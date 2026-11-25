// Command argosctl is the host-side CLI for Argos.
//
// It runs on the machine that owns the corpus: it creates databases, installs
// models, and reads container state. The service itself (argosd) runs in the
// container; this binary talks to it over HTTP.
package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/runtime"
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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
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

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
