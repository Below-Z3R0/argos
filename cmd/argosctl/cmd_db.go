package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/models"
	"github.com/Below-Z3R0/argos/internal/registry"
	qstore "github.com/Below-Z3R0/argos/internal/store/qdrant"
)

func state(m registry.Model, installed bool, cfg config.Config) string {
	var parts []string
	if installed {
		parts = append(parts, "instalado")
	} else {
		parts = append(parts, "no instalado")
	}
	if (m.Task == registry.TaskEmbedding && cfg.Defaults.Embedding == m.ID) ||
		(m.Task == registry.TaskReranker && cfg.Defaults.Reranker == m.ID) {
		parts = append(parts, "default")
	}
	return strings.Join(parts, " · ")
}

// --- db --------------------------------------------------------------------

func cmdDB(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: db <create|list|info|rm>", errUsage)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	switch args[0] {
	case "create":
		return dbCreate(cfg, mgr, args[1:])
	case "list":
		return dbList(mgr)
	case "info":
		return dbInfo(mgr, args[1:])
	case "stats":
		return dbStats(mgr, args[1:])
	case "docs":
		return dbDocs(mgr, args[1:])
	case "reindex":
		return dbReindex(cfg, mgr, args[1:])
	case "rm":
		return dbRemove(cfg, mgr, args[1:])
	default:
		return fmt.Errorf("%w: db %s", errUsage, args[0])
	}
}

func dbCreate(cfg config.Config, mgr *dbpkg.Manager, args []string) error {
	// Flags are accepted before or after the path: `db create ~/x --name y`
	// is what people type, and the stdlib parser stops at the first argument.
	var name, model string
	var positional []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--name", "-name":
			if i+1 < len(args) {
				i++
				name = args[i]
			}
		case "--model", "-model":
			if i+1 < len(args) {
				i++
				model = args[i]
			}
		default:
			positional = append(positional, args[i])
		}
	}
	if len(positional) != 1 {
		return fmt.Errorf("%w: db create <carpeta> [--name N] [--model M]", errUsage)

	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	modelID := model
	if modelID == "" {
		modelID = cfg.Defaults.Embedding
	}
	m, err := cat.Get(modelID)
	if err != nil {
		return err
	}
	modelStore := models.New(filepath.Join(cfg.Paths.Home, "models"))
	if _, ok := modelStore.Status(m.Task, m.ID); !ok {
		return fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
	}
	dims := effectiveDims(m, cfg.Index.Dims)
	warnTruncation(m, dims)
	meta, err := mgr.Create(dbpkg.Meta{
		Name:         name,
		Source:       positional[0],
		Model:        m.ID,
		Dims:         dims,
		Quantization: cfg.Index.Quantization,
	})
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := st.EnsureCollection(ctx, meta.Collection, meta.Dims, meta.Quantization); err != nil {
		_ = mgr.Remove(meta.Name)
		return err
	}
	if err := st.EnsurePayloadIndexes(ctx, meta.Collection); err != nil {
		_ = mgr.Remove(meta.Name)
		return err
	}

	fmt.Printf("base       %s\n", meta.Name)
	fmt.Printf("origen     %s\n", meta.Source)
	fmt.Printf("colección  %s (%d dims, quant %s)\n", meta.Collection, meta.Dims, orNone(meta.Quantization))
	fmt.Printf("modelo     %s\n", meta.Model)
	return nil
}

func dbList(mgr *dbpkg.Manager) error {
	list, err := mgr.List()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("(sin bases; creá una con `argosctl db create <carpeta>`)")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NOMBRE\tMODELO\tDIMS\tCOLECCIÓN\tORIGEN")
	for _, m := range list {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", m.Name, m.Model, m.Dims, m.Collection, m.Source)
	}
	return w.Flush()
}

func dbInfo(mgr *dbpkg.Manager, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: db info <nombre>", errUsage)
	}
	meta, err := mgr.Get(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("nombre     %s\n", meta.Name)
	fmt.Printf("origen     %s\n", meta.Source)
	fmt.Printf("colección  %s\n", meta.Collection)
	fmt.Printf("modelo     %s (%d dims, quant %s)\n", meta.Model, meta.Dims, orNone(meta.Quantization))
	fmt.Printf("creada     %s\n", meta.Created.Format(time.RFC3339))
	man, err := manifest.Open(mgr.ManifestPath(meta.Name))
	if err == nil {
		defer man.Close()
		if all, err := man.All(); err == nil {
			chunks := 0
			for _, f := range all {
				chunks += len(f.Chunks)
			}
			fmt.Printf("archivos   %d\n", len(all))
			fmt.Printf("chunks     %d\n", chunks)
		}
	}
	return nil
}

func dbRemove(cfg config.Config, mgr *dbpkg.Manager, args []string) error {
	var force bool
	var positional []string
	for _, a := range args {
		if a == "--force" || a == "-force" {
			force = true
			continue
		}
		positional = append(positional, a)
	}
	if len(positional) != 1 {
		return fmt.Errorf("%w: db rm <nombre> [--force]", errUsage)
	}
	meta, err := mgr.Get(positional[0])
	corrupt := false
	if err != nil {
		// Una base con el meta.json ilegible no se puede leer, pero si
		// borrar: es justamente la que el operador necesita sacar. Se sigue
		// con el nombre pedido y la coleccion por convencion.
		if _, statErr := os.Stat(mgr.Dir(positional[0])); statErr != nil {
			return err
		}
		meta = dbpkg.Meta{Name: positional[0], Collection: "argos_" + positional[0]}
		corrupt = true
	}
	if !force {
		return fmt.Errorf("esto borra la base %s y su colección; repetí con --force", meta.Name)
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
		if !corrupt {
			return fmt.Errorf("qdrant no disponible: %w (la base no se borró)", err)
		}
		fmt.Fprintf(os.Stderr, "aviso: qdrant no disponible; la coleccion %s puede quedar huerfana\n", meta.Collection)
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := st.DeleteCollection(ctx, meta.Collection); err != nil {
			st.Close()
			if !corrupt {
				return fmt.Errorf("no se pudo borrar la colección %s: %w (la base no se borró)", meta.Collection, err)
			}
			fmt.Fprintf(os.Stderr, "aviso: no se pudo borrar la coleccion %s: %v\n", meta.Collection, err)
		} else {
			st.Close()
		}
	}
	if err := mgr.Remove(meta.Name); err != nil {
		return err
	}
	fmt.Printf("%s: eliminada\n", meta.Name)
	return nil
}

// --- db stats / docs / reindex ---------------------------------------------

func dbStats(mgr *dbpkg.Manager, args []string) error {
	var name string
	asJSON := false
	for _, a := range args {
		if a == "--json" {
			asJSON = true
			continue
		}
		name = a
	}
	if name == "" {
		return fmt.Errorf("%w: db stats <nombre> [--json]", errUsage)
	}
	meta, err := mgr.Get(name)
	if err != nil {
		return err
	}
	man, err := manifest.Open(mgr.ManifestPath(meta.Name))
	if err != nil {
		return err
	}
	defer man.Close()
	all, err := man.All()
	if err != nil {
		return err
	}
	type stat struct{ files, chunks int }
	byExt := map[string]*stat{}
	for _, f := range all {
		ext := filepath.Ext(f.Rel)
		if ext == "" {
			ext = "(sin extensión)"
		}
		st := byExt[ext]
		if st == nil {
			st = &stat{}
			byExt[ext] = st
		}
		st.files++
		st.chunks += len(f.Chunks)
	}
	exts := make([]string, 0, len(byExt))
	for ext := range byExt {
		exts = append(exts, ext)
	}
	sort.Strings(exts)
	totalFiles, totalChunks := 0, 0
	for _, ext := range exts {
		st := byExt[ext]
		totalFiles += st.files
		totalChunks += st.chunks
	}
	if asJSON {
		byExtJSON := make(map[string]map[string]int, len(byExt))
		for ext, st := range byExt {
			byExtJSON[ext] = map[string]int{"files": st.files, "chunks": st.chunks}
		}
		out := map[string]any{
			"db":     meta.Name,
			"files":  totalFiles,
			"chunks": totalChunks,
			"by_ext": byExtJSON,
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TIPO	ARCHIVOS	CHUNKS")
	for _, ext := range exts {
		st := byExt[ext]
		fmt.Fprintf(w, "%s	%d	%d\n", ext, st.files, st.chunks)
	}
	fmt.Fprintf(w, "total	%d	%d\n", totalFiles, totalChunks)
	return w.Flush()
}

func dbDocs(mgr *dbpkg.Manager, args []string) error {
	var name string
	offset, limit := 0, 50
	asJSON := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--offset":
			if i+1 >= len(args) {
				return fmt.Errorf("%w: --offset necesita un numero", errUsage)
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return fmt.Errorf("%w: --offset debe ser un entero >= 0", errUsage)
			}
			offset = n
		case "--limit":
			if i+1 >= len(args) {
				return fmt.Errorf("%w: --limit necesita un numero", errUsage)
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				return fmt.Errorf("%w: --limit debe ser un entero >= 0", errUsage)
			}
			limit = n
		default:
			name = args[i]
		}
	}
	if name == "" {
		return fmt.Errorf("%w: db docs <nombre> [--offset N] [--limit N] [--json]", errUsage)
	}
	meta, err := mgr.Get(name)
	if err != nil {
		return err
	}
	man, err := manifest.Open(mgr.ManifestPath(meta.Name))
	if err != nil {
		return err
	}
	defer man.Close()
	all, err := man.All()
	if err != nil {
		return err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Rel < all[j].Rel })
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	if asJSON {
		type doc struct {
			Path   string `json:"path"`
			Chunks int    `json:"chunks"`
			Hash   string `json:"hash"`
		}
		docs := make([]doc, 0, end-offset)
		for _, f := range all[offset:end] {
			docs = append(docs, doc{Path: f.Rel, Chunks: len(f.Chunks), Hash: f.Hash})
		}
		out, err := json.MarshalIndent(map[string]any{
			"db": meta.Name, "total": len(all), "offset": offset, "limit": limit, "documents": docs,
		}, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ARCHIVO\tCHUNKS\tHASH")
	for _, f := range all[offset:end] {
		fmt.Fprintf(w, "%s\t%d\t%s\n", f.Rel, len(f.Chunks), firstN(f.Hash, 10))
	}
	w.Flush()
	fmt.Printf("\n%d de %d documentos\n", end-offset, len(all))
	return nil
}

func dbReindex(cfg config.Config, mgr *dbpkg.Manager, args []string) error {
	var name, newModel string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--new-model":
			if i+1 < len(args) {
				i++
				newModel = args[i]
			}
		default:
			name = args[i]
		}
	}
	if name == "" {
		return fmt.Errorf("%w: db reindex <nombre> [--new-model M]", errUsage)
	}
	meta, err := mgr.Get(name)
	if err != nil {
		return err
	}
	model := meta.Model
	if newModel != "" {
		model = newModel
	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return err
	}
	m, err := cat.Get(model)
	if err != nil {
		return err
	}
	dims := meta.Dims
	if model != meta.Model {
		dims = effectiveDims(m, cfg.Index.Dims)
		warnTruncation(m, dims)
	}
	modelStore := models.New(filepath.Join(cfg.Paths.Home, "models"))
	if _, ok := modelStore.Status(m.Task, m.ID); !ok {
		return fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
	}
	// New generation: a fresh base over the same source, so the old index
	// stays searchable until the new one finishes.
	baseName := name + "-v2"
	for i := 3; i < 100; i++ {
		if _, err := mgr.Get(baseName); err != nil {
			break
		}
		baseName = fmt.Sprintf("%s-v%d", name, i)
	}
	fresh, err := mgr.CreateGeneration(dbpkg.Meta{
		Name:         baseName,
		Source:       meta.Source,
		Collection:   "argos_" + baseName,
		Model:        model,
		Dims:         dims,
		Quantization: meta.Quantization,
	})
	if err != nil {
		return err
	}
	fmt.Printf("nueva generación: %s (%s, %d dims, colección %s)\n", fresh.Name, fresh.Model, fresh.Dims, fresh.Collection)
	fmt.Printf("siguiente paso: argosctl index --db %s\n", fresh.Name)
	return nil
}
