// Package service implements the long-running Argos engine.
//
// This is the piece that was missing: the CLI loads the model on every command,
// which is fine for administration and terrible for search. The engine keeps
// one embedder and one reranker per (model, dims) alive, so a request only pays
// the inference cost.
package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/resources"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/sparse"
)

// Errors the HTTP layer maps to status codes. Everything else is a 500.
var (
	ErrInvalidRequest   = errors.New("invalid request")
	ErrModelUnavailable = errors.New("model unavailable")
	ErrStoreUnavailable = errors.New("store unavailable")
	// ErrCollectionNotFound marks a collection that is not in the store.
	// It is a 404 and not a 503: reintentar no la hace aparecer, y el
	// que tiene que cambiar algo es el que pide la búsqueda.
	ErrCollectionNotFound = errors.New("collection not found")
	// ErrInsufficientRAM marks a load refused by the RAM guard. It is a
	// distinct sentinel so a caller can tell "this machine has no room" from
	// "the model is broken"; it still satisfies errors.Is(err,
	// ErrModelUnavailable) so the HTTP layer keeps answering 503 without
	// knowing about it.
	ErrInsufficientRAM = errors.New("insufficient ram")
)

const ramHeadroomMB = 256

// Embedder is the subset of the embedding model the engine uses.
type Embedder interface {
	EmbedQuery(ctx context.Context, text string) ([]float32, error)
	Dim() int
	Provider() string
}

// Store searches a collection.
type Store interface {
	Search(ctx context.Context, collection string, vector []float32, limit int, filter map[string]string) ([]runtime.Hit, error)
	SearchHybrid(ctx context.Context, collection string, dense []float32, sparseIdx []uint32, sparseVal []float32, limit int, filter map[string]string) ([]runtime.Hit, error)
	Health(ctx context.Context) error
	// CollectionExists is the preflight: it says whether a collection is
	// there. The engine asks before it loads a model, so a missing
	// collection is not masked by a RAM error.
	CollectionExists(ctx context.Context, collection string) (bool, error)
}

// CollectionNotFoundError names the collection that is missing and says what
// to do about it. It is a distinct type and not only a message: the API maps
// it to 404 and the CLI shows it as it is.
type CollectionNotFoundError struct {
	Collection string
}

// Error is the message the user reads: the name of the collection and the
// two ways out.
func (e *CollectionNotFoundError) Error() string {
	return fmt.Sprintf("la colección %q no existe; creá una base o cambiá index.collection", e.Collection)
}

// Is makes errors.Is(err, ErrCollectionNotFound) true.
func (e *CollectionNotFoundError) Is(target error) bool { return target == ErrCollectionNotFound }

// Reranker scores query/passage pairs.
type Reranker interface {
	Score(ctx context.Context, query string, passages []string) ([]float32, error)
	Provider() string
}

// Factories build the heavy objects. Tests inject fakes; main injects ONNX.
type Factories struct {
	Embedder func(model registry.Model, dims int) (Embedder, error)
	Reranker func(model registry.Model) (Reranker, error)
}

// SearchRequest is the HTTP contract.
type SearchRequest struct {
	Query       string            `json:"query"`
	DB          string            `json:"db,omitempty"`
	DBs         []string          `json:"dbs,omitempty"`
	Model       string            `json:"model,omitempty"`
	ExcludeDBs  []string          `json:"exclude_dbs,omitempty"`
	K           int               `json:"k,omitempty"`
	MaxPerFile  int               `json:"max_per_file,omitempty"`
	MinScore    float64           `json:"min_score,omitempty"`
	Rerank      string            `json:"rerank,omitempty"` // auto | on | off
	Mode        string            `json:"mode,omitempty"`   // dense | hybrid (empty = config)
	RerankDepth int               `json:"rerank_depth,omitempty"`
	Filter      map[string]string `json:"filter,omitempty"`
}

// Hit is one result returned to the client.
type Hit struct {
	DB         string  `json:"db,omitempty"`
	Path       string  `json:"path"`
	Heading    string  `json:"heading"`
	Text       string  `json:"text"`
	Score      float64 `json:"score"`
	Tokens     int     `json:"tokens"`
	ChunkIndex int     `json:"chunk_index"`
}

// SearchResponse is the HTTP response.
type SearchResponse struct {
	Query      string   `json:"query"`
	DB         string   `json:"db"`
	Collection string   `json:"collection"`
	Model      string   `json:"model"`
	Mode       string   `json:"mode"`
	ElapsedMS  int64    `json:"elapsed_ms"`
	Hits       []Hit    `json:"hits"`
	Warnings   []string `json:"warnings,omitempty"`
}

// Target is the resolved base for a request.
type Target struct {
	Name       string
	Collection string
	ModelID    string
	Dims       int
}

// Engine holds the loaded models.
type Engine struct {
	cfg     config.Config
	catalog *registry.Catalog
	store   Store
	fact    Factories
	dbs     *dbpkg.Manager

	mu        sync.Mutex
	embedders map[string]Embedder
	rerankers map[string]Reranker
	states    map[string]*ModelStatus
	metrics   *runtime.Registry
	// loadLocks deduplicates concurrent loads of the same model without
	// holding e.mu during the expensive ONNX session creation.
	loadLocks map[string]*sync.Mutex
	// ramAvailable is injectable for tests; nil means read the host.
	ramAvailable func() int
	// use keeps a search from running while a model is being unloaded.
	use sync.RWMutex
}

// ModelStatus is the lifecycle of one model inside the service.
type ModelStatus struct {
	Key      string `json:"key"`
	State    string `json:"state"` // not_loaded | loading | ready | error
	Provider string `json:"provider,omitempty"`
	Error    string `json:"error,omitempty"`
	LoadMS   int64  `json:"load_ms,omitempty"`
	// RSSMB is how much the process grew while the model loaded. It is an
	// estimate: the whole process is measured, not the model. -1 is unknown.
	RSSMB int `json:"rss_mb"`
}

// New creates an engine.
func New(cfg config.Config, catalog *registry.Catalog, store Store, fact Factories) *Engine {
	return &Engine{
		cfg:          cfg,
		catalog:      catalog,
		store:        store,
		fact:         fact,
		dbs:          dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs")),
		embedders:    map[string]Embedder{},
		rerankers:    map[string]Reranker{},
		states:       map[string]*ModelStatus{},
		loadLocks:    map[string]*sync.Mutex{},
		metrics:      runtime.New(),
		ramAvailable: resources.AvailableRAMMB,
	}
}

// Resolve maps a base name (or "" for the config default) to its target.
func (e *Engine) Resolve(name string) (Target, error) {
	if name == "" {
		// Without a collection there is nothing to search: the config
		// says which collection the search without a base uses, and an
		// empty one is a configuration that was never made.
		if e.cfg.Index.Collection == "" {
			return Target{}, fmt.Errorf("%w: no hay colección configurada; creá una base (argosctl db create) o poné index.collection en la configuración", ErrInvalidRequest)
		}
		modelID := e.cfg.Defaults.Embedding
		m, err := e.catalog.Get(modelID)
		if err != nil {
			// BUG-11: el modelo configurado por defecto no esta en el
			// catalogo. Reintentar no lo va a cargar: es un pedido
			// invalido (400), no una indisponibilidad (503).
			return Target{}, fmt.Errorf("%w: el modelo %q no esta en el catalogo", ErrInvalidRequest, modelID)
		}
		dims := e.cfg.Index.Dims
		if dims == 0 {
			dims = m.EffectiveDims()
		}
		return Target{Name: "default", Collection: e.cfg.Index.Collection, ModelID: modelID, Dims: dims}, nil
	}
	meta, err := e.dbs.Get(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// BUG-5: sin centinela el API respondia 500 por un nombre mal
			// escrito: una base que no existe es un pedido invalido.
			return Target{}, fmt.Errorf("%w: la base %q no existe", ErrInvalidRequest, name)
		}
		return Target{}, err
	}
	return Target{Name: meta.Name, Collection: meta.Collection, ModelID: meta.Model, Dims: meta.Dims}, nil
}

// targets resolves the selector: one base, a comma list, all bases, and the
// optional model/exclude filters. A plain DB keeps the historical behavior.
func (e *Engine) targets(req SearchRequest) ([]Target, error) {
	selectAll := req.DB == "all"
	names := make([]string, 0)
	if req.DB != "" && req.DB != "all" {
		for _, n := range strings.Split(req.DB, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	names = append(names, req.DBs...)
	if !selectAll && len(names) == 0 && req.Model == "" && len(req.ExcludeDBs) == 0 {
		target, err := e.Resolve("")
		if err != nil {
			return nil, err
		}
		return []Target{target}, nil
	}
	if len(names) == 1 && !selectAll && req.Model == "" && len(req.ExcludeDBs) == 0 {
		target, err := e.Resolve(names[0])
		if err != nil {
			return nil, err
		}
		return []Target{target}, nil
	}
	list, err := e.dbs.List()
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("no hay bases registradas")
	}
	wanted := map[string]bool{}
	for _, n := range names {
		wanted[n] = true
	}
	excluded := map[string]bool{}
	for _, n := range req.ExcludeDBs {
		excluded[strings.TrimSpace(n)] = true
	}
	targets := make([]Target, 0, len(list))
	for _, meta := range list {
		if len(wanted) > 0 && !wanted[meta.Name] {
			continue
		}
		if req.Model != "" && req.Model != "all" && meta.Model != req.Model {
			continue
		}
		if excluded[meta.Name] {
			continue
		}
		targets = append(targets, Target{Name: meta.Name, Collection: meta.Collection, ModelID: meta.Model, Dims: meta.Dims})
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("%w: ningún target coincide con el selector", ErrInvalidRequest)
	}
	return targets, nil
}

// Search runs a query against a base.
func (e *Engine) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	e.use.RLock()
	defer e.use.RUnlock()
	start := time.Now()
	defer func() {
		e.metrics.Observe("argos_search_seconds", time.Since(start).Seconds(), nil)
	}()
	if strings.TrimSpace(req.Query) == "" {
		return SearchResponse{}, fmt.Errorf("query vacía")
	}
	if req.K <= 0 {
		req.K = 20
	}
	if req.MaxPerFile <= 0 {
		req.MaxPerFile = 2
	}
	if req.Rerank == "" {
		req.Rerank = "auto"
	}
	switch req.Mode {
	case "":
		if !e.cfg.Search.Hybrid {
			req.Mode = "dense"
		} else {
			req.Mode = "hybrid"
		}
	case "dense", "hybrid":
	default:
		return SearchResponse{}, fmt.Errorf("%w: search.mode %q no es dense|hybrid", ErrInvalidRequest, req.Mode)
	}

	pool := req.K * 3
	targets, err := e.targets(req)
	if err != nil {
		return SearchResponse{}, err
	}

	sv := sparse.Encode(req.Query)
	ranked := make([][]runtime.Hit, 0, len(targets))
	queryVectors := map[string][]float32{}
	for _, target := range targets {
		// The collection is checked BEFORE the model is loaded: with the
		// model first, the RAM guard answered "insufficient ram" and the
		// real cause (the collection is not there) never reached the user.
		if err := e.checkCollection(ctx, target.Collection); err != nil {
			return SearchResponse{}, err
		}
		emb, err := e.embedderFor(target)
		if err != nil {
			return SearchResponse{}, err
		}
		vecKey := fmt.Sprintf("%s/%d", target.ModelID, target.Dims)
		vec, ok := queryVectors[vecKey]
		if !ok {
			vec, err = emb.EmbedQuery(ctx, req.Query)
			if err != nil {
				return SearchResponse{}, fmt.Errorf("%w: %v", ErrModelUnavailable, err)
			}
			queryVectors[vecKey] = vec
		}
		var hits []runtime.Hit
		if req.Mode == "dense" {
			hits, err = e.store.Search(ctx, target.Collection, vec, pool, req.Filter)
		} else {
			hits, err = e.store.SearchHybrid(ctx, target.Collection, vec, sv.Indices, sv.Values, pool, req.Filter)
		}
		if err != nil {
			return SearchResponse{}, fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
		}
		ranked = append(ranked, hits)
	}
	results := fuseHits(targets, ranked)
	var warnings []string

	if req.Rerank != "off" {
		rr, rerr := e.rerankerFor()
		if rerr == nil && rr != nil {
			rerankStart := time.Now()
			defer func() {
				e.metrics.Observe("argos_rerank_seconds", time.Since(rerankStart).Seconds(), nil)
			}()
			depth := req.RerankDepth
			if depth <= 0 || depth > len(results) {
				depth = len(results)
			}
			if depth > 0 {
				passages := make([]string, depth)
				for i := 0; i < depth; i++ {
					passages[i] = results[i].Text
				}
				scores, serr := rr.Score(ctx, req.Query, passages)
				if serr == nil && len(scores) == depth {
					for i := 0; i < depth; i++ {
						results[i].Score = float64(scores[i])
					}
					sort.SliceStable(results[:depth], func(i, j int) bool {
						return results[i].Score > results[j].Score
					})
				} else if serr != nil {
					warnings = append(warnings, "reranker: "+serr.Error())
				}
			}
		} else if req.Rerank == "on" {
			return SearchResponse{}, fmt.Errorf("%w: reranker no disponible: %v", ErrModelUnavailable, rerr)
		} else if rerr != nil {
			warnings = append(warnings, "reranker no disponible: "+rerr.Error())
		}
	}

	out := make([]Hit, 0, req.K)
	perFile := map[string]int{}
	for _, r := range results {
		if req.MinScore > 0 && r.Score < req.MinScore {
			continue
		}
		fileKey := r.DB + "|" + r.Path
		if perFile[fileKey] >= req.MaxPerFile {
			continue
		}
		perFile[fileKey]++
		out = append(out, r)
		if len(out) == req.K {
			break
		}
	}

	dbLabel, modelLabel := "all", "mixed"
	if len(targets) == 1 {
		dbLabel, modelLabel = targets[0].Name, targets[0].ModelID
	}
	e.metrics.Inc("argos_search_total", runtime.Labels{"db": dbLabel, "model": modelLabel})
	e.metrics.Add("argos_hits_total", float64(len(out)), nil)
	resp := SearchResponse{Query: req.Query, Mode: req.Mode, ElapsedMS: time.Since(start).Milliseconds(), Hits: out, Warnings: warnings}
	if len(targets) == 1 {
		resp.DB, resp.Collection, resp.Model = targets[0].Name, targets[0].Collection, targets[0].ModelID
	} else {
		resp.DB, resp.Collection, resp.Model = "all", "all", "mixed"
	}
	return resp, nil
}

// checkCollection is the preflight of the search: it asks the store whether
// the collection is there before any model is loaded. A missing collection is
// a 404 with a name and a hint, not a RAM error.
func (e *Engine) checkCollection(ctx context.Context, collection string) error {
	if collection == "" {
		return fmt.Errorf("%w: no hay colección configurada; creá una base o poné index.collection en la configuración", ErrInvalidRequest)
	}
	exists, err := e.store.CollectionExists(ctx, collection)
	if err != nil {
		// The store could not answer: that is a store failure, and it is
		// not the same as "the collection is not there".
		return fmt.Errorf("%w: %v", ErrStoreUnavailable, err)
	}
	if !exists {
		return &CollectionNotFoundError{Collection: collection}
	}
	return nil
}

// fuseHits merges per-database rankings with reciprocal rank fusion. A chunk
// that appears in two bases adds both contributions, which is intentional:
// agreement between independent indexes is a stronger signal.
func fuseHits(targets []Target, ranked [][]runtime.Hit) []Hit {
	type fused struct {
		hit   Hit
		score float64
	}
	merged := map[string]*fused{}
	for i, target := range targets {
		if i >= len(ranked) {
			break
		}
		for rank, h := range toHits(ranked[i]) {
			h.DB = target.Name
			key := h.DB + "|" + h.Path + "|" + fmt.Sprint(h.ChunkIndex)
			contribution := 1.0 / float64(60+rank+1)
			if cur, ok := merged[key]; ok {
				cur.score += contribution
				continue
			}
			merged[key] = &fused{hit: h, score: contribution}
		}
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return merged[keys[i]].score > merged[keys[j]].score })
	out := make([]Hit, 0, len(keys))
	for _, k := range keys {
		h := merged[k].hit
		h.Score = merged[k].score
		out = append(out, h)
	}
	return out
}

// Status describes what is loaded.
type Status struct {
	Collection string        `json:"collection"`
	Model      string        `json:"model"`
	Embedders  []string      `json:"embedders_loaded"`
	Rerankers  []string      `json:"rerankers_loaded"`
	Provider   string        `json:"provider"`
	Models     []ModelStatus `json:"models"`
	Ready      bool          `json:"ready"`
	// Degraded says that the store answers but there is no embedder
	// loaded, so a search has none to use.
	Degraded bool `json:"degraded"`
	// DegradedReason explains the degradation in words.
	DegradedReason string `json:"degraded_reason,omitempty"`
	// Warnings are non-fatal states worth saying out loud. The biggest one
	// today: the same model resident at two dims, paying for two sessions.
	Warnings []string `json:"warnings,omitempty"`
	// RSSMB is the resident memory of the whole process. The models live
	// inside it, so their rss_mb is a part of this number, not an addition.
	RSSMB int `json:"rss_mb"`
}

// Status reports the live state. The health probe runs after releasing the
// lock: a slow Qdrant must not block a model load.
func (e *Engine) Status(ctx context.Context) Status {
	e.mu.Lock()
	st := Status{Collection: e.cfg.Index.Collection, Model: e.cfg.Defaults.Embedding}
	providers := map[string]bool{}
	byModel := map[string][]int{}
	for k, v := range e.embedders {
		st.Embedders = append(st.Embedders, k)
		providers[v.Provider()] = true
		if id, dims, ok := splitEmbedKey(k); ok {
			byModel[id] = append(byModel[id], dims)
		}
	}
	switch len(providers) {
	case 1:
		for provider := range providers {
			st.Provider = provider
		}
	case 0:
		// No embedder loaded yet.
	default:
		// Several models can be resident at once; a single top-level provider
		// would be whichever map entry won the iteration.
		st.Provider = "mixed"
	}
	for k := range e.rerankers {
		st.Rerankers = append(st.Rerankers, k)
	}
	for _, state := range e.states {
		st.Models = append(st.Models, *state)
	}
	e.mu.Unlock()
	sort.Strings(st.Embedders)
	sort.Strings(st.Rerankers)
	sort.Slice(st.Models, func(i, j int) bool { return st.Models[i].Key < st.Models[j].Key })
	for id, dims := range byModel {
		if len(dims) < 2 {
			continue
		}
		sort.Ints(dims)
		parts := make([]string, len(dims))
		for i, d := range dims {
			parts[i] = strconv.Itoa(d)
		}
		st.Warnings = append(st.Warnings, fmt.Sprintf("%s está cargado dos veces: %s (dos sesiones, dos veces los pesos)", id, strings.Join(parts, " y ")))
	}
	sort.Strings(st.Warnings)
	st.Ready = e.store.Health(ctx) == nil
	// The store answers but there is no embedder: a search has none to use.
	if st.Ready && len(st.Embedders) == 0 {
		st.Degraded = true
		st.DegradedReason = "embedder no cargado"
	}
	st.RSSMB = rssMB()
	return st
}

// Load loads one model ahead of time: embed, rerank or all.
func (e *Engine) Load(ctx context.Context, kind string) error {
	e.use.Lock()
	defer e.use.Unlock()
	switch kind {
	case "embed":
		_, err := e.embedderFor(Target{ModelID: e.cfg.Defaults.Embedding, Dims: e.defaultDims()})
		return err
	case "rerank":
		_, err := e.rerankerFor()
		return err
	case "all":
		if _, err := e.embedderFor(Target{ModelID: e.cfg.Defaults.Embedding, Dims: e.defaultDims()}); err != nil {
			return err
		}
		_, err := e.rerankerFor()
		return err
	default:
		return fmt.Errorf("modelo desconocido %q (embed|rerank|all)", kind)
	}
}

// LoadModel preloads one catalogue entry. For embeddings it loads every
// dimension used by a registered base, so a later `search --db` does not pay
// the session cost; without a base it uses the model's effective dimensions.
func (e *Engine) LoadModel(ctx context.Context, id string) error {
	e.use.Lock()
	defer e.use.Unlock()
	m, err := e.catalog.Get(id)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	switch m.Task {
	case registry.TaskEmbedding:
		dims := e.dimsForModel(id, m)
		for _, dim := range dims {
			if _, err := e.embedderFor(Target{ModelID: id, Dims: dim}); err != nil {
				return err
			}
		}
		return nil
	case registry.TaskReranker:
		_, err := e.rerankerForID(id)
		return err
	default:
		return fmt.Errorf("%w: %s no es embedding ni reranker", ErrInvalidRequest, id)
	}
}

// UnloadModel closes only the sessions of one model. It is idempotent when the
// model is not resident.
func (e *Engine) UnloadModel(id string) error {
	e.use.Lock()
	defer e.use.Unlock()
	m, err := e.catalog.Get(id)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if m.Task == registry.TaskEmbedding {
		prefix := "embed:" + id + "/"
		for key, emb := range e.embedders {
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			if c, ok := emb.(interface{ Close() error }); ok {
				_ = c.Close()
			}
			delete(e.embedders, key)
			if st, ok := e.states[key]; ok {
				st.State = "not_loaded"
				st.Provider = ""
				st.LoadMS = 0
			}
		}
	} else {
		key := "rerank:" + id
		if rr, ok := e.rerankers[id]; ok {
			if c, ok := rr.(interface{ Close() error }); ok {
				_ = c.Close()
			}
			delete(e.rerankers, id)
			if st, ok := e.states[key]; ok {
				st.State = "not_loaded"
				st.Provider = ""
				st.LoadMS = 0
			}
		}
	}
	e.metrics.Set("argos_models_loaded", float64(len(e.embedders)), runtime.Labels{"kind": "embed"})
	e.metrics.Set("argos_models_loaded", float64(len(e.rerankers)), runtime.Labels{"kind": "rerank"})
	e.metrics.Inc("argos_model_unload_total", runtime.Labels{"model": id})
	trimHeap()
	return nil
}

func (e *Engine) dimsForModel(id string, m registry.Model) []int {
	seen := map[int]bool{}
	if list, err := e.dbs.List(); err == nil {
		for _, meta := range list {
			if meta.Model == id && meta.Dims > 0 {
				seen[meta.Dims] = true
			}
		}
	}
	if id == e.cfg.Defaults.Embedding {
		if e.cfg.Index.Dims > 0 {
			seen[e.cfg.Index.Dims] = true
		} else if d := m.EffectiveDims(); d > 0 {
			seen[d] = true
		}
	}
	if len(seen) == 0 {
		if d := m.EffectiveDims(); d > 0 {
			seen[d] = true
		}
	}
	out := make([]int, 0, len(seen))
	for d := range seen {
		out = append(out, d)
	}
	sort.Ints(out)
	return out
}

// Unload closes the sessions and frees their memory. A running search finishes
// first: the RWMutex serializes the two.
func (e *Engine) Unload(kind string) {
	e.use.Lock()
	defer e.use.Unlock()

	dropEmbed := kind == "embed" || kind == "all"
	dropRerank := kind == "rerank" || kind == "all"

	e.mu.Lock()
	defer e.mu.Unlock()
	if dropEmbed {
		for key, emb := range e.embedders {
			if c, ok := emb.(interface{ Close() error }); ok {
				_ = c.Close()
			}
			delete(e.embedders, key)
			if st, ok := e.states[key]; ok {
				st.State = "not_loaded"
				st.Provider = ""
				st.LoadMS = 0
			}
		}
	}
	if dropRerank {
		for id, rr := range e.rerankers {
			if c, ok := rr.(interface{ Close() error }); ok {
				_ = c.Close()
			}
			delete(e.rerankers, id)
			key := "rerank:" + id
			if st, ok := e.states[key]; ok {
				st.State = "not_loaded"
				st.Provider = ""
				st.LoadMS = 0
			}
		}
	}
	e.metrics.Set("argos_models_loaded", float64(len(e.embedders)), runtime.Labels{"kind": "embed"})
	e.metrics.Set("argos_models_loaded", float64(len(e.rerankers)), runtime.Labels{"kind": "rerank"})
	e.metrics.Inc("argos_model_unload_total", runtime.Labels{"model": kind})
	trimHeap()
}

// Metrics renders the Prometheus exposition.
func (e *Engine) Metrics() string { return e.metrics.Render() }

// Ready reports whether Qdrant answers.
func (e *Engine) Ready(ctx context.Context) error { return e.store.Health(ctx) }

// Close releases the loaded models.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range e.embedders {
		if c, ok := v.(interface{ Close() error }); ok {
			_ = c.Close()
		}
	}
	for _, v := range e.rerankers {
		if c, ok := v.(interface{ Close() error }); ok {
			_ = c.Close()
		}
	}
	e.embedders = map[string]Embedder{}
	e.rerankers = map[string]Reranker{}
}

func (e *Engine) defaultDims() int {
	if e.cfg.Index.Dims > 0 {
		return e.cfg.Index.Dims
	}
	if m, err := e.catalog.Get(e.cfg.Defaults.Embedding); err == nil {
		return m.EffectiveDims()
	}
	return 0
}

func (e *Engine) embedderFor(t Target) (Embedder, error) {
	key := fmt.Sprintf("embed:%s/%d", t.ModelID, t.Dims)
	e.mu.Lock()
	if emb, ok := e.embedders[key]; ok {
		e.mu.Unlock()
		return emb, nil
	}
	e.mu.Unlock()

	// Slow path: one loader per model/dims. Different models can load
	// concurrently, and Status keeps reporting "loading" while this runs.
	lk := e.loadLockFor(key)
	lk.Lock()
	defer lk.Unlock()

	e.mu.Lock()
	if emb, ok := e.embedders[key]; ok {
		e.mu.Unlock()
		return emb, nil
	}
	state := &ModelStatus{Key: key, State: "loading"}
	e.states[key] = state
	e.mu.Unlock()
	start := time.Now()

	m, err := e.catalog.Get(t.ModelID)
	if err != nil && errors.Is(err, registry.ErrNotFound) {
		// BUG-11: un id que no esta en el catalogo es un pedido invalido
		// (400), no una indisponibilidad temporal (503): reintentar no
		// cambia nada.
		err = fmt.Errorf("%w: el modelo %q no esta en el catalogo", ErrInvalidRequest, t.ModelID)
	}
	if err == nil {
		err = e.checkRAM(m)
	}
	var emb Embedder
	before := rssMB()
	if err == nil {
		emb, err = e.fact.Embedder(m, t.Dims)
		if err == nil && emb == nil {
			err = fmt.Errorf("modelo %s sin fábrica", t.ModelID)
		}
	}

	delta := rssDelta(before, rssMB())
	e.mu.Lock()
	if err == nil {
		e.embedders[key] = emb
		state.State = "ready"
		state.Provider = emb.Provider()
		state.LoadMS = time.Since(start).Milliseconds()
		state.RSSMB = delta
	} else {
		state.State = "error"
		state.Error = err.Error()
	}
	loaded := len(e.embedders)
	e.mu.Unlock()

	if err != nil {
		e.metrics.Inc("argos_model_load_total", runtime.Labels{"model": t.ModelID, "state": "error"})
		if errors.Is(err, ErrInvalidRequest) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrModelUnavailable, err)
	}
	e.metrics.Observe("argos_model_load_seconds", time.Since(start).Seconds(), runtime.Labels{"model": t.ModelID})
	e.metrics.Inc("argos_model_load_total", runtime.Labels{"model": t.ModelID, "state": "ready"})
	e.metrics.Set("argos_models_loaded", float64(loaded), runtime.Labels{"kind": "embed"})
	if delta >= 0 {
		e.metrics.Set("argos_model_rss_mb", float64(delta), runtime.Labels{"model": t.ModelID})
	}
	return emb, nil
}

func (e *Engine) rerankerFor() (Reranker, error) {
	return e.rerankerForID(e.cfg.Defaults.Reranker)
}

func (e *Engine) rerankerForID(id string) (Reranker, error) {
	key := "rerank:" + id
	e.mu.Lock()
	if rr, ok := e.rerankers[id]; ok {
		e.mu.Unlock()
		return rr, nil
	}
	e.mu.Unlock()

	lk := e.loadLockFor(key)
	lk.Lock()
	defer lk.Unlock()

	e.mu.Lock()
	if rr, ok := e.rerankers[id]; ok {
		e.mu.Unlock()
		return rr, nil
	}
	state := &ModelStatus{Key: key, State: "loading"}
	e.states[key] = state
	e.mu.Unlock()
	start := time.Now()

	m, err := e.catalog.Get(id)
	if err != nil && errors.Is(err, registry.ErrNotFound) {
		// BUG-11: mismo criterio que en embedderFor.
		err = fmt.Errorf("%w: el modelo %q no esta en el catalogo", ErrInvalidRequest, id)
	}
	if err == nil {
		err = e.checkRAM(m)
	}
	var rr Reranker
	before := rssMB()
	if err == nil {
		rr, err = e.fact.Reranker(m)
		if err == nil && rr == nil {
			err = fmt.Errorf("reranker %s sin fábrica", id)
		}
	}

	delta := rssDelta(before, rssMB())
	e.mu.Lock()
	if err == nil {
		e.rerankers[id] = rr
		state.State = "ready"
		state.Provider = rr.Provider()
		state.LoadMS = time.Since(start).Milliseconds()
		state.RSSMB = delta
	} else {
		state.State = "error"
		state.Error = err.Error()
	}
	loaded := len(e.rerankers)
	e.mu.Unlock()

	if err != nil {
		e.metrics.Inc("argos_model_load_total", runtime.Labels{"model": id, "state": "error"})
		if errors.Is(err, ErrInvalidRequest) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrModelUnavailable, err)
	}
	e.metrics.Observe("argos_model_load_seconds", time.Since(start).Seconds(), runtime.Labels{"model": id})
	e.metrics.Inc("argos_model_load_total", runtime.Labels{"model": id, "state": "ready"})
	e.metrics.Set("argos_models_loaded", float64(loaded), runtime.Labels{"kind": "rerank"})
	if delta >= 0 {
		e.metrics.Set("argos_model_rss_mb", float64(delta), runtime.Labels{"model": id})
	}
	return rr, nil
}

func (e *Engine) loadLockFor(key string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	lk := e.loadLocks[key]
	if lk == nil {
		lk = &sync.Mutex{}
		e.loadLocks[key] = lk
	}
	return lk
}

func (e *Engine) checkRAM(m registry.Model) error {
	if m.Specs.RAMMB <= 0 {
		return nil
	}
	// -1 (resources.UnknownRAMMB) means "could not measure": fail-open, the
	// load goes through. 0 means the memory is really exhausted, and that
	// blocks. Reading "unknown" as 0 is what disabled the guard exactly when
	// the RAM was gone (BUG-11).
	available := resources.UnknownRAMMB
	if e.ramAvailable != nil {
		available = e.ramAvailable()
	}
	if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
		return fmt.Errorf("%w: RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB",
			ErrInsufficientRAM, m.ID, m.Specs.RAMMB, ramHeadroomMB, available)
	}
	return nil
}

func toHits(in []runtime.Hit) []Hit {
	out := make([]Hit, 0, len(in))
	for _, h := range in {
		out = append(out, Hit{
			Path:       str(h.Payload["path"]),
			Heading:    str(h.Payload["heading"]),
			Text:       str(h.Payload["text"]),
			Score:      float64(h.Score),
			Tokens:     num(h.Payload["tokens"]),
			ChunkIndex: num(h.Payload["chunk_index"]),
		})
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}

// splitEmbedKey splits "embed:<model>/<dims>" into its parts.
func splitEmbedKey(key string) (model string, dims int, ok bool) {
	rest, found := strings.CutPrefix(key, "embed:")
	if !found {
		return "", 0, false
	}
	slash := strings.LastIndexByte(rest, '/')
	if slash <= 0 {
		return "", 0, false
	}
	d, err := strconv.Atoi(rest[slash+1:])
	if err != nil {
		return "", 0, false
	}
	return rest[:slash], d, true
}
