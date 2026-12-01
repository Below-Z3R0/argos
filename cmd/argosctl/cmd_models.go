package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/wiring"
)

func taskOrAll(v string) (string, error) {
	switch v {
	case "", "all":
		return "", nil
	case registry.TaskEmbedding, registry.TaskReranker:
		return v, nil
	default:
		return "", fmt.Errorf("%w: --task %q", errUsage, v)
	}
}

// --- models ----------------------------------------------------------------

func cmdModels(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: models <list|catalog|show|install|use|remove|verify|sync>", errUsage)
	}
	switch args[0] {
	case "list":
		return modelsList(args[1:])
	case "catalog":
		return modelsCatalog(args[1:])
	case "show":
		return modelsShow(args[1:])
	case "install":
		return modelsInstall(args[1:], false)
	case "use":
		return modelsInstall(args[1:], true)
	case "remove":
		return modelsRemove(args[1:])
	case "verify":
		return modelsVerify(args[1:])
	case "sync":
		return modelsSync(args[1:])
	default:
		return fmt.Errorf("%w: models %s", errUsage, args[0])
	}
}

func newStore() (*models.Store, config.Config, error) {
	cfg, _, err := loadConfig()
	if err != nil {
		return nil, config.Config{}, err
	}
	return wiring.OpenModels(cfg), cfg, nil
}

func modelsList(args []string) error {
	fs := flag.NewFlagSet("models list", flag.ContinueOnError)
	task := fs.String("task", "", "embedding|reranker")
	all := fs.Bool("all", false, "incluye los no instalados")
	if err := fs.Parse(args); err != nil {
		return err
	}
	t, err := taskOrAll(*task)
	if err != nil {
		return err
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	store, cfg, err := newStore()
	if err != nil {
		return err
	}
	mem := memoryStates(cfg)

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TAREA\tID\tRAM\tDISCO\tINSTALADO\tDEFAULT\tMEMORIA")
	empty := true
	for _, m := range cat.ByTask(t) {
		_, ok := store.Status(m.Task, m.ID)
		installed := "sí"
		if !ok {
			installed = "no"
			if dl, exists := store.State(m.Task, m.ID); exists {
				switch dl.State {
				case "downloading":
					pct := 0.0
					if dl.TotalBytes > 0 {
						pct = float64(dl.DoneBytes) / float64(dl.TotalBytes) * 100
					}
					installed = fmt.Sprintf("descargando %.0f%%", pct)
				case "failed":
					installed = "incompleta"
				}
			}
		}
		if !ok && !*all && installed == "no" {
			continue
		}
		empty = false
		def := "—"
		if (m.Task == registry.TaskEmbedding && cfg.Defaults.Embedding == m.ID) ||
			(m.Task == registry.TaskReranker && cfg.Defaults.Reranker == m.ID) {
			def = "sí"
		}
		memLabel := mem[m.ID]
		if memLabel == "" {
			memLabel = "—"
		}
		fmt.Fprintf(w, "%s\t%s\t%d MB\t%d MB\t%s\t%s\t%s\n",
			m.Task, m.ID, m.Specs.RAMMB, m.Specs.DiskMB, installed, def, memLabel)
	}
	w.Flush()
	if empty {
		fmt.Println("(sin modelos instalados; usá `argosctl models catalog`)")
	}
	return nil
}

func modelsCatalog(args []string) error {
	fs := flag.NewFlagSet("models catalog", flag.ContinueOnError)
	task := fs.String("task", "", "embedding|reranker")
	tier := fs.String("tier", "", "filtra por tier")
	if err := fs.Parse(args); err != nil {
		return err
	}
	t, err := taskOrAll(*task)
	if err != nil {
		return err
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	store, cfg, err := newStore()
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TIER	ID	PARAMS	DIMS/CAPAS	RAM	DISCO	LICENCIA	INSTALADO	DEFAULT")
	for _, m := range cat.ByTask(t) {
		if *tier != "" && m.Tier != *tier {
			continue
		}
		_, ok := store.Status(m.Task, m.ID)
		size := fmt.Sprintf("%dx%d", m.EffectiveDims(), m.Specs.MaxTokens)
		if m.Task == registry.TaskReranker {
			size = fmt.Sprintf("%d capas", m.Specs.DecoderLayers)
			if m.Specs.MaxTokens > 0 {
				size = fmt.Sprintf("%d tok", m.Specs.MaxTokens)
			}
		}
		label := m.Tier
		if m.Default {
			label += "*"
		}
		installed := "sí"
		if !ok {
			installed = "no"
		}
		def := "—"
		if (m.Task == registry.TaskEmbedding && cfg.Defaults.Embedding == m.ID) ||
			(m.Task == registry.TaskReranker && cfg.Defaults.Reranker == m.ID) {
			def = "sí"
		}
		fmt.Fprintf(w, "%s	%s	%s	%s	%d MB	%d MB	%s	%s	%s\n",
			label, m.ID, m.Specs.Params, size, m.Specs.RAMMB, m.Specs.DiskMB, m.License, installed, def)
	}
	w.Flush()
	fmt.Println("\n* = default de su tarea. Ficha completa: argosctl models show <id>")
	return nil
}

func modelsShow(args []string) error {
	fs := flag.NewFlagSet("models show", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: models show <id>", errUsage)
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	m, err := cat.Get(fs.Arg(0))
	if err != nil {
		return err
	}
	store, cfg, err := newStore()
	if err != nil {
		return err
	}
	rec, ok := store.Status(m.Task, m.ID)
	fmt.Printf("%s (%s)\n", m.Name, m.ID)
	fmt.Printf("  tarea      %s · tier %s\n", m.Task, m.Tier)
	fmt.Printf("  params     %s\n", m.Specs.Params)
	if m.Specs.Dims > 0 {
		extra := ""
		if m.EffectiveDims() != m.Specs.Dims {
			extra = fmt.Sprintf(" (default %d)", m.EffectiveDims())
		}
		fmt.Printf("  dims       %d%s\n", m.Specs.Dims, extra)
	}
	if m.Specs.DecoderLayers > 0 {
		fmt.Printf("  capas      %d\n", m.Specs.DecoderLayers)
	}
	if m.Specs.MaxTokens > 0 {
		fmt.Printf("  contexto   %d tokens\n", m.Specs.MaxTokens)
	}
	fmt.Printf("  RAM        %d MB (presupuesto)\n", m.Specs.RAMMB)
	fmt.Printf("  disco      %d MB\n", m.Specs.DiskMB)
	fmt.Printf("  licencia   %s\n", m.License)
	fmt.Printf("  oficial    %s\n", m.Homepage)
	if m.Notes != "" {
		fmt.Printf("  notas      %s\n", m.Notes)
	}
	if ok {
		fmt.Printf("  instalado  sí · %s · %d bytes\n", rec.InstalledAt.Format(time.RFC3339), rec.SizeBytes)
	} else {
		fmt.Printf("  instalado  no\n")
	}
	isDefault := (m.Task == registry.TaskEmbedding && cfg.Defaults.Embedding == m.ID) ||
		(m.Task == registry.TaskReranker && cfg.Defaults.Reranker == m.ID)
	def := "no"
	if isDefault {
		def = "sí"
	}
	fmt.Printf("  default    %s\n", def)
	fmt.Println("  archivos:")
	for _, f := range m.Files {
		pin := "sin pin"
		if f.SHA256 != "" {
			pin = f.SHA256
			// A pin shorter than the display width used to slice out of
			// range; a short pin is still a pin, it just does not need the
			// ellipsis.
			if len(pin) > 12 {
				pin = pin[:12] + "…"
			}
		}
		fmt.Printf("    %-14s %6d MB  %s  %s\n", f.Dest, f.SizeMB, pin, f.URL)
	}
	return nil
}

func catModelTask(cat *registry.Catalog, id string) string {
	if m, err := cat.Get(id); err == nil {
		return m.Task
	}
	return "modelo"
}

func modelsRemove(args []string) error {
	fs := flag.NewFlagSet("models remove", flag.ContinueOnError)
	force := fs.Bool("force", false, "borrar aunque sea el default")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("%w: models remove <id>", errUsage)
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	m, err := cat.Get(fs.Arg(0))
	if err != nil {
		return err
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	isDefault := (m.Task == registry.TaskEmbedding && cfg.Defaults.Embedding == m.ID) ||
		(m.Task == registry.TaskReranker && cfg.Defaults.Reranker == m.ID)
	if isDefault && !*force {
		return fmt.Errorf("%s es el default de %s; usá otro modelo o --force", m.ID, m.Task)
	}
	if !*force {
		mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
		if list, err := mgr.List(); err == nil {
			for _, meta := range list {
				if meta.Model == m.ID {
					return fmt.Errorf("%s lo usa la base %s; cambiala o usá --force", m.ID, meta.Name)
				}
			}
		}
		if state, ok := memoryStates(cfg)[m.ID]; ok {
			return fmt.Errorf("%s está cargado en argosd (%s); usá service unload %s o --force", m.ID, state, m.ID)
		}
	}
	store, _, err := newStore()
	if err != nil {
		return err
	}
	if err := store.Remove(m.Task, m.ID); err != nil {
		return err
	}
	fmt.Printf("%s: eliminado\n", m.ID)
	return nil
}

func modelsVerify(args []string) error {
	fs := flag.NewFlagSet("models verify", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	store, _, err := newStore()
	if err != nil {
		return err
	}
	ids := fs.Args()
	if len(ids) == 0 {
		for _, m := range cat.Models {
			if _, ok := store.Status(m.Task, m.ID); ok {
				ids = append(ids, m.ID)
			}
		}
	}
	if len(ids) == 0 {
		fmt.Println("(nada instalado)")
		return nil
	}
	for _, id := range ids {
		m, err := cat.Get(id)
		if err != nil {
			return err
		}
		if err := store.Verify(m.Task, m.ID, m.Files); err != nil {
			fmt.Printf("%s: %v\n", id, err)
			continue
		}
		fmt.Printf("%s: ok\n", id)
	}
	return nil
}
