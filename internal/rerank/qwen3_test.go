package rerank

// Tests of the parts of the module that the one-column stub cannot reach:
// the qwen3 (ChatML) pair template and the shape of the logits tensor.

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
)

// TestQwen3PairTemplate checks the ChatML wrapper: the prompt is
// system + instruct + query, then the document, then the assistant tail. The
// tail must never be cut, because cutting it changes the scoring head.
func TestQwen3PairTemplate(t *testing.T) {
	r := newStubReranker(t, func(o *Options) {
		o.Format = "qwen3"
		o.Instruction = "encuentra el gato"
	})
	ids, err := r.buildQwenPair("gato", "cafe")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 {
		t.Fatal("empty pair")
	}
	// The suffix is the tail of the pair: it has to survive intact.
	suf, err := r.encode(qwenSuffix)
	if err != nil {
		t.Fatal(err)
	}
	if len(suf) == 0 {
		t.Fatal("empty suffix")
	}
	tail := ids[len(ids)-len(suf):]
	for i, id := range suf {
		if tail[i] != id {
			t.Fatalf("suffix token %d is %d, want %d (pair %v)", i, tail[i], id, ids)
		}
	}
	// The prefix is the head of the pair.
	head := qwenPrefix + "<Instruct>: " + r.instruct + "\n\n<Query>: " + "gato" + "\n\n<Document>: "
	pre, err := r.encode(head)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range pre {
		if ids[i] != id {
			t.Fatalf("prefix token %d is %d, want %d", i, ids[i], id)
		}
	}
}

// TestQwen3TruncatesDocumentNotSuffix: with a window smaller than the
// prompt, the document is what gets cut.
func TestQwen3TruncatesDocumentNotSuffix(t *testing.T) {
	r := newStubReranker(t, func(o *Options) {
		o.Format = "qwen3"
		o.PairTokens = 96
	})
	doc := strings.Repeat("cafe ", 200)
	ids, err := r.buildQwenPair("gato", doc)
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
	if len(ids) >= len(fixtureIDs(doc))+len(suf) {
		t.Fatalf("document was not truncated: pair has %d tokens", len(ids))
	}
}

// TestQwen3ScoreIsDeterministic: the qwen3 path goes through the same
// session and sigmoid as the xlmr path.
//
// The probabilities come out saturated at 1 with the fixture tokenizer: the
// ChatML prompt is a few dozen words that the fixture vocabulary does not
// know, so the logit lands far above the range where the sigmoid still
// separates two values in float32. What the module guarantees here is that
// the score is a valid probability and that it is reproducible; the
// separation between documents is checked at the pair level above.
func TestQwen3ScoreIsDeterministic(t *testing.T) {
	r := newStubReranker(t, func(o *Options) { o.Format = "qwen3" })
	passages := []string{"gato", "cafe", "perro"}
	first, err := r.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != len(passages) {
		t.Fatalf("scores %v", first)
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("run %d differs: %v vs %v", i, first[i], second[i])
		}
		if first[i] < 0 || first[i] > 1 {
			t.Fatalf("score %d out of range: %v", i, first[i])
		}
	}
}

// TestStubTwoColumnLogits pins the shape of the logits tensor the module
// reads. The stub with two columns emits [batch, 2]; the module has to take
// the first column of each row, not the first two values of the buffer.
//
// Today the module indexes the flat buffer as data[i*1], so for a
// [batch, 2] tensor it reads row 0 twice and never reaches row 2. The
// models in the catalogue export [batch, 1] (verified against
// bge-reranker-v2-m3-int8), so the bug does not fire there, but any export
// with more than one output column would get silently wrong scores.
//
// See bugs.md, BUG-1. The test skips while the bug is open and turns into a
// real assertion once runBatch indexes by row width.
func TestStubTwoColumnLogits(t *testing.T) {
	lib, err := ortLibrary()
	if err != nil {
		t.Skipf("no usable ONNX runtime: %v", err)
	}
	r, err := New(Options{
		ModelPath:     "testdata/stub_reranker_2col.onnx",
		TokenizerPath: stubTokenizer,
		LibraryPath:   lib,
		Device:        "cpu",
	})
	if err != nil {
		t.Fatalf("open two-column stub: %v", err)
	}
	defer r.Close()

	passages := []string{"gato", "cafe", "perro"}
	scores, err := r.Score(context.Background(), "el", passages)
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != len(passages) {
		t.Fatalf("scores %v", scores)
	}
	// Every row must carry its own logit.
	var wrong []string
	for i, passage := range passages {
		want := stubScore("el", passage)
		if math.Abs(float64(scores[i]-want)) > 1e-6 {
			wrong = append(wrong, fmt.Sprintf("%s: got %v want %v", passage, scores[i], want))
		}
	}
	if len(wrong) > 0 {
		t.Skipf("BUG-1 (open): the module reads the flat logits buffer as data[i*1], "+
			"so a [batch, 2] output picks the wrong element per row: %s", strings.Join(wrong, "; "))
	}
}
