package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/rerank"
	"github.com/Below-Z3R0/argos/internal/service"
	qstore "github.com/Below-Z3R0/argos/internal/store/qdrant"
)

func cmdSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	k := fs.Int("k", 20, "pasajes a devolver")
	dbName := fs.String("db", "", "base a consultar (nombre, a,b, o all)")
	modelFilter := fs.String("model", "", "filtra bases por modelo")
	excludeDB := fs.String("exclude-db", "", "bases a excluir (coma)")
	minScore := fs.Float64("min-score", 0, "descarta resultados por debajo")
	maxPerFile := fs.Int("max-per-file", 2, "máximo de pasajes por archivo")
	rerankMode := fs.String("rerank", "auto", "auto|on|off")
	mode := fs.String("mode", "", "dense|hybrid (default: search.hybrid)")
	rerankDepth := fs.Int("rerank-depth", 0, "candidatos que pasan por el reranker (0 = pool)")
	asJSON := fs.Bool("json", false, "salida JSON")
	explain := fs.Bool("explain", false, "incluye tokens y posición del chunk")
	localOnly := fs.Bool("local", false, "no usar argosd; corre el pipeline local")
	filter := newKVFlag()
	fs.Var(filter, "filter", "filtro payload k=v (repetible)")
	pathPrefix := fs.String("path-prefix", "", "limita a una carpeta del corpus (ej. work, learning/projects)")

	// Accept the query before the flags: `search "x" --db y` is what people
	// type, and the stdlib parser stops at the first positional argument.
	withValue := map[string]bool{
		"-k": true, "--k": true, "--db": true, "--min-score": true,
		"--max-per-file": true, "--rerank": true, "--rerank-depth": true, "--mode": true,
		"--model": true, "--exclude-db": true, "--path-prefix": true, "--filter": true,
	}
	var flagArgs, positional []string
	for i := 0; i < len(args); i++ {
		if withValue[args[i]] && i+1 < len(args) {
			flagArgs = append(flagArgs, args[i], args[i+1])
			i++
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			flagArgs = append(flagArgs, args[i])
			continue
		}
		positional = append(positional, args[i])
	}
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if len(positional) != 1 {
		return fmt.Errorf("%w: search \"consulta\"", errUsage)
	}
	query := positional[0]
	if *mode != "" && *mode != "dense" && *mode != "hybrid" {
		return fmt.Errorf("%w: --mode %q no es dense|hybrid", errUsage, *mode)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	if *minScore > 0 && hybridEnabled(cfg, *mode) {
		fmt.Fprintln(os.Stderr, "aviso: en modo híbrido el score es RRF (~0.0x), no es comparable con coseno; --min-score necesita calibración")
	}
	// Fast path: the resident service already has the models loaded. --local
	// forces the process-local pipeline, which is also the MCP fallback path.
	filters := filter.Map()
	if p := strings.Trim(*pathPrefix, "/"); p != "" {
		if filters == nil {
			filters = map[string]string{}
		}
		// "dirs" holds every ancestor folder of a chunk, so one exact match
		// restricts the search to that subtree.
		filters["dirs"] = p
	}
	if !*localOnly && cfg.Service.URL != "" {
		if done, err := searchViaService(cfg, *dbName, *modelFilter, *excludeDB, query, *k, *maxPerFile, *minScore, *rerankMode, *mode, *rerankDepth, *asJSON, *explain, filters); done {
			return err
		}
	}
	return localEngineSearch(cfg, *dbName, *modelFilter, *excludeDB, query, *k, *maxPerFile,
		*minScore, *rerankMode, *mode, *rerankDepth, *asJSON, *explain, filters)
}

// hybridEnabled resolves the per-command override against the config.
func hybridEnabled(cfg config.Config, mode string) bool {
	switch mode {
	case "dense":
		return false
	case "hybrid":
		return true
	default:
		return cfg.Search.Hybrid
	}
}

// --- search ----------------------------------------------------------------

// localEngineSearch runs the multi-base selector without argosd. It uses the
// same engine as the daemon, so fusion and filters cannot drift between the
// two paths.
func localEngineSearch(cfg config.Config, db, modelFilter, excludeDB, query string, k, maxPerFile int, minScore float64, rerankMode, mode string, depth int, asJSON, explain bool, filter map[string]string) error {
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL)
	if err != nil {
		return fmt.Errorf("qdrant.url debe ser host:puerto: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return err
	}
	st, err := qstore.NewWithREST(host, port, cfg.Qdrant.RESTURL, cfg.Qdrant.SnapshotsPath)
	if err != nil {
		return err
	}
	defer st.Close()

	modelStore := models.New(filepath.Join(cfg.Paths.Home, "models"))
	lib := ortLib(cfg)
	factories := service.Factories{
		Embedder: func(m registry.Model, dims int) (service.Embedder, error) {
			dir, err := modelStore.Dir(m.Task, m.ID)
			if err != nil {
				return nil, err
			}
			if _, ok := modelStore.Status(m.Task, m.ID); !ok {
				return nil, fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
			}
			return embed.NewORT(embed.ORTOptions{
				ModelPath:     filepath.Join(dir, "model.onnx"),
				TokenizerPath: filepath.Join(dir, "tokenizer.json"),
				LibraryPath:   lib,
				Name:          m.ID,
				Dims:          dims,
				MaxTokens:     m.Specs.MaxTokens,
				Pooling:       m.Specs.Pooling,
				QueryInstruct: m.QueryInstruction,
				Prefixes:      m.Prefixes,
				Threads:       cfg.Resources.Threads,
				BatchSize:     cfg.Resources.Batch,
				Device:        cfg.Resources.Devices.Embed,
				GPUIndex:      -1,
			})
		},
		Reranker: func(m registry.Model) (service.Reranker, error) {
			dir, err := modelStore.Dir(m.Task, m.ID)
			if err != nil {
				return nil, err
			}
			if _, ok := modelStore.Status(m.Task, m.ID); !ok {
				return nil, fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
			}
			return rerank.New(rerank.Options{
				ModelPath:     filepath.Join(dir, "model.onnx"),
				TokenizerPath: filepath.Join(dir, "tokenizer.json"),
				LibraryPath:   lib,
				Device:        cfg.Resources.Devices.Rerank,
				GPUIndex:      -1,
				Threads:       cfg.Resources.Threads,
				Format:        m.RerankFormat,
				Instruction:   m.QueryInstruction,
			})
		},
	}
	eng := service.New(cfg, cat, st, factories)
	defer eng.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	resp, err := eng.Search(ctx, service.SearchRequest{
		Query: query, DB: db, Model: modelFilter, ExcludeDBs: splitList(excludeDB),
		K: k, MaxPerFile: maxPerFile, MinScore: minScore,
		Rerank: rerankMode, Mode: mode, RerankDepth: depth, Filter: filter,
	})
	if err != nil {
		return err
	}
	if asJSON {
		data, err := json.MarshalIndent(resp, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	showDB := resp.DB == "all"
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	switch {
	case explain && showDB:
		fmt.Fprintln(w, "SCORE\tDB\tTOKENS\tCHUNK\tARCHIVO\tSECCIÓN")
	case explain:
		fmt.Fprintln(w, "SCORE\tTOKENS\tCHUNK\tARCHIVO\tSECCIÓN")
	case showDB:
		fmt.Fprintln(w, "SCORE\tDB\tARCHIVO\tSECCIÓN")
	default:
		fmt.Fprintln(w, "SCORE\tARCHIVO\tSECCIÓN")
	}
	for _, h := range resp.Hits {
		switch {
		case explain && showDB:
			fmt.Fprintf(w, "%.3f\t%s\t%d\t%d\t%s\t%s\n", h.Score, h.DB, h.Tokens, h.ChunkIndex, h.Path, truncate(h.Heading, 70))
		case explain:
			fmt.Fprintf(w, "%.3f\t%d\t%d\t%s\t%s\n", h.Score, h.Tokens, h.ChunkIndex, h.Path, truncate(h.Heading, 70))
		case showDB:
			fmt.Fprintf(w, "%.3f\t%s\t%s\t%s\n", h.Score, h.DB, h.Path, truncate(h.Heading, 70))
		default:
			fmt.Fprintf(w, "%.3f\t%s\t%s\n", h.Score, h.Path, truncate(h.Heading, 70))
		}
	}
	w.Flush()
	fmt.Printf("\n%d resultados en %d ms (%s, %s)\n", len(resp.Hits), resp.ElapsedMS, resp.Collection, resp.Mode)
	return nil
}

// searchViaService calls argosd. It returns done=false to fall back to the
// local pipeline when the service is not running.
func searchViaService(cfg config.Config, db, modelFilter, excludeDB, query string, k, maxPerFile int, minScore float64, rerank, mode string, depth int, asJSON, explain bool, filter map[string]string) (bool, error) {
	payload, err := json.Marshal(map[string]any{
		"query": query, "db": db, "model": modelFilter, "exclude_dbs": splitList(excludeDB),
		"k": k, "max_per_file": maxPerFile,
		"min_score": minScore, "rerank": rerank, "mode": mode, "rerank_depth": depth,
		"filter": filter,
	})
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(cfg.Service.URL, "/")+"/v1/search", strings.NewReader(string(payload)))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, nil // service down: local fallback
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return true, fmt.Errorf("argosd: %s", strings.TrimSpace(string(raw)))
	}
	if asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
		return true, nil
	}
	var out struct {
		DB         string   `json:"db"`
		Collection string   `json:"collection"`
		Mode       string   `json:"mode"`
		ElapsedMS  int64    `json:"elapsed_ms"`
		Warnings   []string `json:"warnings"`
		Hits       []struct {
			DB         string  `json:"db"`
			Path       string  `json:"path"`
			Heading    string  `json:"heading"`
			Score      float64 `json:"score"`
			Tokens     int     `json:"tokens"`
			ChunkIndex int     `json:"chunk_index"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return false, nil
	}
	for _, w := range out.Warnings {
		fmt.Fprintln(os.Stderr, "aviso:", w)
	}
	showDB := out.DB == "all"
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	switch {
	case explain && showDB:
		fmt.Fprintln(w, "SCORE	DB	TOKENS	CHUNK	ARCHIVO	SECCIÓN")
	case explain:
		fmt.Fprintln(w, "SCORE	TOKENS	CHUNK	ARCHIVO	SECCIÓN")
	case showDB:
		fmt.Fprintln(w, "SCORE	DB	ARCHIVO	SECCIÓN")
	default:
		fmt.Fprintln(w, "SCORE	ARCHIVO	SECCIÓN")
	}
	for _, h := range out.Hits {
		switch {
		case explain && showDB:
			fmt.Fprintf(w, "%.3f	%s	%d	%d	%s	%s\n", h.Score, h.DB, h.Tokens, h.ChunkIndex, h.Path, truncate(h.Heading, 70))
		case explain:
			fmt.Fprintf(w, "%.3f	%d	%d	%s	%s\n", h.Score, h.Tokens, h.ChunkIndex, h.Path, truncate(h.Heading, 70))
		case showDB:
			fmt.Fprintf(w, "%.3f	%s	%s	%s\n", h.Score, h.DB, h.Path, truncate(h.Heading, 70))
		default:
			fmt.Fprintf(w, "%.3f	%s	%s\n", h.Score, h.Path, truncate(h.Heading, 70))
		}
	}
	w.Flush()
	fmt.Printf("\n%d resultados en %d ms (%s, %s, argosd)\n", len(out.Hits), out.ElapsedMS, out.Collection, out.Mode)
	return true, nil
}
