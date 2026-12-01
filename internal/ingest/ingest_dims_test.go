package ingest

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/parse"
)

// dimsEmbedder es un embedder con una medida declarada y otra entregada.
type dimsEmbedder struct{ dim int }

func (e *dimsEmbedder) Name() string { return "dims-model" }
func (e *dimsEmbedder) Dim() int     { return e.dim }
func (e *dimsEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = make([]float32, e.dim)
	}
	return out, nil
}

// TestTheRunRefusesToIndexAVectorOfAnotherWidth: la colección de una base
// tiene la medida con la que se creó. Un embedder que produce otra deja el
// índice con vectores que no se pueden buscar, así que la corrida se corta
// antes de tocar el store.
func TestTheRunRefusesToIndexAVectorOfAnotherWidth(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	man := manFor(t)
	store := newFakeStore()

	// El modelo produce 768 y la base espera 512.
	_, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &dimsEmbedder{dim: 768}, store, man, Options{Collection: "c", Model: "m", Dims: 512})
	if err == nil {
		t.Fatal("the run accepted a model of another width")
	}
	want := "ingest: la base espera 512 dims y el modelo dims-model produce 768"
	if err.Error() != want {
		t.Fatalf("error %q, want %q", err.Error(), want)
	}
	// El store no se tocó: la colección ni siquiera se intentó crear.
	if len(store.points) != 0 {
		t.Fatalf("the store was written: %d points", len(store.points))
	}
}

// TestTheRunIndexesWhenTheWidthMatches: el camino normal no cambia.
func TestTheRunIndexesWhenTheWidthMatches(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	man := manFor(t)
	store := newFakeStore()

	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &dimsEmbedder{dim: 512}, store, man, Options{Collection: "c", Model: "m", Dims: 512})
	if err != nil {
		t.Fatalf("the run refused a matching width: %v", err)
	}
	if stats.Added != 1 || len(store.points) == 0 {
		t.Fatalf("stats %+v, points %d", stats, len(store.points))
	}
}

// TestTheRunWithoutAKnownWidthDoesNotCheck: un llamador que no dice qué
// medida espera (Dims en cero) no dispara el chequeo: la corrida sigue.
func TestTheRunWithoutAKnownWidthDoesNotCheck(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	man := manFor(t)
	store := newFakeStore()

	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &dimsEmbedder{dim: 768}, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatalf("the run refused an unknown width: %v", err)
	}
	if stats.Added != 1 {
		t.Fatalf("stats %+v", stats)
	}
}
