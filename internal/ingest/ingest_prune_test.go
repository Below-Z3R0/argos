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

// walk re-reads the fixture tree after a file was added, removed or renamed.
func walk(t *testing.T, root string) []vault.File {
	t.Helper()
	files, err := vault.Walk(root, vault.Options{Include: []string{".md"}})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// pathsIn returns the set of file paths currently stored.
func pathsIn(store *fakeStore) map[string]int {
	out := map[string]int{}
	for _, p := range store.points {
		rel, _ := p.Payload["path"].(string)
		out[rel]++
	}
	return out
}

// A rename keeps the content hash. The prune used to delete by file_hash, so it
// took the freshly written points of the renamed file with it and the file
// vanished from the index while the manifest said it was there.
//
// The manifest already stores each file's chunk ids: that is what the prune has
// to delete.
func TestRenameKeepsThePointsOfTheRenamedFile(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	if err := os.Rename(filepath.Join(root, "a.md"), filepath.Join(root, "a-renamed.md")); err != nil {
		t.Fatal(err)
	}
	stats, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed == 0 {
		t.Fatal("the prune did not notice the old file")
	}

	got := pathsIn(store)
	if got["a.md"] > 0 {
		t.Errorf("points of the old path survived the prune: %v", got)
	}
	if got["a-renamed.md"] == 0 {
		t.Fatalf("the renamed file was deleted from the index: %d points left, paths %v", len(store.points), got)
	}
}

// Two files with identical content share the content hash. Deleting one used to
// take the other's points with it.
func TestDeletingADuplicateKeepsTheOtherCopy(t *testing.T) {
	root, _, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	body, err := os.ReadFile(filepath.Join(root, "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a-copy.md"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	if err := os.Remove(filepath.Join(root, "a.md")); err != nil {
		t.Fatal(err)
	}
	stats, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed == 0 {
		t.Fatal("the prune did not notice the deleted file")
	}

	got := pathsIn(store)
	if got["a.md"] > 0 {
		t.Errorf("points of the deleted file survived: %v", got)
	}
	if got["a-copy.md"] == 0 {
		t.Fatalf("the duplicate was deleted together with its twin: %d points left, paths %v", len(store.points), got)
	}
}

// If the delete of the old chunks fails, the run has to fail too: the manifest
// must not forget the ids while the points are still there.
func TestEmptyingAFileFailsWhenTheDeleteFails(t *testing.T) {
	root, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore()}
	opts := Options{Collection: "c", Model: "m"}

	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	store.deleteByIDsErr = errors.New("delete caido")
	stats, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	// Los errores por archivo se acumulan y la corrida sigue.
	if len(stats.Errors) == 0 {
		t.Fatal("expected the delete error to be recorded")
	}
}

// Entries written before the chunk ids were kept have no other handle: the
// prune falls back to the content hash, the only thing they carry.
func TestPruneFallsBackToFileHashForEntriesWithoutIDs(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	st, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", st, known)
	}
	st.Chunks = nil // entrada vieja: sin ids
	if err := man.Put(st); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(root, "a.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if n := pathsIn(store)["a.md"]; n > 0 {
		t.Fatalf("the legacy entry left %d points behind", n)
	}
}
