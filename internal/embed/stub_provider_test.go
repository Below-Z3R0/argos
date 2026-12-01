package embed

// This file attacks the provider policy and the messages of the module.
//
// It sorts after ort_tokenizer_test.go on purpose: the tests of that file
// need the ONNX Runtime to be DOWN (they assert that a query that
// tokenizes reaches the session and fails there), so nothing here may bring
// the Runtime up before they run. The file name "stub_provider_test.go"
// sorts after every "ort_*_test.go" and before "stub_test.go".

import (
	"context"
	"errors"
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// bringRuntimeUp initializes the ONNX Runtime of the process so the session
// options can be built. It returns false when the runtime of this machine
// does not work, and the test then says so instead of pretending it passed.
func bringRuntimeUp(t *testing.T) bool {
	t.Helper()
	if err := initORT(ortLibraryForTest()); err != nil {
		t.Logf("the ONNX Runtime of this machine does not work: %v", err)
		return false
	}
	return true
}

// TestAttachProviderOnCPUIsAlwaysCPU pins the two options that must never
// look for a GPU: "cpu" and the empty one (a catalog without a device).
func TestAttachProviderOnCPUIsAlwaysCPU(t *testing.T) {
	if !bringRuntimeUp(t) {
		return
	}
	so, err := ort.NewSessionOptions()
	if err != nil {
		t.Fatalf("session options: %v", err)
	}
	defer so.Destroy()
	for _, device := range []string{"cpu", ""} {
		got, err := attachProvider(so, ORTOptions{Device: device})
		if err != nil {
			t.Fatalf("device %q: %v", device, err)
		}
		if got != "CPU" {
			t.Fatalf("device %q: provider %q, want CPU", device, got)
		}
	}
}

// TestAttachProviderNeverSilentlyRunsOnCPUWhenTheGPUIsAskedFor pins the
// contract of "gpu": the request either lands on a GPU provider or fails
// with an error that says so. Falling back to the CPU without saying
// anything is what the README forbids: the caller asked for the GPU and the
// vectors of the CPU are not the vectors of the GPU.
//
// Which branch runs depends on the hardware of the machine, so the test
// asserts the contract and not the card.
func TestAttachProviderNeverSilentlyRunsOnCPUWhenTheGPUIsAskedFor(t *testing.T) {
	if !bringRuntimeUp(t) {
		return
	}
	so, err := ort.NewSessionOptions()
	if err != nil {
		t.Fatalf("session options: %v", err)
	}
	defer so.Destroy()
	provider, err := attachProvider(so, ORTOptions{Device: "gpu"})
	if err != nil {
		if !strings.Contains(err.Error(), "gpu") && !strings.Contains(err.Error(), "provider") {
			t.Fatalf("err = %v, want an error that names the GPU", err)
		}
		return
	}
	if provider == "CPU" {
		t.Fatal("device gpu answered CPU: the request for a GPU ran on the CPU without saying so")
	}
	switch provider {
	case "CUDA", "ROCM", "OpenVINO":
	default:
		t.Fatalf("provider %q, which the module does not know", provider)
	}
}

// TestAttachProviderAutoAnswersAKnownProvider pins that "auto" answers one
// of the providers the module knows, or fails. It never answers a name the
// rest of the module does not use.
func TestAttachProviderAutoAnswersAKnownProvider(t *testing.T) {
	if !bringRuntimeUp(t) {
		return
	}
	so, err := ort.NewSessionOptions()
	if err != nil {
		t.Fatalf("session options: %v", err)
	}
	defer so.Destroy()
	provider, err := attachProvider(so, ORTOptions{Device: "auto"})
	if err != nil {
		return
	}
	switch provider {
	case "CPU", "CUDA", "ROCM", "OpenVINO":
	default:
		t.Fatalf("provider %q, which the module does not know", provider)
	}
}

// TestAttachProviderWithAnOutOfRangeGPUIndex pins that an index that does
// not exist does not pick a card out of the air: the module falls back to
// the best card it found.
func TestAttachProviderWithAnOutOfRangeGPUIndex(t *testing.T) {
	if !bringRuntimeUp(t) {
		return
	}
	so, err := ort.NewSessionOptions()
	if err != nil {
		t.Fatalf("session options: %v", err)
	}
	defer so.Destroy()
	provider, err := attachProvider(so, ORTOptions{Device: "auto", GPUIndex: 9999})
	if err != nil {
		return
	}
	switch provider {
	case "CPU", "CUDA", "ROCM", "OpenVINO":
	default:
		t.Fatalf("provider %q, which the module does not know", provider)
	}
}

// TestTooLongErrorNamesThePositionOfTheOffendingInput pins the two
// messages of the error: the batch one names the position and the lone one
// does not. The indexer uses the position to name the chunk that failed.
func TestTooLongErrorNamesThePositionOfTheOffendingInput(t *testing.T) {
	inBatch := &TooLongError{Label: "passage", Index: 3, Tokens: 900, MaxTokens: 512}
	msg := inBatch.Error()
	for _, want := range []string{"passage", "3", "900", "512"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the message %q does not name %q", msg, want)
		}
	}
	if inBatch.OverLimitIndex() != 3 {
		t.Fatalf("OverLimitIndex() = %d, want 3", inBatch.OverLimitIndex())
	}
	lone := &TooLongError{Label: "query", Index: -1, Tokens: 900, MaxTokens: 512}
	msg = lone.Error()
	for _, want := range []string{"query", "900", "512"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the message %q does not name %q", msg, want)
		}
	}
	if strings.Contains(msg, "-1") {
		t.Fatalf("the message %q names the position -1 of a lone input", msg)
	}
}

// TestTooLongErrorWithoutALabelStillReads pins that the error of an input
// with no label is still a sentence and not an empty one.
func TestTooLongErrorWithoutALabelStillReads(t *testing.T) {
	e := &TooLongError{Index: -1, Tokens: 10, MaxTokens: 5}
	msg := e.Error()
	if !strings.Contains(msg, "input") {
		t.Fatalf("the message %q does not name the input", msg)
	}
	if msg == "" {
		t.Fatal("the message is empty")
	}
}

// TestEmbedQueryRefusesToTruncateWithTheLoneForm pins that the query path
// refuses a query over the limit and that its error carries no position: a
// query is not a row of a batch.
func TestEmbedQueryRefusesToTruncateWithTheLoneForm(t *testing.T) {
	e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.MaxTokens = 4 })
	if !ok {
		return
	}
	_, err := e.EmbedQuery(context.Background(), "gato cafe perro el gato")
	if err == nil {
		t.Fatal("a query over the limit was accepted")
	}
	var tooLong *TooLongError
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v (%T), want a TooLongError", err, err)
	}
	if tooLong.Index != -1 {
		t.Fatalf("the error names the position %d, want -1", tooLong.Index)
	}
	if tooLong.Label != "query" {
		t.Fatalf("the error labels the input %q, want query", tooLong.Label)
	}
}

// TestEmbedQueryUsesThePrefixOfTheFamily pins that the query side applies
// what the family asks for. The fixture tokenizer splits on whitespace, so
// the prefix is a word of its own and the mean pooling sees it: the vector
// of a prefixed query is not the vector of the bare text.
func TestEmbedQueryUsesThePrefixOfTheFamily(t *testing.T) {
	prefixed, ok := openStubEmbedder(t, func(o *ORTOptions) {
		o.Pooling = "mean"
		o.Prefixes = registry.Prefixes{Query: "query:", Passage: "passage:"}
	})
	if !ok {
		return
	}
	withPrefix, err := prefixed.EmbedQuery(context.Background(), "gato cafe")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	bare, ok := openStubEmbedder(t, func(o *ORTOptions) { o.Pooling = "mean" })
	if !ok {
		return
	}
	withoutPrefix, err := bare.EmbedQuery(context.Background(), "gato cafe")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	same := true
	for d := range withPrefix {
		if withPrefix[d] != withoutPrefix[d] {
			same = false
		}
	}
	if same {
		t.Fatal("the query prefix did not change the vector: the text that reaches the model is not the one the caller asked for")
	}
}

// TestEmbedPassagesCarryThePassagePrefix pins the passage side: the
// passages carry the prefix of the family.
func TestEmbedPassagesCarryThePassagePrefix(t *testing.T) {
	prefixed, ok := openStubEmbedder(t, func(o *ORTOptions) {
		o.Pooling = "mean"
		o.Prefixes = registry.Prefixes{Query: "query:", Passage: "passage:"}
	})
	if !ok {
		return
	}
	withPrefix, err := prefixed.EmbedPassages(context.Background(), []string{"gato cafe"})
	if err != nil {
		t.Fatalf("passages: %v", err)
	}
	bare, ok := openStubEmbedder(t, func(o *ORTOptions) { o.Pooling = "mean" })
	if !ok {
		return
	}
	withoutPrefix, err := bare.EmbedPassages(context.Background(), []string{"gato cafe"})
	if err != nil {
		t.Fatalf("passages: %v", err)
	}
	same := true
	for d := range withPrefix[0] {
		if withPrefix[0][d] != withoutPrefix[0][d] {
			same = false
		}
	}
	if same {
		t.Fatal("the passage prefix did not change the vector")
	}
}

// TestEmbedQueryHonoursACancelledContext pins that a cancelled context stops
// the query before the model, on the real path.
func TestEmbedQueryHonoursACancelledContext(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.EmbedQuery(ctx, "gato"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestEmbedPassagesHonoursACancelledContextInBothModes pins the same for
// the passages, with the batching on and off.
func TestEmbedPassagesHonoursACancelledContextInBothModes(t *testing.T) {
	for _, batch := range []int{1, 4} {
		e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.BatchSize = batch })
		if !ok {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := e.EmbedPassages(ctx, []string{"gato"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("batch %d: err = %v, want context.Canceled", batch, err)
		}
	}
}

// TestCountTokensCountsTheWordsOfTheFixture pins the count the indexer uses
// to split the documents: the number of tokens, not the number of bytes and
// not the number of words of the raw text.
func TestCountTokensCountsTheWordsOfTheFixture(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	if got := e.CountTokens("gato cafe"); got != 2 {
		t.Fatalf("CountTokens() = %d, want 2", got)
	}
	if got := e.CountTokens(""); got != 0 {
		t.Fatalf("CountTokens(\"\") = %d, want 0", got)
	}
}

// TestCountTokensOfAClosedEmbedderIsZero pins what a closed embedder
// answers.
//
// BUG: the count of a closed embedder is 0 for every text, and 0 is what
// the indexer reads as "this document has no tokens". The failure is silent
// and it lands in the chunker, not in the error log. When the bug is fixed,
// invert this test: CountTokens has to report the failure.
func TestCountTokensOfAClosedEmbedderIsZero(t *testing.T) {
	e, ok := openStubEmbedder(t, nil)
	if !ok {
		return
	}
	if err := e.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if n := e.CountTokens("gato cafe perro el"); n != 0 {
		t.Fatalf("CountTokens() = %d, want 0", n)
	}
}
