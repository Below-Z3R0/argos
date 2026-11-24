package rerank

// Tests of the token budget of a pair: the window the model accepts, how
// the query and the passage share it, and the guarantee that the pair that
// reaches the model never exceeds the window.
//
// These tests do not open an ONNX session: they build the pair directly, so
// they run everywhere.

import (
	"strings"
	"testing"

	"github.com/daulet/tokenizers"
)

// fixtureReranker builds a Reranker with the fixture tokenizer and no
// session, for the tests that only need the pair builder.
func fixtureReranker(t *testing.T, format string, limit int) *Reranker {
	t.Helper()
	tok, err := tokenizers.FromFile(stubTokenizer)
	if err != nil {
		t.Fatalf("load fixture tokenizer: %v", err)
	}
	t.Cleanup(func() { _ = tok.Close() })
	return &Reranker{
		tok:       tok,
		cls:       fixtureCLS,
		sep:       fixtureSEP,
		maxTokens: limit,
		pairLimit: limit,
		batch:     8,
		format:    format,
	}
}

// countIDs counts how many ids of the pair are the given one.
func countIDs(ids []int64, id int64) int {
	n := 0
	for _, v := range ids {
		if v == id {
			n++
		}
	}
	return n
}

// TestXlmrPairNeverExceedsTheWindow: a query longer than the window used to
// produce a pair longer than the window, and the model blew up on the
// position embeddings.
func TestXlmrPairNeverExceedsTheWindow(t *testing.T) {
	const limit = 64
	r := fixtureReranker(t, "", limit)
	long := strings.Repeat("gato ", 400)

	ids, err := r.buildPair(long, "cafe")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) > limit {
		t.Fatalf("pair has %d tokens, the window is %d", len(ids), limit)
	}
}

// TestXlmrQueryIsTruncatedToLeaveRoomForThePassage: when the query does not
// fit, the query is the side that gets cut, and the passage still reaches
// the model with something to score.
func TestXlmrQueryIsTruncatedToLeaveRoomForThePassage(t *testing.T) {
	const limit = 64
	r := fixtureReranker(t, "", limit)
	long := strings.Repeat("gato ", 400)

	ids, err := r.buildPair(long, "cafe")
	if err != nil {
		t.Fatal(err)
	}
	queryTokens := countIDs(ids, fixtureVocab["gato"])
	if queryTokens >= 400 {
		t.Fatalf("the query was not truncated: %d tokens of query in the pair", queryTokens)
	}
	if queryTokens > limit/2 {
		t.Fatalf("the query took %d tokens of a window of %d", queryTokens, limit)
	}
	// The passage is the "cafe" id; it has to be there.
	if got := countIDs(ids, fixtureVocab["cafe"]); got == 0 {
		t.Fatal("the passage was cut out of the pair")
	}
}

// TestXlmrShortQueryKeepsTheWholePassage: with a short query nothing
// changes: the passage gets everything the window has left.
func TestXlmrShortQueryKeepsTheWholePassage(t *testing.T) {
	const limit = 64
	r := fixtureReranker(t, "", limit)
	passage := strings.Repeat("cafe ", 30)

	ids, err := r.buildPair("gato", passage)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) > limit {
		t.Fatalf("pair has %d tokens, the window is %d", len(ids), limit)
	}
	if got, want := countIDs(ids, fixtureVocab["cafe"]), 30; got != want {
		t.Fatalf("the passage arrived with %d tokens, want %d", got, want)
	}
}

// TestQwen3PairNeverExceedsTheWindow: the ChatML template puts the query
// inside the prompt, so the same guarantee has to hold there.
func TestQwen3PairNeverExceedsTheWindow(t *testing.T) {
	const limit = 96
	r := fixtureReranker(t, "qwen3", limit)
	long := strings.Repeat("gato ", 400)

	ids, err := r.buildQwenPair(long, "cafe")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) > limit {
		t.Fatalf("pair has %d tokens, the window is %d", len(ids), limit)
	}
}

// TestQwen3KeepsTheSuffixWhenTheQueryIsTruncated: cutting the query must
// not touch the assistant tail: that tail is the scoring head.
func TestQwen3KeepsTheSuffixWhenTheQueryIsTruncated(t *testing.T) {
	const limit = 96
	r := fixtureReranker(t, "qwen3", limit)
	long := strings.Repeat("gato ", 400)

	ids, err := r.buildQwenPair(long, "cafe")
	if err != nil {
		t.Fatal(err)
	}
	suf, err := r.encode(qwenSuffix)
	if err != nil {
		t.Fatal(err)
	}
	tail := ids[len(ids)-len(suf):]
	for i, id := range suf {
		if tail[i] != id {
			t.Fatalf("suffix token %d is %d, want %d", i, tail[i], id)
		}
	}
}
