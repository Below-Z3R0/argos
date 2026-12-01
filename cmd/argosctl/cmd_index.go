package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/chunk"
	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/ingest"
	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/parse"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/vault"
	"github.com/Below-Z3R0/argos/internal/wiring"
	"github.com/daulet/tokenizers"
	"github.com/google/uuid"
)

func cmdIndex(args []string) error {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "solo muestra qué archivos entrarían")
	full := fs.Bool("full", false, "ignora el manifiesto y re-embebe todo")
	withChunks := fs.Bool("chunks", false, "parsea y chunkea para contar (requiere el tokenizer del modelo)")
	maxTokens := fs.Int("max-tokens", 0, "tamaño máximo de chunk (default: config)")
	minTokens := fs.Int("min-tokens", 0, "fusiona chunks menores a esto (default: config)")
	overlap := fs.Int("overlap", -1, "solape en tokens (default: config)")
	limit := fs.Int("limit", 0, "procesa solo los primeros N archivos (para probar)")
	dbName := fs.String("db", "", "base a indexar (por defecto, la config)")
	pathFilter := fs.String("path", "", "indexa solo este archivo o carpeta")
	include := fs.String("include", "", "extensiones a incluir (coma): .md,.pdf")
	exclude := fs.String("exclude", "", "extensiones a excluir (coma): .png")
	excludeDirs := fs.String("exclude-dir", "", "directorios a saltear (coma)")
	pauseAtPct := fs.Int("pause-at-pct", -1, "frena la admisión de archivos al pasar este % de RAM (0 lo desactiva)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pauseAtPct < -1 || *pauseAtPct > 100 {
		return fmt.Errorf("%w: --pause-at-pct tiene que estar entre 0 y 100", errUsage)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	// The flag wins over the config for this run only.
	cfg.Resources.PauseAtPct = pauseAtPctFor(cfg.Resources.PauseAtPct, *pauseAtPct)
	if *dbName == "all" {
		mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
		list, err := mgr.List()
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return fmt.Errorf("no hay bases registradas")
		}
		for _, meta := range list {
			// A base named "all" would send this loop back into the branch it
			// came from: the name is the recursion keyword, not a base.
			if meta.Name == "all" {
				return fmt.Errorf("la base %q usa el nombre reservado de la recursión; renombrala antes de indexar con --db all", meta.Name)
			}
			fmt.Printf("\n== %s ==\n", meta.Name)
			if err := cmdIndex(rewriteDBArg(args, meta.Name)); err != nil {
				return fmt.Errorf("%s: %w", meta.Name, err)
			}
		}
		return nil
	}
	manifestPath := ""
	// Los dims de la base: el pipeline los valida contra los del modelo.
	baseDims := 0
	if *dbName != "" {
		mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
		meta, err := mgr.Get(*dbName)
		if err != nil {
			return err
		}
		cfg.Paths.Vault = meta.Source
		cfg.Index.Collection = meta.Collection
		cfg.Index.Dims = meta.Dims
		cfg.Index.Quantization = meta.Quantization
		cfg.Defaults.Embedding = meta.Model
		baseDims = meta.Dims
		manifestPath = mgr.ManifestPath(meta.Name)
	}
	opts := vault.Options{
		Include:     cfg.Filters.Include,
		Exclude:     cfg.Filters.Exclude,
		ExcludeDirs: cfg.Filters.ExcludeDirs,
	}
	if *include != "" {
		opts.Include = splitList(*include)
	}
	if *exclude != "" {
		opts.Exclude = splitList(*exclude)
	}
	if *excludeDirs != "" {
		opts.ExcludeDirs = splitList(*excludeDirs)
	}

	// A list that is not the whole corpus cannot be compared against the
	// manifest: everything missing from it is still on disk. The prune would
	// delete it from the index for good (BUG-12).
	partial := false

	// The walk has to say what it could not read: a list that is missing
	// files that are still on disk is not the corpus, and the prune would
	// delete them from the index (HIGH, `internal/vault/bugs.md`).
	res, err := vault.WalkChecked(cfg.Paths.Vault, opts)
	if err != nil {
		return err
	}
	files := res.Files
	if res.Partial() {
		partial = true
		fmt.Fprintf(os.Stderr, "aviso: %d entrada(s) del vault no se pudieron leer; el prune se omite\n", len(res.Skipped))
		for _, s := range res.Skipped {
			fmt.Fprintf(os.Stderr, "  %s: %v\n", s.Path, s.Err)
		}
	}
	if *pathFilter != "" {
		files = filterByPath(files, *pathFilter)
		partial = true
		if len(files) == 0 {
			return fmt.Errorf("no hay archivos que coincidan con %s", *pathFilter)
		}
	}
	if *limit > 0 && *limit < len(files) {
		files = files[:*limit]
		partial = true
	}
	// A filter that differs from the config's changes which files the corpus
	// holds: the ones it leaves out are still on disk.
	if !sameList(opts.Include, cfg.Filters.Include) ||
		!sameList(opts.Exclude, cfg.Filters.Exclude) ||
		!sameList(opts.ExcludeDirs, cfg.Filters.ExcludeDirs) {
		partial = true
	}
	// The result the indexer gets: the files that survived the filters, plus
	// the entries the walk could not read. The prune needs both.
	walked := vault.WalkResult{Files: files, Skipped: res.Skipped}
	summary := vault.Summarize(files)

	fmt.Printf("vault    %s\n", cfg.Paths.Vault)
	fmt.Printf("incluye  %s\n", joinOr(opts.Include, "todo"))
	if len(opts.Exclude) > 0 {
		fmt.Printf("excluye  %s\n", strings.Join(opts.Exclude, ", "))
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "\nTIPO\tARCHIVOS\tTAMAÑO")
	exts := make([]string, 0, len(summary.ByExt))
	for ext := range summary.ByExt {
		exts = append(exts, ext)
	}
	sort.Strings(exts)
	for _, ext := range exts {
		st := summary.ByExt[ext]
		fmt.Fprintf(w, "%s\t%d\t%.1f MB\n", ext, st.Files, float64(st.Bytes)/(1<<20))
	}
	fmt.Fprintf(w, "total\t%d\t%.1f MB\n", summary.Total, float64(summary.Bytes)/(1<<20))
	w.Flush()

	chunkCfg := cfg.Chunking
	if *maxTokens > 0 {
		chunkCfg.MaxTokens = *maxTokens
	}
	if *minTokens > 0 {
		chunkCfg.MinTokens = *minTokens
	}
	if *overlap >= 0 {
		chunkCfg.Overlap = *overlap
	}

	if *withChunks {
		stats, err := chunkStats(cfg, files, chunkCfg)
		if err != nil {
			return err
		}
		fmt.Printf("\nchunks   %d (%.0f tokens promedio, %d tokens totales)\n",
			stats.Chunks, stats.AvgTokens, stats.Tokens)
		// Time scales with tokens, not chunks: 738 ms for 512 tokens after
		// pruning the KV outputs, and 128 ms for 512 with e5-base. Per-chunk
		// overhead is small and constant, so the token rate is the stable
		// estimate.
		fmt.Printf("estimado %.1f h con qwen3-embed-0.6b · %.1f h con e5-base (por tokens, medido)\n",
			float64(stats.Tokens)*1.44/3.6e6, float64(stats.Tokens)*0.25/3.6e6)
		if stats.Failed > 0 {
			fmt.Printf("archivos con error de parseo: %d\n", stats.Failed)
		}
	}

	if *dry {
		return nil
	}
	if *dbName == "" && cfg.Index.Collection == "" {
		// Indexar sin base usa la colección de la config. Si no hay
		// ninguna, no hay destino: indexar a una colección vacía
		// escribiría en un sitio que nadie busca.
		return fmt.Errorf("no hay colección configurada; usá --db <base> o poné index.collection en la configuración")
	}
	return runIndex(cfg, walked, chunkCfg, *full, manifestPath, partial, baseDims)
}

// pauseAtPctFor resolves the threshold of the RSS guardian of a run.
//
// The flag wins over the config: -1 keeps the configured value, 0 disables
// the guardian and 1..100 overrides it for this run only.
func pauseAtPctFor(configured, flag int) int {
	if flag < 0 {
		return configured
	}
	return flag
}

// runIndex wires the real pipeline: model, Qdrant, manifest and ingest.
func runIndex(cfg config.Config, walked vault.WalkResult, chunkCfg config.Chunking, full bool, manifestPath string, partial bool, baseDims int) error {
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	m, err := cat.Get(cfg.Defaults.Embedding)
	if err != nil {
		return err
	}
	modelStore := wiring.OpenModels(cfg)
	dir, err := modelStore.Dir(m.Task, m.ID)
	if err != nil {
		return err
	}
	if _, ok := modelStore.Status(m.Task, m.ID); !ok {
		return fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
	}

	warnTruncation(m, cfg.Index.Dims)
	emb, err := embed.NewORT(embed.ORTOptions{
		ModelPath:     filepath.Join(dir, "model.onnx"),
		TokenizerPath: filepath.Join(dir, "tokenizer.json"),
		LibraryPath:   ortLib(cfg),
		Name:          m.ID,
		Dims:          effectiveDims(m, cfg.Index.Dims),
		MaxTokens:     m.Specs.MaxTokens,
		Pooling:       m.Specs.Pooling,
		QueryInstruct: m.QueryInstruction,
		Prefixes:      m.Prefixes,
		Threads:       cfg.Resources.Threads,
		BatchSize:     cfg.Resources.Batch,
		Device:        cfg.Resources.Devices.Embed,
		GPUIndex:      -1,
		CPUArena:      cfg.Resources.CpuArena,
	})
	if err != nil {
		return err
	}
	defer emb.Close()

	counter := func(text string) int {
		if n := emb.CountTokens(text); n > 0 {
			return n
		}
		return len(strings.Fields(text))
	}

	st, err := wiring.OpenStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := os.MkdirAll(filepath.Join(cfg.Paths.Home, "data"), 0o755); err != nil {
		return err
	}
	if manifestPath == "" {
		manifestPath = filepath.Join(cfg.Paths.Home, "data", safeName(cfg.Index.Collection), "manifest.db")
	}
	man, err := manifest.Open(manifestPath)
	if err != nil {
		return err
	}
	defer man.Close()

	splitter := chunk.Splitter{
		Counter:   counter,
		MaxTokens: chunkCfg.MaxTokens,
		MinTokens: chunkCfg.MinTokens,
		Overlap:   chunkCfg.Overlap,
		Namespace: uuid.NameSpaceURL,
	}

	last := time.Now()
	stats, err := ingest.RunWalk(
		context.Background(), walked, parse.DefaultRegistry(), splitter, emb, st, man,
		ingest.Options{
			Collection:   cfg.Index.Collection,
			Model:        m.ID,
			Quantization: cfg.Index.Quantization,
			Full:         full,
			// La medida de la base: el pipeline la contrasta con la del
			// modelo antes de escribir un solo punto.
			Dims: baseDims,
			// A partial list is not the corpus: the prune would delete
			// everything it does not contain (BUG-12).
			Partial:    partial,
			LayoutURL:  cfg.Layout.URL,
			LayoutMode: cfg.Layout.Mode,
			// The upsert batch comes from the config (index.upsert_batch).
			// It is not resources.batch: that one is the embedder's.
			BatchSize: cfg.Index.UpsertBatchOrDefault(),
			// The guardian of RSS: the run stops admitting files when the
			// memory of the process passes this percentage of the total RAM.
			PauseAtPct: cfg.Resources.PauseAtPct,
			Progress: func(ev ingest.Event) {
				if time.Since(last) < 2*time.Second && ev.Current != ev.Total {
					return
				}
				fmt.Printf("\r[%d/%d] %d chunks · %d vectores nuevos · %d reusados",
					ev.Current, ev.Total, ev.Chunks, ev.Embed, ev.Reused)
				last = time.Now()
			},
		})
	if err != nil {
		return err
	}
	fmt.Printf("\nindexado: %d nuevos, %d actualizados, %d sin cambios, %d borrados\n",
		stats.Added, stats.Updated, stats.Skipped, stats.Removed)
	fmt.Printf("chunks %d · vectores nuevos %d · reusados %d · errores %d\n",
		stats.Chunks, stats.Embed, stats.Reused, len(stats.Errors))
	for i, e := range stats.Errors {
		if i == 5 {
			fmt.Println("  …")
			break
		}
		fmt.Println("  error:", e)
	}
	if len(stats.Errors) > 0 {
		return fmt.Errorf("%d archivos fallaron", len(stats.Errors))
	}
	return nil
}

// --- index -----------------------------------------------------------------

type chunkSummary struct {
	Chunks    int
	Tokens    int
	AvgTokens float64
	Failed    int
}

// chunkStats parses and chunks the selected files with the real tokenizer of
// the default embedding model, so the numbers match what indexing would do.
func chunkStats(cfg config.Config, files []vault.File, chunkCfg config.Chunking) (chunkSummary, error) {
	cat, err := registry.LoadEffective()
	if err != nil {
		return chunkSummary{}, err
	}
	m, err := cat.Get(cfg.Defaults.Embedding)
	if err != nil {
		return chunkSummary{}, err
	}
	store := wiring.OpenModels(cfg)
	dir, err := store.Dir(m.Task, m.ID)
	if err != nil {
		return chunkSummary{}, err
	}
	tk, err := tokenizers.FromFile(filepath.Join(dir, "tokenizer.json"))
	if err != nil {
		return chunkSummary{}, fmt.Errorf("tokenizer de %s: %w (¿models install?)", m.ID, err)
	}
	defer tk.Close()

	counter := func(text string) int {
		enc, err := tk.EncodeWithOptionsErr(text, true)
		if err != nil {
			return len(strings.Fields(text))
		}
		return len(enc.IDs)
	}
	splitter := chunk.Splitter{
		Counter:   counter,
		MaxTokens: chunkCfg.MaxTokens,
		MinTokens: chunkCfg.MinTokens,
		Overlap:   chunkCfg.Overlap,
		Namespace: uuid.NameSpaceURL,
	}

	reg := parse.DefaultRegistry()
	var out chunkSummary
	ctx := context.Background()
	for _, f := range files {
		if _, ok := reg.Lookup(f.Path); !ok {
			continue
		}
		doc, err := reg.Parse(ctx, f.Path, f.Rel)
		if err != nil {
			out.Failed++
			continue
		}
		chunks := splitter.Split(doc)
		out.Chunks += len(chunks)
		for _, c := range chunks {
			out.Tokens += c.Tokens
		}
	}
	if out.Chunks > 0 {
		out.AvgTokens = float64(out.Tokens) / float64(out.Chunks)
	}
	return out, nil
}
