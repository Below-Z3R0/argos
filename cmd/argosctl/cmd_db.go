package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/wiring"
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
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}
	mgr := dbpkg.New(filepath.Join(cfg.Paths.Home, "dbs"))
	switch args[0] {
	case "create":
		meta, err := dbCreate(cfg, mgr, args[1:])
		if err != nil {
			return err
		}
		return setInitialCollection(cfg, cfgPath, meta.Collection)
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

func dbCreate(cfg config.Config, mgr *dbpkg.Manager, args []string) (dbpkg.Meta, error) {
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
		return dbpkg.Meta{}, fmt.Errorf("%w: db create <carpeta> [--name N] [--model M]", errUsage)

	}
	cat, err := registry.LoadEffective()
	if err != nil {
		return dbpkg.Meta{}, err
	}
	modelID := model
	if modelID == "" {
		modelID = cfg.Defaults.Embedding
	}
	m, err := cat.Get(modelID)
	if err != nil {
		return dbpkg.Meta{}, err
	}
	modelStore := wiring.OpenModels(cfg)
	if _, ok := modelStore.Status(m.Task, m.ID); !ok {
		return dbpkg.Meta{}, fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
	}
	dims := effectiveDims(m, cfg.Index.Dims)
	// The dims de la base van a la colección y no se pueden cambiar: una
	// base con una medida que el modelo no produce queda sin indexar.
	if err := validateDims(m, dims); err != nil {
		return dbpkg.Meta{}, err
	}
	warnTruncation(m, dims)

	st, err := wiring.OpenStore(cfg)
	if err != nil {
		return dbpkg.Meta{}, err
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The base and its collection are one operation: if the collection does
	// not end up ready, the base is removed and nothing is left behind.
	meta, err := mgr.CreateWithCollection(ctx, st, dbpkg.Meta{
		Name:         name,
		Source:       positional[0],
		Model:        m.ID,
		Dims:         dims,
		Quantization: cfg.Index.Quantization,
	})
	if err != nil {
		return dbpkg.Meta{}, err
	}

	fmt.Printf("base       %s\n", meta.Name)
	fmt.Printf("origen     %s\n", meta.Source)
	fmt.Printf("colección  %s (%d dims, quant %s)\n", meta.Collection, meta.Dims, orNone(meta.Quantization))
	fmt.Printf("modelo     %s\n", meta.Model)
	return meta, nil
}

// setInitialCollection points index.collection at the collection of the base
// that was just created, but only when it is empty: the first base is the
// initial configuration of the index. A collection that is already set is
// the user's choice and this command does not touch it.
func setInitialCollection(cfg config.Config, cfgPath, collection string) error {
	if cfg.Index.Collection != "" {
		return nil
	}
	// Se guarda lo que el archivo tiene: una variable del entorno que pisa
	// una clave no queda congelada en el archivo.
	stored, err := config.LoadStored(cfgPath)
	if err != nil {
		return fmt.Errorf("la base se creó pero no pude leer %s: %w", cfgPath, err)
	}
	stored.Index.Collection = collection
	if err := stored.Save(cfgPath); err != nil {
		return fmt.Errorf("la base se creó pero no pude guardar index.collection en %s: %w", cfgPath, err)
	}
	fmt.Printf("index.collection  %s (configuración inicial)\n", collection)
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
	st, err := wiring.OpenStore(cfg)
	if err != nil {
		// Una URL mal formada no es "Qdrant caído": es un error de
		// configuración, y no se sigue de largo como el store caído.
		if errors.Is(err, wiring.ErrInvalidURL) {
			return err
		}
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
	// offset + limit can wrap when limit is MaxInt, and the wrap turns the
	// slice bounds into a panic. Compute the end without adding when the
	// window would run past the end anyway.
	end := len(all)
	if limit < len(all)-offset {
		end = offset + limit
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
		// La generación nueva tiene su propia colección: sus dims tienen
		// que ser las que el modelo nuevo produce.
		if err := validateDims(m, dims); err != nil {
			return err
		}
		warnTruncation(m, dims)
	}
	modelStore := wiring.OpenModels(cfg)
	if _, ok := modelStore.Status(m.Task, m.ID); !ok {
		return fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
	}
	// New generation: a fresh base over the same source, so the old index
	// stays searchable until the new one finishes.
	fresh, err := mgr.CreateNextGeneration(dbpkg.GenerationSpec{
		Parent:       name,
		Source:       meta.Source,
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
