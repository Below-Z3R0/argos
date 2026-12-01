package embed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/daulet/tokenizers"
	ort "github.com/yalue/onnxruntime_go"

	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/resources"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// ORTOptions configures a model session.
type ORTOptions struct {
	ModelPath     string
	TokenizerPath string
	LibraryPath   string // libonnxruntime.so; empty uses the system path
	Name          string
	Dims          int
	MaxTokens     int
	Pooling       string // last_token | mean | cls
	QueryInstruct string
	Prefixes      registry.Prefixes
	Threads       int
	BatchSize     int    // passages per forward pass; 1 disables batching
	Device        string // auto | cpu | gpu
	GPUIndex      int    // -1 = let auto choose
	// CPUArena keeps the runtime's CPU arena. The arena never returns memory
	// to the system, so unloading leaves the RSS high; off by default.
	CPUArena bool
}

// TooLongError reports that an input did not fit the model's token limit.
//
// The embedder used to cut the token sequence to MaxTokens without saying
// so. Two passages that only differ past the cut reached the model as the
// same sequence, so the model returned the same vector for both: two
// different documents, one point in the space, indistinguishable in the
// ranking. Refusing is the fix: the caller has to know that the text did
// not fit, because the vector would not stand for it.
type TooLongError struct {
	// Label names what was too long: "passage" or "query".
	Label string
	// Index is the position of the input in the batch handed to
	// EmbedPassages, or -1 when the input was not part of a batch.
	Index int
	// Tokens is how many tokens the input had.
	Tokens int
	// MaxTokens is the limit it did not fit.
	MaxTokens int
}

// Error spells out the three numbers the caller needs to report the
// problem: which input, how long it was, and what the limit was.
func (e *TooLongError) Error() string {
	label := e.Label
	if label == "" {
		label = "input"
	}
	if e.Index >= 0 {
		return fmt.Sprintf("embed: %s %d of the batch has %d tokens, the model accepts at most %d",
			label, e.Index, e.Tokens, e.MaxTokens)
	}
	return fmt.Sprintf("embed: the %s has %d tokens, the model accepts at most %d",
		label, e.Tokens, e.MaxTokens)
}

// OverLimitIndex exposes the position of the offending input so a caller
// that owns the batch can name the chunk it came from.
func (e *TooLongError) OverLimitIndex() int { return e.Index }

// ORT runs a transformer encoder/decoder exported to ONNX.
//
// The export used by Qwen3-Embedding keeps the KV cache in the graph, so the
// session expects 2*N empty past_key_values tensors and returns N present
// ones. They are created here and never used for pooling.
type ORT struct {
	session   *ort.DynamicAdvancedSession
	tok       *tokenizers.Tokenizer
	opts      ORTOptions
	inputs    []string
	outputs   []string
	kvInputs  []string
	kvShape   ort.Shape
	kvTensors map[int][]ort.Value
	// kvOrder keeps the batch sizes in use order, oldest first, so the
	// cache stays bounded: every distinct batch size holds one tensor
	// per layer and a long index run can pick many sizes.
	kvOrder   []int
	modelDims int
	dims      int
	indexLast int
	provider  string
	mu        sync.Mutex
}

// initORT delegates to the process-wide initializer: the ONNX Runtime
// environment accepts one initialization, so embed and rerank have to share it
// instead of racing with one sync.Once each.
func initORT(library string) error {
	return runtime.InitORT(library)
}

// discoverRuntime finds the ONNX Runtime to use. The system package may be
// older than the API the Go binding needs, so the bundled copy wins.
func discoverRuntime() string {
	return DiscoverRuntime(os.Getenv("ARGOS_HOME"))
}

// DiscoverRuntime resolves the runtime library: explicit env first, then the
// copy bundled under <home>/runtime, then the system one.
func DiscoverRuntime(home string) string {
	return runtime.DiscoverRuntime(home)
}

// NewORT opens the model and prepares the session.
func NewORT(opts ORTOptions) (*ORT, error) {
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 512
	}
	if opts.Pooling == "" {
		opts.Pooling = "last_token"
	}
	if err := initORT(opts.LibraryPath); err != nil {
		return nil, fmt.Errorf("onnxruntime: %w", err)
	}

	tok, err := tokenizers.FromFile(opts.TokenizerPath)
	if err != nil {
		return nil, fmt.Errorf("embed: load tokenizer %s: %w", opts.TokenizerPath, err)
	}

	infos, outs, err := ort.GetInputOutputInfo(opts.ModelPath)
	if err != nil {
		return nil, fmt.Errorf("embed: inspect model: %w", err)
	}
	var inputNames, outputNames []string
	var kvInputs []string
	var kvHeads, kvDim int
	for _, in := range infos {
		inputNames = append(inputNames, in.Name)
		if strings.HasPrefix(in.Name, "past_key_values.") {
			kvInputs = append(kvInputs, in.Name)
			if len(in.Dimensions) == 4 && in.Dimensions[1] > 0 && in.Dimensions[3] > 0 {
				kvHeads = int(in.Dimensions[1])
				kvDim = int(in.Dimensions[3])
			}
		}
	}
	// Only last_hidden_state is requested. The export also returns 56
	// present.* tensors for the KV cache; asking for them forces the runtime
	// to materialize ~180 MB per 800-token sequence of data nobody reads.
	lastIndex := -1
	modelDims := 0
	for _, out := range outs {
		if out.Name == "last_hidden_state" {
			outputNames = append(outputNames, out.Name)
			lastIndex = 0
			if len(out.Dimensions) > 0 {
				modelDims = int(out.Dimensions[len(out.Dimensions)-1])
			}
		}
	}
	if lastIndex < 0 {
		return nil, errors.New("embed: model has no last_hidden_state output")
	}
	if opts.Dims == 0 {
		opts.Dims = modelDims
	}
	if modelDims == 0 {
		return nil, errors.New("embed: cannot determine the model dimension")
	}
	if opts.Dims > modelDims {
		return nil, fmt.Errorf("embed: dims %d exceeds the model's %d", opts.Dims, modelDims)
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
	if err := so.SetCpuMemArena(opts.CPUArena); err != nil {
		return nil, err
	}
	provider, err := attachProvider(so, opts)
	if err != nil {
		return nil, err
	}

	sess, err := ort.NewDynamicAdvancedSession(opts.ModelPath, inputNames, outputNames, so)
	if err != nil {
		return nil, fmt.Errorf("embed: open session: %w", err)
	}

	if opts.BatchSize <= 0 {
		opts.BatchSize = 1
	}
	o := &ORT{
		session:   sess,
		tok:       tok,
		opts:      opts,
		inputs:    inputNames,
		outputs:   outputNames,
		kvInputs:  kvInputs,
		kvShape:   ort.NewShape(1, int64(kvHeads), 0, int64(kvDim)),
		kvTensors: map[int][]ort.Value{},
		modelDims: modelDims,
		dims:      opts.Dims,
		indexLast: lastIndex,
		provider:  provider,
	}
	if _, err := o.kvFor(1); err != nil {
		sess.Destroy()
		return nil, err
	}
	return o, nil
}

// Close releases the session and the tokenizer.
func (o *ORT) Close() error {
	// The session and the KV tensors are native memory: freeing them while an
	// embedding is still running is a segfault, not an error. Take the same
	// lock the embedding path takes.
	o.mu.Lock()
	defer o.mu.Unlock()
	kvDestroyAll(o.kvTensors)
	o.kvTensors = map[int][]ort.Value{}
	o.kvOrder = nil
	_ = o.tok.Close()
	return o.session.Destroy()
}

// Provider reports the execution provider actually in use.
func (o *ORT) Provider() string { return o.provider }

// attachProvider appends the execution provider the device policy asks for.
// `auto` falls back to CPU when the runtime has no build for the GPU; `gpu`
// fails instead of silently running on CPU.
func attachProvider(so *ort.SessionOptions, opts ORTOptions) (string, error) {
	if opts.Device == "cpu" || opts.Device == "" {
		return "CPU", nil
	}
	gpus := resources.Detect()
	if len(gpus) == 0 {
		if opts.Device == "gpu" {
			return "", errors.New("embed: gpu requested but no GPU was detected")
		}
		return "CPU", nil
	}
	var gpu resources.GPU
	if opts.GPUIndex >= 0 && opts.GPUIndex < len(gpus) {
		gpu = gpus[opts.GPUIndex]
	} else if best, ok := resources.Best(gpus); ok {
		gpu = best
	}
	ep := gpu.Provider()
	if ep == "CPU" {
		return "CPU", nil
	}
	var err error
	switch ep {
	case "CUDA":
		err = so.AppendExecutionProvider("CUDAExecutionProvider", map[string]string{
			"device_id": strconv.Itoa(gpu.Index),
		})
	case "ROCM":
		err = so.AppendExecutionProvider("ROCMExecutionProvider", nil)
	case "OpenVINO":
		err = so.AppendExecutionProvider("OpenVINOExecutionProvider", map[string]string{
			"device_type": "GPU",
		})
	}
	if err == nil {
		return ep, nil
	}
	if opts.Device == "gpu" {
		return "", fmt.Errorf("embed: %s provider unavailable: %w", ep, err)
	}
	return "CPU", nil
}

// Dim implements Embedder.
func (o *ORT) Dim() int { return o.dims }

// Name implements Embedder.
func (o *ORT) Name() string { return o.opts.Name }

// MaxTokens implements Embedder.
func (o *ORT) MaxTokens() int { return o.opts.MaxTokens }

// EmbedQuery embeds a query with the family's instruction or prefix.
func (o *ORT) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefixed := o.opts.Prefixes.Query + text
	if o.opts.QueryInstruct != "" {
		prefixed = "Instruct: " + o.opts.QueryInstruct + "\nQuery: " + text
	}
	return o.embedOne(prefixed, "query", -1)
}

// encode tokenizes a text and refuses to cut it.
//
// The cut used to be silent: the tokens past MaxTokens stopped existing for
// the embedding, so two passages that only differ past the cut reached the
// model as the same sequence and got the same vector. Refusing is the only
// way for the caller to learn that the vector would not stand for the text.
//
// The count is the one of the text as it goes to the model, prefix
// included: that is the sequence whose length the model has to accept.
func (o *ORT) encode(text, label string, index int) ([]int64, error) {
	enc, err := o.tok.EncodeWithOptionsErr(text, true)
	if err != nil {
		return nil, fmt.Errorf("embed: tokenize: %w", err)
	}
	ids := enc.IDs
	if len(ids) == 0 {
		return nil, errors.New("embed: empty input")
	}
	if len(ids) > o.opts.MaxTokens {
		return nil, &TooLongError{
			Label:     label,
			Index:     index,
			Tokens:    len(ids),
			MaxTokens: o.opts.MaxTokens,
		}
	}
	row := make([]int64, len(ids))
	for j, id := range ids {
		row[j] = int64(id)
	}
	return row, nil
}

// kvFor returns one empty KV tensor per layer, cached by batch size.
//
// The cache is bounded: it keeps at most kvCacheCap sizes alive and frees
// the least recently used one to make room for a new one.
//
// The tensors of the batch in flight are never among the freed ones, for
// two reasons: the size being asked for enters the cache after the
// eviction, and every call happens under o.mu (or during construction,
// before the session is shared), which also covers the session run that
// reads them. Destroying a tensor the session still holds would be a
// segfault.
func (o *ORT) kvFor(batch int) ([]ort.Value, error) {
	if v, ok := o.kvTensors[batch]; ok {
		o.kvOrder = kvTouch(o.kvOrder, batch)
		return v, nil
	}
	shape := ort.NewShape(int64(batch), o.kvShape[1], 0, o.kvShape[3])
	out := make([]ort.Value, 0, len(o.kvInputs))
	for range o.kvInputs {
		kv, err := ort.NewEmptyTensor[float32](shape)
		if err != nil {
			for _, t := range out {
				t.Destroy()
			}
			return nil, err
		}
		out = append(out, kv)
	}
	o.kvOrder = kvEvict(o.kvTensors, o.kvOrder, kvCacheCap)
	o.kvTensors[batch] = out
	o.kvOrder = append(o.kvOrder, batch)
	return out, nil
}

// CountTokens returns the token count for the model's tokenizer. It is used by
// the indexer's chunk splitter so the process does not load a second tokenizer.
func (o *ORT) CountTokens(text string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	enc, err := o.tok.EncodeWithOptionsErr(text, true)
	if err != nil {
		return 0
	}
	return len(enc.IDs)
}

// EmbedPassages embeds documents. With BatchSize > 1 it runs one forward
// pass per group of rows that share a token length, so no tensor is ever
// padded; the spike decides whether the batching wins on this hardware.
func (o *ORT) EmbedPassages(ctx context.Context, texts []string) ([][]float32, error) {
	if o.opts.BatchSize <= 1 {
		return o.embedSequential(ctx, texts)
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += o.opts.BatchSize {
		end := start + o.opts.BatchSize
		if end > len(texts) {
			end = len(texts)
		}
		vecs, err := o.embedBatch(ctx, texts[start:end], start)
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (o *ORT) embedSequential(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for i, t := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := o.embedOne(o.opts.Prefixes.Passage+t, "passage", i)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// embedBatch embeds a batch of passages without padding.
//
// The rows are grouped by token length before the forward pass. The export
// quantizes dynamically, so the quantization scales are computed over the
// whole tensor: a padded row changes the vector of the real tokens next to
// it. Grouping by length means every tensor is exact, so a passage's
// vector no longer depends on the width of the other passages.
//
// It still depends on who shares the forward pass: the scale is computed
// over the whole pass, so two rows of the same length change each other.
// See bugs.md.
//
// offset is the position of the first row inside the batch the caller
// handed to EmbedPassages, so the error names the passage the caller knows.
func (o *ORT) embedBatch(ctx context.Context, texts []string, offset int) ([][]float32, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	encoded := make([][]int64, len(texts))
	for i, text := range texts {
		row, err := o.encode(o.opts.Prefixes.Passage+text, "passage", offset+i)
		if err != nil {
			return nil, err
		}
		encoded[i] = row
	}
	return embedGrouped(encoded, o.runGroup)
}

// groupByLength groups the row indexes by token length. The groups come out
// sorted by length and, inside a group, in the order of the input.
func groupByLength(rows [][]int64) [][]int {
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return len(rows[order[a]]) < len(rows[order[b]])
	})
	var groups [][]int
	for _, idx := range order {
		if len(groups) > 0 && len(rows[groups[len(groups)-1][0]]) == len(rows[idx]) {
			groups[len(groups)-1] = append(groups[len(groups)-1], idx)
			continue
		}
		groups = append(groups, []int{idx})
	}
	return groups
}

// embedGrouped runs the rows in groups of equal length and puts the vectors
// back in the order of the input.
//
// The grouping is what keeps the batch free of padding: every forward pass
// sees rows of the same length, so the tensor is exact and a passage's
// vector no longer depends on the width of the other passages.
func embedGrouped(rows [][]int64, run func(group [][]int64) ([][]float32, error)) ([][]float32, error) {
	out := make([][]float32, len(rows))
	for _, group := range groupByLength(rows) {
		chunk := make([][]int64, len(group))
		for i, idx := range group {
			chunk[i] = rows[idx]
		}
		vecs, err := run(chunk)
		if err != nil {
			return nil, err
		}
		if len(vecs) != len(group) {
			return nil, fmt.Errorf("embed: group of %d rows returned %d vectors", len(group), len(vecs))
		}
		for i, idx := range group {
			out[idx] = vecs[i]
		}
	}
	return out, nil
}

// runGroup runs one forward pass over rows that all have the same length.
//
// Every row fills the whole tensor: there is no padding, so the
// attention_mask is all ones and the position_ids restart at zero on each
// row.
func (o *ORT) runGroup(rows [][]int64) ([][]float32, error) {
	batch := len(rows)
	width := len(rows[0])
	inputIDs := make([]int64, batch*width)
	attention := make([]int64, batch*width)
	positions := make([]int64, batch*width)
	for i, row := range rows {
		for j := 0; j < width; j++ {
			idx := i*width + j
			inputIDs[idx] = row[j]
			attention[idx] = 1
			positions[idx] = int64(j)
		}
	}

	idsTensor, err := ort.NewTensor(ort.NewShape(int64(batch), int64(width)), inputIDs)
	if err != nil {
		return nil, err
	}
	defer idsTensor.Destroy()
	maskTensor, err := ort.NewTensor(ort.NewShape(int64(batch), int64(width)), attention)
	if err != nil {
		return nil, err
	}
	defer maskTensor.Destroy()
	posTensor, err := ort.NewTensor(ort.NewShape(int64(batch), int64(width)), positions)
	if err != nil {
		return nil, err
	}
	defer posTensor.Destroy()

	tensors := map[string]ort.Value{"input_ids": idsTensor, "attention_mask": maskTensor, "position_ids": posTensor}
	kvs, err := o.kvFor(batch)
	if err != nil {
		return nil, err
	}
	for i, name := range o.kvInputs {
		tensors[name] = kvs[i]
	}
	inValues := make([]ort.Value, len(o.inputs))
	for i, name := range o.inputs {
		inValues[i] = tensors[name]
	}
	outValues := make([]ort.Value, len(o.outputs))
	if err := o.session.Run(inValues, outValues); err != nil {
		return nil, fmt.Errorf("embed: run batch: %w", err)
	}
	hidden, ok := outValues[o.indexLast].(*ort.Tensor[float32])
	if !ok {
		return nil, errors.New("embed: last_hidden_state has an unexpected type")
	}
	defer hidden.Destroy()
	data := hidden.GetData()
	if len(data) < batch*width*o.modelDims {
		return nil, fmt.Errorf("embed: batch output has %d values", len(data))
	}

	out := make([][]float32, batch)
	for i := range rows {
		row := data[i*width*o.modelDims : (i+1)*width*o.modelDims]
		out[i] = o.pool(row, width)
	}
	return out, nil
}

func (o *ORT) embedOne(text string, label string, index int) ([]float32, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	row, err := o.encode(text, label, index)
	if err != nil {
		return nil, err
	}
	n := len(row)

	inputIDs := make([]int64, n)
	attention := make([]int64, n)
	positions := make([]int64, n)
	for i, id := range row {
		inputIDs[i] = id
		attention[i] = 1
		positions[i] = int64(i)
	}

	tensors := map[string]ort.Value{}
	idsTensor, err := ort.NewTensor(ort.NewShape(1, int64(n)), inputIDs)
	if err != nil {
		return nil, err
	}
	defer idsTensor.Destroy()
	maskTensor, err := ort.NewTensor(ort.NewShape(1, int64(n)), attention)
	if err != nil {
		return nil, err
	}
	defer maskTensor.Destroy()
	posTensor, err := ort.NewTensor(ort.NewShape(1, int64(n)), positions)
	if err != nil {
		return nil, err
	}
	defer posTensor.Destroy()

	tensors["input_ids"] = idsTensor
	tensors["attention_mask"] = maskTensor
	tensors["position_ids"] = posTensor

	// Empty KV cache: the export declares it as an input, so it must be fed.
	// The tensors are reused across calls and freed in Close.
	kvs, err := o.kvFor(1)
	if err != nil {
		return nil, err
	}
	for i, name := range o.kvInputs {
		tensors[name] = kvs[i]
	}

	inValues := make([]ort.Value, len(o.inputs))
	for i, name := range o.inputs {
		v, ok := tensors[name]
		if !ok {
			return nil, fmt.Errorf("embed: no tensor for input %q", name)
		}
		inValues[i] = v
	}
	outValues := make([]ort.Value, len(o.outputs))
	if err := o.session.Run(inValues, outValues); err != nil {
		return nil, fmt.Errorf("embed: run: %w", err)
	}
	for i, v := range outValues {
		if v != nil && i != o.indexLast {
			defer v.Destroy()
		}
	}
	hidden, ok := outValues[o.indexLast].(*ort.Tensor[float32])
	if !ok {
		return nil, errors.New("embed: last_hidden_state has an unexpected type")
	}
	defer hidden.Destroy()

	data := hidden.GetData()
	if len(data) < n*o.modelDims {
		return nil, fmt.Errorf("embed: output has %d values, want %d", len(data), n*o.modelDims)
	}
	return o.pool(data, n), nil
}

// pool reduces the token matrix to one vector and normalizes it.
func (o *ORT) pool(data []float32, n int) []float32 {
	vec := make([]float32, o.modelDims)
	switch o.opts.Pooling {
	case "mean":
		for i := 0; i < n; i++ {
			for d := 0; d < o.modelDims; d++ {
				vec[d] += data[i*o.modelDims+d]
			}
		}
		for d := range vec {
			vec[d] /= float32(n)
		}
	case "cls":
		copy(vec, data[:o.modelDims])
	default: // last_token
		copy(vec, data[(n-1)*o.modelDims:n*o.modelDims])
	}
	// Matryoshka: Qwen3 keeps ~99 % of retrieval quality at half the dims.
	// Truncating after pooling and renormalizing is the documented use.
	if o.dims > 0 && o.dims < len(vec) {
		vec = vec[:o.dims]
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v) * float64(v)
	}
	norm = math.Sqrt(norm)
	if norm > 0 {
		for i := range vec {
			vec[i] = float32(float64(vec[i]) / norm)
		}
	}
	return vec
}
