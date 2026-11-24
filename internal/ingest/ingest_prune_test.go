package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/runtime"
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

// BUG-8: un upsert que falla a mitad deja puntos que el manifiesto no
// conoce.
//
// El upsert escribe por lotes: si el segundo lote falla, el primero ya está
// en el store. Esos puntos no están en el manifiesto, así que el prune no los
// puede borrar nunca: sobreviven al archivo que los produjo y el índice
// queda con contenido que ya no está en el vault.
//
// La corrida fallida tiene que dejar el store como estaba.
func TestAFailedUpsertLeavesNoUntrackedPoints(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	before := pathsIn(store)["a.md"]
	if before == 0 {
		t.Fatal("the fixture did not store the points of a.md")
	}
	oldState, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", oldState, known)
	}

	// El contenido de a.md cambia entero: todos sus chunks son nuevos y se
	// escriben de a uno (BatchSize 1) para que el segundo lote pueda fallar.
	newBody := "# A\n\n" + strings.Repeat("Texto nuevo de la nota. ", 40) + "\n"
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte(newBody), 0o644); err != nil {
		t.Fatal(err)
	}
	stub := &stubStore{fakeStore: store, failUpsertAfter: 1}
	stats, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, stub, man, Options{Collection: "c", Model: "m", BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) == 0 {
		t.Fatal("expected the failed upsert to be recorded")
	}

	// Ningún punto del archivo fallido puede quedar sin rastrear.
	for _, p := range store.points {
		if p.Payload["path"] != "a.md" {
			continue
		}
		if text, _ := p.Payload["text"].(string); strings.Contains(text, "nuevo") {
			t.Fatalf("the failed upsert left an untracked point behind: %q", text)
		}
	}
	if got := pathsIn(store)["a.md"]; got != before {
		t.Fatalf("the failed upsert changed the store: %d points of a.md, want %d", got, before)
	}
	// El manifiesto sigue con el estado anterior: la próxima corrida reindexa
	// el archivo porque su hash cambió.
	st, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", st, known)
	}
	if st.Hash != oldState.Hash {
		t.Fatalf("the failed run rewrote the manifest: %q, want %q", st.Hash, oldState.Hash)
	}
}

// BUG-8b: el prune borra por hash de contenido cuando la entrada del
// manifiesto no tiene ids de chunk.
//
// Las entradas escritas antes de que el manifiesto guardara los ids de chunk
// no tienen forma de borrarse por id: el prune caía a `DeleteByPayload` por
// `file_hash`, y el hash es el del *contenido*. Dos archivos con el mismo
// contenido comparten hash, así que podar uno se llevaba los puntos del otro.
//
// Ahora el prune borra por `path`, que es exacto.
func TestPruneOfALegacyEntryDoesNotTakeThePointsOfASibling(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	siblingPoints := pathsIn(store)["sub/b.md"]
	if siblingPoints == 0 {
		t.Fatal("the fixture did not store the points of sub/b.md")
	}

	// Se simula una entrada vieja: el mismo contenido que sub/b.md y sin ids
	// de chunk, más un punto propio con ese hash.
	hash, err := vault.Hash(filepath.Join(root, "sub", "b.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := man.Put(manifest.FileState{Rel: "legacy.md", Hash: hash, Model: "m"}); err != nil {
		t.Fatal(err)
	}
	store.points["legacy-point"] = runtime.Point{
		ID: "legacy-point",
		Payload: map[string]any{
			"path":      "legacy.md",
			"file_hash": hash,
			"text":      "contenido compartido",
		},
	}

	// legacy.md no está en disco: el prune lo tiene que podar.
	stats, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 1 {
		t.Fatalf("the prune did not remove the file that left the disk: %+v", stats)
	}
	if _, ok := store.points["legacy-point"]; ok {
		t.Fatal("the pruned file kept its points")
	}
	if got := pathsIn(store)["sub/b.md"]; got != siblingPoints {
		t.Fatalf("the prune took the points of the sibling with the same content: %d, want %d", got, siblingPoints)
	}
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

// BUG-11: la corrida no es transaccional — el prune no sabe qué falló.
//
// Una falla en medio del indexado de un archivo deja el store con puntos que
// ninguna entrada del manifiesto conoce. El prune borra por los ids del
// manifiesto, así que esos puntos no los puede borrar nunca: el contenido del
// archivo sobrevive al archivo.
//
// BUG-8 cerró la ventana del upsert a medias y BUG-10 la del manifiesto que
// falla. Faltaba la del borrado de chunks stale: el upsert ya había escrito
// los puntos nuevos cuando el borrado falla.
//
// Toda falla de un archivo tiene que dejar el store como estaba.
func TestAFailedStaleDeleteLeavesNoUntrackedPoints(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	before := pathsIn(store)["a.md"]
	if before == 0 {
		t.Fatal("the fixture did not store the points of a.md")
	}
	prev, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", prev, known)
	}

	// La segunda sección cambia de texto: su chunk es nuevo (id nuevo) y el
	// viejo queda stale. La primera sección no cambia: su chunk se reusa.
	path := filepath.Join(root, "a.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTempFile(t, path, strings.Replace(string(data), "Más texto A.", "Texto nuevo de la otra sección.", 1))

	// El primer DeleteByIDs de la corrida es el borrado de los chunks stale:
	// ese falla, y el rollback que viene después sí.
	stub := &stubStore{fakeStore: store, failDeleteByIDsCall: 1}
	stats, err := Run(context.Background(), walk(t, root), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, stub, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) == 0 {
		t.Fatal("expected the failed delete to be recorded")
	}

	// Ningún punto del archivo fallido puede quedar sin rastrear.
	for _, p := range store.points {
		if p.Payload["path"] != "a.md" {
			continue
		}
		if text, _ := p.Payload["text"].(string); strings.Contains(text, "nuevo") {
			t.Fatalf("the failed delete left an untracked point behind: %q", text)
		}
	}
	if got := pathsIn(store)["a.md"]; got != before {
		t.Fatalf("the failed delete changed the store: %d points of a.md, want %d", got, before)
	}
	// El manifiesto sigue con el estado anterior: la próxima corrida reindexa
	// el archivo porque su hash cambió.
	st, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", st, known)
	}
	if st.Hash != prev.Hash {
		t.Fatalf("the failed run rewrote the manifest: %q, want %q", st.Hash, prev.Hash)
	}
}

// El rollback también puede fallar: si el store no acepta el borrado de los
// puntos que se escribieron, el error tiene que decir las dos cosas. El
// original —el que pasó— y el del rollback.
func TestARollbackFailureIsReportedWithTheUpsertError(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()
	// El primer lote entra, el segundo falla; y el borrado del rollback
	// falla también.
	stub := &stubStore{fakeStore: store, failUpsertAfter: 1, deleteByIDsErr: errors.New("qdrant: delete failed")}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, stub, man, Options{Collection: "c", Model: "m", BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) == 0 {
		t.Fatal("expected the failed upsert to be recorded")
	}
	if !strings.Contains(stats.Errors[0], "rollback:") {
		t.Fatalf("the rollback failure is missing from the error: %q", stats.Errors[0])
	}
}

// Lo mismo con el manifiesto: si el `Put` falla y el rollback también, el
// error nombra los dos.
func TestARollbackFailureIsReportedWithTheManifestError(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "a.md"), "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")
	man := manFor(t)
	store := &stubStore{fakeStore: newFakeStore(), deleteByIDsErr: errors.New("qdrant: delete failed")}
	// El manifiesto se cae justo después del upsert: el `Put` que viene
	// después falla, y el rollback que lo acompaña también.
	store.onUpsertWithWait = func() { _ = man.Close() }
	stats, _ := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if len(stats.Errors) == 0 {
		t.Fatal("expected the failed put to be recorded")
	}
	if !strings.Contains(stats.Errors[0], "rollback:") {
		t.Fatalf("the rollback failure is missing from the error: %q", stats.Errors[0])
	}
}

// Un rollback sin puntos que borrar no toca el store.
func TestARollbackWithoutPointsDoesNothing(t *testing.T) {
	store := newFakeStore()
	if err := rollbackUntracked(context.Background(), store, "c", nil, manifest.FileState{}); err != nil {
		t.Fatal(err)
	}
	if store.deletes != 0 {
		t.Fatalf("the rollback deleted %d points with nothing to roll back", store.deletes)
	}
}

// Un rollback cuyos ids ya conoce el manifiesto no borra nada: esos puntos
// son de la versión anterior del archivo y el manifiesto todavía los
// describe.
func TestARollbackWithOnlyKnownIDsDoesNothing(t *testing.T) {
	store := newFakeStore()
	prev := manifest.FileState{Rel: "a.md", Chunks: []manifest.ChunkRef{{ID: "known"}}}
	points := []runtime.Point{{ID: "known"}}
	if err := rollbackUntracked(context.Background(), store, "c", points, prev); err != nil {
		t.Fatal(err)
	}
	if store.deletes != 0 {
		t.Fatalf("the rollback deleted %d points the manifest already knows", store.deletes)
	}
}
