package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Below-Z3R0/argos/internal/embed"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/resources"
	qstore "github.com/Below-Z3R0/argos/internal/store/qdrant"
)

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

// --- doctor ----------------------------------------------------------------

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
