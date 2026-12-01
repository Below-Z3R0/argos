package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/vault"
	"github.com/Below-Z3R0/argos/internal/wiring"
)

func warnDimsMismatch(cfg config.Config) {
	want := cfg.Index.Dims
	if want == 0 {
		if cat, err := registry.LoadEffective(); err == nil {
			if m, err := cat.Get(cfg.Defaults.Embedding); err == nil {
				want = m.EffectiveDims()
			}
		}
	}
	if st, err := wiring.OpenStore(cfg); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		dim, derr := st.CollectionDim(ctx, cfg.Index.Collection)
		cancel()
		defer st.Close()
		if derr == nil && dim != 0 && want != 0 && dim != want {
			fmt.Fprintf(os.Stderr, "aviso: la colección default %s usa %d dims; index.dims=%d solo aplica a bases nuevas\n",
				cfg.Index.Collection, dim, want)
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

// warnDimsMismatch is informational: index.dims only affects new collections,
// so changing it never rewrites an existing base. It still warns when the
// default collection or a registered base would stop matching the embedder.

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
	st, err := wiring.OpenStore(cfg)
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

// validateDims checks the effective dims against the catalogue entry: the
// collection is created with this width and it never changes, so a width the
// model cannot produce leaves a base that cannot be indexed.
func validateDims(m registry.Model, dims int) error {
	if !m.ProducesVectors() {
		return fmt.Errorf("%w: el modelo %s no produce vectores", errUsage, m.ID)
	}
	if dims <= 0 {
		return fmt.Errorf("%w: las dims tienen que ser mayores que cero", errUsage)
	}
	if dims > m.Specs.Dims {
		return fmt.Errorf("las dims %d no entran: el modelo %s produce hasta %d", dims, m.ID, m.Specs.Dims)
	}
	if !m.Specs.MRL && dims != m.Specs.Dims {
		return fmt.Errorf("las dims %d no son las del modelo %s (%d): no es MRL y no soporta truncado", dims, m.ID, m.Specs.Dims)
	}
	return nil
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
