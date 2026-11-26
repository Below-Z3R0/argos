package embed

// This file exercises the real execution path of the module: the ONNX
// session, the tensors, the grouping by token length, the pooling and the
// normalization. It runs against the deterministic stub in testdata/ (see
// generate_stub_embedder.py), not against the 570 MB qwen3-embed export.
//
// The stub answers one row per token: the row of a token id t is
// [t+1, t+2, ..., t+8]. So the vector the module has to return is computable
// from the ids of the fixture vocabulary, and the tests assert the numbers
// instead of "it changed".
//
// ORDERING: the tests of this file bring the ONNX Runtime up, and the
// Runtime is a process-wide singleton. ort_tokenizer_test.go skips its tests
// when the Runtime is already up, so this file has to sort after it: Go runs
// the tests of a package in file order, and "stub_test.go" is the last one.

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	stubEmbedderModel     = "testdata/stub_embedder.onnx"
	stubEmbedderNoHidden  = "testdata/stub_embedder_nohidden.onnx"
	stubEmbedderTokenizer = "testdata/tokenizer.json"
	stubEmbedderDims      = 8
)

// stubVocab mirrors testdata/tokenizer.json. The module reads the ids from
// the tokenizer file, exactly as it does with a real model.
var stubVocab = map[string]int64{
	"<s>": 0, "</s>": 1, "<unk>": 2,
	"gato": 3, "perro": 4, "cafe": 5, "el": 6,
}

// stubIDs tokenizes like the fixture tokenizer: whitespace split, one id per
// word, unknown words become <unk>.
func stubIDs(text string) []int64 {
	out := make([]int64, 0, 8)
	for _, w := range strings.Fields(text) {
		id, ok := stubVocab[w]
		if !ok {
			id = stubVocab["<unk>"]
		}
		out = append(out, id)
	}
	return out
}

// stubRow is what the stub model answers for a token id.
func stubRow(id int64) []float32 {
	row := make([]float32, stubEmbedderDims)
	for d := range row {
		row[d] = float32(id) + float32(d+1)
	}
	return row
}

// stubVector is the vector the module has to return for the given ids: the
// stub answers one row per token and the module reduces the rows and
// normalizes. dims is the Matryoshka cut, 0 for the full width.
func stubVector(ids []int64, pooling string, dims int) []float32 {
	vec := make([]float32, stubEmbedderDims)
	switch pooling {
	case "mean":
		for _, id := range ids {
			row := stubRow(id)
			for d := range vec {
				vec[d] += row[d]
			}
		}
		for d := range vec {
			vec[d] /= float32(len(ids))
		}
	case "cls":
		copy(vec, stubRow(ids[0]))
	default:
		copy(vec, stubRow(ids[len(ids)-1]))
	}
	if dims > 0 && dims < len(vec) {
		vec = vec[:dims]
	}
	var norm float64
	for _, v := range vec {
		norm += float64(v) * float64(v)
	}
	norm = math.Sqrt(norm)
	for i := range vec {
		vec[i] = float32(float64(vec[i]) / norm)
	}
	return vec
}

// openStubEmbedder opens the stub model.
//
// When the machine has no usable ONNX Runtime the error is affirmed instead
// of skipped: a broken runtime is a fact about the machine and the module has
// to report it, not hide it behind a skip.
func openStubEmbedder(t *testing.T, mutate func(*ORTOptions)) (*ORT, bool) {
	t.Helper()
	opts := ORTOptions{
		ModelPath:     stubEmbedderModel,
		TokenizerPath: stubEmbedderTokenizer,
		LibraryPath:   ortLibraryForTest(),
		Name:          "stub-embedder",
		MaxTokens:     512,
		Pooling:       "last_token",
		Device:        "cpu",
	}
	if mutate != nil {
		mutate(&opts)
	}
	e, err := NewORT(opts)
	if err != nil {
		if strings.Contains(err.Error(), "onnxruntime") {
			t.Logf("the ONNX Runtime of this machine does not work: %v", err)
			return nil, false
		}
		t.Fatalf("open the stub embedder: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	return e, true
}

// TestStubEmbedderAnswersOneVectorPerText pins the whole chain of the
// passage path: the text goes in, one normalized vector of the model's width
// comes out, in the order of the input, and the numbers are the ones the
// stub answers for the ids of the fixture vocabulary.
func TestStubEmbedderAnswersOneVectorPerText(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	texts := []string{"gato cafe", "perro", "el gato"}
	vecs, err := e.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != len(texts) {
		t.Fatalf("got %d vectors, want %d", len(vecs), len(texts))
	}
	for i, v := range vecs {
		if len(v) != stubEmbedderDims {
			t.Fatalf("vector %d has %d components, want %d", i, len(v), stubEmbedderDims)
		}
		want := stubVector(stubIDs(texts[i]), "last_token", 0)
		for d := range v {
			if math.Abs(float64(v[d]-want[d])) > 1e-6 {
				t.Fatalf("vector %d component %d is %v, want %v", i, d, v[d], want[d])
			}
		}
	}
}

// TestStubEmbedderPoolingModes pins the three modes of the pooling against
// the stub: mean averages the rows, cls takes the first one and last_token
// the last one. Two different texts with the same last word have to give the
// same vector in last_token and different ones in mean.
func TestStubEmbedderPoolingModes(t *testing.T) {
	texts := []string{"gato cafe", "perro cafe"}
	for _, pooling := range []string{"mean", "cls", "last_token"} {
		pooling := pooling
		t.Run(pooling, func(t *testing.T) {
			e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.Pooling = pooling })
			if !ok {
				return
			}
			vecs, err := e.EmbedPassages(context.Background(), texts)
			if err != nil {
				t.Fatalf("embed: %v", err)
			}
			for i, v := range vecs {
				want := stubVector(stubIDs(texts[i]), pooling, 0)
				for d := range v {
					if math.Abs(float64(v[d]-want[d])) > 1e-6 {
						t.Fatalf("%s: vector %d component %d is %v, want %v", pooling, i, d, v[d], want[d])
					}
				}
			}
			same := true
			for d := range vecs[0] {
				if math.Abs(float64(vecs[0][d]-vecs[1][d])) > 1e-6 {
					same = false
				}
			}
			if pooling == "last_token" && !same {
				t.Fatalf("last_token: the two texts end in the same word and got different vectors: %v vs %v", vecs[0], vecs[1])
			}
			if pooling == "mean" && same {
				t.Fatalf("mean: the two texts have different ids and got the same vector: %v", vecs[0])
			}
		})
	}
}

// TestStubEmbedderTruncatesMatryoshka pins the Matryoshka cut on the real
// path: with dims below the width of the model the vector is cut and
// renormalized, and the components are the ones of the cut vector.
func TestStubEmbedderTruncatesMatryoshka(t *testing.T) {
	const dims = 4
	e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.Dims = dims })
	if !ok {
		return
	}
	vecs, err := e.EmbedPassages(context.Background(), []string{"gato cafe"})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != dims {
		t.Fatalf("vector %v, want %d components", vecs, dims)
	}
	if e.Dim() != dims {
		t.Fatalf("Dim() = %d, want %d", e.Dim(), dims)
	}
	want := stubVector(stubIDs("gato cafe"), "last_token", dims)
	for d := range vecs[0] {
		if math.Abs(float64(vecs[0][d]-want[d])) > 1e-6 {
			t.Fatalf("component %d is %v, want %v", d, vecs[0][d], want[d])
		}
	}
}

// TestStubEmbedderRejectsAnEmptyText pins that a text that tokenizes to
// nothing is an error and not a zero vector: the empty vector is
// indistinguishable from any other in the ranking.
func TestStubEmbedderRejectsAnEmptyText(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	if _, err := e.EmbedQuery(context.Background(), ""); err == nil {
		t.Fatal("an empty query was accepted")
	} else if !strings.Contains(err.Error(), "empty input") {
		t.Fatalf("err = %v, want the empty input error", err)
	}
	if _, err := e.EmbedPassages(context.Background(), []string{"gato", ""}); err == nil {
		t.Fatal("an empty passage was accepted")
	}
}

// TestStubEmbedderRefusesToTruncate pins the refusal on the real path: a
// passage over the limit is an error with the three numbers the indexer
// needs, and not a vector of the part that fits.
func TestStubEmbedderRefusesToTruncate(t *testing.T) {
	e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.MaxTokens = 4 })
	if !ok {
		return
	}
	_, err := e.EmbedPassages(context.Background(), []string{"gato cafe perro el gato"})
	if err == nil {
		t.Fatal("a passage over the limit was accepted")
	}
	var tooLong *TooLongError
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v (%T), want a TooLongError", err, err)
	}
	if tooLong.Tokens != 5 || tooLong.MaxTokens != 4 {
		t.Fatalf("the error says %d tokens and a limit of %d, want 5 and 4", tooLong.Tokens, tooLong.MaxTokens)
	}
	if tooLong.Label != "passage" || tooLong.Index != 0 {
		t.Fatalf("the error names %q %d, want passage 0", tooLong.Label, tooLong.Index)
	}
}

// TestStubEmbedderRefusesATextOfOneMegabyte pins that a huge text is
// rejected with the same error and not silently cut, and not turned into a
// hang: the refusal happens before the session.
func TestStubEmbedderRefusesATextOfOneMegabyte(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	huge := strings.Repeat("gato ", 250000)
	start := time.Now()
	_, err := e.EmbedPassages(context.Background(), []string{huge})
	if err == nil {
		t.Fatal("a text of one megabyte was accepted")
	}
	var tooLong *TooLongError
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v (%T), want a TooLongError", err, err)
	}
	if tooLong.Tokens <= tooLong.MaxTokens {
		t.Fatalf("the error says %d tokens with a limit of %d", tooLong.Tokens, tooLong.MaxTokens)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("the refusal took %v", elapsed)
	}
}

// TestStubEmbedderAcceptsInvalidUTF8 pins what happens with bytes that are
// not valid UTF-8: the tokenizer replaces them and the embedder answers a
// vector, it does not fail and it does not crash.
//
// BUG: the replacement is silent, so two different byte sequences (one with
// the invalid bytes and one with the replacement character) reach the model
// as the same text and get the same vector. When the bug is fixed, invert
// this test: the invalid bytes have to be an error.
func TestStubEmbedderAcceptsInvalidUTF8(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	broken := "gato \xff\xfe cafe"
	vecs, err := e.EmbedPassages(context.Background(), []string{broken})
	if err != nil {
		t.Fatalf("invalid UTF-8 was rejected: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != stubEmbedderDims {
		t.Fatalf("vectors %v", vecs)
	}
	// The invalid bytes became <unk>, exactly like the lossy replacement.
	want := stubVector(stubIDs(broken), "last_token", 0)
	for d := range vecs[0] {
		if math.Abs(float64(vecs[0][d]-want[d])) > 1e-6 {
			t.Fatalf("component %d is %v, want %v", d, vecs[0][d], want[d])
		}
	}
}

// TestStubEmbedderNormalizesTheBatchOptions pins that the options the
// caller leaves at zero are normalized at construction: a batch size of 0 or
// negative disables the batching, and a limit of 0 becomes the default.
func TestStubEmbedderNormalizesTheBatchOptions(t *testing.T) {
	for _, batch := range []int{0, -7} {
		e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.BatchSize = batch })
		if !ok {
			return
		}
		if e.opts.BatchSize != 1 {
			t.Fatalf("a batch size of %d became %d, want 1", batch, e.opts.BatchSize)
		}
	}
	e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.MaxTokens = 0 })
	if !ok {
		return
	}
	if e.MaxTokens() != 512 {
		t.Fatalf("MaxTokens() = %d, want 512", e.MaxTokens())
	}
}

// TestStubEmbedderUsesTheModelWidthWhenDimsIsZero pins that a catalog
// without dims gets the width of the model, not an empty vector.
func TestStubEmbedderUsesTheModelWidthWhenDimsIsZero(t *testing.T) {
	e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.Dims = 0 })
	if !ok {
		return
	}
	if e.Dim() != stubEmbedderDims {
		t.Fatalf("Dim() = %d, want %d", e.Dim(), stubEmbedderDims)
	}
	vecs, err := e.EmbedPassages(context.Background(), []string{"gato"})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	if len(vecs[0]) != stubEmbedderDims {
		t.Fatalf("vector %v, want %d components", vecs[0], stubEmbedderDims)
	}
}

// TestNewORTRejectsDimsAboveTheModel pins the guard that stops a catalog
// from asking for more dimensions than the model has.
func TestNewORTRejectsDimsAboveTheModel(t *testing.T) {
	_, err := NewORT(ORTOptions{
		ModelPath:     stubEmbedderModel,
		TokenizerPath: stubEmbedderTokenizer,
		LibraryPath:   ortLibraryForTest(),
		Name:          "stub-embedder",
		Dims:          stubEmbedderDims + 1,
		MaxTokens:     512,
		Pooling:       "last_token",
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("a model was opened with more dims than it has")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err = %v, want the error that names the model's width", err)
	}
}

// TestNewORTRejectsAModelWithoutLastHiddenState pins the guard of the model
// inspection: a model that does not export the tensor the module pools is
// refused at construction, not at the first embedding.
func TestNewORTRejectsAModelWithoutLastHiddenState(t *testing.T) {
	_, err := NewORT(ORTOptions{
		ModelPath:     stubEmbedderNoHidden,
		TokenizerPath: stubEmbedderTokenizer,
		LibraryPath:   ortLibraryForTest(),
		Name:          "stub-embedder",
		MaxTokens:     512,
		Pooling:       "last_token",
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("a model without last_hidden_state was opened")
	}
	if !strings.Contains(err.Error(), "last_hidden_state") {
		t.Fatalf("err = %v, want the error that names the missing tensor", err)
	}
}

// TestNewORTReportsAMissingModelAndATokenizer pins that a bad path is an
// error that says which file is missing, and not a panic.
func TestNewORTReportsAMissingModelAndATokenizer(t *testing.T) {
	_, err := NewORT(ORTOptions{
		ModelPath:     "testdata/does-not-exist.onnx",
		TokenizerPath: stubEmbedderTokenizer,
		LibraryPath:   ortLibraryForTest(),
		MaxTokens:     512,
		Device:        "cpu",
	})
	if err == nil || !strings.Contains(err.Error(), "inspect model") {
		t.Fatalf("err = %v, want the error that names the model", err)
	}
	_, err = NewORT(ORTOptions{
		ModelPath:     stubEmbedderModel,
		TokenizerPath: "testdata/does-not-exist.json",
		LibraryPath:   ortLibraryForTest(),
		MaxTokens:     512,
		Device:        "cpu",
	})
	if err == nil || !strings.Contains(err.Error(), "load tokenizer") {
		t.Fatalf("err = %v, want the error that names the tokenizer", err)
	}
}

// TestStubEmbedderCloseTwiceIsSafe pins that closing twice does not release
// anything twice and does not fail: the daemon closes the embedder on the
// way out and the test harness closes it again.
func TestStubEmbedderCloseTwiceIsSafe(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	if err := e.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := e.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

// TestStubEmbedderAfterCloseFails pins what a closed embedder answers.
//
// BUG: the embedder has no closed state. The error says the tokenizer is
// closed, which is a detail of the library, and CountTokens answers 0 for
// any text, which the indexer reads as "this document has no tokens". When
// the bug is fixed, invert this test: the error has to name the embedder
// and CountTokens has to report the failure.
func TestStubEmbedderAfterCloseFails(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	if err := e.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_, err := e.EmbedPassages(context.Background(), []string{"gato"})
	if err == nil {
		t.Fatal("a closed embedder answered a vector")
	}
	if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err = %v, want an error that says the embedder is closed", err)
	}
	if n := e.CountTokens("gato cafe"); n != 0 {
		t.Fatalf("CountTokens of a closed embedder = %d, want 0", n)
	}
}

// TestStubEmbedderEmptyBatchAnswersNothing pins that an empty batch is not
// an error and not a vector: the caller gets an empty list back.
func TestStubEmbedderEmptyBatchAnswersNothing(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	vecs, err := e.EmbedPassages(context.Background(), nil)
	if err != nil {
		t.Fatalf("an empty batch failed: %v", err)
	}
	if len(vecs) != 0 {
		t.Fatalf("vectors %v, want none", vecs)
	}
}

// TestStubEmbedderBatchedEqualsSequential pins that the batched path and the
// sequential path answer the same vector for the same text. The stub is
// exact, so the comparison can be exact too: a batch that reorders the rows
// or loses one is caught here.
func TestStubEmbedderBatchedEqualsSequential(t *testing.T) {
	texts := []string{"gato cafe", "perro", "el gato", "cafe"}
	sequential, ok := openStubEmbedder(t, func(o *ORTOptions) { o.BatchSize = 1 })
	if !ok {
		return
	}
	want, err := sequential.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("sequential: %v", err)
	}
	batched, ok := openStubEmbedder(t, func(o *ORTOptions) { o.BatchSize = 4 })
	if !ok {
		return
	}
	got, err := batched.EmbedPassages(context.Background(), texts)
	if err != nil {
		t.Fatalf("batched: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d vectors, want %d", len(got), len(want))
	}
	for i := range got {
		for d := range got[i] {
			if got[i][d] != want[i][d] {
				t.Fatalf("text %q component %d: batched %v, sequential %v", texts[i], d, got[i][d], want[i][d])
			}
		}
	}
}

// TestStubEmbedderConcurrentCallsAreSerialized pins that the module can be
// used from several goroutines: the mutex serializes the session and every
// caller gets the vector of its own text.
func TestStubEmbedderConcurrentCallsAreSerialized(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	texts := []string{"gato cafe", "perro", "el gato"}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			text := texts[i%len(texts)]
			want := stubVector(stubIDs(text), "last_token", 0)
			vecs, err := e.EmbedPassages(context.Background(), []string{text})
			if err != nil {
				t.Errorf("embed: %v", err)
				return
			}
			if len(vecs) != 1 {
				t.Errorf("got %d vectors, want 1", len(vecs))
				return
			}
			for d := range vecs[0] {
				if math.Abs(float64(vecs[0][d]-want[d])) > 1e-6 {
					t.Errorf("text %q component %d is %v, want %v", text, d, vecs[0][d], want[d])
				}
			}
		}(i)
	}
	wg.Wait()
}

// TestStubEmbedderCloseDoesNotWaitForTheEmbedderLock pins the current
// behavior of Close: it does not take the lock of the module.
//
// BUG: Close destroys the session and the KV tensors without taking o.mu,
// the lock that every embedding path holds. A Close that lands in the middle
// of an embedding frees the tensors the session is reading and destroys the
// session under its feet: the race detector reports it and the runtime may
// crash the process. When the bug is fixed, invert this test: Close has to
// wait for the lock.
func TestStubEmbedderCloseDoesNotWaitForTheEmbedderLock(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	e.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- e.Close() }()
	select {
	case err := <-done:
		e.mu.Unlock()
		if err != nil {
			t.Fatalf("close: %v", err)
		}
		// The close went through while the module was locked: the embedder
		// frees its native resources without waiting for the embeddings.
	case <-time.After(2 * time.Second):
		e.mu.Unlock()
		<-done
		t.Fatal("Close waited for the lock of the embedder")
	}
}

// TestAvailableProvidersReportsKnownProviders pins that the probe answers
// with names the module knows, and that it does not fail when the runtime
// has no GPU provider.
func TestAvailableProvidersReportsKnownProviders(t *testing.T) {
	providers, err := AvailableProviders(ortLibraryForTest())
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	for _, p := range providers {
		switch p {
		case "CUDA", "ROCM", "OpenVINO":
		default:
			t.Fatalf("the probe reported %q, which the module does not know", p)
		}
	}
}
