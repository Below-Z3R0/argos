package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// El prune compara el manifiesto contra la lista que recibió. Si el recorrido
// no pudo leer una parte del árbol, esa lista está incompleta: lo que falta
// sigue en disco y el prune lo borra del índice como si fuera una baja.
//
// Este test documenta el bug: la aserción está invertida, un recorrido
// parcial no puede pruneear.
func TestPruneIsSkippedWhenTheWalkWasPartial(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()

	index(t, files, store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}
	before := pathsIn(store)["sub/b.md"]
	if before == 0 {
		t.Fatal("the fixture did not store the points of sub/b.md")
	}

	// El recorrido no pudo leer `sub/`: la lista viene sin él, pero el archivo
	// sigue en disco.
	res := vault.WalkResult{
		Files: []vault.File{files[0]},
		Skipped: []vault.Skip{
			{Path: "sub", Err: errors.New("permission denied")},
		},
	}
	stats, err := RunWalk(context.Background(), res, parse.DefaultRegistry(), splitter(),
		&fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 0 {
		t.Fatalf("a partial walk removed %d files: %+v", stats.Removed, stats)
	}
	got := pathsIn(store)
	if got["sub/b.md"] != before {
		t.Fatalf("the file the walk could not see lost its points: %d, want %d (%v)",
			got["sub/b.md"], before, got)
	}
	if _, known, err := man.Get("sub/b.md"); err != nil || !known {
		t.Fatalf("the manifest lost the entry of sub/b.md: known=%v err=%v", known, err)
	}
}

// Un recorrido completo sí puede pruneear: lo que no está en la lista no está
// en disco.
func TestPruneStillRunsWhenTheWalkWasComplete(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()

	index(t, files, store, man)
	if err := os.Remove(filepath.Join(root, "sub", "b.md")); err != nil {
		t.Fatal(err)
	}

	res, err := vault.WalkChecked(root, vault.Options{Include: []string{".md"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Partial() {
		t.Fatalf("the walk must be complete: %+v", res.Skipped)
	}
	stats, err := RunWalk(context.Background(), res, parse.DefaultRegistry(), splitter(),
		&fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 1 {
		t.Fatalf("the prune did not remove the file that left the disk: %+v", stats)
	}
	if n := pathsIn(store)["sub/b.md"]; n > 0 {
		t.Fatalf("the deleted file left %d points behind", n)
	}
}
