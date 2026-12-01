package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// BUG-12 (HIGH, arreglado): un indexado parcial (`--path`, `--limit`, filtros)
// le pasa a `Run` un subconjunto del corpus. El prune comparaba el manifiesto
// contra esa lista, así que borraba del índice todo lo que no vino en ella:
// archivos que siguen en disco y que nadie tocó.
//
// Este test documentaba el bug (se llamaba `PruneDeletesFilesMissingFromThe
// List`). Ahora la aserción está invertida: con `Options.Partial` el prune no
// corre, y lo que falta de una lista parcial conserva sus puntos y su entrada
// del manifiesto.
func TestPruneKeepsTheFilesMissingFromTheList(t *testing.T) {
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

	// `argosctl index --path a.md` (y --limit N) le pasan a Run un subconjunto.
	if files[0].Rel != "a.md" {
		t.Fatalf("unexpected first file %q", files[0].Rel)
	}
	stats := indexPartial(t, []vault.File{files[0]}, store, man)
	if stats.Removed != 0 {
		t.Fatalf("a partial run removed %d files: %+v", stats.Removed, stats)
	}
	got := pathsIn(store)
	if got["sub/b.md"] != before {
		t.Fatalf("the file left out of the list lost its points: %d, want %d (%v)", got["sub/b.md"], before, got)
	}
	if got["a.md"] == 0 {
		t.Fatalf("a.md lost its points: %v", got)
	}
	if _, known, err := man.Get("sub/b.md"); err != nil || !known {
		t.Fatalf("the manifest lost the entry of sub/b.md: known=%v err=%v", known, err)
	}
}

// BUG-12b (HIGH, arreglado): el extremo del mismo bug — una lista parcial
// vacía (un filtro que no deja pasar ningún archivo) borraba el índice entero.
//
// Este test documentaba el bug (se llamaba `PruneWipesEverythingWhenTheListIs
// Empty`). Ahora la aserción está invertida: el índice y el manifiesto
// sobreviven.
func TestPruneKeepsTheIndexWhenTheListIsEmpty(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()

	index(t, files, store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}
	before := len(store.points)

	stats := indexPartial(t, nil, store, man)
	if stats.Removed != 0 {
		t.Fatalf("a partial run removed %d files: %+v", stats.Removed, stats)
	}
	if len(store.points) != before {
		t.Fatalf("the index lost points: %d, want %d", len(store.points), before)
	}
	all, err := man.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("the manifest lost entries: %d, want 2", len(all))
	}
}

// El prune completo sigue siendo lo que es: un archivo que ya no está en
// disco se borra del índice y del manifiesto.
func TestCompleteIndexStillPrunesFilesThatLeftTheDisk(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()

	index(t, files, store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}
	if err := os.Remove(filepath.Join(root, "sub", "b.md")); err != nil {
		t.Fatal(err)
	}

	stats := index(t, walk(t, root), store, man)
	if stats.Removed != 1 {
		t.Fatalf("the prune did not remove the file that left the disk: %+v", stats)
	}
	if n := pathsIn(store)["sub/b.md"]; n > 0 {
		t.Fatalf("the deleted file left %d points behind", n)
	}
	if _, known, err := man.Get("sub/b.md"); err != nil || known {
		t.Fatalf("the manifest kept the deleted file: known=%v err=%v", known, err)
	}
}

// indexPartial corre el pipeline declarando que la lista no es el corpus
// entero: el prune no debe tocar nada.
func indexPartial(t *testing.T, files []vault.File, store Store, man *manifest.Manifest) Stats {
	t.Helper()
	opts := Options{Collection: "c", Model: "m", Partial: true}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	return stats
}
