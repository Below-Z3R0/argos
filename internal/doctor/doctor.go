// Package doctor probes the environment and reports what is wrong, without
// printing: the CLI decides how a result looks.
//
// The checks live here and not in the command because a probe that cannot be
// tested is a probe that breaks silently. Every probe returns a value and the
// caller formats it, so the same environment can be reported to a terminal, to
// a test or to a JSON payload later.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/resources"
	"github.com/Below-Z3R0/argos/internal/runtime"
	"github.com/Below-Z3R0/argos/internal/wiring"
)

// Status is the outcome of a probe. The symbol is not part of it: the caller
// decides how a status looks.
type Status int

const (
	// OK means the thing the probe looks for is there and works.
	OK Status = iota
	// Fail means the probe found something that has to be fixed.
	Fail
	// Info is neither pass nor fail: the probe reports a fact.
	Info
)

// Check is one line of the report. Text is the value, never the symbol.
type Check struct {
	Label  string
	Text   string
	Status Status
}

// Run probes the environment in the order an operator reads it: the config,
// the paths it points at, the models it needs, the services it talks to and
// the hardware it runs on.
//
// A check that cannot be made is not an error: the report says what it found
// and the caller decides if that is a problem.
func Run(cfg config.Config) []Check {
	var out []Check
	add := func(label string, st Status, format string, args ...any) {
		out = append(out, Check{Label: label, Text: fmt.Sprintf(format, args...), Status: st})
	}

	if err := cfg.Validate(); err != nil {
		add("config", Fail, "%v", err)
	} else {
		add("config", OK, "válida")
	}

	if err := ensureWritable(cfg.Paths.Home); err != nil {
		add("home", Fail, "%v", err)
	} else {
		add("home", OK, "%s", cfg.Paths.Home)
	}

	if st, err := os.Stat(cfg.Paths.Vault); err != nil {
		add("vault", Fail, "%v", err)
	} else if !st.IsDir() {
		add("vault", Fail, "no es un directorio")
	} else {
		add("vault", OK, "%s", cfg.Paths.Vault)
	}

	cat, err := registry.LoadEffective()
	if err != nil {
		add("catálogo", Fail, "%v", err)
		return out
	}
	store := wiring.OpenModels(cfg)
	for _, task := range []string{registry.TaskEmbedding, registry.TaskReranker} {
		m, err := cat.Default(task)
		if err != nil {
			add(task, Fail, "%v", err)
			continue
		}
		if _, installed := store.Status(m.Task, m.ID); installed {
			add(task, OK, "%s instalado", m.ID)
		} else {
			add(task, Fail, "%s no instalado (argosctl models install %s)", m.ID, m.ID)
		}
	}

	// Qdrant: reachable and consistent with the configured dimension.
	if st, serr := wiring.OpenStore(cfg); serr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		dim, derr := st.CollectionDim(ctx, cfg.Index.Collection)
		cancel()
		st.Close()
		switch {
		case derr != nil:
			// A missing collection is normal before the first index.
			add("qdrant", Info, "%s: colección %s todavía no existe", cfg.Qdrant.URL, cfg.Index.Collection)
		case cfg.Index.Dims > 0 && dim != cfg.Index.Dims:
			add("qdrant", Fail, "%s tiene %d dims y la config %d", cfg.Index.Collection, dim, cfg.Index.Dims)
		default:
			add("qdrant", OK, "%s · %s (%d dims, quant %s)", cfg.Qdrant.URL, cfg.Index.Collection, dim, orNone(cfg.Index.Quantization))
		}
	} else if !errors.Is(serr, wiring.ErrInvalidURL) {
		// Una URL mal formada no se reportaba antes (el parseo estaba
		// aparte y su error se ignoraba): el doctor sigue en silencio.
		add("qdrant", Fail, "%v", serr)
	}

	// Docling is optional: it is reported, not required.
	if cfg.Layout.URL != "" && cfg.Layout.Mode != "never" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(cfg.Layout.URL, "/")+"/health", nil)
		if err == nil {
			if resp, lerr := http.DefaultClient.Do(req); lerr == nil {
				resp.Body.Close()
				add("layout", OK, "%s (%s)", cfg.Layout.URL, cfg.Layout.Mode)
			} else {
				add("layout", Info, "%s no responde (opcional; se usa pdftotext)", cfg.Layout.URL)
			}
		} else {
			add("layout", Info, "%s no responde (opcional; se usa pdftotext)", cfg.Layout.URL)
		}
		cancel()
	}

	gpus := resources.Detect()
	providers, perr := embed.AvailableProviders(ortLib(cfg))
	if perr != nil {
		add("runtime", Fail, "%v", perr)
	} else {
		add("runtime", OK, "EP disponibles: %s", strings.Join(orNoneList(providers), ", "))
	}
	if len(gpus) == 0 {
		add("gpu", Info, "ninguna detectada (CPU)")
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
			add("gpu", OK, "card%d %s %s · driver %s · %s (%s)%s", g.Index, g.Vendor, kind, g.Driver, g.Provider(), avail, name)
		}
		if best, ok := resources.Best(gpus); ok {
			add("device", OK, "%s → %s (embed %s, rerank %s)", best.Vendor, best.Provider(), cfg.Resources.Devices.Embed, cfg.Resources.Devices.Rerank)
		}
	}

	if path, err := exec.LookPath("docker"); err == nil {
		add("docker", OK, "%s", path)
	} else {
		add("docker", Info, "no encontrado (normal dentro de un contenedor; los límites del host no aplican)")
	}
	return out
}

// ensureWritable checks that the directory exists and accepts a file: a home
// that cannot be written to fails later, in the middle of an index.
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

// ortLib prefers the bundled runtime over the system package, which may be
// older than the ONNX API the binding needs.
func ortLib(cfg config.Config) string {
	lib := runtime.DiscoverRuntime(cfg.Paths.Home)
	if lib == "/usr/lib/libonnxruntime.so" {
		return ""
	}
	return lib
}

// orNone names the empty quantization: the report has to say something.
func orNone(v string) string {
	if v == "" {
		return "none"
	}
	return v
}

// orNoneList names the empty list of providers: "ninguno" reads better than
// an empty line.
func orNoneList(values []string) []string {
	if len(values) == 0 {
		return []string{"ninguno"}
	}
	return values
}

// containsString reports whether the list has the value.
func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
