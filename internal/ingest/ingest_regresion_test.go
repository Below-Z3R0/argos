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

// Esta pasada documenta bugs **abiertos**: cada test afirma el comportamiento
// actual y falla cuando el bug se corrige, con el mensaje que dice qué
// invertir. Los que afirman el comportamiento correcto están en
// ingest_pipeline_test.go e ingest_prune_test.go.

var testOpts = Options{Collection: "c", Model: "m"}

// index corre el pipeline con los dobles de siempre y falla si hay error.
func index(t *testing.T, files []vault.File, store Store, man *manifest.Manifest) Stats {
	t.Helper()
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	return stats
}

// touch escribe el archivo y le adelanta el mtime, para que la puerta rápida
// no lo saltee: el caso interesante es el reuso por id, no la puerta rápida.
func touch(t *testing.T, path, body string) {
	t.Helper()
	writeTempFile(t, path, body)
	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
}

// --- BUG-12 (arreglado): el prune ya no borra lo que no está en la lista ---
//
// El prune comparaba el manifiesto contra `present`, y `present` era la lista
// que le pasó el llamador, no el disco. El CLI tiene flags que filtran esa
// lista (--path, --limit, --include, --exclude, --exclude-dir), así que una
// indexación parcial borraba del índice todo lo demás.
//
// El arreglo es explícito: `Options.Partial` dice que la lista no es el
// corpus entero, y entonces el prune no corre. Los tests que documentaban el
// bug se invirtieron y viven ahora en `ingest_partial_test.go`:
//
//	PruneDeletesFilesMissingFromTheList  →  PruneKeepsTheFilesMissingFromTheList
//	PruneWipesEverythingWhenTheListIsEmpty →  PruneKeepsTheIndexWhenTheListIsEmpty

// --- BUG-13: el payload del chunk reusado (arreglado) -----------------------
//
// El reuso por id no re-escribe el punto: el chunk reusado conservaba el
// payload del momento en que se escribió, con los tags, el lang, el mtime,
// el file_hash y el chunk_index de entonces. El índice queda mintiendo.
//
// El payload ahora se reescribe entero cuando el chunk se reusa. Los tests
// que documentaban el bug se invirtieron y se movieron a
// `ingest_payload_test.go`:
//
//	TestReusedChunksKeepTheOldPayload  →  TestReusedChunksGetTheNewPayload
//	TestReusedChunksKeepTheOldChunkIndex → TestReusedChunksGetTheNewChunkIndex

// --- BUG-14: la ruta de archivo vacío propaga el error del manifiesto -------
//
// La ruta de "documento sin chunks" hacía `_ = man.Put(...)`: el error del
// manifiesto se descartaba. El `Run` devolvía una corrida exitosa y el
// sistema no sabía que el store y el manifiesto se habían desincronizado.
//
// El error ahora se propaga como error por archivo: `stats.Errors` lista el
// archivo y la corrida lo dice.
func TestEmptyFileReportsTheManifestPutError(t *testing.T) {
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
	index(t, walkOne(t, root, ".md"), store, man)

	// El archivo queda vacío: la ruta nueva borra los puntos viejos.
	writeTempFile(t, path, "")

	// El store cierra el manifiesto en el momento del borrado: el Put que
	// viene después falla.
	stub := &stubStore{fakeStore: store, onDeleteByIDs: func() { _ = man.Close() }}
	stats, runErr := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, stub, man, testOpts)
	if runErr == nil {
		t.Fatal("expected the run to report the broken manifest")
	}
	if len(stats.Errors) != 1 || !strings.Contains(stats.Errors[0], "a.md") {
		t.Fatalf("expected the manifest error to be recorded for a.md, got %+v", stats.Errors)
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
		t.Fatalf("the manifest entry was rewritten even though the Put failed (%+v)", st)
	}
	// Y los puntos ya no están en el store: el manifiesto y el store no
	// coinciden.
	for _, p := range store.points {
		if p.Payload["path"] == "a.md" {
			t.Fatalf("the points of the emptied file survived: %+v", p.Payload)
		}
	}
}

// --- BUG-15: vaciar un archivo se reporta como "updated" ---------------------
//
// La ruta de "documento sin chunks" devolvía "skipped", así que un archivo
// cuyos puntos acaban de ser borrados contaba como "sin cambios". La stats
// que ve el usuario no refletaba lo que pasó.
//
// Ahora la ruta vacía devuelve "updated" cuando había puntos que borrar, y
// "skipped" cuando el archivo nunca tuvo chunks (no cambió nada).
func TestEmptiedFileIsReportedAsUpdated(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n")

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	writeTempFile(t, path, "")

	stats := index(t, walkOne(t, root, ".md"), store, man)
	if stats.Updated != 1 || stats.Skipped != 0 {
		t.Fatalf("the emptied file has to be reported as updated, not as unchanged (%+v)", stats)
	}
	if len(store.points) != 0 {
		t.Fatalf("the points of the emptied file survived: %d", len(store.points))
	}
}

// --- BUG-16: el hash es el único criterio de skip --------------------------
//
// La puerta rápida comparaba mtime (en segundos) y tamaño. Un archivo cuyo
// contenido cambió pero conserva el mtime y el tamaño -- el mismo segundo en
// que se indexó, o una herramienta que restaura el mtime (`rsync -a`, `cp -p`,
// `tar -x`) -- se saltaba y el índice conservaba el texto viejo para siempre.
//
// Ahora el hash del contenido es el único criterio: el archivo se reindexa.
func TestChangedFileIsReindexedEvenWithTheSameMTimeAndSize(t *testing.T) {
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

	index(t, walkOne(t, root, ".md"), store, man)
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

	stats := index(t, walkOne(t, root, ".md"), store, man)
	if stats.Updated != 1 || stats.Embed == 0 {
		t.Fatalf("the changed file was not re-indexed: %+v", stats)
	}
	for _, p := range store.points {
		text, _ := p.Payload["text"].(string)
		if strings.Contains(text, "viejo") {
			t.Fatalf("the index still carries the old text: %q", text)
		}
		if !strings.Contains(text, "nuevo") {
			t.Fatalf("the index does not carry the new text: %q", text)
		}
	}
}
