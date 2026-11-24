// Package rerank scores (query, passage) pairs with a cross-encoder.
//
// The bge-reranker export used here is an XLM-R encoder: it expects
// <s> query </s> </s> passage </s> and returns one logit per pair. The score is
// squashed with a sigmoid so the output is comparable and filterable.
package rerank

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/daulet/tokenizers"
	ort "github.com/yalue/onnxruntime_go"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/resources"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// Options configures the model session.
type Options struct {
	ModelPath     string
	TokenizerPath string
	LibraryPath   string
	Device        string // auto | cpu | gpu
	GPUIndex      int
	MaxTokens     int
	Threads       int
	BatchSize     int    // pairs per forward pass
	PairTokens    int    // max tokens per pair; 0 uses MaxTokens
	Format        string // ""/xlmr or qwen3 (ChatML seq-cls)
	Instruction   string // reranker task instruction for qwen3
}

// defaultWindow is the token window of the rerankers of the catalogue.
//
// The two rerankers in internal/registry/catalog.yaml declare
// specs.max_tokens: 8192, and the exported model has the position
// embeddings dimensioned for 8192 positions. The window used to be 1024,
// with a per-pair budget of 384, which cut most of every chunk before it
// reached the model. The catalogue is the source of truth and
// TestDefaultWindowMatchesTheCatalog keeps the two in sync.
//
// See bugs.md, BUG-4.
const defaultWindow = 8192

// minPairTokens is the smallest number of tokens one side of a pair keeps
// when the other side needs the room. Below that the side is not worth
// scoring.
const minPairTokens = 16

// applyDefaults fills the options the caller left empty.
func applyDefaults(opts Options) Options {
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = defaultWindow
	}
	if opts.PairTokens <= 0 {
		opts.PairTokens = opts.MaxTokens
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 8
	}
	return opts
}

// Reranker is a cross-encoder session.
type Reranker struct {
	session   *ort.DynamicAdvancedSession
	tok       *tokenizers.Tokenizer
	cls, sep  int64
	maxTokens int
	pairLimit int
	batch     int
	provider  string
	format    string
	instruct  string
	mu        sync.Mutex
}

// New opens the model and reads the pair template from the tokenizer.
func New(opts Options) (*Reranker, error) {
	opts = applyDefaults(opts)
	ids := [2]int64{}
	if opts.Format != "qwen3" {
		var err error
		ids, err = specialIDs(opts.TokenizerPath)
		if err != nil {
			return nil, err
		}
	}
	tok, err := tokenizers.FromFile(opts.TokenizerPath)
	if err != nil {
		return nil, fmt.Errorf("rerank: tokenizer: %w", err)
	}

	// One environment per process, shared with embed. The library is
	// resolved with the same discovery as the rest of the app: the copy
	// Argos bundles wins over the system package, which can be older than
	// the API the Go binding asks for.
	lib := resolveLibrary(opts.LibraryPath)
	if err := runtime.InitORT(lib); err != nil {
		return nil, fmt.Errorf("rerank: onnxruntime %s: %w", lib, err)
	}
	so, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer so.Destroy()
	if opts.Threads > 0 {
		if err := so.SetIntraOpNumThreads(opts.Threads); err != nil {
			return nil, err
		}
	}
	if err := so.SetGraphOptimizationLevel(ort.GraphOptimizationLevelEnableAll); err != nil {
		return nil, err
	}
	provider := attachProvider(so, opts)

	session, err := ort.NewDynamicAdvancedSession(
		opts.ModelPath,
		[]string{"input_ids", "attention_mask"},
		[]string{"logits"},
		so,
	)
	if err != nil {
		return nil, fmt.Errorf("rerank: open session: %w", err)
	}
	return &Reranker{
		session: session, tok: tok, cls: ids[0], sep: ids[1],
		maxTokens: opts.MaxTokens, pairLimit: opts.PairTokens, batch: opts.BatchSize,
		provider: provider, format: opts.Format, instruct: opts.Instruction,
	}, nil
}

// resolveLibrary picks the ONNX Runtime shared library to load.
//
// An explicit path always wins. Without one, the discovery of
// internal/runtime runs: the copy Argos bundles under its home wins over
// the system package, because the system one can be older than the API the
// Go binding asks for (ORT 1.29 against a binding that wants API 31).
//
// The module used to go straight to /usr/lib/libonnxruntime.so, so a
// consumer that did not pass LibraryPath got an error that said nothing
// about where the runtime really comes from. See bugs.md, BUG-3.
func resolveLibrary(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return runtime.DiscoverRuntime(config.Home())
}

// Close releases the session.
func (r *Reranker) Close() error {
	_ = r.tok.Close()
	return r.session.Destroy()
}

// Provider reports the execution provider in use.
func (r *Reranker) Provider() string { return r.provider }

// Score returns one probability per passage, batched.
func (r *Reranker) Score(ctx context.Context, query string, passages []string) ([]float32, error) {
	pairs := make([][]int64, len(passages))
	for i, p := range passages {
		ids, err := r.buildPair(query, p)
		if err != nil {
			return nil, err
		}
		pairs[i] = ids
	}
	out := make([]float32, len(pairs))
	for start := 0; start < len(pairs); start += r.batch {
		end := start + r.batch
		if end > len(pairs) {
			end = len(pairs)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		scores, err := r.runBatch(pairs[start:end])
		if err != nil {
			return nil, err
		}
		copy(out[start:end], scores)
	}
	return out, nil
}

// window is the number of tokens a pair may occupy, specials included.
//
// It is the smaller of the per-pair budget and the window of the model:
// PairTokens is what the caller wants per pair, MaxTokens is what the
// model accepts. The catalogue declares 8192 for both rerankers.
//
// See bugs.md, BUG-4.
func (r *Reranker) window() int {
	limit := r.pairLimit
	if limit <= 0 || limit > r.maxTokens {
		limit = r.maxTokens
	}
	if limit <= 0 {
		limit = defaultWindow
	}
	return limit
}

// buildPair assembles <s> query </s> </s> passage </s> and cuts it so the
// pair always fits the window of the model.
//
// The passage is cut first: it is the long side and the chunker decides its
// length. The query is cut only when it alone does not fit, and then the
// room left is shared between the two sides, so the passage still has
// something to score.
//
// A pair that exceeds the window is what used to break the model: the
// position embeddings are dimensioned for the window of the catalogue
// (8192) and a longer sequence goes out of range.
//
// See bugs.md, BUG-4 and BUG-5.
func (r *Reranker) buildPair(query, passage string) ([]int64, error) {
	if r.format == "qwen3" {
		return r.buildQwenPair(query, passage)
	}
	q, err := r.encode(query)
	if err != nil {
		return nil, err
	}
	p, err := r.encode(passage)
	if err != nil {
		return nil, err
	}
	const specials = 4 // <s> q </s> </s> p </s>
	avail := r.window() - specials
	if avail < 1 {
		return nil, fmt.Errorf("rerank: the window of %d tokens is too small for a pair", r.window())
	}
	// The query never takes more than half of the window, so a runaway
	// query cannot leave the passage with nothing to score.
	if qMax := avail / 2; len(q) > qMax {
		q = q[:qMax]
	}
	budget := avail - len(q)
	if len(p) > budget {
		p = p[:budget]
	}
	ids := make([]int64, 0, len(q)+len(p)+specials)
	ids = append(ids, r.cls)
	ids = append(ids, q...)
	ids = append(ids, r.sep, r.sep)
	ids = append(ids, p...)
	ids = append(ids, r.sep)
	return ids, nil
}

// qwenPrefix and qwenSuffix are the ChatML wrapper Qwen3-Reranker was trained
// with. The seq-cls export folds the yes/no classifier into a single score
// head, so the whole prompt is plain text: no manual <s> pair is involved.
const (
	qwenPrefix = `<|im_start|>system
Judge whether the Document meets the requirements based on the Query and the Instruct provided. Note that the answer can only be "yes" or "no".<|im_end|>
<|im_start|>user
`
	qwenSuffix = `<|im_end|>
<|im_start|>assistant


`
	qwenDefaultInstruct = "Given a web search query, retrieve relevant passages that answer the query"
)

// buildQwenPair assembles the ChatML prompt and cuts it so the pair always
// fits the window of the model.
//
// The suffix (the assistant tail) is never cut: cutting it changes the
// scoring head. The document is cut first, and the query only when it alone
// does not fit. The query is part of the prefix, so cutting it means
// rebuilding the prompt with a shorter query.
//
// See bugs.md, BUG-4 and BUG-5.
func (r *Reranker) buildQwenPair(query, passage string) ([]int64, error) {
	instruct := r.instruct
	if instruct == "" {
		instruct = qwenDefaultInstruct
	}
	suf, err := r.encode(qwenSuffix)
	if err != nil {
		return nil, err
	}
	doc, err := r.encode(passage)
	if err != nil {
		return nil, err
	}
	head := func(q string) string {
		return qwenPrefix + "<Instruct>: " + instruct + "\n\n<Query>: " + q + "\n\n<Document>: "
	}
	pre, err := r.encode(head(query))
	if err != nil {
		return nil, err
	}
	// The query is inside the prefix, so the pair only fits if the query
	// fits. It is cut at word boundaries and the prompt is rebuilt.
	for len(pre)+len(suf)+minPairTokens > r.window() {
		excess := len(pre) + len(suf) + minPairTokens - r.window()
		shorter, err := r.shorterQuery(query, excess)
		if err != nil {
			return nil, err
		}
		if shorter == query {
			return nil, fmt.Errorf("rerank: the qwen3 prompt does not fit the window of %d tokens", r.window())
		}
		query = shorter
		pre, err = r.encode(head(query))
		if err != nil {
			return nil, err
		}
	}
	avail := r.window() - len(pre) - len(suf)
	if avail < 1 {
		return nil, fmt.Errorf("rerank: the window of %d tokens is too small for the qwen3 prompt", r.window())
	}
	if len(doc) > avail {
		doc = doc[:avail]
	}
	ids := make([]int64, 0, len(pre)+len(doc)+len(suf))
	ids = append(ids, pre...)
	ids = append(ids, doc...)
	ids = append(ids, suf...)
	return ids, nil
}

// shorterQuery cuts the tail of a query so that its encoding loses at
// least excess tokens.
//
// The cut is at word boundaries: half a word is not a word. The beginning
// of the query is kept, because that is where the intent usually is.
func (r *Reranker) shorterQuery(query string, excess int) (string, error) {
	if excess <= 0 {
		return query, nil
	}
	words := strings.Fields(query)
	if len(words) == 0 {
		return "", nil
	}
	ids, err := r.encode(query)
	if err != nil {
		return "", err
	}
	target := len(ids) - excess
	if target < 0 {
		target = 0
	}
	// The longest prefix of words that fits the target.
	lo, hi, best := 0, len(words), 0
	for lo <= hi {
		mid := (lo + hi) / 2
		cand, err := r.encode(strings.Join(words[:mid], " "))
		if err != nil {
			return "", err
		}
		if len(cand) <= target {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return strings.Join(words[:best], " "), nil
}
func (r *Reranker) runBatch(pairs [][]int64) ([]float32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows := len(pairs)
	maxLen := 0
	for _, p := range pairs {
		if len(p) > maxLen {
			maxLen = len(p)
		}
	}
	ids := make([]int64, rows*maxLen)
	mask := make([]int64, rows*maxLen)
	for i, p := range pairs {
		for j, id := range p {
			ids[i*maxLen+j] = id
			mask[i*maxLen+j] = 1
		}
	}
	idsTensor, err := ort.NewTensor(ort.NewShape(int64(rows), int64(maxLen)), ids)
	if err != nil {
		return nil, err
	}
	defer idsTensor.Destroy()
	maskTensor, err := ort.NewTensor(ort.NewShape(int64(rows), int64(maxLen)), mask)
	if err != nil {
		return nil, err
	}
	defer maskTensor.Destroy()

	outputs := make([]ort.Value, 1)
	if err := r.session.Run([]ort.Value{idsTensor, maskTensor}, outputs); err != nil {
		return nil, fmt.Errorf("rerank: run: %w", err)
	}
	logits, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, errors.New("rerank: unexpected output type")
	}
	defer logits.Destroy()
	data := logits.GetData()
	width, err := logitWidth(logits.GetShape(), len(data), rows)
	if err != nil {
		return nil, err
	}
	out := make([]float32, rows)
	for i := 0; i < rows; i++ {
		out[i] = float32(1 / (1 + math.Exp(-float64(data[i*width]))))
	}
	return out, nil
}

// logitWidth says how many values each row of the logits tensor has.
//
// The score of a pair is the first column of its row. The models of the
// catalogue export [batch, 1], but a two-class head exports [batch, 2], and
// then the flat buffer has to be read row by row: data[i*1] would read the
// second column of the previous row and hand every pair somebody else's
// score. See bugs.md, BUG-1.
//
// The width comes from the buffer itself (values per row) and is checked
// against the shape the runtime reported, so a tensor that does not line up
// with the number of pairs is an error instead of a shifted score.
func logitWidth(shape ort.Shape, values, rows int) (int, error) {
	if rows <= 0 {
		return 0, errors.New("rerank: no pairs to score")
	}
	if values%rows != 0 {
		return 0, fmt.Errorf("rerank: output has %d values for %d pairs", values, rows)
	}
	width := values / rows
	if len(shape) >= 2 {
		declared := int(shape[len(shape)-1])
		if declared > 0 && declared != width {
			return 0, fmt.Errorf("rerank: logits shape %v does not match %d values for %d pairs", shape, values, rows)
		}
	}
	if width != 1 && width != 2 {
		return 0, fmt.Errorf("rerank: unsupported logits width %d: the model must emit one or two columns", width)
	}
	return width, nil
}

func (r *Reranker) encode(text string) ([]int64, error) {
	enc, err := r.tok.EncodeWithOptionsErr(text, false)
	if err != nil {
		return nil, fmt.Errorf("rerank: tokenize: %w", err)
	}
	out := make([]int64, len(enc.IDs))
	for i, id := range enc.IDs {
		out[i] = int64(id)
	}
	return out, nil
}

// specialIDs reads the ids of <s> and </s>. Tokenizers come in two shapes:
// Unigram stores vocab as a list of [token, score] pairs (the index is the
// id), BPE stores a token->id map. Added tokens are checked first because
// some exports only declare the markers there.
func specialIDs(path string) ([2]int64, error) {
	var ids [2]int64
	var found [2]bool
	data, err := os.ReadFile(path)
	if err != nil {
		return ids, err
	}
	var doc struct {
		AddedTokens []struct {
			ID      int64  `json:"id"`
			Content string `json:"content"`
		} `json:"added_tokens"`
		Model struct {
			Vocab json.RawMessage `json:"vocab"`
		} `json:"model"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return ids, fmt.Errorf("rerank: parse tokenizer: %w", err)
	}
	set := func(token string, id int64) {
		switch token {
		case "<s>":
			ids[0], found[0] = id, true
		case "</s>":
			ids[1], found[1] = id, true
		}
	}
	for _, t := range doc.AddedTokens {
		set(t.Content, t.ID)
	}
	vocab := strings.TrimSpace(string(doc.Model.Vocab))
	switch {
	case strings.HasPrefix(vocab, "["):
		var pairs []json.RawMessage
		if err := json.Unmarshal(doc.Model.Vocab, &pairs); err != nil {
			return ids, fmt.Errorf("rerank: parse unigram vocab: %w", err)
		}
		for i, raw := range pairs {
			var pair []json.RawMessage
			if err := json.Unmarshal(raw, &pair); err != nil || len(pair) == 0 {
				continue
			}
			var token string
			if err := json.Unmarshal(pair[0], &token); err != nil {
				continue
			}
			set(token, int64(i))
		}
	case strings.HasPrefix(vocab, "{"):
		var table map[string]int64
		if err := json.Unmarshal(doc.Model.Vocab, &table); err != nil {
			return ids, fmt.Errorf("rerank: parse bpe vocab: %w", err)
		}
		for token, id := range table {
			set(token, id)
		}
	default:
		return ids, errors.New("rerank: tokenizer has no vocabulary")
	}
	if !found[0] || !found[1] {
		return ids, fmt.Errorf("rerank: tokenizer does not declare <s> and </s> (found %v/%v)", found[0], found[1])
	}
	return ids, nil
}

// attachProvider mirrors the embedding policy: a discrete GPU first, then the
// integrated one, then CPU.
func attachProvider(so *ort.SessionOptions, opts Options) string {
	if opts.Device == "cpu" || opts.Device == "" {
		return "CPU"
	}
	gpus := resources.Detect()
	if len(gpus) == 0 {
		return "CPU"
	}
	var gpu resources.GPU
	if opts.GPUIndex >= 0 && opts.GPUIndex < len(gpus) {
		gpu = gpus[opts.GPUIndex]
	} else if best, ok := resources.Best(gpus); ok {
		gpu = best
	}
	switch gpu.Provider() {
	case "CUDA":
		if err := so.AppendExecutionProvider("CUDAExecutionProvider", map[string]string{"device_id": strconv.Itoa(gpu.Index)}); err == nil {
			return "CUDA"
		}
	case "ROCM":
		if err := so.AppendExecutionProvider("ROCMExecutionProvider", nil); err == nil {
			return "ROCM"
		}
	case "OpenVINO":
		if err := so.AppendExecutionProvider("OpenVINOExecutionProvider", map[string]string{"device_type": "GPU"}); err == nil {
			return "OpenVINO"
		}
	}
	return "CPU"
}
