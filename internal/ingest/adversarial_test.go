package ingest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// Ataque adversarial al camino del documento: el corpus roto.
//
// Cada test afirma UN comportamiento. Los marcados con BUG afirman el
// comportamiento DEFECTUOSO de hoy: cuando se arregle, hay que invertir el
// test.

// wrongDimEmbedder devuelve vectores con UNA dimensión menos de la que
// declara. El conteo de vectores es el correcto: solo la dimensión miente.
type wrongDimEmbedder struct{ dim int }

func (e *wrongDimEmbedder) Name() string { return "wrong-dim" }
func (e *wrongDimEmbedder) Dim() int     { return e.dim }
func (e *wrongDimEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		v := make([]float32, e.dim-1)
		v[0] = float32(i)
		out[i] = v
	}
	return out, nil
}

// failsAtChunkEmbedder falla cuando le pasan más de un lote: es el caso
// "el embedder falla en el chunk 5 de 10".
type failsAtChunkEmbedder struct {
	dim  int
	fail int
}

func (e *failsAtChunkEmbedder) Name() string { return "fails-at" }
func (e *failsAtChunkEmbedder) Dim() int     { return e.dim }
func (e *failsAtChunkEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	if len(texts) > e.fail {
		return nil, fmt.Errorf("the model refused the passage")
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = make([]float32, e.dim)
	}
	return out, nil
}

// TestAVectorWithTheWrongDimensionIsAccepted: el embedder declara una
// dimensión y entrega otra.
func TestAVectorWithTheWrongDimensionIsAccepted(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	man := manFor(t)
	store := newFakeStore()
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &wrongDimEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	// BUG: el pipeline valida el NÚMERO de vectores pero no su LONGITUD: un
	// embedder que entrega la dimensión equivocada pasa el control y los
	// puntos se escriben con una dimensión que no es la de la colección. En
	// Qdrant el error llega tarde (al upsert) y habla de la colección, no
	// del modelo; con el store real el archivo queda sin indexar y el
	// operador no sabe que el modelo devolvió otra dimensión. Cuando
	// ingest valide len(vector) == Dim(), invertir este test.
	if err != nil {
		t.Fatalf("the run failed instead of accepting the vector: %v", err)
	}
	if len(store.points) == 0 {
		t.Fatalf("no points were written")
	}
	for id, p := range store.points {
		if len(p.Vector) == 4 {
			t.Fatalf("point %s has 4 dimensions: the bug was fixed, invert this test", id)
		}
	}
	if stats.Errors != nil {
		t.Fatalf("errors %+v", stats.Errors)
	}
}

// TestTheCorpusContinuesAfterAnUnreadableFileInTheMiddle: un archivo roto en
// medio del corpus no aborta la corrida.
func TestTheCorpusContinuesAfterAnUnreadableFileInTheMiddle(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	// Un .docx que no es un zip: el parser falla y el archivo se pierde.
	writeTempFile(t, filepath.Join(root, "b.md"), "# B\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	bad := filepath.Join(root, "c.md")
	if err := os.WriteFile(bad, []byte("# C\n\nroto"), 0o644); err != nil {
		t.Fatal(err)
	}
	// El archivo del medio es el que no se puede parsear: se hace un .md
	// con la extensión de un formato binario.
	if err := os.Rename(bad, filepath.Join(root, "c.docx")); err != nil {
		t.Fatal(err)
	}
	files, err := vault.Walk(root, vault.Options{Include: []string{".md", ".docx"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("files %d: %+v", len(files), files)
	}
	man := manFor(t)
	store := newFakeStore()
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatalf("the run aborted: %v", err)
	}
	if len(stats.Errors) != 1 || !strings.Contains(stats.Errors[0], "c.docx") {
		t.Fatalf("expected one error for c.docx, got %+v", stats.Errors)
	}
	if stats.Added != 2 {
		t.Fatalf("the two readable files were not indexed: %+v", stats)
	}
	if len(store.points) == 0 {
		t.Fatal("no points were written for the readable files")
	}
	for _, p := range store.points {
		if p.Payload["path"] == "c.docx" {
			t.Fatalf("the unreadable file was indexed: %+v", p.Payload)
		}
	}
}

// TestTheEmbedderThatFailsOnOneChunkKeepsThePointsOfTheFile: el embedder
// falla en un chunk del medio; el archivo no se indexa pero sus puntos
// anteriores siguen, y el resto del corpus sí se indexa.
func TestTheEmbedderThatFailsOnOneChunkKeepsThePointsOfTheFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "# A\n\n"+strings.Repeat("Texto de la nota. ", 60)+"\n")
	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	before := len(store.points)
	if before == 0 {
		t.Fatal("the first run stored no points")
	}

	// El archivo cambia y el embedder falla en cuanto le pasan más de un
	// lote: es el "falla en el chunk 5 de 10".
	writeTempFile(t, path, "# A\n\n"+strings.Repeat("Texto distinto. ", 200)+"\n")
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &failsAtChunkEmbedder{dim: 4, fail: 1}, store, man, opts)
	if err != nil {
		t.Fatalf("the run aborted: %v", err)
	}
	if len(stats.Errors) != 1 || !strings.Contains(stats.Errors[0], "a.md") {
		t.Fatalf("expected the error of a.md, got %+v", stats.Errors)
	}
	if len(store.points) != before {
		t.Fatalf("the points of the file were lost: %d of %d", len(store.points), before)
	}
}

// TestAPartialWalkDoesNotDeleteThePointsOfTheFilesItDidNotSee: un recorrido
// parcial no puede borrar lo que no tocó.
func TestAPartialWalkDoesNotDeleteThePointsOfTheFilesItDidNotSee(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	writeTempFile(t, filepath.Join(root, "b.md"), "# B\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}
	files, err := vault.Walk(root, vault.Options{Include: []string{".md"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	before := len(store.points)

	// La segunda corrida ve SOLO a.md: el resto del corpus no se recorrió.
	partial := []vault.File{files[0]}
	stats, err := Run(context.Background(), partial, parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m", Partial: true})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 0 {
		t.Fatalf("a partial list removed %d files", stats.Removed)
	}
	if len(store.points) != before {
		t.Fatalf("the points of the unseen file were deleted: %d of %d", len(store.points), before)
	}
}
