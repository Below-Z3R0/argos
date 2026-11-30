package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
)

func modelsInstall(args []string, use bool) error {
	fs := flag.NewFlagSet("models install", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "no pedir confirmación")
	allow := fs.Bool("allow-unpinned", false, "instalar aunque falte sha256")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("%w: falta el id del modelo", errUsage)

	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	store, cfg, err := newStore()
	if err != nil {
		return err
	}

	for _, id := range fs.Args() {
		m, err := cat.Get(id)
		if err != nil {
			return err
		}
		if _, ok := store.Status(m.Task, m.ID); !ok {
			fmt.Printf("%s: %d MB desde %s (%s)\n", m.ID, m.Specs.DiskMB, m.Files[0].URL, m.License)
			if !*yes {
				fmt.Print("¿instalar? [y/N] ")
				var answer string
				fmt.Scanln(&answer)
				if strings.ToLower(strings.TrimSpace(answer)) != "y" {
					return fmt.Errorf("%w: instalación cancelada", errUsage)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			last := time.Now()
			err = store.Install(ctx, m, models.Options{
				AllowUnpinned: *allow,
				Progress: func(done, total int64) {
					if time.Since(last) < time.Second && done < total {
						return
					}
					pct := 0.0
					if total > 0 {
						pct = float64(done) / float64(total) * 100
					}
					fmt.Printf("\r  %s: %3.0f%%  %.0f/%.0f MB", m.ID, pct, float64(done)/(1<<20), float64(total)/(1<<20))
					last = time.Now()
				},
			})
			cancel()
			if err != nil {
				return err
			}
			fmt.Printf("\r  %s: instalado\n", m.ID)
		} else {
			fmt.Printf("%s: ya instalado\n", m.ID)
		}

		if use {
			if err := setDefault(&cfg, m); err != nil {
				return err
			}
		}
	}
	if use {
		cfgPath, err := config.FilePath()
		if err != nil {
			return err
		}
		// Se guarda lo que el archivo tiene: una variable del entorno que
		// pisa una clave no queda congelada en el archivo.
		stored, err := config.LoadStored(cfgPath)
		if err != nil {
			return err
		}
		stored.Defaults = cfg.Defaults
		if err := stored.Save(cfgPath); err != nil {
			return err
		}
		if catModelTask(cat, fs.Arg(0)) == registry.TaskEmbedding {
			if m, err := cat.Get(cfg.Defaults.Embedding); err == nil {
				warnDefaultDims(cfg, effectiveDims(m, cfg.Index.Dims))
			}
		}
		fmt.Printf("default %s: %s\n", catModelTask(cat, fs.Arg(0)), fs.Arg(0))
	}
	return nil
}

func setDefault(cfg *config.Config, m registry.Model) error {
	switch m.Task {
	case registry.TaskEmbedding:
		cfg.Defaults.Embedding = m.ID
	case registry.TaskReranker:
		cfg.Defaults.Reranker = m.ID
	default:
		return fmt.Errorf("unknown task %q", m.Task)
	}
	return nil
}

// modelsSync downloads the files of the selected models, computes their
// sha256, and writes the pins to the user catalogue. It is a maintainer
// command: it is the only one that touches the network without installing.
func modelsSync(args []string) error {
	fs := flag.NewFlagSet("models sync", flag.ContinueOnError)
	all := fs.Bool("all", false, "todos los modelos del catálogo")
	fromStore := fs.Bool("from-store", false, "hashear los archivos ya instalados en vez de descargarlos")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	var targets []registry.Model
	if *all {
		targets = cat.Models
	} else {
		for _, id := range fs.Args() {
			m, err := cat.Get(id)
			if err != nil {
				return err
			}
			targets = append(targets, m)
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("%w: models sync <id>... | --all", errUsage)
	}

	out := registry.Catalog{Version: cat.Version, Updated: time.Now().Format("2006-01-02")}
	client := &http.Client{Timeout: 30 * time.Minute}
	store, _, err := newStore()
	if err != nil {
		return err
	}
	for _, m := range targets {
		for i := range m.Files {
			fmt.Printf("%s/%s: calculando sha256…\n", m.ID, m.Files[i].Dest)
			var sum string
			var size int64
			if *fromStore {
				dir, derr := store.Dir(m.Task, m.ID)
				if derr != nil {
					return derr
				}
				sum, size, err = hashFileAt(filepath.Join(dir, m.Files[i].Dest))
			} else {
				sum, size, err = hashURL(context.Background(), client, m.Files[i].URL)
			}
			if err != nil {
				return err
			}
			m.Files[i].SHA256 = sum
			if m.Files[i].SizeBytes == 0 {
				m.Files[i].SizeBytes = size
			}
		}
		out.Models = append(out.Models, m)
	}
	path, err := registry.UserCatalogPath()
	if err != nil {
		return err
	}
	data, err := registry.Marshal(out)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("pines escritos en %s\n", path)
	return nil
}

// hashFileAt returns the sha256 and size of a local file.
func hashFileAt(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// hashURL downloads a URL and returns its sha256 and size without storing it.
func hashURL(ctx context.Context, client *http.Client, url string) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("%s: %s", url, resp.Status)
	}
	h := sha256.New()
	n, err := io.Copy(h, resp.Body)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
