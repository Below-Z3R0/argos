package ingest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// --- BUG-12: el prune borra lo que no está en la lista que recibió Run ------
//
// El prune compara el manifiesto contra `present`, y `present` es la lista que
// le pasó el llamador, no el disco. El CLI tiene flags que filtran esa lista
// (--path, --limit, --include, --exclude, --exclude-dir), así que una
// indexación parcial borra del índice todo lo demás.
//
// Cuando el prune aprenda a comparar contra el disco (o el CLI deje de pasar
// un subconjunto), hay que invertir la aserción: b.md tiene que conservar sus
// puntos.
func TestPruneDeletesFilesMissingFromTheList(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	// `argosctl index --path a.md` (y --limit N) le pasan a Run un subconjunto.
	if files[0].Rel != "a.md" {
		t.Fatalf("unexpected first file %q", files[0].Rel)
	}
	subset := []vault.File{files[0]}

	stats, err := Run(context.Background(), subset, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 1 {
		t.Fatalf("the prune did not notice the file left out of the list: %+v", stats)
	}
	got := pathsIn(store)
	if got["sub/b.md"] > 0 {
		t.Fatal("BUG-12 was fixed: update this test to assert the file left out of the list keeps its points")
	}
	if got["a.md"] == 0 {
		t.Fatalf("a.md lost its points too: %v", got)
	}
}

// --- BUG-13: un chunk reusado conserva el payload viejo ---------------------
//
// El reuso por id no re-escribe el punto: el chunk reusado conserva el
// payload del momento en que se escribió, con los tags, el lang, el mtime,
// el file_hash y el chunk_index de entonces. El índice queda mintiendo.
//
// Cuando el reuso reescriba el payload, hay que invertir la aserción: los
// puntos tienen que decir "nuevo" y el chunk_index tiene que ser el nuevo.
func TestReusedChunksKeepTheOldPayload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	files := walkOne(t, root, ".md")
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	// Sólo cambia el frontmatter: el cuerpo -- y por lo tanto el texto de los
	// chunks -- es idéntico, así que los ids de los chunks no cambian.
	changed := strings.Replace(body, "[viejo]", "[nuevo]", 1)
	writeTempFile(t, path, changed)

	// El mtime se adelanta para que la puerta rápida no lo saltee: el caso
	// interesante es el reuso por id, no la puerta rápida.
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	files = walkOne(t, root, ".md")

	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Embed != 0 || stats.Reused == 0 {
		t.Fatalf("expected the chunks to be reused, not re-embedded: %+v", stats)
	}

	newHash := ""
	if st, ok, _ := man.Get("a.md"); ok {
		newHash = st.Hash
	}
	// El punto reusado conserva el payload viejo.
	stale := 0
	for _, p := range store.points {
		tags, _ := p.Payload["tags"].([]string)
		if len(tags) == 1 && tags[0] == "viejo" {
			stale++
		}
	}
	if stale != len(store.points) {
		t.Fatal("BUG-13 was fixed: update this test to assert the payload keeps the old tag")
	}
	if newHash == "" {
		t.Fatal("the manifest has no hash for a.md")
	}
	// Y el file_hash del payload tampoco se actualizó: el manifiesto dice
	// hash nuevo, el store dice hash viejo.
	oldPayload := 0
	for _, p := range store.points {
		if p.Payload["file_hash"] != newHash {
			oldPayload++
		}
	}
	if oldPayload != len(store.points) {
		t.Fatal("BUG-13 was fixed: update this test to assert the payload keeps the old file_hash")
	}
}

// --- BUG-14: el camino de archivo vacío se come el error del manifiesto -----
//
// La ruta de "documento sin chunks" hace `_ = man.Put(...)`: el error del
// manifiesto se descarta. El manifiesto queda diciendo que el archivo tiene
// los chunks viejos, que en el store ya no existen.
//
// Cuando la ruta vacía reporte el error del Put, hay que invertir la
// aserción: stats.Errors tiene que listar el archivo.
func TestEmptyFileIgnoresTheManifestPutError(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")

	dbPath := filepath.Join(t.TempDir(), "m.db")
	man, err := manifest.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = man.Close() })

	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	files := walkOne(t, root, ".md")
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}

	// El archivo queda vacío: la ruta nueva borra los puntos viejos.
	writeTempFile(t, path, "")
	files = walkOne(t, root, ".md")

	// El store cierra el manifiesto en el momento del borrado: el Put que
	// viene después falla.
	stub := &stubStore{fakeStore: store, onDeleteByIDs: func() { _ = man.Close() }}
	stats, runErr := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, stub, man, opts)
	if runErr == nil {
		t.Fatal("expected the run to report the broken manifest")
	}
	if len(stats.Errors) != 0 {
		t.Fatal("BUG-14 was fixed: update this test to assert the per-file error is recorded")
	}

	// El manifiesto sigue diciendo que el archivo tiene los chunks viejos.
	man2, err := manifest.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer man2.Close()
	st, found, err := man2.Get("a.md")
	if err != nil {
		t.Fatal(err)
	}
	if !found || len(st.Chunks) == 0 {
		t.Fatalf("BUG-14 was fixed: the manifest entry was rewritten (%+v)", st)
	}
	// Y los puntos ya no están en el store: el manifiesto y el store no
	// coinciden.
	for _, p := range store.points {
		if p.Payload["path"] == "a.md" {
			t.Fatalf("the points of the emptied file survived: %+v", p.Payload)
		}
	}
}

// --- BUG-13b: el chunk_index del payload tampoco se actualiza --------------
//
// El reuso por id no reescribe el punto, así que el `chunk_index` que el
// servicio devuelve en cada resultado de búsqueda queda desfasado cuando se
// inserta una sección antes.
//
// Cuando el reuso reescriba el payload, hay que invertir la aserción: el
// chunk_index tiene que ser el nuevo.
func TestReusedChunksKeepTheOldChunkIndex(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "# A\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n\n## Una\n\n" +
		strings.Repeat("Seccion uno. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	files := walkOne(t, root, ".md")
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	before := 0
	for range store.points {
		before++
	}
	if before < 2 {
		t.Fatalf("the fixture needs at least two chunks: %d", before)
	}

	// Se inserta una sección al principio: los textos de las secciones viejas
	// no cambian, así que sus ids tampoco.
	updated := "# A\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n\n## Cero\n\n" +
		strings.Repeat("Seccion cero. ", 20) + "\n\n## Una\n\n" +
		strings.Repeat("Seccion uno. ", 20) + "\n"
	writeTempFile(t, path, updated)

	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	files = walkOne(t, root, ".md")

	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Embed != 1 || stats.Reused == 0 {
		t.Fatalf("expected one new chunk and the rest reused: %+v", stats)
	}
	// El chunk reusado conserva su chunk_index viejo, que ya no corresponde.
	maxIndex := 0
	for _, p := range store.points {
		idx, _ := p.Payload["chunk_index"].(int)
		if idx > maxIndex {
			maxIndex = idx
		}
	}
	if maxIndex != before-1 {
		t.Fatalf("BUG-13b was fixed: the chunk indexes were refreshed (max=%d, want %d)", maxIndex, before)
	}
}

// --- BUG-12b: una lista vacía borra el índice entero ------------------------
//
// El prune compara el manifiesto contra la lista recibida. Si la lista viene
// vacía -- un vault sin archivos, o un filtro que no deja pasar nada -- el
// prune borra todo lo que el manifiesto tenga.
//
// Cuando el prune aprenda a distinguir "no está en la lista" de "no está en
// el disco", hay que invertir la aserción.
func TestPruneWipesEverythingWhenTheListIsEmpty(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	stats, err := Run(context.Background(), nil, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 2 {
		t.Fatalf("the prune did not remove both files: %+v", stats)
	}
	if len(store.points) != 0 {
		t.Fatal("BUG-12b was fixed: update this test to assert the index survives an empty list")
	}
	all, err := man.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatal("BUG-12b was fixed: update this test to assert the manifest survives an empty list")
	}
}

// --- BUG-15: vaciar un archivo se reporta como "sin cambios" -----------------
//
// La ruta de "documento sin chunks" devuelve "skipped", así que un archivo
// cuyos puntos acaban de ser borrados cuenta como "sin cambios". La stats que
// ve el usuario no refleja lo que pasó.
//
// Cuando la ruta vacía devuelva "updated", hay que invertir la aserción.
func TestEmptiedFileIsReportedAsSkipped(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")

	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	files := walkOne(t, root, ".md")
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	before := len(store.points)
	if before == 0 {
		t.Fatal("the first run stored no points")
	}

	writeTempFile(t, path, "")
	files = walkOne(t, root, ".md")

	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 1 || stats.Updated != 0 {
		t.Fatalf("BUG-15 was fixed: update this test to assert the emptied file is reported as updated (%+v)", stats)
	}
	if len(store.points) != 0 {
		t.Fatalf("the points of the emptied file survived: %d", len(store.points))
	}
}

// --- BUG-16: la puerta rápida se come un cambio de contenido ---------------
//
// La puerta rápida compara mtime (en segundos) y tamaño. Un archivo cuyo
// contenido cambió pero conserva el mtime y el tamaño -- el mismo segundo en
// que se indexó, o una herramienta que restaura el mtime -- se saltea y el
// índice conserva el texto viejo para siempre.
//
// Cuando la puerta rápida verifique el hash, hay que invertir la aserción.
func TestFastPathSkipsAFileWhoseContentChanged(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	old := "# A\n\n" + strings.Repeat("Texto viejo. ", 20) + "\n"
	new := "# A\n\n" + strings.Repeat("Texto nuevo. ", 20) + "\n"
	if len(old) != len(new) {
		t.Fatalf("the fixture needs both bodies to have the same size: %d vs %d", len(old), len(new))
	}
	writeTempFile(t, path, old)

	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}

	files := walkOne(t, root, ".md")
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	st, ok, err := man.Get("a.md")
	if err != nil || !ok {
		t.Fatalf("manifest %v %v", ok, err)
	}

	// Se cambia el contenido y se le devuelve el mtime que tenía al indexarse.
	writeTempFile(t, path, new)
	stamp := time.Unix(st.MTime, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	files = walkOne(t, root, ".md")

	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 1 || stats.Embed != 0 {
		t.Fatalf("BUG-16 was fixed: update this test to assert the changed file is re-indexed (%+v)", stats)
	}
	for _, p := range store.points {
		if text, _ := p.Payload["text"].(string); strings.Contains(text, "nuevo") {
			t.Fatal("BUG-16 was fixed: the index carries the new text")
		}
	}
}
