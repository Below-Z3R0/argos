package ingest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/vault"
)

// --- dobles ----------------------------------------------------------------

// stubStore envuelve el fakeStore en memoria con fallas por llamada. Permite
// ejercitar cada rama de error del pipeline sin Qdrant.
type stubStore struct {
	*fakeStore
	created             bool
	ensureCollectionErr error
	ensurePayloadErr    error
	upsertErr           error
	failUpsertAfter     int
	upsertCalls         int
	deleteByIDsErr      error
	deleteByIDSCalls    int
	failDeleteByIDsCall int
	deleteByPayloadErr  error
	setPayloadErr       error
	deletedIDs          []string
	calls               []string
	onDeleteByPayload   func()
	onDeleteByIDs       func()
	onUpsertWithWait    func()
}

func (s *stubStore) EnsureCollection(context.Context, string, int, string) (bool, error) {
	s.calls = append(s.calls, "ensureCollection")
	if s.ensureCollectionErr != nil {
		return false, s.ensureCollectionErr
	}
	return s.created, nil
}

func (s *stubStore) EnsurePayloadIndexes(context.Context, string) error {
	s.calls = append(s.calls, "ensurePayloadIndexes")
	return s.ensurePayloadErr
}

func (s *stubStore) UpsertWithWait(ctx context.Context, c string, points []runtime.Point, wait bool) error {
	s.calls = append(s.calls, "upsert")
	if s.upsertErr != nil {
		return s.upsertErr
	}
	// failUpsertAfter: the first N upserts of this store go through, the next
	// one fails. It is how a batched upsert dies halfway.
	s.upsertCalls++
	if s.failUpsertAfter > 0 && s.upsertCalls > s.failUpsertAfter {
		return errors.New("qdrant: write failed")
	}
	if err := s.fakeStore.UpsertWithWait(ctx, c, points, wait); err != nil {
		return err
	}
	if s.onUpsertWithWait != nil {
		s.onUpsertWithWait()
	}
	return nil
}

func (s *stubStore) DeleteByIDs(ctx context.Context, c string, ids []string) error {
	s.calls = append(s.calls, "deleteByIDs")
	s.deletedIDs = append(s.deletedIDs, ids...)
	s.deleteByIDSCalls++
	// failDeleteByIDsCall: the Nth call to DeleteByIDs fails, the others go
	// through. It is how a delete fails while the rollback that follows it
	// succeeds.
	if s.failDeleteByIDsCall > 0 && s.deleteByIDSCalls == s.failDeleteByIDsCall {
		return errors.New("qdrant: delete failed")
	}
	if s.deleteByIDsErr != nil {
		return s.deleteByIDsErr
	}
	if s.onDeleteByIDs != nil {
		s.onDeleteByIDs()
	}
	return s.fakeStore.DeleteByIDs(ctx, c, ids)
}

func (s *stubStore) DeleteByPayload(ctx context.Context, c, field, value string) error {
	s.calls = append(s.calls, "deleteByPayload")
	if s.deleteByPayloadErr != nil {
		return s.deleteByPayloadErr
	}
	if s.onDeleteByPayload != nil {
		s.onDeleteByPayload()
	}
	return s.fakeStore.DeleteByPayload(ctx, c, field, value)
}

func (s *stubStore) SetPayload(ctx context.Context, c string, id string, payload map[string]any) error {
	s.calls = append(s.calls, "setPayload")
	if s.setPayloadErr != nil {
		return s.setPayloadErr
	}
	return s.fakeStore.SetPayload(ctx, c, id, payload)
}

// batchStore solo recuerda los lotes que recibió.
type batchStore struct {
	batches []int
	waits   []bool
}

func (b *batchStore) EnsureCollection(context.Context, string, int, string) (bool, error) {
	return true, nil
}
func (b *batchStore) EnsurePayloadIndexes(context.Context, string) error { return nil }
func (b *batchStore) UpsertWithWait(_ context.Context, _ string, points []runtime.Point, wait bool) error {
	b.batches = append(b.batches, len(points))
	b.waits = append(b.waits, wait)
	return nil
}
func (b *batchStore) DeleteByIDs(context.Context, string, []string) error { return nil }
func (b *batchStore) DeleteByPayload(context.Context, string, string, string) error {
	return nil
}
func (b *batchStore) SetPayload(context.Context, string, string, map[string]any) error {
	return nil
}

// failParser rompe el parseo de una extensión.
type failParser struct{ err error }

func (f failParser) Extensions() []string { return []string{".boom"} }
func (f failParser) Parse(context.Context, string, string) (parse.Document, error) {
	return parse.Document{}, f.err
}

// docParser devuelve un documento fijo para una extensión.
type docParser struct {
	doc parse.Document
}

func (d docParser) Extensions() []string { return []string{".docx"} }
func (d docParser) Parse(_ context.Context, path, rel string) (parse.Document, error) {
	out := d.doc
	out.Path = path
	out.Rel = rel
	return out, nil
}

// shortEmbedder devuelve menos vectores que textos: el pipeline lo rechaza.
type shortEmbedder struct{ dim int }

func (s shortEmbedder) Name() string { return "short" }
func (s shortEmbedder) Dim() int     { return s.dim }
func (s shortEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for i := range texts {
		if i == len(texts)-1 {
			break // falta un vector
		}
		v := make([]float32, s.dim)
		v[0] = float32(i)
		out = append(out, v)
	}
	return out, nil
}

// closingEmbedder cierra el manifiesto en el momento del embed: el estado
// anterior ya se leyó, el guardado posterior falla.
type closingEmbedder struct {
	dim   int
	close func()
}

func (c closingEmbedder) Name() string { return "closing" }
func (c closingEmbedder) Dim() int     { return c.dim }
func (c closingEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	c.close()
	out := make([][]float32, len(texts))
	for i := range texts {
		v := make([]float32, c.dim)
		v[0] = float32(i)
		out[i] = v
	}
	return out, nil
}

// manFor abre un manifiesto real en un bbolt temporal.
func manFor(t *testing.T) *manifest.Manifest {
	t.Helper()
	man, err := manifest.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = man.Close() })
	return man
}

func writeTempFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func walkOne(t *testing.T, root, ext string) []vault.File {
	t.Helper()
	files, err := vault.Walk(root, vault.Options{Include: []string{ext}})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// --- collection y contexto -------------------------------------------------

// Una colección que no se puede crear aborta la corrida entera: sin colección
// no hay dónde escribir y no tiene sentido seguir.
func TestEnsureCollectionErrorAbortsTheRun(t *testing.T) {
	_, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore(), ensureCollectionErr: errors.New("no collection")}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err == nil {
		t.Fatal("expected the collection error to abort the run")
	}
	if stats.Scanned != len(files) {
		t.Fatalf("scanned = %d, want %d", stats.Scanned, len(files))
	}
	if len(store.points) != 0 {
		t.Fatalf("wrote %d points after a failed collection setup", len(store.points))
	}
}

// Los índices de payload son parte de la creación: si fallan, la colección
// queda a medias y el archivo no puede filtrarse por carpeta.
func TestEnsurePayloadIndexesErrorAbortsTheRun(t *testing.T) {
	_, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore(), created: true, ensurePayloadErr: errors.New("no indexes")}
	_, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err == nil {
		t.Fatal("expected the payload index error to abort the run")
	}
	if len(store.points) != 0 {
		t.Fatalf("wrote %d points after a failed index setup", len(store.points))
	}
}

// Cancelar el contexto corta la corrida entre archivos, no en el medio de uno.
func TestCanceledContextStopsTheRun(t *testing.T) {
	_, files, man := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// El progreso se emite una vez por archivo, con el total del lote.
func TestProgressReportsEveryFile(t *testing.T) {
	_, files, man := fixture(t)
	var events []Event
	_, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, Options{
		Collection: "c",
		Model:      "m",
		Progress:   func(e Event) { events = append(events, e) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != len(files) {
		t.Fatalf("got %d events, want %d", len(events), len(files))
	}
	for i, e := range events {
		if e.Current != i+1 || e.Total != len(files) {
			t.Fatalf("event %d: current=%d total=%d", i, e.Current, e.Total)
		}
		if e.Rel == "" || e.Action == "" {
			t.Fatalf("event %d is empty: %+v", i, e)
		}
	}
}

// --- errores por archivo ---------------------------------------------------

// Un manifiesto cerrado hace fallar la lectura del estado previo: el error se
// registra por archivo y la corrida sigue.
func TestClosedManifestRecordsAnErrorPerFile(t *testing.T) {
	_, files, man := fixture(t)
	if err := man.Close(); err != nil {
		t.Fatal(err)
	}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if err == nil {
		t.Fatal("expected the prune to fail on a closed manifest")
	}
	if len(stats.Errors) != len(files) {
		t.Fatalf("got %d errors, want %d: %v", len(stats.Errors), len(files), stats.Errors)
	}
	if !strings.Contains(stats.Errors[0], files[0].Rel) {
		t.Fatalf("error %q does not name the file", stats.Errors[0])
	}
}

// Un archivo que desaparece entre el recorrido y el hash no detiene la corrida.
func TestHashErrorIsRecordedPerFile(t *testing.T) {
	_, _, man := fixture(t)
	files := []vault.File{{
		Path:  filepath.Join(t.TempDir(), "ghost.md"),
		Rel:   "ghost.md",
		Ext:   ".md",
		Size:  12,
		MTime: 1,
	}}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) != 1 {
		t.Fatalf("stats %+v", stats)
	}
	if !strings.Contains(stats.Errors[0], "ghost.md") {
		t.Fatalf("error %q does not name the file", stats.Errors[0])
	}
}

// Un parser que falla no detiene la corrida: el error queda en Stats.Errors.
func TestParseErrorIsRecordedPerFile(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "bad.boom"), "contenido\n")
	reg := parse.NewRegistry()
	reg.Register(failParser{err: errors.New("boom roto")})
	stats, err := Run(context.Background(), walkOne(t, root, ".boom"), reg, splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), manFor(t), Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) != 1 || !strings.Contains(stats.Errors[0], "bad.boom") {
		t.Fatalf("stats %+v", stats)
	}
}

// Una extensión sin parser se cuenta como omitida, no como error.
func TestUnsupportedExtensionIsSkipped(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "x.bin"), "\x00\x01\x02")
	store := newFakeStore()
	stats, err := Run(context.Background(), walkOne(t, root, ".bin"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, manFor(t), Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 1 || stats.Embed != 0 || len(stats.Errors) != 0 {
		t.Fatalf("stats %+v", stats)
	}
	if len(store.points) != 0 {
		t.Fatalf("wrote %d points for an unsupported extension", len(store.points))
	}
}

// El embedder puede devolver otra cantidad de vectores que chunks: el pipeline
// lo detecta en vez de escribir vectores cruzados.
func TestEmbedderWithWrongVectorCountIsAnError(t *testing.T) {
	_, files, man := fixture(t)
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), shortEmbedder{dim: 4}, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) == 0 {
		t.Fatal("expected the vector count mismatch to be recorded")
	}
	if !strings.Contains(stats.Errors[0], "vectors") {
		t.Fatalf("error %q does not mention the mismatch", stats.Errors[0])
	}
}

// Un upsert que falla se registra por archivo y no aborta la corrida.
func TestUpsertErrorIsRecordedPerFile(t *testing.T) {
	_, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore(), upsertErr: errors.New("qdrant caido")}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) != len(files) {
		t.Fatalf("got %d errors, want %d: %v", len(stats.Errors), len(files), stats.Errors)
	}
}

// BUG-10: un error del manifiesto deja los puntos del archivo sin estado.
//
// El upsert escribe los puntos y el manifiesto se guarda después. Si el
// `Put` falla, los puntos quedan en el store y **ninguna entrada del
// manifiesto los conoce**: el prune no los puede borrar nunca, así que el
// contenido del archivo sobrevive al archivo.
//
// La corrida fallida tiene que dejar el store como estaba.
func TestAManifestPutErrorLeavesNoUntrackedPoints(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("# A\n\n"+strings.Repeat("Texto de la nota. ", 30)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "m.db")
	man, err := manifest.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = man.Close() })

	store := &stubStore{fakeStore: newFakeStore()}
	// El manifiesto se cae justo después del upsert: el `Put` que viene
	// después falla.
	store.onUpsertWithWait = func() { _ = man.Close() }

	stats, runErr := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(),
		splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"})
	if runErr == nil {
		t.Fatal("expected the run to fail on the closed manifest")
	}
	if len(stats.Errors) == 0 {
		t.Fatalf("expected the put failure to be recorded: %+v", stats)
	}
	if len(store.points) != 0 {
		t.Fatalf("the failed put left %d points in the store: %+v", len(store.points), store.points)
	}

	// Y el manifiesto no dice que el archivo está indexado.
	man2, err := manifest.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer man2.Close()
	if _, known, err := man2.Get("a.md"); err != nil || known {
		t.Fatalf("the manifest claims the file is indexed: known=%v err=%v", known, err)
	}
}

// Si el manifiesto no se puede guardar, el archivo se indexa pero el estado no
// queda: la próxima corrida lo vuelve a procesar.
func TestManifestPutErrorIsRecordedPerFile(t *testing.T) {
	_, files, man := fixture(t)
	emb := closingEmbedder{dim: 4, close: func() { _ = man.Close() }}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), emb, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if err == nil {
		t.Fatal("expected the prune to fail on the closed manifest")
	}
	if len(stats.Errors) == 0 {
		t.Fatalf("expected the put failure to be recorded: %+v", stats)
	}
}

// --- regla de skip ---------------------------------------------------------

// Un archivo tocado pero con el mismo contenido se saltea por hash: el modelo
// no cambió y el contenido tampoco.
func TestTouchedFileWithSameContentIsSkipped(t *testing.T) {
	root, files, man := fixture(t)
	emb := &fakeEmbedder{dim: 4}
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), emb, store, man, opts); err != nil {
		t.Fatal(err)
	}
	touched := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(filepath.Join(root, "a.md"), touched, touched); err != nil {
		t.Fatal(err)
	}
	calls := emb.calls
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), emb, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != len(files) || stats.Embed != 0 {
		t.Fatalf("stats %+v", stats)
	}
	if emb.calls != calls {
		t.Fatal("no debería haber embebido nada")
	}
}

// modelEmbedder etiqueta cada vector con el tag de su modelo: así el test
// puede verificar de qué modelo es cada vector que quedó en el store.
type modelEmbedder struct {
	tag   float32
	dim   int
	calls int
}

func (m *modelEmbedder) Name() string { return "model" }
func (m *modelEmbedder) Dim() int     { return m.dim }
func (m *modelEmbedder) EmbedPassages(_ context.Context, texts []string) ([][]float32, error) {
	m.calls++
	out := make([][]float32, len(texts))
	for i := range texts {
		v := make([]float32, m.dim)
		v[0] = m.tag
		out[i] = v
	}
	return out, nil
}

// BUG-6: cambiar de modelo tiene que re-embeber.
//
// El id de un chunk es rel#hash#occurrence: depende del contenido, no del
// modelo. Por eso el reuso por chunk sólo es válido si el modelo es el mismo.
// Sin esa condición, un cambio de modelo reusa todos los vectores viejos y el
// manifiesto declara un modelo que no es el de los vectores: el índice queda
// mixto en silencio.
func TestModelChangeReEmbedsChunksWithTheNewModel(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()
	oldEmb := &modelEmbedder{tag: 1, dim: 4}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), oldEmb, store, man, Options{Collection: "c", Model: "model-a"}); err != nil {
		t.Fatal(err)
	}

	newEmb := &modelEmbedder{tag: 2, dim: 4}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), newEmb, store, man, Options{Collection: "c", Model: "model-b"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 0 {
		t.Fatalf("a model change must not be skipped: %+v", stats)
	}
	if stats.Updated != len(files) {
		t.Fatalf("stats %+v", stats)
	}
	if newEmb.calls == 0 {
		t.Fatal("the embedder was not called after the model changed")
	}
	if stats.Embed == 0 || stats.Reused != 0 {
		t.Fatalf("the model change must re-embed every chunk: %+v", stats)
	}
	// Cada vector guardado tiene que ser del modelo nuevo.
	for id, p := range store.points {
		if len(p.Vector) == 0 || p.Vector[0] != newEmb.tag {
			t.Fatalf("point %s carries a vector from the old model: %v", id, p.Vector)
		}
	}
	// Y el manifiesto declara el modelo nuevo.
	st, known, err := man.Get(files[0].Rel)
	if err != nil || !known {
		t.Fatalf("manifest %v %v", st, known)
	}
	if st.Model != "model-b" {
		t.Fatalf("manifest model = %q, want model-b", st.Model)
	}
}

// --full sí re-embebe todo, modelo incluido.
func TestFullRunReEmbedsWithTheNewModel(t *testing.T) {
	_, files, man := fixture(t)
	store := newFakeStore()
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	emb := &fakeEmbedder{dim: 4}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), emb, store, man, Options{Collection: "c", Model: "m2", Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Embed == 0 || stats.Reused != 0 {
		t.Fatalf("stats %+v", stats)
	}
}

// Si el borrado de los chunks stale falla, el archivo queda con los puntos
// nuevos y los viejos: el error se registra por archivo.
func TestDeleteStaleErrorIsRecordedPerFile(t *testing.T) {
	root, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore()}
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	prev, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", prev, known)
	}
	path := filepath.Join(root, "a.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTempFile(t, path, strings.Replace(string(data), "Texto de la nota A.", "Texto distinto de la nota A.", 1))

	store.deleteByIDsErr = errors.New("delete caido")
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Errors) != 1 || !strings.Contains(stats.Errors[0], "a.md") {
		t.Fatalf("stats %+v", stats)
	}
}

// BUG-7: vaciar un archivo deja sus chunks viejos huérfanos en el índice.
//
// El camino de "documento sin chunks" (ingest.go:189-201) graba el estado en
// el manifiesto y vuelve, sin llegar al cálculo de chunks stale. Los ids viejos
// estaban solo en esa entrada, así que el Put los borraba y los puntos quedaban
// huérfanos para siempre: aparecían en las búsquedas con texto que ya no existe.
//
// Ahora se borran antes de grabar.
func TestEmptyingAFileDeletesItsPoints(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	before := len(store.points)
	if before == 0 {
		t.Fatal("expected points for the fixture")
	}

	// a.md queda sin texto: el splitter no devuelve ningún chunk.
	writeTempFile(t, filepath.Join(root, "a.md"), "")
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	// El camino de "documento sin chunks" devuelve la acción "updated" cuando
	// el archivo tenía puntos: un archivo vaciado no se confunde con uno sin
	// cambios (BUG-15). El otro archivo del fixture no cambió y sigue skipped.
	if stats.Updated != 1 || stats.Skipped != 1 {
		t.Fatalf("stats %+v", stats)
	}
	if len(store.points) >= before {
		t.Fatalf("an emptied file kept its points: %d before, %d after", before, len(store.points))
	}
	for _, p := range store.points {
		if p.Payload["path"] == "a.md" {
			t.Fatal("a point of the emptied file survived")
		}
	}
	// El manifiesto ya no lista ningún chunk del archivo vacío.
	st, known, err := man.Get("a.md")
	if err != nil || !known {
		t.Fatalf("manifest %v %v", st, known)
	}
	if len(st.Chunks) != 0 {
		t.Fatalf("manifest still lists %d chunks", len(st.Chunks))
	}
}

// --- chunks: reuso, stale y documentos vacíos ------------------------------

// Cambiar el texto de un chunk cambia su id: el id viejo queda stale y se
// borra después del upsert, nunca antes.
func TestStaleChunkIsDeletedAfterTheUpsert(t *testing.T) {
	root, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore()}
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	prev, known, err := man.Get("a.md")
	if err != nil || !known || len(prev.Chunks) == 0 {
		t.Fatalf("manifest %+v %v", prev, known)
	}
	oldID := prev.Chunks[0].ID

	path := filepath.Join(root, "a.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(string(data), "Texto de la nota A.", "Texto cambiado de la nota A.", 1)
	writeTempFile(t, path, changed)

	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Updated != 1 {
		t.Fatalf("stats %+v", stats)
	}
	if len(store.deletedIDs) != 1 || store.deletedIDs[0] != oldID {
		t.Fatalf("deleted ids %v, want %v", store.deletedIDs, oldID)
	}
	if _, alive := store.points[oldID]; alive {
		t.Fatal("the stale point survived")
	}
	// El upsert del chunk nuevo tiene que ocurrir antes del borrado del viejo.
	upsertAt, deleteAt := -1, -1
	for i, c := range store.calls {
		if c == "upsert" && upsertAt < 0 {
			upsertAt = i
		}
		if c == "deleteByIDs" && deleteAt < 0 {
			deleteAt = i
		}
	}
	if upsertAt < 0 || deleteAt < 0 || upsertAt > deleteAt {
		t.Fatalf("calls %v", store.calls)
	}
}

// Un documento sin chunks se registra igual: la próxima corrida lo saltea sin
// volver a parsearlo.
func TestDocumentWithoutChunksIsRecordedAndSkipped(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "empty.docx"), "x")
	reg := parse.NewRegistry()
	reg.Register(docParser{doc: parse.Document{Title: "Vacío"}})
	man := manFor(t)
	stats, err := Run(context.Background(), walkOne(t, root, ".docx"), reg, splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 1 || stats.Chunks != 0 {
		t.Fatalf("stats %+v", stats)
	}
	st, known, err := man.Get("empty.docx")
	if err != nil || !known {
		t.Fatalf("the empty document was not recorded: %v %v", st, known)
	}
	// Segunda pasada: la puerta rápida de mtime+size lo saltea.
	stats, err = Run(context.Background(), walkOne(t, root, ".docx"), reg, splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, Options{Collection: "c", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Skipped != 1 || stats.Embed != 0 {
		t.Fatalf("stats %+v", stats)
	}
}

// --- layout (docling) -------------------------------------------------------

// Con needs_ocr el documento pasa por docling y el resultado reemplaza al
// original.
func TestLayoutConversionReplacesTheDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown")
		fmt.Fprint(w, "# Convertido\n\ntexto convertido por docling.\n")
	}))
	defer srv.Close()

	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "doc.docx"), "x")
	reg := parse.NewRegistry()
	reg.Register(docParser{doc: parse.Document{
		Title: "Original",
		Meta:  map[string]string{"needs_ocr": "true"},
		Sections: []parse.Section{
			{Level: 1, Heading: "Original", Path: "Original", Lines: []string{"cuerpo original del documento"}},
		},
	}})
	store := newFakeStore()
	stats, err := Run(context.Background(), walkOne(t, root, ".docx"), reg, splitter(), &fakeEmbedder{dim: 4}, store, manFor(t), Options{
		Collection: "c",
		Model:      "m",
		LayoutURL:  srv.URL,
		LayoutMode: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Embed == 0 {
		t.Fatalf("stats %+v", stats)
	}
	found := false
	for _, p := range store.points {
		text, _ := p.Payload["text"].(string)
		if strings.Contains(text, "convertido por docling") {
			found = true
		}
		if strings.Contains(text, "cuerpo original") {
			t.Fatal("the original document was indexed instead of the conversion")
		}
	}
	if !found {
		t.Fatal("the converted markdown was not indexed")
	}
}

// Si docling falla, el documento original se indexa igual: el error de layout
// no es fatal.
func TestLayoutFailureKeepsTheOriginalDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "doclingmurió", http.StatusInternalServerError)
	}))
	defer srv.Close()

	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "doc.docx"), "x")
	reg := parse.NewRegistry()
	reg.Register(docParser{doc: parse.Document{
		Title: "Original",
		Meta:  map[string]string{"needs_ocr": "true"},
		Sections: []parse.Section{
			{Level: 1, Heading: "Original", Path: "Original", Lines: []string{"cuerpo original del documento"}},
		},
	}})
	store := newFakeStore()
	stats, err := Run(context.Background(), walkOne(t, root, ".docx"), reg, splitter(), &fakeEmbedder{dim: 4}, store, manFor(t), Options{
		Collection: "c",
		Model:      "m",
		LayoutURL:  srv.URL,
		LayoutMode: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Embed == 0 || len(stats.Errors) != 0 {
		t.Fatalf("stats %+v", stats)
	}
	found := false
	for _, p := range store.points {
		text, _ := p.Payload["text"].(string)
		if strings.Contains(text, "cuerpo original") {
			found = true
		}
	}
	if !found {
		t.Fatal("the original document was not indexed")
	}
}

// activeLayout decide si un documento pasa por docling.
func TestActiveLayoutModes(t *testing.T) {
	ocr := parse.Document{Meta: map[string]string{"needs_ocr": "true"}}
	plain := parse.Document{Meta: map[string]string{}}
	if activeLayout("never", ocr) {
		t.Fatal("never must not convert")
	}
	if !activeLayout("always", plain) {
		t.Fatal("always must convert")
	}
	if !activeLayout("auto", ocr) {
		t.Fatal("auto must convert a document that needs OCR")
	}
	if activeLayout("auto", plain) {
		t.Fatal("auto must not convert a document with a text layer")
	}
}

// --- prune -----------------------------------------------------------------

// Un prune que falla en el store aborta la corrida.
func TestPruneStoreErrorAbortsTheRun(t *testing.T) {
	root, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore()}
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "sub", "b.md")); err != nil {
		t.Fatal(err)
	}
	store.deleteByIDsErr = errors.New("delete caido")
	_, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err == nil {
		t.Fatal("expected the prune error to abort the run")
	}
}

// Si el manifiesto no se puede actualizar después de borrar en el store, la
// corrida falla: el archivo se vuelve a prunear en la próxima.
func TestPruneManifestErrorAbortsTheRun(t *testing.T) {
	root, files, man := fixture(t)
	store := &stubStore{fakeStore: newFakeStore()}
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "sub", "b.md")); err != nil {
		t.Fatal(err)
	}
	store.onDeleteByIDs = func() { _ = man.Close() }
	_, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err == nil {
		t.Fatal("expected the manifest error to abort the run")
	}
}

// Un dry run cuenta lo que se borraría pero no borra ni del store ni del
// manifiesto.
func TestDryRunCountsPrunedFilesWithoutDeletingThem(t *testing.T) {
	root, files, man := fixture(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "sub", "b.md")); err != nil {
		t.Fatal(err)
	}
	pointsBefore := len(store.points)
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, Options{Collection: "c", Model: "m", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 1 {
		t.Fatalf("stats %+v", stats)
	}
	if len(store.points) != pointsBefore {
		t.Fatalf("the dry run changed the store: %d points, want %d", len(store.points), pointsBefore)
	}
	// Los puntos del archivo borrado siguen ahí: el dry run no borra.
	stillThere := false
	for _, p := range store.points {
		if p.Payload["path"] == "sub/b.md" {
			stillThere = true
		}
	}
	if !stillThere {
		t.Fatal("the dry run deleted the points of the removed file")
	}
	if _, known, err := man.Get("sub/b.md"); err != nil || !known {
		t.Fatalf("the dry run deleted the manifest entry: %v %v", known, err)
	}
}

// BUG-5: el prune borra por file_hash. Dos archivos con el mismo contenido
// comparten hash, así que borrar uno borra los puntos del otro: un archivo
// desaparece del índice sin haber sido tocado.
//
// Este test documenta el comportamiento actual. Cuando se corrija el prune
// (borrar por path, o por un id que distinga path+hash), hay que invertir la
// aserción: el archivo hermano tiene que conservar sus puntos (BUG-5).
func TestPruneKeepsTheIdenticalSibling(t *testing.T) {
	root := t.TempDir()
	body := "# Copia\n\n" + strings.Repeat("mismo contenido en dos archivos. ", 20) + "\n"
	writeTempFile(t, filepath.Join(root, "a.md"), body)
	writeTempFile(t, filepath.Join(root, "b.md"), body)
	files := walkOne(t, root, ".md")
	man := manFor(t)
	store := newFakeStore()
	opts := Options{Collection: "c", Model: "m"}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts); err != nil {
		t.Fatal(err)
	}
	if len(store.points) == 0 {
		t.Fatal("expected points for both files")
	}
	if err := os.Remove(filepath.Join(root, "a.md")); err != nil {
		t.Fatal(err)
	}
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, store, man, opts)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Removed != 1 {
		t.Fatalf("stats %+v", stats)
	}
	// b.md sigue en disco: sus puntos no se tocan.
	kept := 0
	for _, p := range store.points {
		if p.Payload["path"] == "b.md" {
			kept++
		}
	}
	if kept == 0 {
		t.Fatal("el hermano con el mismo contenido perdió sus puntos")
	}
}

// --- lotes -----------------------------------------------------------------

// Los lotes se escriben en trozos y solo el último espera.
func TestUpsertBatchesWaitsOnlyOnTheLastBatch(t *testing.T) {
	rec := &batchStore{}
	points := make([]runtime.Point, 5)
	for i := range points {
		points[i] = runtime.Point{ID: fmt.Sprintf("id-%d", i)}
	}
	if err := upsertBatches(context.Background(), rec, "c", points, 2); err != nil {
		t.Fatal(err)
	}
	if len(rec.batches) != 3 || rec.batches[0] != 2 || rec.batches[1] != 2 || rec.batches[2] != 1 {
		t.Fatalf("batches %v", rec.batches)
	}
	for i, w := range rec.waits {
		want := i == len(rec.waits)-1
		if w != want {
			t.Fatalf("batch %d waited=%v, want %v", i, w, want)
		}
	}
}

// El pipeline respects el tamaño de lote configurado.
func TestRunSplitsUpsertsInBatches(t *testing.T) {
	root := t.TempDir()
	writeTempFile(t, filepath.Join(root, "big.md"), "# Big\n\n"+strings.Repeat("palabra ", 400)+"\n\n## Dos\n\n"+strings.Repeat("otra ", 400)+"\n")
	rec := &batchStore{}
	stats, err := Run(context.Background(), walkOne(t, root, ".md"), parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, rec, manFor(t), Options{Collection: "c", Model: "m", BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Embed < 2 {
		t.Fatalf("stats %+v", stats)
	}
	if len(rec.batches) != stats.Embed {
		t.Fatalf("got %d batches for %d embedded chunks", len(rec.batches), stats.Embed)
	}
	for _, n := range rec.batches {
		if n != 1 {
			t.Fatalf("batch sizes %v", rec.batches)
		}
	}
}
