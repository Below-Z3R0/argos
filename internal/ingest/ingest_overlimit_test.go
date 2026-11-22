package ingest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/chunk"
	"github.com/Below-Z3R0/argos/internal/parse"
)

// overLimitEmbedder refuses the passage at the given position of the batch,
// the way the ORT embedder does when a passage does not fit the model's
// token limit.
type overLimitEmbedder struct {
	dim   int
	index int
}

func (o *overLimitEmbedder) Name() string { return "over-limit" }
func (o *overLimitEmbedder) Dim() int     { return o.dim }

func (o *overLimitEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	if o.index < len(texts) {
		return nil, &refusalError{index: o.index}
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = make([]float32, o.dim)
	}
	return out, nil
}

// refusalError is the shape the embed package returns: the error and the
// position of the passage that did not fit.
type refusalError struct {
	index int
}

func (r *refusalError) Error() string {
	return fmt.Sprintf("embed: passage %d of the batch has 800 tokens, the model accepts at most 512", r.index)
}

func (r *refusalError) OverLimitIndex() int { return r.index }

// TestTheErrorNamesTheFileAndTheChunk pins that a refused passage is
// reported with the file it came from and the chunk inside it.
//
// The embedder knows the token count and the model's limit; it does not
// know which file or chunk it was handed. That is the pipeline's business,
// and without it the operator gets a number and no place to look.
func TestTheErrorNamesTheFileAndTheChunk(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()
	emb := &overLimitEmbedder{dim: 4, index: 0}

	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), emb, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) == 0 {
		t.Fatal("expected the refusal to be recorded per file")
	}
	found := false
	for _, e := range stats.Errors {
		if !strings.Contains(e, "chunk ") {
			continue
		}
		found = true
		if !strings.Contains(e, ".md") {
			t.Errorf("the error %q does not name the file", e)
		}
	}
	if !found {
		t.Fatalf("no error named a chunk: %v", stats.Errors)
	}
}

// TestNameChunkLeavesOtherErrorsAlone pins that the chunk naming only
// touches the refusal: every other error travels unchanged.
func TestNameChunkLeavesOtherErrorsAlone(t *testing.T) {
	base := errors.New("embedder down")
	got := nameChunk(base, []chunk.Chunk{{Index: 0, Heading: "A"}})
	if !errors.Is(got, base) {
		t.Fatalf("got %v, want the original error", got)
	}
	if got.Error() != base.Error() {
		t.Errorf("the message changed: %q", got.Error())
	}
}

// TestNameChunkIgnoresAnIndexOutOfRange pins that an index the caller
// cannot resolve does not produce a misleading name.
func TestNameChunkIgnoresAnIndexOutOfRange(t *testing.T) {
	base := &refusalError{index: 7}
	got := nameChunk(base, []chunk.Chunk{{Index: 0, Heading: "A"}})
	if !errors.Is(got, base) {
		t.Fatalf("got %v, want the original error", got)
	}
	if strings.Contains(got.Error(), "chunk 0") {
		t.Errorf("the message names a chunk that does not exist: %q", got.Error())
	}
}
