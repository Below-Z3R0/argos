// Command argosctl is the host-side CLI for Argos.
//
// It runs on the machine that owns the corpus: it creates databases, installs
// models, and reads container state. The service itself (argosd) runs in the
// container; this binary talks to it over HTTP.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/rerank"
	"github.com/Below-Z3R0/argos/internal/resources"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/service"
	qstore "github.com/Below-Z3R0/argos/internal/store/qdrant"
	"github.com/Below-Z3R0/argos/internal/vault"
	"gopkg.in/yaml.v3"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "argosctl:", err)
		os.Exit(exitCode(err))
	}
}

func exitCode(err error) int {
	switch {
	case errors.Is(err, errUsage):
		return 1
	case errors.Is(err, registry.ErrNotFound), errors.Is(err, models.ErrNotInstalled):
		return 2
	default:
		return 2
	}
}

var errUsage = errors.New("usage")

// commands maps the first argument to its handler. Aliases share the entry so
// adding a command is one line here and one function, not two edits.
var commands = map[string]func([]string) error{
	"version":    cmdVersion,
	"--version":  cmdVersion,
	"-v":         cmdVersion,
	"help":       cmdHelp,
	"-h":         cmdHelp,
	"--help":     cmdHelp,
	"init":       cmdInit,
	"paths":      cmdPaths,
	"models":     cmdModels,
	"config":     cmdConfig,
	"index":      cmdIndex,
	"db":         cmdDB,
	"search":     cmdSearch,
	"service":    cmdService,
	"snapshot":   cmdSnapshot,
	"completion": cmdCompletion,
	"eval":       cmdEval,
	"doctor":     cmdDoctor,
}

func cmdVersion([]string) error {
	fmt.Println(runtime.String())
	return nil
}

func cmdHelp([]string) error {
	usage()
	return nil
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return errUsage
	}
	cmd, ok := commands[args[0]]
	if !ok {
		usage()
		return fmt.Errorf("%w: unknown command %q", errUsage, args[0])
	}
	return cmd(args[1:])
}

func usage() {
	fmt.Fprint(os.Stderr, `argosctl — control de Argos

Uso:
  argosctl <comando> [flags]

Comandos:
  init        crea la raíz de estado, la config y el .env del stack
  paths       muestra las rutas en uso
  models      lista, instala y elige modelos (list|catalog|show|install|use|remove|verify|sync)
  config      path|list|get|set (rutas, defaults y filtros)
  index       --dry-run: qué archivos entrarían con los filtros actuales
  db          crea y administra bases independientes (create|list|info|rm)
  search      busca en una base (con reranker opcional)
  service     estado y carga/descarga de modelos en argosd (status|load|unload [embed|rerank|all|<modelo>])
  snapshot    crea, lista, borra o restaura snapshots de una base
  completion  script de autocompletado (bash|zsh|fish)
  eval        mide recall@k/MRR contra un set de consultas
  doctor      verifica entorno, rutas y modelos
  version     versión del binario
`)
}

// --- helpers ---------------------------------------------------------------

func loadConfig() (config.Config, string, error) {
	path, err := config.FilePath()
	if err != nil {
		return config.Config{}, "", err
	}
	cfg, err := config.Load(path)
	return cfg, path, err
}

// --- init / paths ----------------------------------------------------------

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	home := fs.String("home", "", "raíz de estado (default: la de la config)")
	vault := fs.String("vault", "", "ruta del corpus")
	noCompose := fs.Bool("no-compose", false, "no escribir el .env del stack")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}
	if *home != "" {
		cfg.Paths.Home = *home
	}
	if *vault != "" {
		cfg.Paths.Vault = *vault
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	for _, sub := range []string{"data", "models", "qdrant", "docling"} {
		if err := os.MkdirAll(filepath.Join(cfg.Paths.Home, sub), 0o755); err != nil {
			return err
		}
	}
	for _, sub := range []string{"embeddings", "rerankers"} {
		if err := os.MkdirAll(filepath.Join(cfg.Paths.Home, "models", sub), 0o755); err != nil {
			return err
		}
	}
	if err := cfg.Save(cfgPath); err != nil {
		return err
	}
	fmt.Printf("config   %s\n", cfgPath)
	fmt.Printf("home     %s\n", cfg.Paths.Home)
	fmt.Printf("vault    %s\n", cfg.Paths.Vault)

	if !*noCompose && cfg.Paths.Compose != "" {
		if err := writeEnv(cfg); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "aviso: no se pudo escribir el .env: %v\n", err)
			}
		} else {
			fmt.Printf("env      %s\n", filepath.Join(cfg.Paths.Compose, ".env"))
		}
	}
	return nil
}

func cmdPaths(args []string) error {
	fs := flag.NewFlagSet("paths", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}
	fmt.Printf("config   %s\n", cfgPath)
	fmt.Printf("home     %s\n", cfg.Paths.Home)
	fmt.Printf("models   %s\n", filepath.Join(cfg.Paths.Home, "models"))
	fmt.Printf("data     %s\n", filepath.Join(cfg.Paths.Home, "data"))
	fmt.Printf("qdrant   %s\n", filepath.Join(cfg.Paths.Home, "qdrant"))
	fmt.Printf("vault    %s\n", cfg.Paths.Vault)
	fmt.Printf("compose  %s\n", cfg.Paths.Compose)
	return nil
}

// --- doctor ----------------------------------------------------------------

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}
	fmt.Printf("config   %s\n", cfgPath)
	ok := true

	if err := cfg.Validate(); err != nil {
		fmt.Printf("config   ✗ %v\n", err)
		ok = false
	} else {
		fmt.Printf("config   ✓ válida\n")
	}

	if err := ensureWritable(cfg.Paths.Home); err != nil {
		fmt.Printf("home     ✗ %v\n", err)
		ok = false
	} else {
		fmt.Printf("home     ✓ %s\n", cfg.Paths.Home)
	}

	if st, err := os.Stat(cfg.Paths.Vault); err != nil {
		fmt.Printf("vault    ✗ %v\n", err)
		ok = false
	} else if !st.IsDir() {
		fmt.Printf("vault    ✗ no es un directorio\n")
		ok = false
	} else {
		fmt.Printf("vault    ✓ %s\n", cfg.Paths.Vault)
	}

	cat, err := registry.LoadEffective()
	if err != nil {
		fmt.Printf("catálogo ✗ %v\n", err)
		ok = false
		return finish(ok)
	}
	store, _, err := newStore()
	if err != nil {
		return err
	}
	for _, task := range []string{registry.TaskEmbedding, registry.TaskReranker} {
		m, err := cat.Default(task)
		if err != nil {
			fmt.Printf("%-8s ✗ %v\n", task, err)
			ok = false
			continue
		}
		if _, installed := store.Status(m.Task, m.ID); installed {
			fmt.Printf("%-8s ✓ %s instalado\n", task, m.ID)
		} else {
			fmt.Printf("%-8s ✗ %s no instalado (argosctl models install %s)\n", task, m.ID, m.ID)
			ok = false
		}
	}

	// Qdrant: reachable and consistent with the configured dimension.
	if host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL); err == nil {
		if port, perr := strconv.Atoi(portStr); perr == nil {
			if st, serr := qstore.NewWithREST(host, port, cfg.Qdrant.RESTURL, cfg.Qdrant.SnapshotsPath); serr == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				dim, derr := st.CollectionDim(ctx, cfg.Index.Collection)
				cancel()
				st.Close()
				switch {
				case derr != nil:
					// A missing collection is normal before the first index.
					fmt.Printf("qdrant   · %s: colección %s todavía no existe\n", cfg.Qdrant.URL, cfg.Index.Collection)
				case cfg.Index.Dims > 0 && dim != cfg.Index.Dims:
					fmt.Printf("qdrant   ✗ %s tiene %d dims y la config %d\n", cfg.Index.Collection, dim, cfg.Index.Dims)
					ok = false
				default:
					fmt.Printf("qdrant   ✓ %s · %s (%d dims, quant %s)\n", cfg.Qdrant.URL, cfg.Index.Collection, dim, orNone(cfg.Index.Quantization))
				}
			} else {
				fmt.Printf("qdrant   ✗ %v\n", serr)
				ok = false
			}
		}
	}

	// Docling is optional: it is reported, not required.
	if cfg.Layout.URL != "" && cfg.Layout.Mode != "never" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(cfg.Layout.URL, "/")+"/health", nil)
		if resp, lerr := http.DefaultClient.Do(req); lerr == nil {
			resp.Body.Close()
			fmt.Printf("layout   ✓ %s (%s)\n", cfg.Layout.URL, cfg.Layout.Mode)
		} else {
			fmt.Printf("layout   · %s no responde (opcional; se usa pdftotext)\n", cfg.Layout.URL)
		}
		cancel()
	}

	gpus := resources.Detect()
	providers, perr := embed.AvailableProviders(ortLib(cfg))
	if perr != nil {
		fmt.Printf("runtime  ✗ %v\n", perr)
		ok = false
	} else {
		fmt.Printf("runtime  ✓ EP disponibles: %s\n", strings.Join(orNoneList(providers), ", "))
	}
	if len(gpus) == 0 {
		fmt.Printf("gpu      · ninguna detectada (CPU)\n")
	} else {
		for _, g := range gpus {
			kind := "integrada"
			if g.Dedicated() {
				kind = "dedicada"
			}
			name := ""
			if g.Name != "" {
				name = " (" + g.Name + ")"
			}
			avail := "no disponible en esta build"
			if containsString(providers, g.Provider()) {
				avail = "EP disponible"
			}
			if name != "" {
				fmt.Printf("gpu      ✓ card%d %s %s · driver %s · %s (%s)%s\n",
					g.Index, g.Vendor, kind, g.Driver, g.Provider(), avail, name)
			} else {
				fmt.Printf("gpu      ✓ card%d %s %s · driver %s · %s (%s)\n",
					g.Index, g.Vendor, kind, g.Driver, g.Provider(), avail)
			}
		}
		if best, ok := resources.Best(gpus); ok {
			fmt.Printf("device   %s → %s (embed %s, rerank %s)\n",
				best.Vendor, best.Provider(), cfg.Resources.Devices.Embed, cfg.Resources.Devices.Rerank)
		}
	}

	if path, err := exec.LookPath("docker"); err == nil {
		fmt.Printf("docker   ✓ %s\n", path)
	} else {
		fmt.Printf("docker   · no encontrado (normal dentro de un contenedor; los límites del host no aplican)\n")
	}
	return finish(ok)
}

func finish(ok bool) error {
	if !ok {
		return errors.New("doctor encontró problemas")
	}
	fmt.Println("\ntodo en orden")
	return nil
}

func ensureWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// warnDimsMismatch is informational: index.dims only affects new collections,
// so changing it never rewrites an existing base. It still warns when the
// default collection or a registered base would stop matching the embedder.
func warnDimsMismatch(cfg config.Config) {
	want := cfg.Index.Dims
	if want == 0 {
		if cat, err := registry.LoadEffective(); err == nil {
			if m, err := cat.Get(cfg.Defaults.Embedding); err == nil {
				want = m.EffectiveDims()
			}
		}
	}
	if host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL); err == nil {
		if port, err := strconv.Atoi(portStr); err == nil {
			if st, err := qstore.NewWithREST(host, port, cfg.Qdrant.RESTURL, cfg.Qdrant.SnapshotsPath); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				dim, derr := st.CollectionDim(ctx, cfg.Index.Collection)
				cancel()
				st.Close()
				if derr == nil && dim != 0 && want != 0 && dim != want {
					fmt.Fprintf(os.Stderr, "aviso: la colección default %s usa %d dims; index.dims=%d solo aplica a bases nuevas\n",
						cfg.Index.Collection, dim, want)
				}
			}
		}
	}
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	list, err := mgr.List()
	if err != nil {
		return
	}
	for _, meta := range list {
		fmt.Fprintf(os.Stderr, "aviso: %s ya usa %d dims; index.dims solo aplica a bases nuevas (db reindex --new-model)\n",
			meta.Name, meta.Dims)
	}
}

// warnTruncation tells the user when a smaller vector is not Matryoshka: the
// model was not trained for it and quality drops faster.
func warnTruncation(m registry.Model, dims int) {
	if dims > 0 && dims < m.Specs.Dims && !m.Specs.MRL {
		fmt.Fprintf(os.Stderr, "aviso: %s no es MRL; truncar de %d a %d dims pierde más calidad de la esperada\n",
			m.ID, m.Specs.Dims, dims)
	}
}

// warnDefaultDims catches the common case after `models use`: the default
// collection was built with another model/dimension, so a plain `search`
// without --db will fail even though the model itself is fine.
func warnDefaultDims(cfg config.Config, dims int) {
	if dims <= 0 {
		return
	}
	host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL)
	if err != nil {
		return
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return
	}
	st, err := qstore.NewWithREST(host, port, cfg.Qdrant.RESTURL, cfg.Qdrant.SnapshotsPath)
	if err != nil {
		return
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := st.CollectionDim(ctx, cfg.Index.Collection)
	if err == nil && got != 0 && got != dims {
		fmt.Fprintf(os.Stderr, "aviso: la colección default %s usa %d dims y el nuevo default usa %d; "+
			"buscá con --db o creá una base nueva (db reindex)\n",
			cfg.Index.Collection, got, dims)
	}
}

// effectiveDims applies an explicit override, or the catalogue default for
// that model. Models without Matryoshka default to their native size, so a
// global 512 can no longer truncate e5 by accident.
func effectiveDims(m registry.Model, configured int) int {
	if configured > 0 {
		return configured
	}
	return m.EffectiveDims()
}

// safeName keeps a collection name usable as a directory.
func safeName(s string) string {
	clean := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
	if clean == "" {
		return "default"
	}
	return clean
}

// ortLib prefers the bundled runtime over the system package, which may be
// older than the ONNX API the binding needs.
func ortLib(cfg config.Config) string {
	lib := embed.DiscoverRuntime(cfg.Paths.Home)
	if lib == "/usr/lib/libonnxruntime.so" {
		return ""
	}
	return lib
}

// filterByPath keeps the files under a given file or directory.
func filterByPath(files []vault.File, target string) []vault.File {
	abs, err := filepath.Abs(target)
	if err != nil {
		abs = target
	}
	var out []vault.File
	for _, f := range files {
		if f.Path == abs || strings.HasPrefix(f.Path, abs+string(filepath.Separator)) {
			out = append(out, f)
		}
	}
	return out
}

func splitList(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// sameList compares two filter lists as sets: the order does not matter,
// they are sets of extensions or directories.
func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, v := range a {
		if !slices.Contains(b, v) {
			return false
		}
	}
	return true
}

func joinOr(values []string, fallback string) string {
	if len(values) == 0 {
		return fallback
	}
	return strings.Join(values, ", ")
}

func orNone(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

// --- search ----------------------------------------------------------------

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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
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

// kvFlag collects repeated --filter k=v values.
type kvFlag map[string]string

func newKVFlag() kvFlag { return kvFlag{} }

func (f kvFlag) String() string { return "" }

func (f kvFlag) Set(v string) error {
	i := strings.IndexByte(v, '=')
	if i <= 0 {
		return fmt.Errorf("filtro inválido %q (usá k=v)", v)
	}
	f[v[:i]] = v[i+1:]
	return nil
}

func (f kvFlag) Map() map[string]string { return map[string]string(f) }

// --- service ---------------------------------------------------------------

func cmdService(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: service <status|load|unload> [embed|rerank|all|<modelo>]", errUsage)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Service.URL == "" {
		return fmt.Errorf("service.url está vacío")
	}
	base := strings.TrimSuffix(cfg.Service.URL, "/")

	if args[0] == "status" {
		client := &http.Client{Timeout: 10 * time.Second}
		resp, err := client.Get(base + "/v1/status")
		if err != nil {
			return fmt.Errorf("argosd no responde en %s: %w", base, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("argosd: %s: %s", resp.Status, strings.TrimSpace(string(raw)))
		}
		var pretty any
		if json.Unmarshal(raw, &pretty) == nil {
			out, _ := json.MarshalIndent(pretty, "", "  ")
			fmt.Println(string(out))
			return nil
		}
		fmt.Println(string(raw))
		return nil
	}

	if args[0] != "load" && args[0] != "unload" {
		return fmt.Errorf("%w: service %s", errUsage, args[0])
	}
	kind := "all"
	if len(args) > 1 {
		kind = args[1]
	}
	body, _ := json.Marshal(map[string]string{"model": kind})
	client := &http.Client{Timeout: 6 * time.Minute}
	resp, err := client.Post(base+"/v1/models/"+args[0], "application/json", strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("argosd no responde en %s: %w", base, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("argosd: %s", strings.TrimSpace(string(raw)))
	}
	fmt.Printf("%s %s: ok\n", args[0], kind)
	return nil
}

// --- snapshots -------------------------------------------------------------

func cmdSnapshot(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: snapshot <create|list|delete|restore>", errUsage)
	}
	action := args[0]
	rest := args[1:]
	dbName := ""
	var name string
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--db":
			if i+1 < len(rest) {
				i++
				dbName = rest[i]
			}
		default:
			name = rest[i]
		}
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	collection := cfg.Index.Collection
	if dbName != "" {
		mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
		meta, err := mgr.Get(dbName)
		if err != nil {
			return err
		}
		collection = meta.Collection
	}
	host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL)
	if err != nil {
		return err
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	switch action {
	case "create":
		snap, err := st.CreateSnapshot(ctx, collection)
		if err != nil {
			return err
		}
		fmt.Printf("%s\t%s\t%.1f MB\n", snap.Name, snap.CreatedAt, float64(snap.Size)/(1<<20))
		return nil
	case "list":
		snaps, err := st.ListSnapshots(ctx, collection)
		if err != nil {
			return err
		}
		if len(snaps) == 0 {
			fmt.Println("(sin snapshots)")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NOMBRE\tCREADO\tTAMAÑO")
		for _, snap := range snaps {
			fmt.Fprintf(w, "%s\t%s\t%.1f MB\n", snap.Name, snap.CreatedAt, float64(snap.Size)/(1<<20))
		}
		return w.Flush()
	case "delete":
		if name == "" {
			return fmt.Errorf("%w: snapshot delete <nombre>", errUsage)
		}
		if err := st.DeleteSnapshot(ctx, collection, name); err != nil {
			return err
		}
		fmt.Printf("%s: eliminado\n", name)
		return nil
	case "restore":
		if name == "" {
			return fmt.Errorf("%w: snapshot restore <nombre>", errUsage)
		}
		if err := st.RestoreSnapshot(ctx, collection, name); err != nil {
			return err
		}
		fmt.Printf("%s: restaurado en %s\n", name, collection)
		return nil
	default:
		return fmt.Errorf("%w: snapshot %s", errUsage, action)
	}
}

// memoryStates asks argosd which models are loaded. A down service is not an
// error here: the list is still useful offline.
func memoryStates(cfg config.Config) map[string]string {
	out := map[string]string{}
	if cfg.Service.URL == "" {
		return out
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(strings.TrimSuffix(cfg.Service.URL, "/") + "/v1/status")
	if err != nil {
		return out
	}
	defer resp.Body.Close()
	var st struct {
		Models []struct {
			Key   string `json:"key"`
			State string `json:"state"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&st) != nil {
		return out
	}
	for _, m := range st.Models {
		id := m.Key
		if i := strings.IndexByte(id, ':'); i >= 0 {
			id = id[i+1:]
		}
		if i := strings.IndexByte(id, '/'); i >= 0 {
			id = id[:i]
		}
		out[id] = m.State
	}
	return out
}

func orNoneList(values []string) []string {
	if len(values) == 0 {
		return []string{"ninguno"}
	}
	return values
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// --- completion -------------------------------------------------------------

func cmdCompletion(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: completion bash|zsh|fish", errUsage)
	}
	commands := "help init paths models config index search db service snapshot doctor version completion"
	switch args[0] {
	case "bash":
		fmt.Printf("_argosctl() { COMPREPLY=( $(compgen -W \"%s\" -- \"${COMP_WORDS[COMP_CWORD]}\") ); }\ncomplete -F _argosctl argosctl\n", commands)
	case "zsh":
		fmt.Printf(`#compdef argosctl
_arguments -C '1:comando:->cmd' '*::arg:->args'
case $state in
  cmd) _values 'comando' %s ;;
  args) _files ;;
esac
`, commands)
	case "fish":
		for _, c := range strings.Fields(commands) {
			fmt.Printf("complete -c argosctl -f -a %s\n", c)
		}
	default:
		return fmt.Errorf("%w: shell %q", errUsage, args[0])
	}
	return nil
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// rewriteDBArg replaces the value of --db so a recursive call indexes one base.
func rewriteDBArg(args []string, name string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--db" || a == "-db":
			out = append(out, a, name)
			i++
		case strings.HasPrefix(a, "--db=") || strings.HasPrefix(a, "-db="):
			out = append(out, a[:strings.IndexByte(a, '=')+1]+name)
		default:
			out = append(out, a)
		}
	}
	return out
}

// --- eval ------------------------------------------------------------------

type evalSet struct {
	Queries []struct {
		Query   string `yaml:"query"`
		Path    string `yaml:"path"`
		Heading string `yaml:"heading,omitempty"`
	} `yaml:"queries"`
}

// cmdEval runs the eval set through the resident service and reports recall@k
// and MRR. It needs argosd because loading the model per query would make the
// measurement meaningless.
func cmdEval(args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	dbName := fs.String("db", "", "base a evaluar")
	k := fs.Int("k", 8, "profundidad de corte")
	file := fs.String("file", "testdata/eval.yaml", "set de consultas")
	rerank := fs.String("rerank", "off", "auto|on|off")
	mode := fs.String("mode", "", "dense|hybrid (default: search.hybrid)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *mode != "" && *mode != "dense" && *mode != "hybrid" {
		return fmt.Errorf("%w: --mode %q no es dense|hybrid", errUsage, *mode)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	if cfg.Service.URL == "" {
		return fmt.Errorf("eval requiere service.url (argosd)")
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	var set evalSet
	if err := yaml.Unmarshal(raw, &set); err != nil {
		return fmt.Errorf("eval: %w", err)
	}
	if len(set.Queries) == 0 {
		return fmt.Errorf("eval: %s no tiene consultas", *file)
	}

	hits, found, mrr := 0, 0, 0.0
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RESULTADO\tCONSULTA\tESPERADO")
	for _, q := range set.Queries {
		rank, err := rankOf(cfg, *dbName, q.Query, q.Path, *k, *rerank, *mode)
		if err != nil {
			return fmt.Errorf("eval %q: %w", q.Query, err)
		}
		hits++
		if rank > 0 {
			found++
			mrr += 1.0 / float64(rank)
			fmt.Fprintf(w, "ok (%d)\t%s\t%s\n", rank, truncate(q.Query, 60), q.Path)
			continue
		}
		fmt.Fprintf(w, "MISS\t%s\t%s\n", truncate(q.Query, 60), q.Path)
	}
	w.Flush()
	fmt.Printf("\nrecall@%d: %d/%d = %.1f%%\n", *k, found, hits, float64(found)/float64(hits)*100)
	fmt.Printf("MRR: %.3f\n", mrr/float64(hits))
	return nil
}

func rankOf(cfg config.Config, db, query, wantPath string, k int, rerank, mode string) (int, error) {
	body, _ := json.Marshal(map[string]any{"query": query, "db": db, "k": k, "rerank": rerank, "mode": mode, "max_per_file": 1})
	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Post(strings.TrimSuffix(cfg.Service.URL, "/")+"/v1/search", "application/json", strings.NewReader(string(body)))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return 0, fmt.Errorf("argosd: %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	var out struct {
		Hits []struct {
			Path string `json:"path"`
		} `json:"hits"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	for i, h := range out.Hits {
		if strings.TrimPrefix(h.Path, "./") == strings.TrimPrefix(wantPath, "./") {
			return i + 1, nil
		}
	}
	return 0, nil
}
