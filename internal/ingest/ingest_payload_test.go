package ingest

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/parse"
)

// El payload del chunk reusado (BUG-13, arreglado).
//
// El reuso por id no re-embebe: el chunk conserva su vector porque el texto
// y el modelo no cambiaron. Pero el payload sí podía quedar viejo: los tags,
// el lang, el mtime, el file_hash y el chunk_index son datos del archivo, y
// el archivo puede cambiar sin que cambie el texto del chunk.
//
// Estos tests **afirman el comportamiento correcto**: cuando el reuso
// reescribía el payload, los dos que documentaban el bug (en
// `ingest_regresion_test.go`) se invirtieron y se movieron acá.

// TestReusedChunksGetTheNewPayload: sólo cambia el frontmatter, así que el
// texto de los chunks -- y por lo tanto sus ids -- no cambian. El reuso es
// total, pero el payload tiene que quedar al día: los tags nuevos y el hash
// nuevo del archivo.
func TestReusedChunksGetTheNewPayload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()

	files := walkOne(t, root, ".md")
	index(t, files, store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	// Sólo cambia el frontmatter: el cuerpo -- y por lo tanto el texto de los
	// chunks -- es idéntico, así que los ids de los chunks no cambian.
	touch(t, path, strings.Replace(body, "[viejo]", "[nuevo]", 1))

	stats := index(t, walkOne(t, root, ".md"), store, man)
	if stats.Embed != 0 || stats.Reused == 0 {
		t.Fatalf("expected the chunks to be reused, not re-embedded: %+v", stats)
	}

	st, ok, err := man.Get("a.md")
	if err != nil || !ok {
		t.Fatalf("manifest %v %v", ok, err)
	}
	staleTags, staleHash := 0, 0
	for _, p := range store.points {
		tags, _ := p.Payload["tags"].([]string)
		if len(tags) == 1 && tags[0] == "viejo" {
			staleTags++
		}
		if p.Payload["file_hash"] != st.Hash {
			staleHash++
		}
	}
	if staleTags != 0 {
		t.Fatalf("%d points still carry the old tag: the payload of a reused chunk is not rewritten", staleTags)
	}
	if staleHash != 0 {
		t.Fatalf("%d points still carry the old file_hash: the payload of a reused chunk is not rewritten", staleHash)
	}
}

// TestReusedChunksGetTheNewChunkIndex: al insertar una sección al principio,
// los textos de las secciones viejas no cambian (el `prefix` es el
// breadcrumb de la sección, no su posición), así que sus ids tampoco: se
// reusan. Pero su posición en el documento sí cambió, y el `chunk_index` del
// payload tiene que reflejarlo.
func TestReusedChunksGetTheNewChunkIndex(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	seccion := strings.Repeat("Seccion uno. ", 20) + "\n"
	writeTempFile(t, path, "# A\n\n"+strings.Repeat("Texto de la nota. ", 20)+"\n\n## Una\n\n"+seccion)

	man := manFor(t)
	store := newFakeStore()

	files := walkOne(t, root, ".md")
	index(t, files, store, man)
	before := len(store.points)
	if before < 2 {
		t.Fatalf("the fixture needs at least two chunks: %d", before)
	}

	// Se inserta una sección al principio: los textos de las secciones viejas
	// no cambian, así que sus ids tampoco.
	touch(t, path, "# A\n\n"+strings.Repeat("Texto de la nota. ", 20)+"\n\n## Cero\n\n"+
		strings.Repeat("Seccion cero. ", 20)+"\n\n## Una\n\n"+seccion)

	stats := index(t, walkOne(t, root, ".md"), store, man)
	if stats.Embed != 1 || stats.Reused == 0 {
		t.Fatalf("expected one new chunk and the rest reused: %+v", stats)
	}

	// Los índices se renumeraron: el chunk nuevo entra en el medio.
	maxIndex := 0
	for _, p := range store.points {
		if idx, _ := p.Payload["chunk_index"].(int); idx > maxIndex {
			maxIndex = idx
		}
	}
	if maxIndex != before {
		t.Fatalf("the chunk indexes were not refreshed: max=%d, want %d", maxIndex, before)
	}
}

// TestARemovedTagDisappearsFromTheIndex: el payload se reescribe entero, no
// se le agrega encima. Un tag que se saca del frontmatter tiene que
// desaparecer del punto: si se mezclara, el índice seguiría contestando con
// un tag que el archivo ya no tiene.
func TestARemovedTagDisappearsFromTheIndex(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo, otro]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}

	touch(t, path, strings.Replace(body, "[viejo, otro]", "[nuevo]", 1))

	stats := index(t, walkOne(t, root, ".md"), store, man)
	if stats.Embed != 0 || stats.Reused == 0 {
		t.Fatalf("expected the chunks to be reused: %+v", stats)
	}
	for _, p := range store.points {
		tags, _ := p.Payload["tags"].([]string)
		for _, tag := range tags {
			if tag != "nuevo" {
				t.Fatalf("the point still carries the removed tag %q: %v", tag, tags)
			}
		}
	}
}

// TestTheFrontmatterDatesReachThePayload: `created` y `updated` estaban en
// `doc.Meta` y se tiraban. Ahora viajan en el payload de cada punto.
//
// El valor es el que `internal/parse` dejó en `doc.Meta`: una string. Por eso
// el frontmatter de la fixture los escribe entre comillas.
func TestTheFrontmatterDatesReachThePayload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "---\ncreated: \"2024-03-05\"\nupdated: \"2025-01-02\"\n---\n\n# Nota\n\n"+
		strings.Repeat("Texto de la nota. ", 20)+"\n")

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}
	for _, p := range store.points {
		if p.Payload["created"] != "2024-03-05" {
			t.Fatalf("created = %v, want 2024-03-05", p.Payload["created"])
		}
		if p.Payload["updated"] != "2025-01-02" {
			t.Fatalf("updated = %v, want 2025-01-02", p.Payload["updated"])
		}
	}
}

// TestAnUnquotedDateStillReachesThePayload: un YAML sin comillas es una
// fecha, y `internal/parse` la deja como la string que hace de ella. Lo que
// importa es que el dato llegue al payload y no se tire.
func TestAnUnquotedDateStillReachesThePayload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "---\ncreated: 2024-03-05\n---\n\n# Nota\n\n"+
		strings.Repeat("Texto de la nota. ", 20)+"\n")

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}
	for _, p := range store.points {
		v, ok := p.Payload["created"].(string)
		if !ok || v == "" {
			t.Fatalf("created did not reach the payload: %v", p.Payload)
		}
		if !strings.Contains(v, "2024-03-05") {
			t.Fatalf("created = %q, want the date of the frontmatter", v)
		}
	}
}

// TestADocumentWithoutDatesHasNoDateFields: las fechas son opcionales. Un
// documento sin ellas no inventa los campos.
func TestADocumentWithoutDatesHasNoDateFields(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	writeTempFile(t, path, "# Nota\n\n"+strings.Repeat("Texto de la nota. ", 20)+"\n")

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	if len(store.points) == 0 {
		t.Fatal("the first run stored no points")
	}
	for _, p := range store.points {
		if _, ok := p.Payload["created"]; ok {
			t.Fatalf("created appeared out of nowhere: %v", p.Payload)
		}
		if _, ok := p.Payload["updated"]; ok {
			t.Fatalf("updated appeared out of nowhere: %v", p.Payload)
		}
	}
}

// TestAFailedPayloadRewriteRollsBackTheNewPoints: si la reescritura del
// payload falla, los puntos nuevos que ya se escribieron quedan sin
// entrada en el manifiesto: el prune no los puede borrar nunca. Se revierten,
// como el resto de las escrituras a medias.
func TestAFailedPayloadRewriteRollsBackTheNewPoints(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	before := len(store.points)
	if before == 0 {
		t.Fatal("the first run stored no points")
	}

	// Sólo cambia el frontmatter y se agrega una sección: hay un chunk
	// reusado (payload) y uno nuevo (upsert).
	touch(t, path, strings.Replace(body, "[viejo]", "[nuevo]", 1)+"\n## Nueva\n\nSeccion nueva.\n")

	stub := &stubStore{fakeStore: store, setPayloadErr: errors.New("qdrant: set payload failed")}
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, stub, man, testOpts)
	if err != nil {
		t.Fatalf("the run aborted: %v", err)
	}
	if len(stats.Errors) != 1 || !strings.Contains(stats.Errors[0], "a.md") {
		t.Fatalf("expected the payload error to be recorded for a.md, got %+v", stats.Errors)
	}
	// El punto nuevo se revirtió: el store queda como estaba.
	if len(store.points) != before {
		t.Fatalf("the failed payload rewrite left %d points, want the previous %d", len(store.points), before)
	}
}

// TestThePayloadRewriteHappensAfterTheUpsert: el orden importa. El upsert
// va antes de la reescritura del payload: los dos escriben sobre el mismo
// archivo, y el upsert es el que garantiza que el vector del chunk nuevo
// exista.
func TestThePayloadRewriteHappensAfterTheUpsert(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)

	touch(t, path, strings.Replace(body, "[viejo]", "[nuevo]", 1)+"\n## Nueva\n\nSeccion nueva.\n")

	stub := &stubStore{fakeStore: store}
	if _, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, stub, man, testOpts); err != nil {
		t.Fatal(err)
	}
	upsert, setPayload := -1, -1
	for i, c := range stub.calls {
		if c == "upsert" && upsert < 0 {
			upsert = i
		}
		if c == "setPayload" && setPayload < 0 {
			setPayload = i
		}
	}
	if upsert < 0 || setPayload < 0 {
		t.Fatalf("the run did not upsert and rewrite the payload: %v", stub.calls)
	}
	if upsert > setPayload {
		t.Fatalf("the payload was rewritten before the upsert: %v", stub.calls)
	}
}

// TestARollbackFailureIsReportedWithThePayloadError: lo mismo que con el
// upsert y con el manifiesto. Si la reescritura del payload falla y el
// rollback que la acompaña también, el error nombra las dos cosas.
func TestARollbackFailureIsReportedWithThePayloadError(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()
	index(t, walkOne(t, root, ".md"), store, man)

	// Sólo cambia el frontmatter y se agrega una sección: hay un chunk
	// reusado (payload) y uno nuevo (upsert).
	touch(t, path, strings.Replace(body, "[viejo]", "[nuevo]", 1)+"\n## Nueva\n\nSeccion nueva.\n")

	stub := &stubStore{
		fakeStore:      store,
		setPayloadErr:  errors.New("qdrant: set payload failed"),
		deleteByIDsErr: errors.New("qdrant: delete failed"),
	}
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, stub, man, testOpts)
	if err != nil {
		t.Fatalf("the run aborted: %v", err)
	}
	if len(stats.Errors) == 0 {
		t.Fatal("expected the failed payload rewrite to be recorded")
	}
	if !strings.Contains(stats.Errors[0], "rollback:") {
		t.Fatalf("the rollback failure is missing from the error: %q", stats.Errors[0])
	}
}

// TestTheDryRunDoesNotRewriteThePayload: el dry run no escribe nada.
func TestTheDryRunDoesNotRewriteThePayload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	before := store.setPayload

	touch(t, path, strings.Replace(body, "[viejo]", "[nuevo]", 1))
	if _, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man,
		Options{Collection: "c", Model: "m", DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if store.setPayload != before {
		t.Fatalf("the dry run rewrote %d payloads", store.setPayload-before)
	}
}

// TestTheReusedChunkKeepsItsVector: reescribir el payload no puede tocar el
// vector: el texto del chunk no cambió, así que el vector sigue siendo el
// del modelo con el que se embebió.
func TestTheReusedChunkKeepsItsVector(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.md")
	body := "---\ntags: [viejo]\n---\n\n# Nota\n\n" + strings.Repeat("Texto de la nota. ", 20) + "\n"
	writeTempFile(t, path, body)

	man := manFor(t)
	store := newFakeStore()

	index(t, walkOne(t, root, ".md"), store, man)
	var id string
	var vector []float32
	for pid, p := range store.points {
		id, vector = pid, p.Vector
	}
	if id == "" {
		t.Fatal("the first run stored no points")
	}

	touch(t, path, strings.Replace(body, "[viejo]", "[nuevo]", 1))
	if _, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man, testOpts); err != nil {
		t.Fatal(err)
	}
	p, ok := store.points[id]
	if !ok {
		t.Fatalf("the reused point %s is gone", id)
	}
	for i := range vector {
		if p.Vector[i] != vector[i] {
			t.Fatal("the payload rewrite changed the vector of the reused point")
		}
	}
	tags, _ := p.Payload["tags"].([]string)
	if len(tags) != 1 || tags[0] != "nuevo" {
		t.Fatalf("the reused point still carries the old tags: %v", p.Payload["tags"])
	}
}
