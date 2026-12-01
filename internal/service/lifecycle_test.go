package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/resources"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// ---------------------------------------------------------------------------
// Dobles adicionales
// ---------------------------------------------------------------------------

// errStore devuelve un error configurable en Search/SearchHybrid/Health.
type errStore struct {
	searchErr error
	hybridErr error
	healthErr error
	// collectionMissing makes the preflight fail with a 404.
	collectionMissing bool
	limits            []int
	lastColl          string
	lastVec           []float32
	lastSpar          []uint32
}

func (s *errStore) Search(_ context.Context, coll string, vec []float32, limit int, _ map[string]string) ([]runtime.Hit, error) {
	s.limits = append(s.limits, limit)
	s.lastColl = coll
	s.lastVec = vec
	if s.searchErr != nil {
		return nil, s.searchErr
	}
	return nil, nil
}

func (s *errStore) SearchHybrid(_ context.Context, coll string, vec []float32, idx []uint32, _ []float32, limit int, _ map[string]string) ([]runtime.Hit, error) {
	s.limits = append(s.limits, limit)
	s.lastColl = coll
	s.lastVec = vec
	s.lastSpar = idx
	if s.hybridErr != nil {
		return nil, s.hybridErr
	}
	return nil, nil
}

func (s *errStore) Health(context.Context) error { return s.healthErr }

// CollectionExists: the collection is there unless the test says it is not.
func (s *errStore) CollectionExists(context.Context, string) (bool, error) {
	return !s.collectionMissing, nil
}

// countingEmbedder cuenta cuántas veces se construyó la sesión.
type countingEmbedder struct {
	calls int
}

func (c *countingEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	return []float32{1, 0}, nil
}
func (c *countingEmbedder) Dim() int         { return 2 }
func (c *countingEmbedder) Provider() string { return "CPU" }

// closeEmbedder implementa Close() para probar el cierre de sesión.
type closeEmbedder struct {
	*countingEmbedder
	closed int
}

func (c *closeEmbedder) Close() error { c.closed++; return nil }

// closeReranker implementa Close() para probar el cierre de sesión.
type closeReranker struct {
	closed int
}

func (c *closeReranker) Score(_ context.Context, _ string, passages []string) ([]float32, error) {
	out := make([]float32, len(passages))
	for i := range passages {
		out[i] = 0.5
	}
	return out, nil
}
func (c *closeReranker) Provider() string { return "CPU" }
func (c *closeReranker) Close() error     { c.closed++; return nil }

// blockingEmbedder se queda en la factory hasta que se la libera.
type blockingEmbedder struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	return []float32{1, 0}, nil
}
func (b *blockingEmbedder) Dim() int         { return 2 }
func (b *blockingEmbedder) Provider() string { return "CPU" }

// blockingReranker es el equivalente para el reranker.
type blockingReranker struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingReranker) Score(_ context.Context, _ string, passages []string) ([]float32, error) {
	out := make([]float32, len(passages))
	return out, nil
}
func (b *blockingReranker) Provider() string { return "CPU" }

// ---------------------------------------------------------------------------
// Load / Unload / Close / Metrics / Ready
// ---------------------------------------------------------------------------

func TestLoadKinds(t *testing.T) {
	cfg := testConfig(t)
	emb := &countingEmbedder{}
	rr := &closeReranker{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { emb.calls++; return emb, nil },
		Reranker: func(registry.Model) (Reranker, error) { return rr, nil },
	})

	if err := e.Load(context.Background(), "embed"); err != nil {
		t.Fatal(err)
	}
	if emb.calls != 1 {
		t.Fatalf("embedder constructions = %d, want 1", emb.calls)
	}
	if err := e.Load(context.Background(), "rerank"); err != nil {
		t.Fatal(err)
	}
	// "all" carga embedder + reranker; el embedder ya está en cache.
	if err := e.Load(context.Background(), "all"); err != nil {
		t.Fatal(err)
	}
	if emb.calls != 1 {
		t.Fatalf("embedder constructions = %d after all, want 1 (cache)", emb.calls)
	}
	st := e.Status(context.Background())
	if len(st.Embedders) != 1 || len(st.Rerankers) != 1 {
		t.Fatalf("status %+v", st)
	}
	if err := e.Load(context.Background(), "bogus"); err == nil {
		t.Fatal("expected an error for an unknown model kind")
	}
}

func TestLoadAllFailsWhenEmbedderFails(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return nil, errors.New("boom") },
		Reranker: func(registry.Model) (Reranker, error) { return &closeReranker{}, nil },
	})
	if err := e.Load(context.Background(), "all"); err == nil {
		t.Fatal("expected an error when the embedder fails")
	}
	if err := e.Load(context.Background(), "rerank"); err != nil {
		t.Fatalf("rerank should still be loadable: %v", err)
	}
}

func TestUnloadKinds(t *testing.T) {
	cfg := testConfig(t)
	emb := &closeEmbedder{countingEmbedder: &countingEmbedder{}}
	rr := &closeReranker{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return emb, nil },
		Reranker: func(registry.Model) (Reranker, error) { return rr, nil },
	})
	if err := e.Load(context.Background(), "all"); err != nil {
		t.Fatal(err)
	}

	e.Unload("embed")
	if emb.closed != 1 {
		t.Fatalf("embedder closed %d times, want 1", emb.closed)
	}
	st := e.Status(context.Background())
	if len(st.Embedders) != 0 {
		t.Fatalf("embedders still loaded: %v", st.Embedders)
	}
	if len(st.Rerankers) != 1 {
		t.Fatalf("rerankers should survive an embed unload: %v", st.Rerankers)
	}
	// El estado pasa a not_loaded pero la entrada sigue en states.
	if len(st.Models) == 0 {
		t.Fatal("expected the model state to remain listed")
	}
	for _, m := range st.Models {
		if m.Key == "embed:embed/2" && m.State != "not_loaded" {
			t.Fatalf("embedder state = %q, want not_loaded", m.State)
		}
	}

	e.Unload("rerank")
	if rr.closed != 1 {
		t.Fatalf("reranker closed %d times, want 1", rr.closed)
	}
	e.Unload("all")
}

func TestCloseReleasesModels(t *testing.T) {
	cfg := testConfig(t)
	emb := &closeEmbedder{countingEmbedder: &countingEmbedder{}}
	rr := &closeReranker{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return emb, nil },
		Reranker: func(registry.Model) (Reranker, error) { return rr, nil },
	})
	if err := e.Load(context.Background(), "all"); err != nil {
		t.Fatal(err)
	}
	e.Close()
	if emb.closed != 1 || rr.closed != 1 {
		t.Fatalf("closed: embed=%d rerank=%d, want 1 and 1", emb.closed, rr.closed)
	}
	st := e.Status(context.Background())
	if len(st.Embedders) != 0 || len(st.Rerankers) != 0 {
		t.Fatalf("maps not emptied: %+v", st)
	}
	// BUG-10: Close() no toca states, así que el estado sigue diciendo "ready".
	if len(st.Models) == 0 {
		t.Fatal("expected the model state to remain listed")
	}
	for _, m := range st.Models {
		if m.State == "ready" {
			t.Logf("BUG-10 reproducido: el estado %q sigue en ready tras Close()", m.Key)
		}
	}
}

func TestMetricsAndReady(t *testing.T) {
	cfg := testConfig(t)
	emb := &countingEmbedder{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { emb.calls++; return emb, nil },
	})
	out := e.Metrics()
	if out != "" {
		t.Fatalf("expected an empty exposition with no metrics, got %q", out)
	}
	// Con actividad, la exposición tiene contenido.
	if _, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"}); err != nil {
		t.Fatal(err)
	}
	out = e.Metrics()
	if out == "" {
		t.Fatal("expected a Prometheus exposition after a search")
	}
	if err := e.Ready(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}

	down := &errStore{healthErr: errors.New("qdrant caido")}
	e2 := New(cfg, catalog(), down, Factories{})
	if err := e2.Ready(context.Background()); err == nil {
		t.Fatal("expected the health error")
	}
	if st := e2.Status(context.Background()); st.Ready {
		t.Fatal("status.ready must be false when the store is down")
	}
}

// ---------------------------------------------------------------------------
// LoadModel / UnloadModel / dimsForModel / defaultDims
// ---------------------------------------------------------------------------

func TestLoadModelUnknownID(t *testing.T) {
	e := New(testConfig(t), catalog(), &fakeStore{}, Factories{})
	err := e.LoadModel(context.Background(), "nope")
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
}

func TestLoadModelUnknownTask(t *testing.T) {
	cfg := testConfig(t)
	cat := &registry.Catalog{Models: []registry.Model{
		{ID: "chat", Name: "C", Task: "chat", Tier: "balanced", Specs: registry.Specs{Dims: 2}},
	}}
	e := New(cfg, cat, &fakeStore{}, Factories{})
	err := e.LoadModel(context.Background(), "chat")
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
}

func TestLoadModelRerankerAndUnload(t *testing.T) {
	cfg := testConfig(t)
	rr := &closeReranker{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Reranker: func(registry.Model) (Reranker, error) { return rr, nil },
	})
	if err := e.LoadModel(context.Background(), "rr"); err != nil {
		t.Fatal(err)
	}
	st := e.Status(context.Background())
	if len(st.Rerankers) != 1 {
		t.Fatalf("rerankers = %v", st.Rerankers)
	}
	if err := e.UnloadModel("rr"); err != nil {
		t.Fatal(err)
	}
	if rr.closed != 1 {
		t.Fatalf("reranker closed %d times, want 1", rr.closed)
	}
	st = e.Status(context.Background())
	if len(st.Rerankers) != 0 {
		t.Fatalf("rerankers still loaded: %v", st.Rerankers)
	}
	// UnloadModel de un reranker que no está residente es idempotente.
	if err := e.UnloadModel("rr"); err != nil {
		t.Fatalf("second unload: %v", err)
	}
}

func TestUnloadModelUnknownID(t *testing.T) {
	e := New(testConfig(t), catalog(), &fakeStore{}, Factories{})
	err := e.UnloadModel("nope")
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
}

func TestUnloadModelOnlyTouchesThatModel(t *testing.T) {
	cfg := testConfig(t)
	cat := &registry.Catalog{Models: []registry.Model{
		{ID: "embed-a", Name: "A", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 2}},
		{ID: "embed-b", Name: "B", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 2}},
	}}
	a := &closeEmbedder{countingEmbedder: &countingEmbedder{}}
	b := &closeEmbedder{countingEmbedder: &countingEmbedder{}}
	e := New(cfg, cat, &fakeStore{}, Factories{
		Embedder: func(m registry.Model, _ int) (Embedder, error) {
			if m.ID == "embed-a" {
				return a, nil
			}
			return b, nil
		},
	})
	if _, err := e.embedderFor(Target{ModelID: "embed-a", Dims: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.embedderFor(Target{ModelID: "embed-b", Dims: 2}); err != nil {
		t.Fatal(err)
	}
	if err := e.UnloadModel("embed-a"); err != nil {
		t.Fatal(err)
	}
	if a.closed != 1 {
		t.Fatalf("embed-a closed %d times, want 1", a.closed)
	}
	if b.closed != 0 {
		t.Fatalf("embed-b closed %d times, want 0", b.closed)
	}
	st := e.Status(context.Background())
	if len(st.Embedders) != 1 {
		t.Fatalf("embedders = %v, want only embed-b", st.Embedders)
	}
}

func TestDimsForModelUsesRegisteredBases(t *testing.T) {
	cfg := testConfig(t)
	src := t.TempDir()
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	dir := filepath.Join(src, "notas")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Create(dbpkg.Meta{Name: "notas", Source: dir, Model: "embed", Dims: 4}); err != nil {
		t.Fatal(err)
	}
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	dims := e.dimsForModel("embed", registry.Model{ID: "embed", Specs: registry.Specs{Dims: 2}})
	// La base registrada aporta 4; el default aporta 2 (cfg.Index.Dims).
	if len(dims) != 2 || dims[0] != 2 || dims[1] != 4 {
		t.Fatalf("dims = %v, want [2 4]", dims)
	}
}

func TestDimsForModelFallsBackToEffectiveDims(t *testing.T) {
	cfg := testConfig(t)
	cfg.Index.Dims = 0
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	// Un modelo que no es el default y no tiene bases: solo EffectiveDims.
	dims := e.dimsForModel("otro", registry.Model{ID: "otro", Specs: registry.Specs{Dims: 7}})
	if len(dims) != 1 || dims[0] != 7 {
		t.Fatalf("dims = %v, want [7]", dims)
	}
	// El default sin cfg.Index.Dims usa EffectiveDims del catálogo.
	dims = e.dimsForModel("embed", registry.Model{ID: "embed", Specs: registry.Specs{Dims: 2}})
	if len(dims) != 1 || dims[0] != 2 {
		t.Fatalf("dims = %v, want [2]", dims)
	}
}

func TestLoadModelLoadsEveryDimsOfTheModel(t *testing.T) {
	cfg := testConfig(t)
	src := t.TempDir()
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	dir := filepath.Join(src, "notas")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Create(dbpkg.Meta{Name: "notas", Source: dir, Model: "embed", Dims: 4}); err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(_ registry.Model, dims int) (Embedder, error) {
			seen[dims] = true
			return &countingEmbedder{}, nil
		},
	})
	if err := e.LoadModel(context.Background(), "embed"); err != nil {
		t.Fatal(err)
	}
	if !seen[2] || !seen[4] {
		t.Fatalf("dims loaded = %v, want both 2 and 4", seen)
	}
}

func TestDefaultDims(t *testing.T) {
	cfg := testConfig(t)
	cfg.Index.Dims = 0
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	if got := e.defaultDims(); got != 2 {
		t.Fatalf("defaultDims = %d, want 2 (EffectiveDims)", got)
	}
	// Sin modelo en el catálogo el default es 0.
	empty := &registry.Catalog{}
	e2 := New(cfg, empty, &fakeStore{}, Factories{})
	if got := e2.defaultDims(); got != 0 {
		t.Fatalf("defaultDims = %d, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// Resolve / targets
// ---------------------------------------------------------------------------

func TestResolveDefaultUsesEffectiveDims(t *testing.T) {
	cfg := testConfig(t)
	cfg.Index.Dims = 0
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	target, err := e.Resolve("")
	if err != nil {
		t.Fatal(err)
	}
	if target.Dims != 2 {
		t.Fatalf("dims = %d, want 2", target.Dims)
	}
	if target.Collection != "c" || target.ModelID != "embed" || target.Name != "default" {
		t.Fatalf("target = %+v", target)
	}
}

func TestResolveDefaultUnknownModel(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, &registry.Catalog{}, &fakeStore{}, Factories{})
	if _, err := e.Resolve(""); err == nil {
		t.Fatal("expected an error for a missing default model")
	}
}

func TestResolveUnknownBase(t *testing.T) {
	e := New(testConfig(t), catalog(), &fakeStore{}, Factories{})
	_, err := e.Resolve("nope")
	if err == nil {
		t.Fatal("expected an error for an unknown base")
	}
	// BUG-5: una base inexistente es un pedido invalido (400), no un 500.
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
}

func TestTargetsNoBasesRegistered(t *testing.T) {
	e := New(testConfig(t), catalog(), &fakeStore{}, Factories{})
	_, err := e.targets(SearchRequest{DB: "all"})
	if err == nil {
		t.Fatal("expected an error when no base is registered")
	}
}

func TestTargetsListError(t *testing.T) {
	cfg := testConfig(t)
	// Un archivo donde debería estar el directorio de bases: List() falla.
	if err := os.WriteFile(filepath.Join(cfg.Paths.Home, "dbs"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	_, err := e.targets(SearchRequest{DB: "all"})
	if err == nil {
		t.Fatal("expected the listing error to propagate")
	}
}

func TestTargetsFiltersByNameModelAndExclude(t *testing.T) {
	cfg := testConfig(t)
	src := t.TempDir()
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	for _, item := range []struct{ name, model string }{
		{"uno", "embed"},
		{"dos", "otro"},
		{"tres", "embed"},
	} {
		dir := filepath.Join(src, item.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Create(dbpkg.Meta{Name: item.name, Source: dir, Model: item.model, Dims: 2}); err != nil {
			t.Fatal(err)
		}
	}
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	names := func(req SearchRequest) []string {
		t.Helper()
		got, err := e.targets(req)
		if err != nil {
			t.Fatalf("%+v: %v", req, err)
		}
		out := make([]string, 0, len(got))
		for _, tg := range got {
			out = append(out, tg.Name)
		}
		return out
	}
	if got := names(SearchRequest{DB: "uno,dos"}); len(got) != 2 || got[0] != "dos" || got[1] != "uno" {
		t.Fatalf("comma list = %v, want [dos uno]", got)
	}
	if got := names(SearchRequest{DBs: []string{"tres"}}); len(got) != 1 || got[0] != "tres" {
		t.Fatalf("dbs list = %v, want [tres]", got)
	}
	if got := names(SearchRequest{DB: "all", Model: "embed"}); len(got) != 2 {
		t.Fatalf("model filter = %v, want 2 bases", got)
	}
	if got := names(SearchRequest{DB: "all", ExcludeDBs: []string{"uno", "dos"}}); len(got) != 1 || got[0] != "tres" {
		t.Fatalf("exclude = %v, want [tres]", got)
	}
	if got := names(SearchRequest{DB: "all", Model: "all"}); len(got) != 3 {
		t.Fatalf("model all = %v, want 3 bases", got)
	}
}

// ---------------------------------------------------------------------------
// Caché de embedders y rerankers
// ---------------------------------------------------------------------------

func TestEmbedderCacheKeyIsModelAndDims(t *testing.T) {
	cfg := testConfig(t)
	emb := &countingEmbedder{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(_ registry.Model, _ int) (Embedder, error) { return emb, nil },
	})
	if _, err := e.embedderFor(Target{ModelID: "embed", Dims: 2}); err != nil {
		t.Fatal(err)
	}
	st := e.Status(context.Background())
	if len(st.Embedders) != 1 || st.Embedders[0] != "embed:embed/2" {
		t.Fatalf("embedders = %v, want [embed:embed/2]", st.Embedders)
	}
	// Mismo modelo, otros dims: otra clave y otra sesión.
	if _, err := e.embedderFor(Target{ModelID: "embed", Dims: 8}); err != nil {
		t.Fatal(err)
	}
	st = e.Status(context.Background())
	if len(st.Embedders) != 2 {
		t.Fatalf("embedders = %v, want 2 keys", st.Embedders)
	}
	found := map[string]bool{}
	for _, k := range st.Embedders {
		found[k] = true
	}
	if !found["embed:embed/2"] || !found["embed:embed/8"] {
		t.Fatalf("keys = %v", st.Embedders)
	}
}

func TestEmbedderSecondCallHitsTheCache(t *testing.T) {
	cfg := testConfig(t)
	emb := &countingEmbedder{}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { emb.calls++; return emb, nil },
	})
	for i := 0; i < 5; i++ {
		if _, err := e.embedderFor(Target{ModelID: "embed", Dims: 2}); err != nil {
			t.Fatal(err)
		}
	}
	if emb.calls != 1 {
		t.Fatalf("factory calls = %d, want 1", emb.calls)
	}
}

func TestEmbedderFactoryReturningNilIsAnError(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return nil, nil },
	})
	_, err := e.embedderFor(Target{ModelID: "embed", Dims: 2})
	if err == nil {
		t.Fatal("expected an error when the factory returns nil")
	}
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable", err)
	}
}

func TestRerankerFactoryReturningNilIsAnError(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Reranker: func(registry.Model) (Reranker, error) { return nil, nil },
	})
	_, err := e.rerankerFor()
	if err == nil {
		t.Fatal("expected an error when the factory returns nil")
	}
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable", err)
	}
}

func TestConcurrentEmbedderLoadIsDeduplicated(t *testing.T) {
	cfg := testConfig(t)
	block := &blockingEmbedder{started: make(chan struct{}), release: make(chan struct{})}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) {
			block.once.Do(func() { close(block.started) })
			<-block.release
			return &countingEmbedder{}, nil
		},
	})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.embedderFor(Target{ModelID: "embed", Dims: 2})
		}(i)
	}
	<-block.started
	close(block.release)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
	}
	st := e.Status(context.Background())
	if len(st.Embedders) != 1 {
		t.Fatalf("embedders = %v, want 1 (la carga se deduplica)", st.Embedders)
	}
}

func TestConcurrentRerankerLoadIsDeduplicated(t *testing.T) {
	cfg := testConfig(t)
	block := &blockingReranker{started: make(chan struct{}), release: make(chan struct{})}
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Reranker: func(registry.Model) (Reranker, error) {
			block.once.Do(func() { close(block.started) })
			<-block.release
			return &closeReranker{}, nil
		},
	})
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.rerankerFor()
		}(i)
	}
	<-block.started
	close(block.release)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: %v", i, err)
		}
	}
	if len(e.Status(context.Background()).Rerankers) != 1 {
		t.Fatal("expected exactly one reranker")
	}
}

// ---------------------------------------------------------------------------
// checkRAM
// ---------------------------------------------------------------------------

func TestCheckRAM(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{})

	// Sin RAM declarada no hay guard.
	if err := e.checkRAM(registry.Model{ID: "m", Specs: registry.Specs{RAMMB: 0}}); err != nil {
		t.Fatalf("model without ram_mb should pass: %v", err)
	}
	// RAM suficiente.
	e.ramAvailable = func() int { return 4096 }
	if err := e.checkRAM(registry.Model{ID: "m", Specs: registry.Specs{RAMMB: 1024}}); err != nil {
		t.Fatalf("enough ram should pass: %v", err)
	}
	// RAM insuficiente: 1024 + 256 > 900.
	e.ramAvailable = func() int { return 900 }
	err := e.checkRAM(registry.Model{ID: "m", Specs: registry.Specs{RAMMB: 1024}})
	if err == nil {
		t.Fatal("expected a RAM error")
	}
	// -1 = "no pude medir" (resources.UnknownRAMMB): fail-open, no bloquea.
	e.ramAvailable = func() int { return resources.UnknownRAMMB }
	if err := e.checkRAM(registry.Model{ID: "m", Specs: registry.Specs{RAMMB: 1024}}); err != nil {
		t.Fatalf("unknown ram must not block: %v", err)
	}
	// 0 = la memoria se agotó de verdad: el guard bloquea (BUG-11).
	e.ramAvailable = func() int { return 0 }
	err = e.checkRAM(registry.Model{ID: "m", Specs: registry.Specs{RAMMB: 1024}})
	if err == nil {
		t.Fatal("exhausted ram must block the load")
	}
	if !errors.Is(err, ErrInsufficientRAM) {
		t.Fatalf("error = %v, want ErrInsufficientRAM", err)
	}
	// ramAvailable nil es "no pude medir" también: fail-open.
	e.ramAvailable = nil
	if err := e.checkRAM(registry.Model{ID: "m", Specs: registry.Specs{RAMMB: 1024}}); err != nil {
		t.Fatalf("nil ramAvailable should not fail: %v", err)
	}
}

func TestEmbedderRAMErrorIsModelUnavailable(t *testing.T) {
	cfg := testConfig(t)
	cat := &registry.Catalog{Models: []registry.Model{
		{ID: "embed", Name: "E", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 2, RAMMB: 2048}},
	}}
	e := New(cfg, cat, &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	e.ramAvailable = func() int { return 512 }
	_, err := e.embedderFor(Target{ModelID: "embed", Dims: 2})
	if err == nil {
		t.Fatal("expected a RAM error")
	}
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable", err)
	}
}

// ---------------------------------------------------------------------------
// Cobertura de config
// ---------------------------------------------------------------------------

func TestRAMGuardErrorHasItsOwnSentinel(t *testing.T) {
	// BUG-18: el guard de RAM tiene su propio centinela: el cliente puede
	// distinguir "no hay RAM" de "el modelo no existe".
	cfg := testConfig(t)
	cat := &registry.Catalog{Models: []registry.Model{
		{ID: "embed", Name: "E", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 2, RAMMB: 2048}},
	}}
	e := New(cfg, cat, &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	e.ramAvailable = func() int { return 512 }
	_, err := e.embedderFor(Target{ModelID: "embed", Dims: 2})
	if err == nil {
		t.Fatal("expected a RAM error")
	}
	if !errors.Is(err, ErrInsufficientRAM) {
		t.Fatalf("error = %v, want ErrInsufficientRAM", err)
	}
	// El API sigue respondiendo 503: el centinela no rompe el mapeo.
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable too", err)
	}
}

func TestNewUsesTheConfiguredHome(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.Home = t.TempDir()
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	if e.dbs.Root != filepath.Join(cfg.Paths.Home, "dbs") {
		t.Fatalf("dbs root = %q", e.dbs.Root)
	}
}
