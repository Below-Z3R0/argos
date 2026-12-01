// Package rerank scores (query, passage) pairs with a cross-encoder.
//
// The bge-reranker export used here is an XLM-R encoder: it expects
// <s> query </s> </s> passage </s> and returns one logit per pair. The score is
// squashed with a sigmoid so the output is comparable and filterable.
package rerank

import (
	"bufio"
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

// tokenizer is the part of the Rust tokenizer that the module uses.
//
// It is an interface so the tests can substitute one that records what
// happens to it: the tokenizer is native memory and the module has to
// release it exactly once.
type tokenizer interface {
	EncodeWithOptionsErr(text string, addSpecialTokens bool,
		opts ...tokenizers.EncodeOption) (tokenizers.Encoding, error)
	Close() error
}

// openTokenizer opens the tokenizer file.
//
// It is a variable so the tests can put a fake in its place.
var openTokenizer = func(path string) (tokenizer, error) {
	tok, err := tokenizers.FromFile(path)
	if err != nil {
		return nil, err
	}
	return tok, nil
}

// Reranker is a cross-encoder session.
type Reranker struct {
	session   *ort.DynamicAdvancedSession
	tok       tokenizer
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
	tok, err := openTokenizer(opts.TokenizerPath)
	if err != nil {
		return nil, fmt.Errorf("rerank: tokenizer: %w", err)
	}
	// From here on the tokenizer belongs to this function: every failure
	// has to release it, because its memory is native and a failed load
	// would leave it alive until the process ends.
	opened := false
	defer func() {
		if !opened {
			_ = tok.Close()
		}
	}()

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
	opened = true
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

// Close releases the session and the tokenizer.
//
// It is safe to call it more than once: the second call does nothing and
// returns nil. The state of the object says that it is no longer usable,
// so a Score after a Close fails with an error instead of reaching a
// released session.
func (r *Reranker) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session == nil && r.tok == nil {
		return nil
	}
	var err error
	if r.session != nil {
		err = r.session.Destroy()
		r.session = nil
	}
	if r.tok != nil {
		if cerr := r.tok.Close(); err == nil {
			err = cerr
		}
		r.tok = nil
	}
	return err
}

// Provider reports the execution provider in use.
func (r *Reranker) Provider() string { return r.provider }

// Score returns one probability per passage, batched.
func (r *Reranker) Score(ctx context.Context, query string, passages []string) ([]float32, error) {
	pairs, err := r.buildPairs(query, passages)
	if err != nil {
		return nil, err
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

// buildPairs tokenizes every passage under the lock that Close takes: the
// tokenizer is freed by Close and encoding into a freed tokenizer is a crash.
func (r *Reranker) buildPairs(query string, passages []string) ([][]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tok == nil {
		return nil, errors.New("rerank: the reranker is closed")
	}
	pairs := make([][]int64, len(passages))
	for i, p := range passages {
		ids, err := r.buildPair(query, p)
		if err != nil {
			return nil, err
		}
		pairs[i] = ids
	}
	return pairs, nil
}

func (r *Reranker) runBatch(pairs [][]int64) ([]float32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session == nil {
		return nil, errors.New("rerank: the reranker is closed")
	}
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
	if r.tok == nil {
		return nil, errors.New("rerank: the reranker is closed")
	}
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

// specialIDs reads the ids of <s> and </s> without materializing the
// vocabulary.
//
// The tokenizer of a reranker is a 16 MB file whose vocabulary has 250002
// entries. Parsing it whole cost 320 ms and 135 MiB of allocations per
// load, on a path that runs every time a model is opened.
//
// The scanner walks the file with a streaming decoder: the added tokens are
// read first, and the vocabulary is walked only until both markers are
// found. The vocabulary wins over the added tokens, as before.
//
// Tokenizers come in two shapes: Unigram stores vocab as a list of
// [token, score] pairs (the index is the id), BPE stores a token->id map.
// Added tokens are checked too because some exports only declare the
// markers there.
func specialIDs(path string) ([2]int64, error) {
	var ids [2]int64
	var found [2]bool
	file, err := os.Open(path)
	if err != nil {
		return ids, err
	}
	defer file.Close()
	dec := json.NewDecoder(bufio.NewReader(file))
	dec.UseNumber()
	open, err := dec.Token()
	if err != nil {
		return ids, fmt.Errorf("rerank: parse tokenizer: %w", err)
	}
	if delim, ok := open.(json.Delim); !ok || delim != '{' {
		return ids, errors.New("rerank: parse tokenizer: the file is not a JSON object")
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ids, fmt.Errorf("rerank: parse tokenizer: %w", err)
		}
		switch name, _ := key.(string); name {
		case "added_tokens":
			var added []addedToken
			if err := dec.Decode(&added); err != nil {
				return ids, fmt.Errorf("rerank: parse tokenizer: %w", err)
			}
			for _, t := range added {
				setSpecial(&ids, &found, t.Content, t.ID)
			}
		case "model":
			done, err := scanModel(dec, &ids, &found)
			if err != nil {
				return ids, err
			}
			if done {
				return finishSpecial(ids, found)
			}
		default:
			if err := skipValue(dec); err != nil {
				return ids, fmt.Errorf("rerank: parse tokenizer: %w", err)
			}
		}
	}
	return finishSpecial(ids, found)
}

// addedToken is an entry of the added_tokens list of a tokenizer.
type addedToken struct {
	ID      int64  `json:"id"`
	Content string `json:"content"`
}

// setSpecial records the id of a marker token, if it is one.
func setSpecial(ids *[2]int64, found *[2]bool, token string, id int64) {
	switch token {
	case "<s>":
		ids[0], found[0] = id, true
	case "</s>":
		ids[1], found[1] = id, true
	}
}

// finishSpecial reports the ids found, or the error that says they are
// missing.
func finishSpecial(ids [2]int64, found [2]bool) ([2]int64, error) {
	if !found[0] || !found[1] {
		return ids, fmt.Errorf("rerank: tokenizer does not declare <s> and </s> (found %v/%v)", found[0], found[1])
	}
	return ids, nil
}

// scanModel reads the vocabulary of the model section of a tokenizer.
//
// It reports whether both markers were found, in which case the caller
// stops: the rest of a 250002 entry vocabulary is not interesting.
func scanModel(dec *json.Decoder, ids *[2]int64, found *[2]bool) (bool, error) {
	open, err := dec.Token()
	if err != nil {
		return false, fmt.Errorf("rerank: parse tokenizer: %w", err)
	}
	if delim, ok := open.(json.Delim); !ok || delim != '{' {
		return false, errors.New("rerank: tokenizer has no vocabulary")
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false, fmt.Errorf("rerank: parse tokenizer: %w", err)
		}
		if name, _ := key.(string); name == "vocab" {
			return scanVocab(dec, ids, found)
		}
		if err := skipValue(dec); err != nil {
			return false, fmt.Errorf("rerank: parse tokenizer: %w", err)
		}
	}
	return false, errors.New("rerank: tokenizer has no vocabulary")
}

// scanVocab walks the vocabulary of a tokenizer.
//
// A Unigram vocabulary is a list of [token, score] pairs and the id is the
// index of the pair. A BPE vocabulary is a map and the id is the value.
// The walk stops as soon as both markers are found in the vocabulary.
func scanVocab(dec *json.Decoder, ids *[2]int64, found *[2]bool) (bool, error) {
	open, err := dec.Token()
	if err != nil {
		return false, fmt.Errorf("rerank: parse tokenizer: %w", err)
	}
	delim, ok := open.(json.Delim)
	if !ok {
		return false, errors.New("rerank: tokenizer has no vocabulary")
	}
	var inVocab [2]bool
	switch delim {
	case '[':
		index := int64(0)
		for dec.More() {
			token, ok, err := firstString(dec)
			if err != nil {
				return false, fmt.Errorf("rerank: parse unigram vocab: %w", err)
			}
			if ok {
				switch token {
				case "<s>":
					ids[0], inVocab[0] = index, true
				case "</s>":
					ids[1], inVocab[1] = index, true
				}
			}
			index++
			if inVocab[0] && inVocab[1] {
				found[0], found[1] = true, true
				return true, nil
			}
		}
	case '{':
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return false, fmt.Errorf("rerank: parse bpe vocab: %w", err)
			}
			value, err := dec.Token()
			if err != nil {
				return false, fmt.Errorf("rerank: parse bpe vocab: %w", err)
			}
			id, err := tokenID(value)
			if err != nil {
				return false, fmt.Errorf("rerank: parse bpe vocab: %w", err)
			}
			token, _ := key.(string)
			switch token {
			case "<s>":
				ids[0], inVocab[0] = id, true
			case "</s>":
				ids[1], inVocab[1] = id, true
			}
			if inVocab[0] && inVocab[1] {
				found[0], found[1] = true, true
				return true, nil
			}
		}
	default:
		return false, errors.New("rerank: tokenizer has no vocabulary")
	}
	// The vocabulary did not declare both markers: the added tokens, if
	// they declared them, still count.
	found[0] = found[0] || inVocab[0]
	found[1] = found[1] || inVocab[1]
	return false, nil
}

// firstString reads the first string of the value the decoder is on and
// skips the rest of it.
//
// The vocabulary of a Unigram tokenizer is a list of pairs, and only the
// first element of each pair is the token. An entry that is not a pair is
// reported as not ok and skipped, the way the old parser skipped it.
func firstString(dec *json.Decoder) (string, bool, error) {
	open, err := dec.Token()
	if err != nil {
		return "", false, err
	}
	delim, ok := open.(json.Delim)
	if !ok || delim != '[' {
		return "", false, errors.New("the entry is not a pair")
	}
	name := ""
	got := false
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return "", false, err
		}
		if delim, ok := token.(json.Delim); ok {
			if err := skipNested(dec, delim); err != nil {
				return "", false, err
			}
			continue
		}
		if !got {
			name, _ = token.(string)
			got = true
		}
	}
	if _, err := dec.Token(); err != nil {
		return "", false, err
	}
	return name, got, nil
}

// tokenID reads the id of a BPE vocabulary entry.
func tokenID(value json.Token) (int64, error) {
	switch v := value.(type) {
	case json.Number:
		return v.Int64()
	case float64:
		return int64(v), nil
	default:
		return 0, errors.New("the id is not a number")
	}
}

// skipValue skips the value the decoder is on.
//
// The value is walked token by token instead of being materialized: the
// normalizer of a tokenizer carries a precompiled charmap of several
// megabytes that nobody reads.
func skipValue(dec *json.Decoder) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	if delim != '[' && delim != '{' {
		return errors.New("unexpected delimiter")
	}
	return skipNested(dec, delim)
}

// skipNested skips the rest of an array or an object whose opening
// delimiter was already read.
func skipNested(dec *json.Decoder, delim json.Delim) error {
	switch delim {
	case '[':
		for dec.More() {
			if err := skipValue(dec); err != nil {
				return err
			}
		}
	case '{':
		for dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			if err := skipValue(dec); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected delimiter")
	}
	_, err := dec.Token()
	return err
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
