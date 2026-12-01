package rerank

// Tests of the lifecycle of the resources of a reranker: the tokenizer is
// native memory of the Rust library and has to be released exactly once,
// even when opening the model fails.

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/daulet/tokenizers"
)

// fakeTokenizer records whether it was released.
type fakeTokenizer struct {
	closed  int
	release error
}

func (f *fakeTokenizer) EncodeWithOptionsErr(text string, addSpecialTokens bool,
	opts ...tokenizers.EncodeOption) (tokenizers.Encoding, error) {
	return tokenizers.Encoding{}, nil
}

func (f *fakeTokenizer) Close() error {
	f.closed++
	return f.release
}

// withFakeTokenizer makes the module open a fake tokenizer instead of the
// real one, and returns it.
func withFakeTokenizer(t *testing.T) *fakeTokenizer {
	t.Helper()
	fake := &fakeTokenizer{}
	original := openTokenizer
	openTokenizer = func(string) (tokenizer, error) { return fake, nil }
	t.Cleanup(func() { openTokenizer = original })
	return fake
}

// TestNewReleasesTheTokenizerWhenTheSessionFails: a model that does not
// open leaves the tokenizer behind.
//
// The tokenizer is a Rust object: its memory belongs to the process until it
// is freed, and a failed load has to free it. A daemon that retries a
// broken model would otherwise accumulate native memory.
func TestNewReleasesTheTokenizerWhenTheSessionFails(t *testing.T) {
	fake := withFakeTokenizer(t)

	_, err := New(Options{
		ModelPath:     filepath.Join(t.TempDir(), "does-not-exist.onnx"),
		TokenizerPath: stubTokenizer,
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("expected an error for a model that does not exist")
	}
	if fake.closed != 1 {
		t.Fatalf("the tokenizer was released %d times, want 1", fake.closed)
	}
}

// TestNewKeepsTheTokenizerOfAWorkingModel: the tokenizer of a model that
// opens belongs to the reranker, not to the failed-load path.
func TestNewKeepsTheTokenizerOfAWorkingModel(t *testing.T) {
	// The probe of the runtime opens models of its own, so it has to run
	// before the fake tokenizer is in place.
	lib, err := ortLibrary()
	if err != nil {
		t.Skipf("no usable ONNX runtime: %v", err)
	}
	fake := withFakeTokenizer(t)

	r, err := New(Options{
		ModelPath:     stubModel,
		TokenizerPath: stubTokenizer,
		LibraryPath:   lib,
		Device:        "cpu",
	})
	if err != nil {
		t.Fatalf("open the stub reranker: %v", err)
	}
	defer r.Close()
	if fake.closed != 0 {
		t.Fatalf("the tokenizer was released %d times while the model opened", fake.closed)
	}
}

// TestCloseIsIdempotent: closing twice does not release anything twice.
func TestCloseIsIdempotent(t *testing.T) {
	fake := withFakeTokenizer(t)
	r := &Reranker{tok: fake}

	if err := r.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if fake.closed != 1 {
		t.Fatalf("the tokenizer was released %d times, want 1", fake.closed)
	}
}

// TestCloseReportsTheErrorOfTheRelease: the error of the release is not
// swallowed.
func TestCloseReportsTheErrorOfTheRelease(t *testing.T) {
	want := errors.New("the release failed")
	fake := withFakeTokenizer(t)
	fake.release = want
	r := &Reranker{tok: fake}

	if err := r.Close(); !errors.Is(err, want) {
		t.Fatalf("close error %v, want %v", err, want)
	}
}
