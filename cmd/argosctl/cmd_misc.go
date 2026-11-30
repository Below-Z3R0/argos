package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/wiring"
	"gopkg.in/yaml.v3"
)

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
	// Lo que se guarda es lo que el archivo tiene, más el home y el vault
	// que `init` acaba de crear: una variable del entorno no queda
	// congelada en el archivo.
	stored, err := config.LoadStored(cfgPath)
	if err != nil {
		return err
	}
	stored.Paths.Home = cfg.Paths.Home
	stored.Paths.Vault = cfg.Paths.Vault
	if *home != "" {
		cfg.Paths.Home = *home
		stored.Paths.Home = *home
	}
	if *vault != "" {
		cfg.Paths.Vault = *vault
		stored.Paths.Vault = *vault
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
	if err := stored.Save(cfgPath); err != nil {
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

// --- init / paths ----------------------------------------------------------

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
			return fmt.Errorf("argosd: %s: %w", resp.Status, serviceError(raw))
		}
		// Warnings go to stderr: stdout stays the JSON of the status.
		var st struct {
			Warnings []string `json:"warnings"`
		}
		if json.Unmarshal(raw, &st) == nil {
			for _, w := range st.Warnings {
				fmt.Fprintln(os.Stderr, "aviso:", w)
			}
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
	if collection == "" && dbName == "" {
		return fmt.Errorf("no hay colección configurada; usá --db <base> o poné index.collection en la configuración")
	}
	if dbName != "" {
		mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
		meta, err := mgr.Get(dbName)
		if err != nil {
			return err
		}
		collection = meta.Collection
	}
	st, err := wiring.OpenStore(cfg)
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
		return 0, fmt.Errorf("argosd: %s: %w", resp.Status, serviceError(raw))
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
