package embed

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file holds the tests that need neither the ONNX model nor the ONNX
// Runtime. They pin the arithmetic of the module: the pooling modes, the
// Matryoshka truncation, the normalization and the paths that must fail
// before the model is touched.
//
// The tests that need the real model live in ort_batch_test.go behind the
// ARGOS_TEST_MODEL_DIR gate. See tests.md.

// TestPoolMeanPooling pins the "mean" mode: every real token contributes,
// and the padding that follows does not.
func TestPoolMeanPooling(t *testing.T) {
	o := &ORT{modelDims: 2, dims: 2, opts: ORTOptions{Pooling: "mean"}}
	// Two real tokens, then a third row that is padding and must be ignored.
	data := []float32{1, 2, 3, 4, 999, 999}
	vec := o.pool(data, 2)
	if len(vec) != 2 {
		t.Fatalf("len %d, want 2", len(vec))
	}
	// Mean of (1,2) and (3,4) is (2,3); normalized by sqrt(13).
	want := math.Sqrt(13)
	if math.Abs(float64(vec[0])-2/want) > 1e-5 || math.Abs(float64(vec[1])-3/want) > 1e-5 {
		t.Fatalf("vector %v, want [%.6f %.6f]", vec, 2/want, 3/want)
	}
	if math.Abs(norm(vec)-1) > 1e-5 {
		t.Fatalf("not normalized: %f", norm(vec))
	}
}

// TestPoolCLSPooling pins the "cls" mode: the first token represents the
// sequence.
func TestPoolCLSPooling(t *testing.T) {
	o := &ORT{modelDims: 2, dims: 2, opts: ORTOptions{Pooling: "cls"}}
	data := []float32{3, 4, 100, 100}
	vec := o.pool(data, 2)
	if len(vec) != 2 {
		t.Fatalf("len %d, want 2", len(vec))
	}
	if math.Abs(float64(vec[0])-0.6) > 1e-5 || math.Abs(float64(vec[1])-0.8) > 1e-5 {
		t.Fatalf("vector %v, want [0.6 0.8]", vec)
	}
}

// TestPoolLastTokenPooling pins the default mode, which is the one the
// catalog uses for Qwen3: the last real token represents the sequence.
func TestPoolLastTokenPooling(t *testing.T) {
	o := &ORT{modelDims: 2, dims: 2, opts: ORTOptions{Pooling: "last_token"}}
	data := []float32{100, 100, 3, 4, 999, 999}
	vec := o.pool(data, 2)
	if math.Abs(float64(vec[0])-0.6) > 1e-5 || math.Abs(float64(vec[1])-0.8) > 1e-5 {
		t.Fatalf("vector %v, want [0.6 0.8]", vec)
	}
}

// TestPoolUnknownPoolingFallsBackToLastToken pins the fallback: an unknown
// mode name must not produce a zero vector, it must behave like the default.
// A typo in the catalog ("Last_Token") would otherwise silently return
// garbage.
func TestPoolUnknownPoolingFallsBackToLastToken(t *testing.T) {
	o := &ORT{modelDims: 2, dims: 2, opts: ORTOptions{Pooling: "Last_Token"}}
	data := []float32{100, 100, 3, 4}
	vec := o.pool(data, 2)
	if math.Abs(float64(vec[0])-0.6) > 1e-5 || math.Abs(float64(vec[1])-0.8) > 1e-5 {
		t.Fatalf("vector %v, want [0.6 0.8]", vec)
	}
}

// TestPoolEmptyPoolingNameUsesLastToken pins the same fallback for an empty
// mode, which is what a catalog entry without "pooling" produces.
func TestPoolEmptyPoolingNameUsesLastToken(t *testing.T) {
	o := &ORT{modelDims: 2, dims: 2}
	data := []float32{100, 100, 3, 4}
	vec := o.pool(data, 2)
	if math.Abs(float64(vec[0])-0.6) > 1e-5 || math.Abs(float64(vec[1])-0.8) > 1e-5 {
		t.Fatalf("vector %v, want [0.6 0.8]", vec)
	}
}

// TestPoolTruncatesMatryoshkaAndRenormalizes pins the Matryoshka contract:
// the vector is truncated to the requested dims and then renormalized, so
// the tail that was discarded cannot leak into the result.
func TestPoolTruncatesMatryoshkaAndRenormalizes(t *testing.T) {
	o := &ORT{modelDims: 4, dims: 2, opts: ORTOptions{Pooling: "cls"}}
	data := []float32{3, 4, 100, 100, 6, 8, 0, 0}
	vec := o.pool(data, 2)
	if len(vec) != 2 {
		t.Fatalf("len %d, want 2", len(vec))
	}
	if math.Abs(float64(vec[0])-0.6) > 1e-5 || math.Abs(float64(vec[1])-0.8) > 1e-5 {
		t.Fatalf("vector %v, want [0.6 0.8]", vec)
	}
	if math.Abs(norm(vec)-1) > 1e-5 {
		t.Fatalf("not normalized after truncation: %f", norm(vec))
	}
}

// TestPoolKeepsFullVectorWhenDimsMatch pins that a model used at its native
// width is not truncated.
func TestPoolKeepsFullVectorWhenDimsMatch(t *testing.T) {
	o := &ORT{modelDims: 4, dims: 4, opts: ORTOptions{Pooling: "cls"}}
	vec := o.pool([]float32{3, 4, 0, 0}, 1)
	if len(vec) != 4 {
		t.Fatalf("len %d, want 4", len(vec))
	}
	if math.Abs(float64(vec[0])-0.6) > 1e-5 || math.Abs(float64(vec[1])-0.8) > 1e-5 {
		t.Fatalf("vector %v, want [0.6 0.8 0 0]", vec)
	}
}

// TestPoolWithoutDimsDoesNotTruncate pins that dims 0 means "keep the
// native width". NewORT always resolves dims to the model width, so this
// only happens on a hand-built embedder, but the pool must not return an
// empty vector there.
func TestPoolWithoutDimsDoesNotTruncate(t *testing.T) {
	o := &ORT{modelDims: 4, dims: 0, opts: ORTOptions{Pooling: "cls"}}
	vec := o.pool([]float32{3, 4, 0, 0}, 1)
	if len(vec) != 4 {
		t.Fatalf("len %d, want 4", len(vec))
	}
}

// TestPoolZeroVectorStaysZeroWithoutNaN pins the degenerate case: a
// sequence whose pooled vector is all zeros must not become NaN.
//
// The normalization divides by the norm, and the norm of a zero vector is
// zero. Dividing by zero gives NaN, and a NaN vector poisons every
// comparison downstream: the cosine is NaN, so the result silently
// disappears from the ranking instead of failing loudly.
func TestPoolZeroVectorStaysZeroWithoutNaN(t *testing.T) {
	for _, pooling := range []string{"mean", "cls", "last_token"} {
		o := &ORT{modelDims: 4, dims: 2, opts: ORTOptions{Pooling: pooling}}
		vec := o.pool([]float32{0, 0, 0, 0, 0, 0, 0, 0}, 2)
		if len(vec) != 2 {
			t.Fatalf("%s: len %d, want 2", pooling, len(vec))
		}
		for i, v := range vec {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				t.Fatalf("%s: vector %v has a non-finite value at %d", pooling, vec, i)
			}
			if v != 0 {
				t.Fatalf("%s: vector %v, want all zeros", pooling, vec)
			}
		}
	}
}

// TestPoolNormalizesToUnitLength pins that every pooling mode returns a
// unit vector, because the search compares by cosine and Qdrant stores the
// norms.
func TestPoolNormalizesToUnitLength(t *testing.T) {
	for _, pooling := range []string{"mean", "cls", "last_token"} {
		o := &ORT{modelDims: 3, dims: 3, opts: ORTOptions{Pooling: pooling}}
		vec := o.pool([]float32{1, -2, 3, 0.5, 0.25, -8}, 2)
		if math.Abs(norm(vec)-1) > 1e-5 {
			t.Fatalf("%s: norm %f, want 1", pooling, norm(vec))
		}
	}
}

// TestEmbedderAccessors pins the getters the rest of the system uses to
// name the base and to size the vector.
func TestEmbedderAccessors(t *testing.T) {
	o := &ORT{dims: 1024, provider: "CPU", opts: ORTOptions{Name: "qwen3-embed-0.6b", MaxTokens: 512}}
	if o.Dim() != 1024 {
		t.Errorf("Dim() = %d, want 1024", o.Dim())
	}
	if o.Name() != "qwen3-embed-0.6b" {
		t.Errorf("Name() = %q, want %q", o.Name(), "qwen3-embed-0.6b")
	}
	if o.MaxTokens() != 512 {
		t.Errorf("MaxTokens() = %d, want 512", o.MaxTokens())
	}
	if o.Provider() != "CPU" {
		t.Errorf("Provider() = %q, want %q", o.Provider(), "CPU")
	}
}

// TestDiscoverRuntimePrefersExplicitEnv pins the first rule of the runtime
// lookup: an explicit path always wins.
func TestDiscoverRuntimePrefersExplicitEnv(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "/opt/custom/libonnxruntime.so")
	if got := DiscoverRuntime("/home/somewhere"); got != "/opt/custom/libonnxruntime.so" {
		t.Fatalf("DiscoverRuntime() = %q, want the explicit path", got)
	}
}

// TestDiscoverRuntimeFindsBundledCopy pins the second rule: the copy bundled
// under <home>/runtime is used before the system one.
func TestDiscoverRuntimeFindsBundledCopy(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "")
	home := t.TempDir()
	bundled := filepath.Join(home, "runtime", "onnxruntime-1.31.0", "lib", "libonnxruntime.so")
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundled, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := DiscoverRuntime(home)
	if got != bundled {
		t.Fatalf("DiscoverRuntime() = %q, want %q", got, bundled)
	}
}

// TestDiscoverRuntimeFallsBackToSystemPath pins the last rule: with no
// environment override and no bundled copy, the system library is used.
func TestDiscoverRuntimeFallsBackToSystemPath(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "")
	got := DiscoverRuntime("")
	if got != "/usr/lib/libonnxruntime.so" {
		t.Fatalf("DiscoverRuntime() = %q, want the system path", got)
	}
}

// TestDiscoverRuntimeIgnoresMissingHome pins that a home without a runtime
// directory falls back to the system path instead of failing.
func TestDiscoverRuntimeIgnoresMissingHome(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "")
	got := DiscoverRuntime(filepath.Join(t.TempDir(), "does", "not", "exist"))
	if got != "/usr/lib/libonnxruntime.so" {
		t.Fatalf("DiscoverRuntime() = %q, want the system path", got)
	}
}

// TestDiscoverRuntimeReadsArgosHome pins the environment wiring: the
// runtime lives under ARGOS_HOME, which is what the compose file and
// argosctl set.
func TestDiscoverRuntimeReadsArgosHome(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "")
	home := t.TempDir()
	bundled := filepath.Join(home, "runtime", "onnxruntime-1.31.0", "lib", "libonnxruntime.so")
	if err := os.MkdirAll(filepath.Dir(bundled), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundled, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGOS_HOME", home)
	got := discoverRuntime()
	if got != bundled {
		t.Fatalf("discoverRuntime() = %q, want %q", got, bundled)
	}
}

// TestEmbedQueryHonoursCancelledContext pins that a cancelled context stops
// the query before the model is touched.
func TestEmbedQueryHonoursCancelledContext(t *testing.T) {
	o := &ORT{opts: ORTOptions{Pooling: "last_token"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := o.EmbedQuery(ctx, "chunking")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestEmbedPassagesHonoursCancelledContext pins the same for the passage
// path, in both the sequential and the batched mode.
func TestEmbedPassagesHonoursCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, batch := range []int{1, 4} {
		o := &ORT{opts: ORTOptions{Pooling: "last_token", BatchSize: batch}}
		if _, err := o.EmbedPassages(ctx, []string{"a", "b"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("batch %d: err = %v, want context.Canceled", batch, err)
		}
	}
}

// TestEmbedPassagesWithoutTokenizerFails pins that a missing tokenizer is
// reported as an error instead of a panic. The embedder is always built by
// NewORT, which loads the tokenizer, so this only guards against a future
// refactor that builds the struct by hand.
func TestEmbedPassagesWithoutTokenizerFails(t *testing.T) {
	o := &ORT{opts: ORTOptions{Pooling: "last_token", BatchSize: 1}}
	_, err := o.EmbedPassages(context.Background(), []string{"a"})
	if err == nil {
		t.Fatal("expected an error without a tokenizer")
	}
	if !strings.Contains(err.Error(), "tokenize") {
		t.Fatalf("err = %v, want a tokenize error", err)
	}
}

// TestEmbedBatchWithoutTokenizerFails pins the same for the batched path.
func TestEmbedBatchWithoutTokenizerFails(t *testing.T) {
	o := &ORT{opts: ORTOptions{Pooling: "last_token", BatchSize: 4}}
	_, err := o.EmbedPassages(context.Background(), []string{"a", "b"})
	if err == nil {
		t.Fatal("expected an error without a tokenizer")
	}
	if !strings.Contains(err.Error(), "tokenize") {
		t.Fatalf("err = %v, want a tokenize error", err)
	}
}
