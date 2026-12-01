package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Below-Z3R0/argos/internal/config"
	"gopkg.in/yaml.v3"
)

func writeEnv(cfg config.Config) error {
	if _, err := os.Stat(cfg.Paths.Compose); err != nil {
		return err
	}
	body := fmt.Sprintf("# Generado por `argosctl init`. No editar a mano.\nARGOS_HOME=%s\nVAULT_PATH=%s\n",
		cfg.Paths.Home, cfg.Paths.Vault)
	path := filepath.Join(cfg.Paths.Compose, ".env")
	tmp, err := os.CreateTemp(cfg.Paths.Compose, ".env-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// --- config ----------------------------------------------------------------

// configSet writes one key into the configuration file.
//
// The file is written from the stored view (the file and the defaults, no
// environment): a variable that pins a key must not be frozen into the file,
// and the key the user wrote has to be the one that stays in the file.
//
// The warnings talk about the effective configuration: that is the one the
// process is going to use.
func configSet(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("%w: config set <clave> <valor>", errUsage)
	}
	cfgPath, err := config.FilePath()
	if err != nil {
		return err
	}
	stored, err := config.LoadStored(cfgPath)
	if err != nil {
		return err
	}
	if err := setKey(&stored, args[0], args[1]); err != nil {
		return err
	}
	if err := stored.Save(cfgPath); err != nil {
		return err
	}
	if effective, err := config.Load(cfgPath); err == nil && args[0] == "index.dims" {
		warnDimsMismatch(effective)
	}
	warnEnvOverride(args[0])
	fmt.Printf("%s = %s\n", args[0], args[1])
	return nil
}

// warnEnvOverride says that a variable of this environment pins the key that
// was just written: the file will not have effect until the variable is
// gone. It does not block the write.
func warnEnvOverride(key string) {
	env := config.EnvOverrideFor(key)
	if env == "" {
		return
	}
	fmt.Fprintf(os.Stderr, "aviso: %s pisa %s en este entorno; el archivo no tendrá efecto hasta que la variable no esté\n", env, key)
}

func cmdConfig(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: config <path|list|get|set>", errUsage)
	}
	if args[0] == "set" {
		return configSet(args[1:])
	}
	cfg, cfgPath, err := loadConfig()
	if err != nil {
		return err
	}

	switch args[0] {
	case "path":
		fmt.Println(cfgPath)
		return nil
	case "list":
		data, err := yaml.Marshal(cfg)
		if err != nil {
			return err
		}
		fmt.Print(string(data))
		return nil
	case "get":
		if len(args) != 2 {
			return fmt.Errorf("%w: config get <clave>", errUsage)
		}
		v, err := getKey(cfg, args[1])
		if err != nil {
			return err
		}
		fmt.Println(v)
		return nil
	case "reset":
		if len(args) != 2 {
			return fmt.Errorf("%w: config reset <clave>", errUsage)
		}
		if err := resetKey(cfgPath, args[1]); err != nil {
			return err
		}
		effective, _, err := loadConfig()
		if err == nil {
			if v, gerr := getKey(effective, args[1]); gerr == nil {
				fmt.Printf("%s = %s (default)\n", args[1], v)
			}
		}
		return nil
	default:
		return fmt.Errorf("%w: config %s", errUsage, args[0])
	}
}

func getKey(cfg config.Config, key string) (string, error) {
	switch key {
	case "paths.home":
		return cfg.Paths.Home, nil
	case "paths.vault":
		return cfg.Paths.Vault, nil
	case "paths.compose":
		return cfg.Paths.Compose, nil
	case "defaults.embedding":
		return cfg.Defaults.Embedding, nil
	case "defaults.reranker":
		return cfg.Defaults.Reranker, nil
	case "filters.include":
		return strings.Join(cfg.Filters.Include, ","), nil
	case "filters.exclude":
		return strings.Join(cfg.Filters.Exclude, ","), nil
	case "filters.exclude_dirs":
		return strings.Join(cfg.Filters.ExcludeDirs, ","), nil
	case "chunking.max_tokens":
		return fmt.Sprint(cfg.Chunking.MaxTokens), nil
	case "chunking.min_tokens":
		return fmt.Sprint(cfg.Chunking.MinTokens), nil
	case "chunking.overlap":
		return fmt.Sprint(cfg.Chunking.Overlap), nil
	case "resources.mode":
		return cfg.Resources.Mode, nil
	case "resources.devices.embed":
		return cfg.Resources.Devices.Embed, nil
	case "resources.devices.rerank":
		return cfg.Resources.Devices.Rerank, nil
	case "resources.threads":
		return fmt.Sprint(cfg.Resources.Threads), nil
	case "resources.batch":
		return fmt.Sprint(cfg.Resources.Batch), nil
	case "resources.cpu_arena":
		return fmt.Sprint(cfg.Resources.CpuArena), nil
	case "qdrant.url":
		return cfg.Qdrant.URL, nil
	case "qdrant.rest_url":
		return cfg.Qdrant.RESTURL, nil
	case "qdrant.snapshots_path":
		return cfg.Qdrant.SnapshotsPath, nil
	case "search.hybrid":
		return strconv.FormatBool(cfg.Search.Hybrid), nil
	case "service.url":
		return cfg.Service.URL, nil
	case "index.collection":
		return cfg.Index.Collection, nil
	case "index.dims":
		return fmt.Sprint(cfg.Index.Dims), nil
	case "index.quantization":
		return cfg.Index.Quantization, nil
	case "index.upsert_batch":
		return fmt.Sprint(cfg.Index.UpsertBatch), nil
	case "layout.url":
		return cfg.Layout.URL, nil
	case "layout.mode":
		return cfg.Layout.Mode, nil
	default:
		return "", fmt.Errorf("%w: clave %q", errUsage, key)
	}
}

func setKey(cfg *config.Config, key, value string) error {
	list := func() []string {
		var out []string
		for _, v := range strings.Split(value, ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	switch key {
	case "paths.home":
		cfg.Paths.Home = value
	case "paths.vault":
		cfg.Paths.Vault = value
	case "paths.compose":
		cfg.Paths.Compose = value
	case "defaults.embedding":
		cfg.Defaults.Embedding = value
	case "defaults.reranker":
		cfg.Defaults.Reranker = value
	case "filters.include":
		cfg.Filters.Include = list()
	case "filters.exclude":
		cfg.Filters.Exclude = list()
	case "filters.exclude_dirs":
		cfg.Filters.ExcludeDirs = list()
	case "chunking.max_tokens", "chunking.min_tokens", "chunking.overlap":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s debe ser un número", key)
		}
		switch key {
		case "chunking.max_tokens":
			cfg.Chunking.MaxTokens = n
		case "chunking.min_tokens":
			cfg.Chunking.MinTokens = n
		default:
			cfg.Chunking.Overlap = n
		}
	case "service.url":
		cfg.Service.URL = value
	case "qdrant.url":
		cfg.Qdrant.URL = value
	case "qdrant.rest_url":
		cfg.Qdrant.RESTURL = strings.TrimSuffix(value, "/")
	case "qdrant.snapshots_path":
		cfg.Qdrant.SnapshotsPath = value
	case "search.hybrid":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("search.hybrid debe ser true o false")
		}
		cfg.Search.Hybrid = b
	case "index.collection":
		// An empty collection is not a collection: it means "nothing is
		// configured yet". `config reset index.collection` is the way back
		// to the default.
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("index.collection no puede quedar vacío; usá `config reset index.collection`")
		}
		cfg.Index.Collection = value
	case "index.dims":
		if value == "auto" {
			cfg.Index.Dims = 0
			break
		}
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("index.dims debe ser un número o auto")
		}
		cfg.Index.Dims = n
	case "index.quantization":
		cfg.Index.Quantization = value
	case "index.upsert_batch":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("index.upsert_batch debe ser un número")
		}
		if n <= 0 {
			return fmt.Errorf("index.upsert_batch debe ser mayor que 0")
		}
		cfg.Index.UpsertBatch = n
	case "layout.url":
		cfg.Layout.URL = value
	case "layout.mode":
		cfg.Layout.Mode = value
	case "resources.devices.embed":
		cfg.Resources.Devices.Embed = value
	case "resources.devices.rerank":
		cfg.Resources.Devices.Rerank = value
	case "resources.mode":
		cfg.Resources.Mode = value
	case "resources.cpu_arena":
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("resources.cpu_arena debe ser true o false")
		}
		cfg.Resources.CpuArena = b
	case "resources.threads", "resources.batch":
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s debe ser un número", key)
		}
		if key == "resources.threads" {
			cfg.Resources.Threads = n
		} else {
			cfg.Resources.Batch = n
		}
	default:
		return fmt.Errorf("%w: clave %q", errUsage, key)
	}
	return cfg.Validate()
}

// resetKey removes one key from the YAML file so the code default returns.
// It edits the raw document instead of saving the loaded struct, which would
// also materialize every other default.
func resetKey(path, key string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no hay configuración en %s", path)
	}
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	parts := strings.Split(key, ".")
	cur := doc
	for _, part := range parts[:len(parts)-1] {
		next, ok := cur[part].(map[string]any)
		if !ok {
			return fmt.Errorf("clave %q no existe", key)
		}
		cur = next
	}
	last := parts[len(parts)-1]
	if _, ok := cur[last]; !ok {
		return fmt.Errorf("clave %q no existe", key)
	}
	delete(cur, last)
	out, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
