package service

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// ---------------------------------------------------------------------------
// Dobles
// ---------------------------------------------------------------------------

// failingEmbedder falla al embeber la query (no al cargarse).
type failingEmbedder struct{}

func (failingEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	return nil, errors.New("onnx exploded")
}
func (failingEmbedder) Dim() int         { return 2 }
func (failingEmbedder) Provider() string { return "CPU" }

// brokenEmbedder falla al construirse.
type brokenEmbedder struct{}

func (brokenEmbedder) EmbedQuery(context.Context, string) ([]float32, error) {
	return []float32{1, 0}, nil
}
func (brokenEmbedder) Dim() int         { return 2 }
func (brokenEmbedder) Provider() string { return "CPU" }

// brokenReranker falla al scorear (no al cargarse).
type brokenReranker struct{}

func (brokenReranker) Score(context.Context, string, []string) ([]float32, error) {
	return nil, errors.New("reranker roto")
}
func (brokenReranker) Provider() string { return "CPU" }

// shortReranker devuelve menos scores que passages.
type shortReranker struct{}

func (shortReranker) Score(_ context.Context, _ string, passages []string) ([]float32, error) {
	return make([]float32, len(passages)-1), nil
}
func (shortReranker) Provider() string { return "CPU" }

// countingReranker cuenta los pasajes que recibió.
type countingReranker struct {
	passages int
}

func (c *countingReranker) Score(_ context.Context, _ string, passages []string) ([]float32, error) {
	c.passages = len(passages)
	out := make([]float32, len(passages))
	for i := range out {
		out[i] = 0.5
	}
	return out, nil
}
func (c *countingReranker) Provider() string { return "CPU" }

// ---------------------------------------------------------------------------
// Errores centinela: el contrato con internal/api
// ---------------------------------------------------------------------------

func TestSearchStoreErrorIsStoreUnavailable(t *testing.T) {
	cfg := testConfig(t)
	store := &errStore{searchErr: errors.New("qdrant no contesta")}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Mode: "dense", Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error")
	}
	// internal/api mapea ErrStoreUnavailable a 502.
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("error = %v, want ErrStoreUnavailable (502)", err)
	}
	if errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, must not be ErrModelUnavailable", err)
	}
}

func TestSearchHybridStoreErrorIsStoreUnavailable(t *testing.T) {
	cfg := testConfig(t)
	store := &errStore{hybridErr: errors.New("qdrant no contesta")}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Mode: "hybrid", Rerank: "off"})
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("error = %v, want ErrStoreUnavailable (502)", err)
	}
}

func TestSearchEmbedFailureIsModelUnavailable(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return failingEmbedder{}, nil },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error")
	}
	// internal/api mapea ErrModelUnavailable a 503.
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable (503)", err)
	}
}

func TestSearchEmbedderLoadFailureIsModelUnavailable(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return nil, errors.New("sin sesión") },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable (503)", err)
	}
}

func TestSearchUnknownModelIsModelUnavailable(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, &registry.Catalog{}, &fakeStore{}, Factories{})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error")
	}
	// El catálogo vacío hace fallar Resolve("") antes de tocar el embedder.
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
	if errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, must not be ErrModelUnavailable", err)
	}
}

func TestSearchUnknownBaseIsInvalidRequest(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	_, err := e.Search(context.Background(), SearchRequest{Query: "q", DB: "nope", Rerank: "off"})
	if err == nil {
		t.Fatal("expected an error")
	}
	// BUG-5: una base inexistente es un pedido invalido (400), no un 500.
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
}

// ---------------------------------------------------------------------------
// Modo de búsqueda
// ---------------------------------------------------------------------------

func TestSearchModeDefaultsToConfig(t *testing.T) {
	cfg := testConfig(t)
	cfg.Search.Hybrid = false
	store := &fakeStore{}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Mode != "dense" {
		t.Fatalf("mode = %q, want dense (config hybrid=false)", resp.Mode)
	}
	if store.searchCalls != 1 || store.hybridCalls != 0 {
		t.Fatalf("dense: search=%d hybrid=%d", store.searchCalls, store.hybridCalls)
	}

	cfg2 := testConfig(t)
	cfg2.Search.Hybrid = true
	store2 := &fakeStore{}
	e2 := New(cfg2, catalog(), store2, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	resp2, err := e2.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if resp2.Mode != "hybrid" {
		t.Fatalf("mode = %q, want hybrid (config hybrid=true)", resp2.Mode)
	}
	if store2.hybridCalls != 1 {
		t.Fatalf("hybrid calls = %d, want 1", store2.hybridCalls)
	}
}

func TestSearchPoolIsThreeTimesK(t *testing.T) {
	cfg := testConfig(t)
	store := &errStore{searchErr: errors.New("boom")}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	if _, err := e.Search(context.Background(), SearchRequest{Query: "q", K: 7, Mode: "dense", Rerank: "off"}); err == nil {
		t.Fatal("expected the store error")
	}
	if len(store.limits) != 1 || store.limits[0] != 21 {
		t.Fatalf("pool = %v, want [21] (K*3)", store.limits)
	}
}

func TestSearchHybridPassesSparseVector(t *testing.T) {
	cfg := testConfig(t)
	store := &errStore{hybridErr: errors.New("boom")}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	if _, err := e.Search(context.Background(), SearchRequest{Query: "notas del vault", Mode: "hybrid", Rerank: "off"}); err == nil {
		t.Fatal("expected the store error")
	}
	if len(store.lastSpar) == 0 {
		t.Fatal("expected a non-empty sparse vector")
	}
	if len(store.lastVec) == 0 {
		t.Fatal("expected a dense vector")
	}
}

// ---------------------------------------------------------------------------
// Filtros de la respuesta
// ---------------------------------------------------------------------------

func TestMinScoreDropsEverythingOnRRFScale(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{hits: []runtime.Hit{hit("a.md", "uno", 0.9, 1)}}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	// El score fusionado es RRF: 1/(60+1) ≈ 0.0164. Un umbral de 0.5 lo descarta todo.
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", MinScore: 0.5, Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 0 {
		t.Fatalf("hits = %d, want 0 (BUG-2: min_score se compara contra el score RRF)", len(resp.Hits))
	}
	// Un umbral por debajo de 1/61 deja pasar el primer resultado.
	resp, err = e.Search(context.Background(), SearchRequest{Query: "q", MinScore: 0.01, Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(resp.Hits))
	}
}

func TestMaxPerFileLimitsHitsPerFile(t *testing.T) {
	cfg := testConfig(t)
	store := &fakeStore{hits: []runtime.Hit{
		hit("a.md", "c1", 0.9, 1),
		hit("a.md", "c2", 0.8, 2),
		hit("a.md", "c3", 0.7, 3),
		hit("b.md", "c4", 0.6, 4),
	}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", MaxPerFile: 1, K: 10, Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 2 {
		t.Fatalf("hits = %d, want 2 (uno por archivo)", len(resp.Hits))
	}
	if resp.Hits[0].Path != "a.md" || resp.Hits[1].Path != "b.md" {
		t.Fatalf("hits = %+v", resp.Hits)
	}
}

func TestSearchCutsAtK(t *testing.T) {
	cfg := testConfig(t)
	store := &fakeStore{hits: []runtime.Hit{
		hit("a.md", "c1", 0.9, 1),
		hit("b.md", "c2", 0.8, 2),
		hit("c.md", "c3", 0.7, 3),
	}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", K: 2, Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 2 {
		t.Fatalf("hits = %d, want 2", len(resp.Hits))
	}
}

// ---------------------------------------------------------------------------
// Rerank
// ---------------------------------------------------------------------------

func TestRerankErrorBecomesAWarning(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return brokenReranker{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "auto"})
	if err != nil {
		t.Fatalf("a broken reranker must degrade, not fail: %v", err)
	}
	if len(resp.Warnings) != 1 {
		t.Fatalf("warnings = %v, want 1", resp.Warnings)
	}
	if len(resp.Hits) != 1 {
		t.Fatalf("hits = %d, want 1 (la búsqueda sigue)", len(resp.Hits))
	}
}

func TestRerankerUnavailableBecomesAWarning(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return nil, errors.New("no instalado") },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "auto"})
	if err != nil {
		t.Fatalf("auto must degrade: %v", err)
	}
	if len(resp.Warnings) != 1 {
		t.Fatalf("warnings = %v, want 1", resp.Warnings)
	}
	if len(resp.Hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(resp.Hits))
	}
	// Con "on" el mismo caso es un error duro (503 en el API).
	if _, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "on"}); !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("error = %v, want ErrModelUnavailable", err)
	}
}

func TestRerankDepthLimitsPassages(t *testing.T) {
	cfg := testConfig(t)
	rr := &countingReranker{}
	store := &fakeStore{hits: []runtime.Hit{
		hit("a.md", "c1", 0.9, 1),
		hit("b.md", "c2", 0.8, 2),
		hit("c.md", "c3", 0.7, 3),
	}}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return rr, nil },
	})
	if _, err := e.Search(context.Background(), SearchRequest{Query: "q", RerankDepth: 2}); err != nil {
		t.Fatal(err)
	}
	if rr.passages != 2 {
		t.Fatalf("passages = %d, want 2", rr.passages)
	}
	// Sin profundidad explícita rerankea todo el set fusionado (BUG-7).
	rr2 := &countingReranker{}
	e2 := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return rr2, nil },
	})
	if _, err := e2.Search(context.Background(), SearchRequest{Query: "q"}); err != nil {
		t.Fatal(err)
	}
	if rr2.passages != 3 {
		t.Fatalf("passages = %d, want 3 (BUG-7: rerankea todo el pool)", rr2.passages)
	}
}

func TestRerankScoreReplacesTheFusedScore(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return &fakeReranker{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 1 {
		t.Fatalf("hits = %d", len(resp.Hits))
	}
	// El score del reranker (1.0 con un solo pasaje) reemplaza al score RRF (~0.0164).
	if resp.Hits[0].Score <= 0.02 {
		t.Fatalf("score = %v, want the reranker score (BUG-2: la escala cambia tras el rerank)", resp.Hits[0].Score)
	}
}

func TestRerankWithMismatchedScoreCountIsSilent(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
		Reranker: func(registry.Model) (Reranker, error) { return shortReranker{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hits) != 1 {
		t.Fatalf("hits = %d", len(resp.Hits))
	}
	// BUG-8: la longitud equivocada se pierde en silencio, sin warning.
	if len(resp.Warnings) != 0 {
		t.Fatalf("warnings = %v, want 0 (BUG-8: el descarte es silencioso)", resp.Warnings)
	}
}

// ---------------------------------------------------------------------------
// Fusión RRF: la fórmula exacta
// ---------------------------------------------------------------------------

func TestFuseHitsUsesReciprocalRankFusion(t *testing.T) {
	targets := []Target{{Name: "a"}}
	ranked := [][]runtime.Hit{{
		testHit("x.md", 0),
		testHit("y.md", 0),
		testHit("z.md", 0),
	}}
	out := fuseHits(targets, ranked)
	if len(out) != 3 {
		t.Fatalf("hits = %d, want 3", len(out))
	}
	want := []float64{1.0 / 61, 1.0 / 62, 1.0 / 63}
	for i, w := range want {
		if out[i].Score != w {
			t.Fatalf("hit %d score = %v, want %v (1/(60+rank+1))", i, out[i].Score, w)
		}
	}
}

func TestFuseHitsDoesNotAccumulateAcrossBases(t *testing.T) {
	// El mismo chunk en dos bases produce dos entradas con el MISMO score:
	// la clave de fusión incluye el DB, así que las contribuciones no se suman.
	targets := []Target{{Name: "a"}, {Name: "b"}}
	ranked := [][]runtime.Hit{
		{testHit("x.md", 0)},
		{testHit("x.md", 0)},
	}
	out := fuseHits(targets, ranked)
	if len(out) != 2 {
		t.Fatalf("hits = %d, want 2 (BUG-1)", len(out))
	}
	if out[0].Score != 1.0/61 || out[1].Score != 1.0/61 {
		t.Fatalf("scores = %v, %v; want 1/61 each (BUG-1: no se acumulan)", out[0].Score, out[1].Score)
	}
	if out[0].DB == out[1].DB {
		t.Fatalf("both hits came from %q", out[0].DB)
	}
}

func TestFuseHitsAccumulatesWithinTheSameBase(t *testing.T) {
	// Dos hits con la misma clave (mismo DB, path y chunk) sí acumulan.
	targets := []Target{{Name: "a"}}
	ranked := [][]runtime.Hit{
		{testHit("x.md", 0), testHit("x.md", 0)},
	}
	out := fuseHits(targets, ranked)
	if len(out) != 1 {
		t.Fatalf("hits = %d, want 1", len(out))
	}
	want := 1.0/61 + 1.0/62
	if math.Abs(out[0].Score-want) > 1e-12 {
		t.Fatalf("score = %v, want %v", out[0].Score, want)
	}
}

func TestFuseHitsKeepsTheChunkIndexInTheKey(t *testing.T) {
	targets := []Target{{Name: "a"}}
	ranked := [][]runtime.Hit{{testHit("x.md", 0), testHit("x.md", 1)}}
	out := fuseHits(targets, ranked)
	if len(out) != 2 {
		t.Fatalf("hits = %d, want 2 (chunk index distinto = resultado distinto)", len(out))
	}
}

// ---------------------------------------------------------------------------
// toHits: conversión de payload
// ---------------------------------------------------------------------------

func TestToHitsConvertsPayloadTypes(t *testing.T) {
	in := []runtime.Hit{
		{Score: 0.5, Payload: map[string]any{
			"path": "a.md", "heading": "H", "text": "T",
			"tokens": int64(12), "chunk_index": int64(3),
		}},
		{Score: 0.4, Payload: map[string]any{
			"path": "b.md", "heading": "H2", "text": "T2",
			"tokens": 7, "chunk_index": 4,
		}},
		{Score: 0.3, Payload: map[string]any{
			"path": "c.md", "heading": "H3", "text": "T3",
			"tokens": 2.9, "chunk_index": 5.9,
		}},
		{Score: 0.2, Payload: map[string]any{
			"path": "d.md", "heading": "H4", "text": "T4",
			"tokens": "nope", "chunk_index": nil,
		}},
	}
	out := toHits(in)
	if len(out) != 4 {
		t.Fatalf("hits = %d, want 4", len(out))
	}
	if out[0].Tokens != 12 || out[0].ChunkIndex != 3 {
		t.Fatalf("int64 payload: %+v", out[0])
	}
	if out[1].Tokens != 7 || out[1].ChunkIndex != 4 {
		t.Fatalf("int payload: %+v", out[1])
	}
	if out[2].Tokens != 2 || out[2].ChunkIndex != 5 {
		t.Fatalf("float64 payload: %+v", out[2])
	}
	// BUG-17: los tipos raros se silencian a cero.
	if out[3].Tokens != 0 || out[3].ChunkIndex != 0 {
		t.Fatalf("unexpected payload: %+v", out[3])
	}
}

func TestToHitsIgnoresMissingPayloadFields(t *testing.T) {
	out := toHits([]runtime.Hit{{Score: 1}})
	if len(out) != 1 {
		t.Fatalf("hits = %d", len(out))
	}
	if out[0].Path != "" || out[0].Heading != "" || out[0].Text != "" {
		t.Fatalf("expected empty strings, got %+v", out[0])
	}
	if out[0].Tokens != 0 || out[0].ChunkIndex != 0 {
		t.Fatalf("expected zeros, got %+v", out[0])
	}
}

// ---------------------------------------------------------------------------
// Etiquetas de la respuesta
// ---------------------------------------------------------------------------

func TestSearchResponseLabelsForOneAndManyTargets(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{hits: []runtime.Hit{hit("a.md", "x", 0.9, 1)}}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	resp, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.DB != "default" || resp.Collection != "c" || resp.Model != "embed" {
		t.Fatalf("labels = %q/%q/%q", resp.DB, resp.Collection, resp.Model)
	}

	// Con dos bases las etiquetas son agregadas.
	src := t.TempDir()
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	for _, name := range []string{"uno", "dos"} {
		dir := filepath.Join(src, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Create(dbpkg.Meta{Name: name, Source: dir, Model: "embed", Dims: 2}); err != nil {
			t.Fatal(err)
		}
	}
	resp2, err := e.Search(context.Background(), SearchRequest{Query: "q", DB: "all", Rerank: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if resp2.DB != "all" || resp2.Collection != "all" || resp2.Model != "mixed" {
		t.Fatalf("labels = %q/%q/%q, want all/all/mixed", resp2.DB, resp2.Collection, resp2.Model)
	}
}
