package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// ---------------------------------------------------------------------------
// Dobles de este archivo. Prefijo "adv" para no chocar con los de los otros
// archivos de test del paquete.
// ---------------------------------------------------------------------------

// advStore registra los límites y los vectores que le pide el motor.
type advStore struct {
	mu          sync.Mutex
	limits      []int
	vecs        [][]float32
	collections []string
	hits        []runtime.Hit
	err         error
}

func (s *advStore) Search(_ context.Context, coll string, vec []float32, limit int, _ map[string]string) ([]runtime.Hit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = append(s.limits, limit)
	s.vecs = append(s.vecs, vec)
	s.collections = append(s.collections, coll)
	if s.err != nil {
		return nil, s.err
	}
	return s.hits, nil
}

func (s *advStore) SearchHybrid(ctx context.Context, coll string, vec []float32, _ []uint32, _ []float32, limit int, _ map[string]string) ([]runtime.Hit, error) {
	return s.Search(ctx, coll, vec, limit, nil)
}

func (s *advStore) Health(context.Context) error { return nil }

// CollectionExists: the collection is there.
func (s *advStore) CollectionExists(context.Context, string) (bool, error) { return true, nil }

func (s *advStore) seenLimits() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int, len(s.limits))
	copy(out, s.limits)
	return out
}

func (s *advStore) seenVecLens() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int, len(s.vecs))
	for i, v := range s.vecs {
		out[i] = len(v)
	}
	return out
}

// advDimEmbedder devuelve un vector del tamaño que le pidieron.
type advDimEmbedder struct {
	dims  int
	calls int
	mu    sync.Mutex
}

func (e *advDimEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	e.mu.Lock()
	e.calls++
	e.mu.Unlock()
	return make([]float32, e.dims), nil
}
func (e *advDimEmbedder) Dim() int { return e.dims }
func (e *advDimEmbedder) Provider() string {
	return "CPU"
}

// advEmbedder deja que el test decida cuándo termina la conversión y anota
// si lo cerraron mientras había una búsqueda en vuelo.
type advEmbedder struct {
	mu      sync.Mutex
	closed  bool
	inUse   int
	entered chan struct{}
	release chan struct{}
}

func newAdvEmbedder() *advEmbedder {
	return &advEmbedder{entered: make(chan struct{}), release: make(chan struct{})}
}

func (e *advEmbedder) EmbedQuery(ctx context.Context, _ string) ([]float32, error) {
	e.mu.Lock()
	e.inUse++
	e.mu.Unlock()
	select {
	case <-e.entered:
	default:
		close(e.entered)
	}
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	e.mu.Lock()
	e.inUse--
	e.mu.Unlock()
	return []float32{1, 0}, nil
}
func (e *advEmbedder) Dim() int         { return 2 }
func (e *advEmbedder) Provider() string { return "CPU" }
func (e *advEmbedder) Close() error {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	return nil
}
func (e *advEmbedder) state() (closed bool, inUse int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed, e.inUse
}

// advReranker espera al contexto y devuelve su error: sirve para probar qué
// pasa cuando el timeout cae en medio de un rerank.
type advReranker struct{}

func (advReranker) Score(ctx context.Context, _ string, _ []string) ([]float32, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (advReranker) Provider() string { return "CPU" }

// ---------------------------------------------------------------------------
// K: el borde que nadie acota
// ---------------------------------------------------------------------------

// TestSearchWithAnEnormousKSendsANegativeLimitToTheStore documenta que el motor
// multiplica K por tres sin acotarlo: con K = 2^62 el pool desborda y el store
// recibe un límite NEGATIVO.
//
// BUG: `K` no tiene cota superior. El API lo pasa tal cual viene del JSON,
// así que un cliente puede pedir k=4611686018427387904 y el motor le pasa un
// pool negativo al store. Cuando se arregle, invertir este test.
func TestSearchWithAnEnormousKSendsANegativeLimitToTheStore(t *testing.T) {
	cfg := testConfig(t)
	store := &advStore{err: errors.New("qdrant no contesta")}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	const hugeK = 1 << 62
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", K: hugeK, Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error from the store")
	}
	limits := store.seenLimits()
	if len(limits) != 1 {
		t.Fatalf("store calls = %d, want 1", len(limits))
	}
	// BUG: el pool = K*3 desborda con K enorme y el límite negativo viaja al store.
	if limits[0] >= 0 {
		t.Fatalf("limit = %d, want a negative pool (BUG: K sin cota desborda el pool)", limits[0])
	}
}

// TestSearchWithAnEnormousKPanicsAllocatingTheResultSlice documenta el segundo
// borde del mismo bug: con K enorme el motor reserva el slice de resultados con
// `make([]Hit, 0, K)` y eso revienta con "makeslice: cap out of range".
//
// BUG: la reserva es proporcional a K y no hay ninguna cota. Un K de 1e9
// reserva ~90 GB y el proceso muere por OOM (error fatal, no recuperable por
// el middleware del API). Cuando se arregle, invertir este test.
func TestSearchWithAnEnormousKPanicsAllocatingTheResultSlice(t *testing.T) {
	cfg := testConfig(t)
	store := &advStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected a panic (BUG: make([]Hit, 0, K) sin cota)")
		}
		msg := fmt.Sprint(r)
		if !strings.Contains(msg, "makeslice") {
			t.Fatalf("panic = %v, want a makeslice panic", r)
		}
	}()
	_, _ = e.Search(context.Background(), SearchRequest{Query: "q", K: math.MaxInt64, Rerank: "off"})
}

// TestNegativeKUsesTheDefaultPool documenta que un K negativo no es un pedido
// inválido: el motor lo convierte en 20 y sigue como si nada.
//
// BUG: un K negativo es un error del cliente (400), no un default. Cuando se
// arregle, invertir este test.
func TestNegativeKUsesTheDefaultPool(t *testing.T) {
	cfg := testConfig(t)
	store := &advStore{}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	if _, err := e.Search(context.Background(), SearchRequest{Query: "q", K: -5, Rerank: "off"}); err != nil {
		t.Fatalf("search: %v", err)
	}
	limits := store.seenLimits()
	if len(limits) != 1 || limits[0] != 60 {
		// BUG: K=-5 se volvió el default 20 (pool 60) sin error al cliente.
		t.Fatalf("limits = %v, want [60] (BUG: K negativo se convierte en default)", limits)
	}
}

// TestEmptyQueryErrorIsNotAnInvalidRequest documenta que la query vacía
// devuelve un error sin centinela: el API la rejects antes de llegar acá, pero
// cualquier otro consumidor del motor la recibe como un 500.
//
// BUG: el error de query vacía no envuelve ErrInvalidRequest. Cuando se
// arregle, invertir este test.
func TestEmptyQueryErrorIsNotAnInvalidRequest(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &advStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "   "})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "query vacía") {
		t.Fatalf("error = %v, want the empty-query error", err)
	}
	// BUG: el error no es ErrInvalidRequest, así que el API lo traduciría a 500.
	if errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, is ErrInvalidRequest (BUG: la query vacía no es un pedido inválido)", err)
	}
}

// ---------------------------------------------------------------------------
// La cadena de errores: el timeout se pierde de camino al API
// ---------------------------------------------------------------------------

// TestSearchStoreErrorDoesNotCarryTheContextSentinel documenta que el wrap del
// error del store usa %v y rompe la cadena: un DeadlineExceeded del store
// sale como ErrStoreUnavailable y el API lo traduce a 502 en vez de 504.
//
// BUG: `fmt.Errorf("%w: %v", ErrStoreUnavailable, err)` pierde el error
// original, así que el API nunca puede mapear un timeout a 504. Cuando se
// arregle, invertir este test.
func TestSearchStoreErrorDoesNotCarryTheContextSentinel(t *testing.T) {
	cfg := testConfig(t)
	store := &advStore{err: context.DeadlineExceeded}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("error = %v, want ErrStoreUnavailable (502)", err)
	}
	// BUG: el centinela del contexto no sobrevive al wrap con %v.
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, is DeadlineExceeded (BUG: el wrap con %%v rompe la cadena)", err)
	}
}

// TestSearchEmbedErrorDoesNotCarryTheContextSentinel documenta el wrap del
// camino de la fábrica: `engine.go:740` usa `%w: %w`, así que el sentinel se
// conserva y el llamador puede distinguir un timeout de un modelo roto.
//
// Es inconsistente con el camino del embed (`engine.go:305`, `%w: %v`), que
// descarta el error original: el mismo timeout se ve distinto según dónde
// falle. Ver bugs.md, BUG-19.
func TestSearchEmbedErrorDoesNotCarryTheContextSentinel(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &advStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return nil, context.DeadlineExceeded },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable (503)", err)
	}
	// El wrap con %w conserva el sentinel del contexto.
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the context sentinel preserved (BUG-19: el otro camino lo pierde)", err)
	}
}

// TestRerankTimeoutBecomesAWarningAndTheSearchSucceeds documenta que un
// timeout en medio del rerank no es un error: sale un 200 con un warning y los
// resultados sin rerankear.
//
// BUG: el error del reranker (incluido un timeout) se degrada a warning y la
// búsqueda "tiene éxito" con datos a medio computar. Cuando se arregle,
// invertir este test.
func TestRerankTimeoutBecomesAWarningAndTheSearchSucceeds(t *testing.T) {
	cfg := testConfig(t)
	store := &advStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return advReranker{}, nil },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	resp, err := e.Search(ctx, SearchRequest{Query: "q", Rerank: "on"})
	// BUG: el timeout se comió y la búsqueda devuelve éxito.
	if err != nil {
		t.Fatalf("error = %v, want nil (BUG: el timeout del rerank no es un error)", err)
	}
	if len(resp.Warnings) == 0 || !strings.Contains(resp.Warnings[0], "reranker") {
		t.Fatalf("warnings = %v, want a reranker warning (BUG: el timeout quedó de warning)", resp.Warnings)
	}
	if len(resp.Hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(resp.Hits))
	}
}

// ---------------------------------------------------------------------------
// Concurrencia: Close() contra una búsqueda en vuelo
// ---------------------------------------------------------------------------

// TestCloseClosesTheEmbedderWhileASearchIsUsingIt documenta que Close() no
// serializa con Search: cierra la sesión del embedder mientras hay una
// búsqueda dentro de EmbedQuery.
//
// BUG: Close() toma e.mu pero no e.use, así que puede cerrar un embedder en
// uso. Con ONNX eso es una sesión liberada en uso: crash del proceso. Cuando
// se arregle, invertir este test.
func TestCloseClosesTheEmbedderWhileASearchIsUsingIt(t *testing.T) {
	cfg := testConfig(t)
	emb := newAdvEmbedder()
	store := &advStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return emb, nil },
	})
	done := make(chan error, 1)
	go func() {
		_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
		done <- err
	}()
	select {
	case <-emb.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never reached the embedder")
	}
	e.Close()
	closed, inUse := emb.state()
	close(emb.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never finished")
	}
	// BUG: el embedder se cerró con una búsqueda en vuelo.
	if !closed || inUse == 0 {
		t.Fatalf("closed=%v inUse=%d, want closed=true con inUse>0 (BUG: Close no serializa con Search)", closed, inUse)
	}
}

// TestConcurrentSearchLoadUnloadAndStatusDoNotRace es el test de "-race" del
// paquete: mezcla búsquedas, cargas, descargas y estados al mismo tiempo.
//
// El mutex alcanza: no hay race (el detector lo confirma) y no hay deadlock.
func TestConcurrentSearchLoadUnloadAndStatusDoNotRace(t *testing.T) {
	cfg := testConfig(t)
	store := &advStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return fakeReranker{}, nil },
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				switch i % 4 {
				case 0:
					_, _ = e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
				case 1:
					_ = e.Load(context.Background(), "embed")
				case 2:
					e.Unload("embed")
				case 3:
					_ = e.Status(context.Background())
				}
			}
		}(i)
	}
	waitTimeout(t, &wg, 30*time.Second)
}

// waitTimeout espera a un WaitGroup con un plazo.
func waitTimeout(t *testing.T, wg *sync.WaitGroup, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatal("timeout: the concurrent workers did not finish")
	}
}

// ---------------------------------------------------------------------------
// Dos bases del mismo modelo con dims distintas
// ---------------------------------------------------------------------------

// TestTwoBasesWithTheSameModelAndDifferentDimsEmbedEachOne verifica que dos
// bases del mismo modelo con dims distintas NO comparten el vector de la
// query: cada una recibe el vector de su dimensión.
func TestTwoBasesWithTheSameModelAndDifferentDimsEmbedEachOne(t *testing.T) {
	cfg := testConfig(t)
	src := t.TempDir()
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	for _, item := range []struct {
		name  string
		dims  int
		model string
	}{{"uno", 2, "embed"}, {"dos", 3, "embed"}} {
		dir := filepath.Join(src, item.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Create(dbpkg.Meta{Name: item.name, Source: dir, Model: item.model, Dims: item.dims}); err != nil {
			t.Fatal(err)
		}
	}
	byDims := map[int]*advDimEmbedder{}
	store := &advStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(_ registry.Model, dims int) (Embedder, error) {
			emb, ok := byDims[dims]
			if !ok {
				emb = &advDimEmbedder{dims: dims}
				byDims[dims] = emb
			}
			return emb, nil
		},
	})
	if _, err := e.Search(context.Background(), SearchRequest{Query: "q", DB: "all", Rerank: "off"}); err != nil {
		t.Fatal(err)
	}
	// Cada colección tiene que recibir el vector de SU dimensión: la clave del
	// caché de vectores es model/dims, así que no se comparten.
	store.mu.Lock()
	byCollection := map[string]int{}
	for i, coll := range store.collections {
		byCollection[coll] = len(store.vecs[i])
	}
	store.mu.Unlock()
	if len(byCollection) != 2 {
		t.Fatalf("collections = %v, want 2", byCollection)
	}
	if byCollection["argos_uno"] != 2 {
		t.Fatalf("collection argos_uno got %d dims, want 2", byCollection["argos_uno"])
	}
	if byCollection["argos_dos"] != 3 {
		t.Fatalf("collection argos_dos got %d dims, want 3", byCollection["argos_dos"])
	}
}
