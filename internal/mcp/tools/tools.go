// Package tools exposes the Argos CLI as MCP tools.
//
// Every tool shells out to argosctl: the CLI already validates input, resolves
// config and formats errors, and duplicating that in a second binary would
// drift. The MCP layer only adds: JSON contracts, async jobs and a read-only
// switch.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Below-Z3R0/argos/internal/mcp/daemon"
	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// Deps are the collaborators the tools need.
type Deps struct {
	Runner   *runner.Runner
	Jobs     *jobs.Manager
	Daemon   *daemon.Client
	Metrics  *runtime.Registry
	ReadOnly bool
	// Groups are the tool families this server exposes. A nil Groups means
	// all of them.
	Groups Groups
	// Auth knows the tokens of the server. A nil Auth means no tokens.
	Auth *Auth
	// Vault is the root of the read-only vault resource. Empty disables it.
	Vault string
}

// Register adds the tools of the exposed families to the server, plus the
// read-only vault resource and the search-and-cite prompt.
//
// The families come from Deps.Groups: a nil Groups publishes everything, and
// a set publishes only what it names. That is what the -tools flag of
// argos-mcp moves. Resources and prompts do not depend on that surface.
func Register(s *mcp.Server, d Deps) {
	if d.Groups.Has(GroupSearch) {
		addSearch(s, d)
	}
	if d.Groups.Has(GroupStatus) {
		addServiceStatus(s, d)
	}
	if d.Groups.Has(GroupJobs) {
		addJobStatus(s, d)
		addJobList(s, d)
		addJobCancel(s, d)
	}
	if d.Groups.Has(GroupDB) {
		addDB(s, d)
	}
	if d.Groups.Has(GroupConfig) {
		addConfig(s, d)
	}
	if d.Groups.Has(GroupModels) {
		addModels(s, d)
	}
	if d.Groups.Has(GroupSnapshot) {
		addSnapshot(s, d)
	}
	if d.Groups.Has(GroupIndex) {
		addIndex(s, d)
	}
	if d.Groups.Has(GroupEval) {
		addEval(s, d)
	}
	if d.Groups.Has(GroupDoctor) {
		addDoctor(s, d)
	}
	if d.Groups.Has(GroupPaths) {
		addPaths(s, d)
	}
	// Resources and prompts are read-only: they belong to the server, not to
	// a tool family.
	addVaultResource(s, d)
	addBuscarYCitar(s)
}

// addSearch registers the search tool.
func addSearch(s *mcp.Server, d Deps) {
	addTool(s, d, "search", &mcp.Tool{
		Name:        "search",
		Description: "Busca pasajes en una base de Argos. Devuelve JSON con path, heading, text y score.",
		Annotations: ann("Buscar en el vault", true, false, false, false)}, func(ctx context.Context, _ *mcp.CallToolRequest, in SearchInput) (*mcp.CallToolResult, any, error) {
		// Prefer the resident service: it keeps the models loaded. The CLI
		// fallback pays a model load on every call, so it is reserved for
		// the one case where there is no answer to forward: the daemon
		// not responding at all.
		if in.K > searchKMax {
			return d.fail(fmt.Errorf("k máximo %d (pediste %d)", searchKMax, in.K)), nil, nil
		}
		if d.Daemon != nil {
			raw, err := d.Daemon.Search(ctx, map[string]any{
				"query": in.Query, "db": in.DB, "k": in.K,
				"model": in.Model, "exclude_dbs": in.ExcludeDBs,
				"max_per_file": in.MaxPerFile, "min_score": in.MinScore,
				"rerank": in.Rerank, "mode": in.Mode, "rerank_depth": in.RerankDepth,
				"filter": in.Filter, "path_prefix": in.PathPrefix,
			})
			if err == nil {
				d.inc(runtime.Labels{"source": "daemon"})
				out := buildSearchOutput(string(raw), in.K)
				return text(string(raw)), out, nil
			}
			var statusErr *daemon.StatusError
			if errors.As(err, &statusErr) {
				// El daemon respondió: su error es la respuesta. Caer al CLI
				// acá cambiaría la causa real por una carga de modelo.
				return d.fail(fmt.Errorf("search: %w", err)), nil, nil
			}
			log.Printf("mcp: argosd no responde (%v); search sigue por el CLI local", err)
		}
		args := []string{"search", in.Query, "--json", "--local"}
		if in.DB != "" {
			args = append(args, "--db", in.DB)
		}
		if in.Model != "" {
			args = append(args, "--model", in.Model)
		}
		if len(in.ExcludeDBs) > 0 {
			args = append(args, "--exclude-db", strings.Join(in.ExcludeDBs, ","))
		}
		if in.K > 0 {
			args = append(args, "--k", fmt.Sprint(in.K))
		}
		if in.MaxPerFile > 0 {
			args = append(args, "--max-per-file", fmt.Sprint(in.MaxPerFile))
		}
		if in.MinScore > 0 {
			args = append(args, "--min-score", fmt.Sprint(in.MinScore))
		}
		if in.Rerank != "" {
			args = append(args, "--rerank", in.Rerank)
		}
		if in.Mode != "" {
			args = append(args, "--mode", in.Mode)
		}
		if in.RerankDepth > 0 {
			args = append(args, "--rerank-depth", fmt.Sprint(in.RerankDepth))
		}
		for k, v := range in.Filter {
			args = append(args, "--filter", k+"="+v)
		}
		if in.PathPrefix != "" {
			args = append(args, "--path-prefix", in.PathPrefix)
		}
		d.inc(runtime.Labels{"source": "cli"})
		res, _, err := d.run(ctx, args...)
		if err != nil || res.IsError {
			return res, nil, err
		}
		return res, buildSearchOutput(textOf(res), in.K), nil
	})
}

// addServiceStatus registers the service_status tool.
func addServiceStatus(s *mcp.Server, d Deps) {
	addTool(s, d, "service_status", &mcp.Tool{
		Name:        "service_status",
		Description: "Estado del servicio argosd: colección, modelo y modelos cargados en memoria.",
		Annotations: ann("Estado del servicio", true, false, false, false)}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		if d.Daemon == nil {
			return d.fail(errors.New("argosd no está configurado (--argosd http://127.0.0.1:7712)")), nil, nil
		}
		raw, err := d.Daemon.Status(ctx)
		if err != nil {
			return d.fail(err), nil, nil
		}
		return text(string(raw)), nil, nil
	})
}

// addIndex registers the index tool.
func addIndex(s *mcp.Server, d Deps) {
	addTool(s, d, "index", &mcp.Tool{
		Name:        "index",
		Description: "Indexa una base. Sin dry_run arranca un job en segundo plano y devuelve job_id; con dry_run cuenta y sale.",
		Annotations: ann("Indexar una base", false, false, false, false)}, func(ctx context.Context, req *mcp.CallToolRequest, in IndexInput) (*mcp.CallToolResult, any, error) {
		if !in.DryRun {
			if err := d.writable(req); err != nil {
				return d.fail(err), nil, nil
			}
		}
		args := []string{"index"}
		if in.DB != "" {
			args = append(args, "--db", in.DB)
		}
		if in.Path != "" {
			args = append(args, "--path", in.Path)
		}
		if in.Full {
			args = append(args, "--full")
		}
		if in.DryRun {
			args = append(args, "--dry-run")
			if in.CountChunks {
				args = append(args, "--chunks")
			}
			return d.run(ctx, args...)
		}
		job, err := d.Jobs.Start(ctx, args...)
		if err != nil {
			return d.fail(err), nil, nil
		}
		if err := d.heavyJobSlot(req, job.ID); err != nil {
			return d.fail(err), nil, nil
		}
		if in.Wait {
			return d.waitForJob(ctx, req, job.ID)
		}
		out, _ := json.MarshalIndent(job, "", "  ")
		return text(string(out)), nil, nil
	})
}

// addEval registers the eval tool.
func addEval(s *mcp.Server, d Deps) {
	addTool(s, d, "eval", &mcp.Tool{
		Name:        "eval",
		Description: "Mide recall@k y MRR sobre un set de consultas. Corre como job; requiere argosd.",
		Annotations: ann("Evaluar el recall", true, false, false, false)}, func(ctx context.Context, req *mcp.CallToolRequest, in EvalInput) (*mcp.CallToolResult, any, error) {
		if err := d.writable(req); err != nil {
			return d.fail(err), nil, nil
		}
		args := []string{"eval"}
		if in.File != "" {
			args = append(args, "--file", in.File)
		}
		if in.DB != "" {
			args = append(args, "--db", in.DB)
		}
		if in.K > 0 {
			args = append(args, "--k", fmt.Sprint(in.K))
		}
		if in.Rerank != "" {
			args = append(args, "--rerank", in.Rerank)
		}
		if in.Mode != "" {
			args = append(args, "--mode", in.Mode)
		}
		job, err := d.Jobs.Start(ctx, args...)
		if err != nil {
			return d.fail(err), nil, nil
		}
		if err := d.heavyJobSlot(req, job.ID); err != nil {
			return d.fail(err), nil, nil
		}
		if in.Wait {
			return d.waitForJob(ctx, req, job.ID)
		}
		out, _ := json.MarshalIndent(job, "", "  ")
		return text(string(out)), nil, nil
	})
}

// addJobStatus registers the job_status tool.
func addJobStatus(s *mcp.Server, d Deps) {
	addTool(s, d, "job_status", &mcp.Tool{
		Name:        "job_status",
		Description: "Consulta un job de indexación por id: estado, salida y código de salida.",
		Annotations: ann("Estado de un job", true, false, false, false)}, func(_ context.Context, _ *mcp.CallToolRequest, in JobInput) (*mcp.CallToolResult, any, error) {
		job, ok := d.Jobs.GetWindow(in.ID, in.Offset, in.Limit)
		if !ok {
			return d.fail(fmt.Errorf("job %s no existe", in.ID)), nil, nil
		}
		out, _ := json.MarshalIndent(job, "", "  ")
		return text(string(out)), jobOutput(job), nil
	})
}

// addJobList registers the job_list tool.
func addJobList(s *mcp.Server, d Deps) {
	addTool(s, d, "job_list", &mcp.Tool{
		Name:        "job_list",
		Description: "Lista los jobs recientes de esta sesión del servidor MCP.",
		Annotations: ann("Listar jobs", true, false, false, false)}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		out, _ := json.MarshalIndent(d.Jobs.List(), "", "  ")
		return text(string(out)), nil, nil
	})
}

// addJobCancel registers the job_cancel tool.
func addJobCancel(s *mcp.Server, d Deps) {
	addTool(s, d, "job_cancel", &mcp.Tool{
		Name:        "job_cancel",
		Description: "Cancela un job en ejecución. Devuelve si el job existía y seguía corriendo.",
		Annotations: ann("Cancelar un job", false, false, true, false)}, func(_ context.Context, _ *mcp.CallToolRequest, in JobInput) (*mcp.CallToolResult, any, error) {
		if !d.Jobs.Cancel(in.ID) {
			return d.fail(fmt.Errorf("job %s no existe o ya terminó", in.ID)), nil, nil
		}
		return text(fmt.Sprintf("job %s cancelado", in.ID)), nil, nil
	})
}

// addDoctor registers the doctor tool.
func addDoctor(s *mcp.Server, d Deps) {
	addTool(s, d, "doctor", &mcp.Tool{
		Name:        "doctor",
		Description: "Verifica entorno: config, rutas, modelos, Qdrant, GPU y Docker.",
		Annotations: ann("Diagnosticar el entorno", true, false, false, false)}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return d.run(ctx, "doctor")
	})
}

// addPaths registers the paths tool.
func addPaths(s *mcp.Server, d Deps) {
	addTool(s, d, "paths", &mcp.Tool{
		Name:        "paths",
		Description: "Muestra las rutas efectivas: home, modelos, data, vault y compose.",
		Annotations: ann("Ver las rutas", true, false, false, false)}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return d.run(ctx, "paths")
	})
}

// addDB registers the collapsed db tool.
func addDB(s *mcp.Server, d Deps) {
	addTool(s, d, "db", &mcp.Tool{
		Name:        "db",
		Description: "Bases de Argos. action=list|info|create|rm. list e info leen; create y rm escriben, y rm exige force=true.",
		Annotations: ann("Bases de Argos", false, true, false, false)},
		func(ctx context.Context, req *mcp.CallToolRequest, in DBInput) (*mcp.CallToolResult, any, error) {
			switch in.Action {
			case "list":
				res, _, err := d.run(ctx, "db", "list")
				if err != nil || res.IsError {
					return res, nil, err
				}
				dbs, perr := parseDBList(textOf(res))
				if perr != nil {
					return res, DBOutput{Action: "list", Warning: perr.Error()}, nil
				}
				return res, DBOutput{Action: "list", DBs: dbs}, nil
			case "info":
				if in.Name == "" {
					return d.fail(errors.New("db info necesita el nombre de la base")), nil, nil
				}
				res, _, err := d.run(ctx, "db", "info", in.Name)
				if err != nil || res.IsError {
					return res, nil, err
				}
				meta, perr := parseDBInfo(textOf(res))
				if perr != nil {
					return res, DBOutput{Action: "info", Warning: perr.Error()}, nil
				}
				return res, DBOutput{Action: "info", DB: &meta}, nil
			case "create":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				args := []string{"db", "create", in.Path}
				if in.Name != "" {
					args = append(args, "--name", in.Name)
				}
				if in.Model != "" {
					args = append(args, "--model", in.Model)
				}
				return d.run(ctx, args...)
			case "rm":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				if !in.Force {
					return d.fail(errors.New("borrar requiere force=true")), nil, nil
				}
				return d.run(ctx, "db", "rm", in.Name, "--force")
			default:
				return d.fail(fmt.Errorf("acción de db desconocida: %q (list|info|create|rm)", in.Action)), nil, nil
			}
		})
}

// addConfig registers the collapsed config tool.
func addConfig(s *mcp.Server, d Deps) {
	addTool(s, d, "config", &mcp.Tool{
		Name:        "config",
		Description: "Configuración de Argos. action=get|set. set escribe y solo acepta claves conocidas.",
		Annotations: ann("Configuración de Argos", false, true, true, false)},
		func(ctx context.Context, req *mcp.CallToolRequest, in ConfigInput) (*mcp.CallToolResult, any, error) {
			switch in.Action {
			case "get":
				return d.run(ctx, "config", "get", in.Key)
			case "set":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				if !allowedKey(in.Key) {
					return d.fail(fmt.Errorf("clave no permitida: %s", in.Key)), nil, nil
				}
				return d.run(ctx, "config", "set", in.Key, in.Value)
			default:
				return d.fail(fmt.Errorf("acción de config desconocida: %q (get|set)", in.Action)), nil, nil
			}
		})
}

// addModels registers the collapsed models tool.
func addModels(s *mcp.Server, d Deps) {
	addTool(s, d, "models", &mcp.Tool{
		Name:        "models",
		Description: "Modelos de embeddings y rerank. action=load|unload|install|use|catalog.",
		Annotations: ann("Modelos de Argos", false, false, true, true)},
		func(ctx context.Context, req *mcp.CallToolRequest, in ModelsInput) (*mcp.CallToolResult, any, error) {
			switch in.Action {
			case "load":
				if d.Daemon == nil {
					return d.fail(errors.New("argosd no está configurado")), nil, nil
				}
				raw, err := d.Daemon.Load(ctx, in.Model)
				if err != nil {
					return d.fail(err), nil, nil
				}
				return text(string(raw)), nil, nil
			case "unload":
				if d.Daemon == nil {
					return d.fail(errors.New("argosd no está configurado")), nil, nil
				}
				raw, err := d.Daemon.Unload(ctx, in.Model)
				if err != nil {
					return d.fail(err), nil, nil
				}
				return text(string(raw)), nil, nil
			case "install":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				return d.run(ctx, "models", "install", "--yes", in.ID)
			case "use":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				return d.run(ctx, "models", "use", in.ID)
			case "catalog":
				args := []string{"models", "catalog"}
				if in.Task != "" {
					args = append(args, "--task", in.Task)
				}
				return d.run(ctx, args...)
			default:
				return d.fail(fmt.Errorf("acción de models desconocida: %q (load|unload|install|use|catalog)", in.Action)), nil, nil
			}
		})
}

// addSnapshot registers the collapsed snapshot tool.
func addSnapshot(s *mcp.Server, d Deps) {
	addTool(s, d, "snapshot", &mcp.Tool{
		Name:        "snapshot",
		Description: "Snapshots de una base. action=create|list|delete|restore. delete y restore sobrescriben datos.",
		Annotations: ann("Snapshots de Argos", false, true, false, false)},
		func(ctx context.Context, req *mcp.CallToolRequest, in SnapshotInput) (*mcp.CallToolResult, any, error) {
			switch in.Action {
			case "create":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				return d.run(ctx, snapshotArgs("create", in.DB, "")...)
			case "list":
				return d.run(ctx, snapshotArgs("list", in.DB, "")...)
			case "delete":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				return d.run(ctx, snapshotArgs("delete", in.DB, in.Name)...)
			case "restore":
				if err := d.writable(req); err != nil {
					return d.fail(err), nil, nil
				}
				return d.run(ctx, snapshotArgs("restore", in.DB, in.Name)...)
			default:
				return d.fail(fmt.Errorf("acción de snapshot desconocida: %q (create|list|delete|restore)", in.Action)), nil, nil
			}
		})
}

// --- inputs ----------------------------------------------------------------

type SearchInput struct {
	Query       string            `json:"query" jsonschema:"consulta en lenguaje natural"`
	DB          string            `json:"db,omitempty" jsonschema:"base a consultar; vacío usa la colección de la config"`
	Model       string            `json:"model,omitempty" jsonschema:"filtra bases por modelo"`
	ExcludeDBs  []string          `json:"exclude_dbs,omitempty" jsonschema:"bases a excluir"`
	K           int               `json:"k,omitempty" jsonschema:"pasajes a devolver (default 20)"`
	MaxPerFile  int               `json:"max_per_file,omitempty" jsonschema:"máximo de pasajes por archivo"`
	MinScore    float64           `json:"min_score,omitempty" jsonschema:"descarta resultados por debajo de este score"`
	Rerank      string            `json:"rerank,omitempty" jsonschema:"auto|on|off"`
	Mode        string            `json:"mode,omitempty" jsonschema:"dense|hybrid; vacío usa la config"`
	RerankDepth int               `json:"rerank_depth,omitempty" jsonschema:"candidatos que pasan por el reranker"`
	Filter      map[string]string `json:"filter,omitempty" jsonschema:"filtros de payload, por ejemplo {\"lang\":\"es\"}"`
	PathPrefix  string            `json:"path_prefix,omitempty" jsonschema:"limita a una carpeta del corpus, por ejemplo work o learning/projects"`
}

// EvalInput drives the recall harness. A file only makes sense inside the
// container, where testdata is mounted with the repo.
type EvalInput struct {
	DB     string `json:"db,omitempty" jsonschema:"base a evaluar"`
	File   string `json:"file,omitempty" jsonschema:"set YAML de consultas (default testdata/eval.yaml)"`
	K      int    `json:"k,omitempty" jsonschema:"profundidad de corte (default 8)"`
	Rerank string `json:"rerank,omitempty" jsonschema:"auto|on|off"`
	Mode   string `json:"mode,omitempty" jsonschema:"dense|hybrid; vacío usa la config"`
	Wait   bool   `json:"wait,omitempty" jsonschema:"espera a que termine y manda notificaciones de progreso"`
}

type IndexInput struct {
	DB          string `json:"db,omitempty" jsonschema:"base a indexar"`
	Path        string `json:"path,omitempty" jsonschema:"archivo o carpeta puntual"`
	Full        bool   `json:"full,omitempty" jsonschema:"ignora el manifiesto y re-embebe todo"`
	DryRun      bool   `json:"dry_run,omitempty" jsonschema:"solo cuenta, no escribe"`
	CountChunks bool   `json:"count_chunks,omitempty" jsonschema:"en dry_run, parsea y cuenta chunks con el tokenizer"`
	Wait        bool   `json:"wait,omitempty" jsonschema:"espera a que termine y manda notificaciones de progreso"`
}

type SnapshotInput struct {
	Action string `json:"action" jsonschema:"create|list|delete|restore"`
	DB     string `json:"db,omitempty" jsonschema:"base"`
	Name   string `json:"name,omitempty" jsonschema:"nombre del snapshot"`
}

type JobInput struct {
	ID     string `json:"id" jsonschema:"id del job"`
	Offset int    `json:"offset,omitempty" jsonschema:"offset en bytes para paginar la salida"`
	Limit  int    `json:"limit,omitempty" jsonschema:"bytes a devolver (default 16 KiB)"`
}

// DBInput drives the collapsed db tool: one action and the fields it needs.
type DBInput struct {
	Action string `json:"action" jsonschema:"list|info|create|rm"`
	Name   string `json:"name,omitempty" jsonschema:"nombre de la base"`
	Path   string `json:"path,omitempty" jsonschema:"carpeta raíz a indexar (create)"`
	Model  string `json:"model,omitempty" jsonschema:"modelo de embeddings (create)"`
	Force  bool   `json:"force,omitempty" jsonschema:"confirmación explícita (rm)"`
}

// ConfigInput drives the collapsed config tool.
type ConfigInput struct {
	Action string `json:"action" jsonschema:"get|set"`
	Key    string `json:"key,omitempty" jsonschema:"clave punteada"`
	Value  string `json:"value,omitempty" jsonschema:"valor (set)"`
}

// ModelsInput drives the collapsed models tool.
type ModelsInput struct {
	Action string `json:"action" jsonschema:"load|unload|install|use|catalog"`
	Model  string `json:"model,omitempty" jsonschema:"embed|rerank|all o id del modelo (load|unload)"`
	ID     string `json:"id,omitempty" jsonschema:"id del modelo (install|use)"`
	Task   string `json:"task,omitempty" jsonschema:"embedding|reranker (catalog)"`
}

// --- helpers ---------------------------------------------------------------

// ann builds the MCP annotations of a tool: the four behavior hints a client
// uses to decide whether to auto-approve or to ask the user.
//
// The hints are per tool, not per profile: a read-only tool says so, and the
// destructive ones are marked so a client can require confirmation.
func ann(title string, readOnly, destructive, idempotent, openWorld bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    readOnly,
		DestructiveHint: &destructive,
		IdempotentHint:  idempotent,
		OpenWorldHint:   &openWorld,
	}
}

func (d Deps) run(ctx context.Context, args ...string) (*mcp.CallToolResult, any, error) {
	res, err := d.Runner.Run(ctx, args...)
	if err != nil {
		return d.fail(err), nil, nil
	}
	out := res.Stdout
	if res.Stderr != "" {
		if out != "" {
			out += "\n"
		}
		out += res.Stderr
	}
	if res.ExitCode != 0 {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = fmt.Sprintf("argosctl salió con código %d", res.ExitCode)
		}
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}, nil, nil
	}
	return text(out), nil, nil
}

func (d Deps) inc(labels runtime.Labels) {
	if d.Metrics != nil {
		d.Metrics.Inc("argos_mcp_search_total", labels)
	}
}

func (d Deps) fail(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

// writable says whether the caller may write.
//
// The global --read-only blocks every write. A token marked ":ro" is blocked
// too, even when the server is not in read-only mode.
func (d Deps) writable(req *mcp.CallToolRequest) error {
	if d.ReadOnly {
		return fmt.Errorf("el servidor está en modo solo lectura")
	}
	if req != nil && req.Extra != nil {
		if id, ok := d.Auth.Authorize(req.Extra.Header); ok && id.ReadOnly {
			return fmt.Errorf("el token %s es de solo lectura", id.Key)
		}
	}
	return nil
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// allowedKey keeps the tool from writing arbitrary YAML keys.
func allowedKey(key string) bool {
	prefixes := []string{
		"paths.", "defaults.", "filters.", "chunking.", "resources.",
		"qdrant.", "index.", "layout.",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

func snapshotArgs(action, db, name string) []string {
	args := []string{"snapshot", action}
	if name != "" {
		args = append(args, name)
	}
	if db != "" {
		args = append(args, "--db", db)
	}
	return args
}
