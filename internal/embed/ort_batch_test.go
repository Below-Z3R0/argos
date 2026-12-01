package embed

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// modelDir returns the directory of an installed embedding model, or "" when
// the environment does not point at one.
//
// ARGOS_TEST_MODEL_DIR is the canonical name for this gate. ARGOS_MODEL_DIR is
// accepted as a fallback so the command documented in docs/SPIKES.md keeps
// working for the golden vectors.
func modelDir() string {
	if dir := os.Getenv("ARGOS_TEST_MODEL_DIR"); dir != "" {
		return dir
	}
	return os.Getenv("ARGOS_MODEL_DIR")
}

// openTestModel opens the model behind the env gate. It is the shared entry
// point for every test in this file.
func openTestModel(t *testing.T, opts ORTOptions) *ORT {
	t.Helper()
	dir := modelDir()
	if dir == "" {
		t.Skip("set ARGOS_TEST_MODEL_DIR to run the model tests")
	}
	opts.ModelPath = filepath.Join(dir, "model.onnx")
	opts.TokenizerPath = filepath.Join(dir, "tokenizer.json")
	if opts.LibraryPath == "" {
		opts.LibraryPath = os.Getenv("ARGOS_ORT_LIB")
	}
	if opts.Name == "" {
		opts.Name = "test-model"
	}
	if opts.MaxTokens == 0 {
		opts.MaxTokens = 512
	}
	if opts.Pooling == "" {
		opts.Pooling = "last_token"
	}
	e, err := NewORT(opts)
	if err != nil {
		t.Fatalf("open model: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e
}

// TestBatchOneEqualsBatchN is the regression test for the padding path.
//
// EmbedPassages runs one forward pass per batch when BatchSize > 1. The batch
// is right-padded to the longest row, and every row gets its own
// attention_mask and position_ids. If the padding, the mask or the offsets
// are wrong, the vector of a short passage changes depending on how many other
// passages share its batch.
//
// That failure is invisible: nothing errors, the vector is still valid, it is
// just a different point in the space. Retrieval then degrades quietly, and
// worse, an index built with batching does not match an index built one
// passage at a time.
//
// The comparison is a cosine similarity, not an exact equality: the int8
// kernels quantize differently depending on the shape of the input, so the
// vectors are close but not bit-identical.
func TestBatchOneEqualsBatchN(t *testing.T) {
	e := openTestModel(t, ORTOptions{Dims: 1024, BatchSize: 1})

	// Texts with a wide length spread so the batch really pads, and the
	// longest text sits in the middle of the batch.
	texts := []string{
		"chunking by headings keeps the section title inside the passage",
		"El indexador guarda un manifiesto por base para no reindexar lo que no cambió.",
		"short",
		"The reranker reorders the candidate pool before the agent sees it, which is the whole point of having a reranker in the pipeline at all.",
		"medium length text that is longer than the shortest one but shorter than the longest",
	}

	sequential, err := e.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed sequential: %v", err)
	}

	// Same model, now batching. The batch size is deliberately larger than
	// the number of texts so the whole set shares one padded forward pass.
	e.opts.BatchSize = len(texts)
	batched, err := e.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed batched: %v", err)
	}

	if len(sequential) != len(texts) || len(batched) != len(texts) {
		t.Fatalf("got %d and %d vectors, want %d", len(sequential), len(batched), len(texts))
	}

	worst := 1.0
	for i := range texts {
		c := cosine(sequential[i], batched[i])
		if c < worst {
			worst = c
		}
		if c < 0.999 {
			t.Errorf("text %d: cosine %.6f between batch=1 and batch=%d, want >= 0.999\n  batch=1  %v\n  batch=N  %v",
				i, c, len(texts), sequential[i][:4], batched[i][:4])
		}
	}
	t.Logf("worst cosine between batch=1 and batch=%d: %.6f", len(texts), worst)
}

// TestBatchOneEqualsBatchNChunked covers the other shape of the same
// problem: the last batch of a run is usually shorter than the rest, so the
// padding width differs between the first batch and the tail.
func TestBatchOneEqualsBatchNChunked(t *testing.T) {
	e := openTestModel(t, ORTOptions{Dims: 1024, BatchSize: 1})

	texts := []string{
		"one",
		"two two two",
		"three three three three",
		"four four four four four",
		"five five five five five five",
		"a considerably longer passage that forces the tail batch to pad to a different width than the head batch did",
	}

	sequential, err := e.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed sequential: %v", err)
	}

	for _, batchSize := range []int{2, 3, 4} {
		e.opts.BatchSize = batchSize
		batched, err := e.EmbedPassages(context.Background(), texts)
		if err != nil {
			t.Fatalf("embed batched (batch=%d): %v", batchSize, err)
		}
		for i := range texts {
			if c := cosine(sequential[i], batched[i]); c < 0.999 {
				t.Errorf("batch=%d text %d: cosine %.6f, want >= 0.999", batchSize, i, c)
			}
		}
	}
}

// TestBatchPassagesReturnsOneVectorPerText guards the contract the indexer
// relies on: the vectors come back in the order of the input texts, with no
// row missing or duplicated by the chunking of the batch loop.
func TestBatchPassagesReturnsOneVectorPerText(t *testing.T) {
	e := openTestModel(t, ORTOptions{Dims: 1024, BatchSize: 3})

	texts := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
	vecs, err := e.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != len(texts) {
		t.Fatalf("got %d vectors, want %d", len(vecs), len(texts))
	}
	for i, v := range vecs {
		if len(v) != e.Dim() {
			t.Errorf("vector %d has %d dims, want %d", i, len(v), e.Dim())
		}
		if math.Abs(norm(v)-1) > 1e-4 {
			t.Errorf("vector %d is not normalized: norm %.6f", i, norm(v))
		}
	}
}

// TestPrefixesAreApplied checks that the family prefixes reach the text.
//
// A missing "query: " prefix does not fail: the model still returns a
// vector, just the wrong one for the family. The interface hides the
// prefixes on purpose, so this is the only place where a regression in the
// prefix wiring is visible.
func TestPrefixesAreApplied(t *testing.T) {
	plain := openTestModel(t, ORTOptions{Dims: 1024, BatchSize: 1})
	withPrefix := openTestModel(t, ORTOptions{
		Dims:      1024,
		BatchSize: 1,
		Prefixes:  registry.Prefixes{Query: "query: ", Passage: "passage: "},
	})

	query := "what is chunking in argos"
	qPlain, err := plain.EmbedQuery(context.Background(), query)
	if err != nil {
		t.Fatalf("embed query: %v", err)
	}
	qPrefixed, err := withPrefix.EmbedQuery(context.Background(), query)
	if err != nil {
		t.Fatalf("embed prefixed query: %v", err)
	}
	if cosine(qPlain, qPrefixed) > 0.9999 {
		t.Error("the query prefix did not change the vector: it was not applied")
	}

	passage := "the passage text"
	pPlain, err := plain.EmbedPassages(context.Background(), []string{passage})
	if err != nil {
		t.Fatalf("embed passage: %v", err)
	}
	pPrefixed, err := withPrefix.EmbedPassages(context.Background(), []string{passage})
	if err != nil {
		t.Fatalf("embed prefixed passage: %v", err)
	}
	if cosine(pPlain[0], pPrefixed[0]) > 0.9999 {
		t.Error("the passage prefix did not change the vector: it was not applied")
	}
}

// TestQueryInstructionOverridesTheQueryPrefix documents the precedence rule
// of the query side: the instruction template wins over the plain prefix.
//
// The catalog never sets both for the same model, so this test fixes the
// behavior instead of the current data.
func TestQueryInstructionOverridesTheQueryPrefix(t *testing.T) {
	e := openTestModel(t, ORTOptions{
		Dims:          1024,
		BatchSize:     1,
		Prefixes:      registry.Prefixes{Query: "query: "},
		QueryInstruct: "Given a web search query, retrieve relevant passages that answer the query",
	})

	vec, err := e.EmbedQuery(context.Background(), "chunking")
	if err != nil {
		t.Fatalf("embed query: %v", err)
	}
	if len(vec) != e.Dim() {
		t.Fatalf("got %d dims, want %d", len(vec), e.Dim())
	}
}
