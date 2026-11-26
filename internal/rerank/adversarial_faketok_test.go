package rerank

// This file attacks the module with a tokenizer that fails on purpose.
//
// The Rust tokenizer is native memory and can fail: it can refuse a text it
// cannot encode, and the module has to report that instead of panicking or
// returning a pair with no ids. The fake here fails on a chosen substring,
// so every call site of the encoder can be reached one at a time.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/daulet/tokenizers"
)

// selectiveTokenizer fails when the text contains a marker, and encodes
// normally otherwise.
type selectiveTokenizer struct {
	marker string
}

func (s selectiveTokenizer) EncodeWithOptionsErr(text string, addSpecialTokens bool,
	opts ...tokenizers.EncodeOption) (tokenizers.Encoding, error) {
	if s.marker != "" && strings.Contains(text, s.marker) {
		return tokenizers.Encoding{}, errors.New("no se pudo codificar")
	}
	return tokenizers.Encoding{IDs: []uint32{3, 5}}, nil
}

func (s selectiveTokenizer) Close() error { return nil }

// withSelectiveTokenizer puts a tokenizer that fails on the marker in place
// of the real one.
func withSelectiveTokenizer(t *testing.T, marker string) {
	t.Helper()
	original := openTokenizer
	openTokenizer = func(string) (tokenizer, error) { return selectiveTokenizer{marker: marker}, nil }
	t.Cleanup(func() { openTokenizer = original })
}

// TestBuildQwenPairReportsAFailureOfTheSuffix pins that a failure of the
// encoder reaches the caller when the module encodes the tail of the prompt.
func TestBuildQwenPairReportsAFailureOfTheSuffix(t *testing.T) {
	withSelectiveTokenizer(t, "assistant")
	r := &Reranker{tok: selectiveTokenizer{marker: "assistant"}, cls: fixtureCLS, sep: fixtureSEP, maxTokens: 512, pairLimit: 512}
	if _, err := r.buildQwenPair("gato", "cafe"); err == nil {
		t.Fatal("a tokenizer that fails was ignored")
	} else if !strings.Contains(err.Error(), "tokenize") {
		t.Fatalf("err = %v, want the error that names the tokenizer", err)
	}
}

// TestBuildQwenPairReportsAFailureOfTheDocument pins the same for the
// document of the pair.
func TestBuildQwenPairReportsAFailureOfTheDocument(t *testing.T) {
	r := &Reranker{tok: selectiveTokenizer{marker: "cafe"}, cls: fixtureCLS, sep: fixtureSEP, maxTokens: 512, pairLimit: 512}
	if _, err := r.buildQwenPair("gato", "cafe"); err == nil {
		t.Fatal("a tokenizer that fails was ignored")
	}
}

// TestBuildQwenPairReportsAFailureOfThePrompt pins the same for the head of
// the prompt, which carries the query.
func TestBuildQwenPairReportsAFailureOfThePrompt(t *testing.T) {
	r := &Reranker{tok: selectiveTokenizer{marker: "gato"}, cls: fixtureCLS, sep: fixtureSEP, maxTokens: 512, pairLimit: 512}
	if _, err := r.buildQwenPair("gato", "cafe"); err == nil {
		t.Fatal("a tokenizer that fails was ignored")
	}
}

// TestShorterQueryReportsAFailureOfTheTokenizer pins that the failure of the
// encoder reaches the caller of the cut of the query.
func TestShorterQueryReportsAFailureOfTheTokenizer(t *testing.T) {
	r := &Reranker{tok: selectiveTokenizer{marker: "gato"}, cls: fixtureCLS, sep: fixtureSEP}
	if _, err := r.shorterQuery("gato cafe", 10); err == nil {
		t.Fatal("a tokenizer that fails was ignored")
	}
}

// TestNewReportsATokenizerThatCannotBeOpened pins the error of the
// constructor when the tokenizer does not open.
//
// This is the path that does it right: the error says "rerank: tokenizer:"
// and the caller knows which file failed. The path that does it wrong is
// the one that reads the file before, in
// TestNewReportsATokenizerThatDoesNotOpen.
func TestNewReportsATokenizerThatCannotBeOpened(t *testing.T) {
	original := openTokenizer
	openTokenizer = func(string) (tokenizer, error) {
		return nil, errors.New("no se pudo abrir el tokenizer")
	}
	t.Cleanup(func() { openTokenizer = original })
	_, err := New(Options{
		ModelPath:     stubModel,
		TokenizerPath: stubTokenizer,
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("a tokenizer that does not open was accepted")
	}
	if !strings.Contains(err.Error(), "tokenizer") {
		t.Fatalf("err = %v, want the error that names the tokenizer", err)
	}
}

// TestTokenIDReadsTheIdsOfBothShapes pins the two shapes of a number the
// decoder can hand over.
func TestTokenIDReadsTheIdsOfBothShapes(t *testing.T) {
	// The decoder is created with UseNumber, so the numbers arrive as
	// json.Number.
	if got, err := tokenID(json.Number("42")); err != nil || got != 42 {
		t.Fatalf("tokenID(json.Number) = %d, %v", got, err)
	}
	// The other shape is accepted too, even if the decoder does not
	// produce it.
	if got, err := tokenID(float64(42)); err != nil || got != 42 {
		t.Fatalf("tokenID(float64) = %d, %v", got, err)
	}
	if _, err := tokenID("cuarenta y dos"); err == nil {
		t.Fatal("a text was accepted as an id")
	}
}

// TestScoreOfARerankerWithoutATokenizerIsRefused pins the error of a
// reranker whose tokenizer is gone.
func TestScoreOfARerankerWithoutATokenizerIsRefused(t *testing.T) {
	r := &Reranker{}
	if _, err := r.Score(context.Background(), "gato", []string{"cafe"}); err == nil {
		t.Fatal("a reranker without a tokenizer scored")
	}
}
