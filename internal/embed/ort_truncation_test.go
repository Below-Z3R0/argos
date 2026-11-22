package embed

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// This file covers the truncation bug of bugs.md (the ALTO): the embedder cut
// the token sequence to MaxTokens without saying so.
//
// Two passages that are equal up to the cut and differ after it reached the
// model as the *same* sequence, so the model returned the *same* vector for
// both: two different documents, one vector, indistinguishable in the
// ranking. The fix refuses the passage instead of shortening it in silence.
//
// The tests assert on the error through an interface, not on a concrete
// type, so this file compiles against the code that still truncates: the
// failure it reports then is the bug, not a compile error.

// overLimit is the error the embedder returns when an input does not fit the
// model's token limit. It exposes the position of the offending input so
// the caller can name the chunk it came from.
type overLimit interface {
	error
	OverLimitIndex() int
}

// TestEmbedPassagesRefusesToTruncate pins the refusal on the passage path.
//
// The tokenizer is the in-memory BPE of ort_tokenizer_test.go: it splits on
// whitespace and looks up every word, so the token count of the input is the
// word count. The limit is 4 and the passage has 6 words, so the passage
// does not fit.
//
// The check happens before the session, so this test needs no model.
func TestEmbedPassagesRefusesToTruncate(t *testing.T) {
	o := &ORT{
		tok: bpeWordsTokenizer(t, "w1", "w2", "w3", "w4", "w5", "w6"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 4,
			BatchSize: 1,
		},
	}
	_, err := o.EmbedPassages(context.Background(), []string{"w1 w2 w3 w4 w5 w6"})
	var tooLong overLimit
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v, want a refusal: a passage over the limit must not be shortened in silence", err)
	}
	if tooLong.OverLimitIndex() != 0 {
		t.Errorf("the error names the passage %d, want 0", tooLong.OverLimitIndex())
	}
	msg := err.Error()
	for _, want := range []string{"6", "4"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message %q does not mention %q", msg, want)
		}
	}
}

// TestEmbedBatchRefusesToTruncate pins the same refusal on the batched path,
// where the rows are grouped by length before the forward pass.
func TestEmbedBatchRefusesToTruncate(t *testing.T) {
	o := &ORT{
		tok: bpeWordsTokenizer(t, "w1", "w2", "w3", "w4", "w5", "w6"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 4,
			BatchSize: 4,
		},
	}
	_, err := o.EmbedPassages(context.Background(), []string{"w1 w2 w3 w4 w5 w6"})
	var tooLong overLimit
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v, want a refusal: a row over the limit must not be shortened in silence", err)
	}
	msg := err.Error()
	for _, want := range []string{"6", "4"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message %q does not mention %q", msg, want)
		}
	}
}

// TestEmbedBatchNamesTheOffendingRow pins that the error points at the row
// that did not fit, not at the first one of the batch: the caller has to be
// able to tell which chunk to fix.
func TestEmbedBatchNamesTheOffendingRow(t *testing.T) {
	o := &ORT{
		tok: bpeWordsTokenizer(t, "w1", "w2", "w3", "w4", "w5", "w6"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 4,
			BatchSize: 4,
		},
	}
	// The second row is the one that does not fit.
	_, err := o.EmbedPassages(context.Background(), []string{"w1 w2", "w1 w2 w3 w4 w5 w6"})
	var tooLong overLimit
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if tooLong.OverLimitIndex() != 1 {
		t.Errorf("the error names the passage %d, want 1", tooLong.OverLimitIndex())
	}
}

// TestEmbedQueryRefusesToTruncate pins the query path: a query over the
// limit used to be cut in silence too, and two queries that differ past the
// cut got the same vector.
func TestEmbedQueryRefusesToTruncate(t *testing.T) {
	o := &ORT{
		tok: bpeWordsTokenizer(t, "w1", "w2", "w3", "w4", "w5", "w6"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 4,
		},
	}
	_, err := o.EmbedQuery(context.Background(), "w1 w2 w3 w4 w5 w6")
	var tooLong overLimit
	if !errors.As(err, &tooLong) {
		t.Fatalf("err = %v, want a refusal: a query over the limit must not be shortened in silence", err)
	}
	msg := err.Error()
	for _, want := range []string{"6", "4"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the message %q does not mention %q", msg, want)
		}
	}
}

// TestTwoPassagesThatDifferAfterTheCutDoNotShareTheVector is the regression
// test of the ALTO, against the real model.
//
// The two passages are equal for more tokens than the model's limit and
// differ only at the end. Before the fix the embedder cut both to the limit
// and the model returned the same vector for the two: cosine 1.00000000,
// bit for bit. Two different documents, one point in the space.
//
// After the fix the embedder refuses the passage, so the index never stores
// a vector that stands for a text the model did not read.
//
// The test needs the model: set ARGOS_TEST_MODEL_DIR.
func TestTwoPassagesThatDifferAfterTheCutDoNotShareTheVector(t *testing.T) {
	const limit = 512
	e := openTestModel(t, ORTOptions{MaxTokens: limit})

	// The body has to be longer than the limit for the cut to happen, and
	// the two passages have to be equal over that whole length: only the
	// last word differs.
	body := strings.TrimSpace(strings.Repeat("alpha beta gamma delta ", 300))
	if n := e.CountTokens(body); n <= limit {
		t.Skipf("the body is only %d tokens, need more than %d to reach the cut", n, limit)
	}
	first := body + " zulu"
	second := body + " yankee"

	vecs, err := e.EmbedPassages(context.Background(), []string{first, second})
	if err != nil {
		// The fixed behavior: the passage does not fit and the embedder
		// says so instead of reading half of it.
		msg := err.Error()
		if !strings.Contains(msg, fmt.Sprint(limit)) {
			t.Errorf("the error %q does not mention the limit %d", msg, limit)
		}
		return
	}
	if len(vecs) != 2 {
		t.Fatalf("got %d vectors, want 2", len(vecs))
	}
	if c := cosine(vecs[0], vecs[1]); c > 0.9999 {
		t.Errorf("cosine %.8f between two passages that differ after the cut: the model read the same tokens for both", c)
	}
}

// TestPassagesThatDifferBeforeTheCutGetDifferentVectors is the control of
// the test above: when the passages fit and differ, the model tells them
// apart. Without it, "the two vectors are identical" could just mean the
// model does not read the tail at all.
//
// The test needs the model: set ARGOS_TEST_MODEL_DIR.
func TestPassagesThatDifferBeforeTheCutGetDifferentVectors(t *testing.T) {
	e := openTestModel(t, ORTOptions{MaxTokens: 512})

	first := "el indexador guarda un manifiesto por base para no reindexar lo que no cambió"
	second := "la consulta se responde con vectores densos y después rerankea los candidatos"

	vecs, err := e.EmbedPassages(context.Background(), []string{first, second})
	if err != nil {
		t.Fatalf("embed: %v", err)
	}
	c := cosine(vecs[0], vecs[1])
	if c > 0.999 {
		t.Errorf("cosine %.8f between two different passages, want < 0.999", c)
	}
	t.Logf("cosine %.8f between two passages that differ before the cut", c)
}
