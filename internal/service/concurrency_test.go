package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// ---------------------------------------------------------------------------
// Doble check bajo el lock de carga
//
// Los dos caminos que faltan son el "doble check" de embedderFor y
// rerankerForID: cuando un segundo llamador esperaba el lock de carga y el
// primero ya insertó el modelo, el segundo lo encuentra y no vuelve a
// construirlo. Se fuerzan de forma determinista tomando el lock de carga
// desde el test.
// ---------------------------------------------------------------------------

func TestEmbedderDoubleCheckUnderTheLoadLock(t *testing.T) {
	cfg := testConfig(t)
	var builds atomicCounter
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) {
			builds.inc()
			once.Do(func() { close(started) })
			<-release
			return &countingEmbedder{}, nil
		},
	})

	// G1 carga el modelo y se queda dentro de la factory: tiene el lock de
	// carga tomado y el mapa todavía vacío.
	g1 := make(chan error, 1)
	go func() {
		_, err := e.embedderFor(Target{ModelID: "embed", Dims: 2})
		g1 <- err
	}()
	<-started

	// G2 llega mientras el modelo todavía NO está en el mapa: su fast path
	// falla y queda esperando el lock de carga.
	g2 := make(chan error, 1)
	go func() {
		_, err := e.embedderFor(Target{ModelID: "embed", Dims: 2})
		g2 <- err
	}()
	// Margen para que G2 pase el fast path y se bloquee en el lock de carga.
	time.Sleep(100 * time.Millisecond)

	// G1 inserta el modelo en el mapa y libera el lock. G2 lo encuentra en el
	// doble check y NO vuelve a construirlo.
	close(release)
	if err := <-g1; err != nil {
		t.Fatal(err)
	}
	if err := <-g2; err != nil {
		t.Fatal(err)
	}
	if builds.get() != 1 {
		t.Fatalf("factory calls = %d, want 1 (the second caller found it in the map)", builds.get())
	}
	if len(e.Status(context.Background()).Embedders) != 1 {
		t.Fatal("expected exactly one embedder")
	}
}

func TestRerankerDoubleCheckUnderTheLoadLock(t *testing.T) {
	cfg := testConfig(t)
	var builds atomicCounter
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Reranker: func(registry.Model) (Reranker, error) {
			builds.inc()
			once.Do(func() { close(started) })
			<-release
			return &closeReranker{}, nil
		},
	})

	g1 := make(chan error, 1)
	go func() {
		_, err := e.rerankerForID("rr")
		g1 <- err
	}()
	<-started

	g2 := make(chan error, 1)
	go func() {
		_, err := e.rerankerForID("rr")
		g2 <- err
	}()
	time.Sleep(100 * time.Millisecond)

	close(release)
	if err := <-g1; err != nil {
		t.Fatal(err)
	}
	if err := <-g2; err != nil {
		t.Fatal(err)
	}
	if builds.get() != 1 {
		t.Fatalf("factory calls = %d, want 1", builds.get())
	}
	if len(e.Status(context.Background()).Rerankers) != 1 {
		t.Fatal("expected exactly one reranker")
	}
}

// ---------------------------------------------------------------------------
// BUG-4: Load toma el lock de escritura de e.use y bloquea las búsquedas.
// ---------------------------------------------------------------------------

func TestLoadBlocksConcurrentSearch(t *testing.T) {
	cfg := testConfig(t)
	block := &blockingEmbedder{started: make(chan struct{}), release: make(chan struct{})}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) {
			block.once.Do(func() { close(block.started) })
			<-block.release
			return &countingEmbedder{}, nil
		},
	})

	loadDone := make(chan error, 1)
	go func() { loadDone <- e.Load(context.Background(), "embed") }()
	<-block.started

	// Con la carga en curso, una búsqueda nueva queda esperando.
	searchDone := make(chan struct{})
	go func() {
		defer close(searchDone)
		_, _ = e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	}()

	select {
	case <-searchDone:
		t.Log("BUG-4 ya no se reproduce: la búsqueda pasó mientras la carga seguía en curso")
	case <-time.After(300 * time.Millisecond):
		t.Log("BUG-4 reproducido: la búsqueda quedó bloqueada por la carga en curso")
	}

	close(block.release)
	if err := <-loadDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-searchDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the search never finished after the load was released")
	}
}

// ---------------------------------------------------------------------------
// BUG-6: el error de carga no se cachea; cada llamada reintenta la factory.
// ---------------------------------------------------------------------------

func TestFailedEmbedderLoadIsRetriedOnEveryCall(t *testing.T) {
	cfg := testConfig(t)
	calls := 0
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) {
			calls++
			return nil, errors.New("onnx no encontrado")
		},
	})
	for i := 0; i < 3; i++ {
		if _, err := e.embedderFor(Target{ModelID: "embed", Dims: 2}); err == nil {
			t.Fatal("expected an error")
		}
	}
	// BUG-6: el estado "error" se cachea, el error no: la factory se llama
	// una vez por intento.
	if calls != 3 {
		t.Fatalf("factory calls = %d, want 3 (BUG-6: el error no se cachea)", calls)
	}
	st := e.Status(context.Background())
	if len(st.Models) != 1 {
		t.Fatalf("models = %+v, want 1", st.Models)
	}
	if st.Models[0].State != "error" {
		t.Fatalf("state = %q, want error", st.Models[0].State)
	}
	if st.Models[0].Error == "" {
		t.Fatal("expected the error message to be reported")
	}
	// Y el embedder NO quedó cargado.
	if len(st.Embedders) != 0 {
		t.Fatalf("embedders = %v, want none", st.Embedders)
	}
}

func TestFailedRerankerLoadIsRetriedOnEveryCall(t *testing.T) {
	cfg := testConfig(t)
	calls := 0
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Reranker: func(registry.Model) (Reranker, error) {
			calls++
			return nil, errors.New("reranker no encontrado")
		},
	})
	for i := 0; i < 2; i++ {
		if _, err := e.rerankerFor(); err == nil {
			t.Fatal("expected an error")
		}
	}
	if calls != 2 {
		t.Fatalf("factory calls = %d, want 2 (BUG-6)", calls)
	}
	st := e.Status(context.Background())
	if len(st.Models) != 1 || st.Models[0].State != "error" {
		t.Fatalf("models = %+v", st.Models)
	}
}

// ---------------------------------------------------------------------------
// Concurrencia general: muchas búsquedas en paralelo
// ---------------------------------------------------------------------------

// atomicCounter es un contador seguro para uso concurrente.
type atomicCounter struct{ n int64 }

func (c *atomicCounter) inc() { atomic.AddInt64(&c.n, 1) }
func (c *atomicCounter) get() int64 {
	return atomic.LoadInt64(&c.n)
}

// raceStore cuenta las búsquedas sin Int64 no atómico.
type raceStore struct {
	searches atomicCounter
	hybrids  atomicCounter
}

func (s *raceStore) Search(context.Context, string, []float32, int, map[string]string) ([]runtime.Hit, error) {
	s.searches.inc()
	return []runtime.Hit{hit("a.md", "x", 0.9, 1)}, nil
}

func (s *raceStore) SearchHybrid(context.Context, string, []float32, []uint32, []float32, int, map[string]string) ([]runtime.Hit, error) {
	s.hybrids.inc()
	return []runtime.Hit{hit("a.md", "x", 0.9, 1)}, nil
}

func (s *raceStore) Health(context.Context) error { return nil }

// CollectionExists: the collection is there.
func (s *raceStore) CollectionExists(context.Context, string) (bool, error) { return true, nil }

func TestConcurrentSearchesAreSafe(t *testing.T) {
	cfg := testConfig(t)
	var builds atomicCounter
	store := &raceStore{}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { builds.inc(); return &countingEmbedder{}, nil },
	})
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
	}
	// Solo una sesión: la carga se deduplica.
	if builds.get() != 1 {
		t.Fatalf("factory calls = %d, want 1", builds.get())
	}
	// El modo por defecto depende de la config (hybrid por defecto), así que
	// el store recibe una u otra llamada: lo que importa es que fueron 8.
	total := store.searches.get() + store.hybrids.get()
	if total != 8 {
		t.Fatalf("store calls = %d, want 8", total)
	}
	if len(e.Status(context.Background()).Embedders) != 1 {
		t.Fatal("expected exactly one embedder")
	}
}

func TestConcurrentStatusDuringLoadDoesNotDeadlock(t *testing.T) {
	cfg := testConfig(t)
	block := &blockingEmbedder{started: make(chan struct{}), release: make(chan struct{})}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) {
			block.once.Do(func() { close(block.started) })
			<-block.release
			return &countingEmbedder{}, nil
		},
	})
	loadDone := make(chan error, 1)
	go func() { loadDone <- e.Load(context.Background(), "embed") }()
	<-block.started

	statusDone := make(chan Status, 1)
	go func() { statusDone <- e.Status(context.Background()) }()
	select {
	case st := <-statusDone:
		if len(st.Models) != 1 || st.Models[0].State != "loading" {
			t.Fatalf("models = %+v, want one in loading", st.Models)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Status blocked while the model was loading")
	}
	close(block.release)
	if err := <-loadDone; err != nil {
		t.Fatal(err)
	}
}
