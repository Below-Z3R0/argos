// Package config loads and persists the user configuration.
//
// The file is YAML, missing values fall back to defaults, and saving is
// atomic: a crash mid-write must never leave a truncated config.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// maxCatalogDims is the biggest vector size any model of the catalogue can
// produce (internal/registry/catalog.yaml). The catalogue is not importable
// from here: internal/registry imports internal/config, so the check would
// be an import cycle. The constant is kept in sync by the external test
// (catalog_bounds_test.go), which reads the real catalogue.
const maxCatalogDims = 1024

// defaultEmbeddingMaxTokens is the context the default embedding model of the
// catalogue accepts (internal/registry/catalog.yaml, qwen3-embed-0.6b). The
// catalogue is not importable from here for the same reason as maxCatalogDims;
// the external test keeps this number tied to the real entry.
const defaultEmbeddingMaxTokens = 4096

// DefaultUpsertBatch is the number of points per upsert call when the
// configuration does not say. It is the batch of the *upsert*, not the one
// of the embedder (resources.batch): the points are already in memory, so
// the batch only decides how big each write to Qdrant is.
const DefaultUpsertBatch = 64

// Config is the on-disk configuration.
type Config struct {
	Paths     Paths     `yaml:"paths"`
	Defaults  Defaults  `yaml:"defaults"`
	Filters   Filters   `yaml:"filters"`
	Chunking  Chunking  `yaml:"chunking"`
	Qdrant    Qdrant    `yaml:"qdrant"`
	Service   Service   `yaml:"service"`
	Layout    Layout    `yaml:"layout"`
	Index     Index     `yaml:"index"`
	Search    Search    `yaml:"search"`
	Resources Resources `yaml:"resources"`
}

// Chunking controls passage size. The defaults follow the 400–512 token
// consensus: NVIDIA found 128 tokens worst and 512–1024 best, FloTorch found
// 512 the best end-to-end, and Anthropic's numbers assume 800.
type Chunking struct {
	MaxTokens int `yaml:"max_tokens"`
	MinTokens int `yaml:"min_tokens"`
	Overlap   int `yaml:"overlap"`
}

// Qdrant is the vector store endpoint.
type Qdrant struct {
	URL     string `yaml:"url"` // host:port
	RESTURL string `yaml:"rest_url"`
	// SnapshotsPath is the directory inside the Qdrant container. Restoring
	// by file:// needs the path Qdrant sees, not the host mount point.
	SnapshotsPath string `yaml:"snapshots_path"`
}

// Service points at argosd. When reachable, the CLI uses it instead of loading
// the model itself.
type Service struct {
	URL string `yaml:"url"`
}

// Layout configures the optional docling-serve sidecar for OCR and complex
// PDF layouts.
type Layout struct {
	URL  string `yaml:"url"`
	Mode string `yaml:"mode"` // auto | always | never
}

// Index names the collection.
type Index struct {
	// Collection is the collection of the index without a base. It is
	// empty by default: the system has no collection until a base is
	// created, and `db create` sets this one. A name that points to
	// nothing is a search that finds nothing (and an error that says
	// so).
	Collection string `yaml:"collection"`
	// Dims overrides the model's default vector size (0 = the model's
	// default, see the catalogue). Changing it changes the vector space: it
	// requires a new collection.
	Dims int `yaml:"dims"`
	// Quantization compresses stored vectors: none | int8.
	Quantization string `yaml:"quantization"`
	// UpsertBatch is the number of points per upsert call. It is not the
	// batch of the embedder (that one is resources.batch): these points are
	// already in memory, so a big batch only raises the RAM peak.
	UpsertBatch int `yaml:"upsert_batch"`
}

// UpsertBatchOrDefault returns the batch size to use for the upsert: the
// configured one, or the default when the configuration left it at zero.
func (i Index) UpsertBatchOrDefault() int {
	if i.UpsertBatch > 0 {
		return i.UpsertBatch
	}
	return DefaultUpsertBatch
}

// Search controls retrieval. Dense-only is kept as a comparison and debugging
// mode; hybrid is the default because sparse handles exact terms that the
// embedding blurs.
type Search struct {
	Hybrid bool `yaml:"hybrid"`
}

// Filters decide what the indexer reads. The default is Markdown only: a vault
// full of binaries and attachments should not be indexed by accident.
type Filters struct {
	Include     []string `yaml:"include"`
	Exclude     []string `yaml:"exclude"`
	ExcludeDirs []string `yaml:"exclude_dirs"`
}

// Paths are the host directories Argos uses. State never lives inside the
// corpus: Home is a reserved directory, Vault is the read-only source.
type Paths struct {
	Home  string `yaml:"home"`
	Vault string `yaml:"vault"`
	// Compose is the checkout where `argosctl init` writes the stack's
	// .env. It is left out of the file when empty: an empty value would
	// shadow the detected default forever, because the file wins over the
	// default.
	Compose string `yaml:"compose,omitempty"`
}

// Defaults pins one model per task.
type Defaults struct {
	Embedding string `yaml:"embedding"`
	Reranker  string `yaml:"reranker"`
}

// Resources holds application-level tuning. Container limits are not here:
// they belong to Docker and are set through `argosctl resources`.
type Resources struct {
	Mode       string  `yaml:"mode"`
	Devices    Devices `yaml:"devices"`
	Threads    int     `yaml:"threads"`
	Batch      int     `yaml:"batch"`
	PauseAtPct int     `yaml:"pause_at_pct"`
	// CpuArena keeps ONNX Runtime's CPU arena. The arena never returns memory
	// to the system, so unloading a model leaves the RSS high. Off by default:
	// RSS follows real use and `unload` gives the memory back.
	CpuArena bool `yaml:"cpu_arena"`
}

// Devices chooses the execution provider per model. `auto` picks a discrete
// GPU when present, then the integrated one, then CPU.
type Devices struct {
	Embed  string `yaml:"embed"`
	Rerank string `yaml:"rerank"`
}

// Default returns the configuration used when no file exists.
//
// It reads no environment: these are the values of the binary, nothing else.
// The environment is applied by Load, after the file, so that a variable
// wins over the file without touching the disk.
func Default() Config {
	return Config{
		Paths: Paths{
			Home:    homeDefault(),
			Vault:   vaultDefault(),
			Compose: composeDefault(),
		},
		Defaults: Defaults{
			Embedding: "qwen3-embed-0.6b",
			Reranker:  "bge-reranker-v2-m3-int8",
		},
		Filters: Filters{
			Include:     []string{".md"},
			ExcludeDirs: []string{".git", ".obsidian", ".rag", ".trash", "node_modules", "venv", ".venv"},
		},
		Chunking:  Chunking{MaxTokens: 800, MinTokens: 500, Overlap: 120},
		Qdrant:    Qdrant{URL: "127.0.0.1:6334", SnapshotsPath: "/qdrant/snapshots"},
		Service:   Service{URL: "http://127.0.0.1:7712"},
		Layout:    Layout{URL: "http://127.0.0.1:5001", Mode: "auto"},
		Index:     Index{Collection: "", Dims: 0, Quantization: "int8", UpsertBatch: DefaultUpsertBatch},
		Search:    Search{Hybrid: true},
		Resources: Resources{Mode: "auto", Devices: Devices{Embed: "auto", Rerank: "auto"}, Threads: 0, Batch: 1, PauseAtPct: 90},
	}
}

// envOverride is one environment variable and the configuration field it
// overrides. The environment wins over the file: the deployment overrides
// the persisted state without editing the disk.
type envOverride struct {
	// env is the name of the variable.
	env string
	// key is the configuration key, as the CLI names it ("paths.home").
	key string
	// read returns the value of the variable, or "" when it is not set.
	read func() string
	// apply writes the value into the configuration.
	apply func(*Config, string)
}

// envOverrides is the whole table env → campo. A variable that is not here
// does not override anything.
var envOverrides = []envOverride{
	{
		env:   "ARGOS_QDRANT_URL",
		key:   "qdrant.url",
		read:  func() string { return envOr("ARGOS_QDRANT_URL") },
		apply: func(c *Config, v string) { c.Qdrant.URL = v },
	},
	{
		env:   "ARGOS_SERVICE_URL",
		key:   "service.url",
		read:  func() string { return envText("ARGOS_SERVICE_URL") },
		apply: func(c *Config, v string) { c.Service.URL = v },
	},
	{
		env:   "ARGOS_LAYOUT_URL",
		key:   "layout.url",
		read:  func() string { return envText("ARGOS_LAYOUT_URL") },
		apply: func(c *Config, v string) { c.Layout.URL = v },
	},
	{
		env:   "ARGOS_LAYOUT",
		key:   "layout.mode",
		read:  func() string { return envText("ARGOS_LAYOUT") },
		apply: func(c *Config, v string) { c.Layout.Mode = v },
	},
	{
		env:   "ARGOS_HOME",
		key:   "paths.home",
		read:  func() string { return envPath("ARGOS_HOME") },
		apply: func(c *Config, v string) { c.Paths.Home = v },
	},
	{
		env:   "ARGOS_VAULT",
		key:   "paths.vault",
		read:  func() string { return envPath("ARGOS_VAULT") },
		apply: func(c *Config, v string) { c.Paths.Vault = v },
	},
	{
		env:   "ARGOS_COMPOSE_DIR",
		key:   "paths.compose",
		read:  func() string { return envPath("ARGOS_COMPOSE_DIR") },
		apply: func(c *Config, v string) { c.Paths.Compose = v },
	},
}

// applyEnv writes the environment over the configuration: the env wins over
// the file. A variable that is not set, or that is blank, changes nothing.
func applyEnv(cfg *Config) {
	for _, o := range envOverrides {
		v := o.read()
		if v == "" {
			continue
		}
		o.apply(cfg, v)
	}
}

// EnvOverrideFor returns the environment variable that pins the given
// configuration key in this environment, or "" when no variable does. It is
// what `config set` uses to warn that the key it writes will not take
// effect while the variable is exported.
func EnvOverrideFor(key string) string {
	for _, o := range envOverrides {
		if o.key != key {
			continue
		}
		if o.read() == "" {
			return ""
		}
		return o.env
	}
	return ""
}

// FilePath is where the config lives: inside the state root, next to the
// models and the bases, so moving or backing up ARGOS_HOME carries the
// configuration with it. ARGOS_CONFIG overrides the whole path.
func FilePath() (string, error) {
	if p := os.Getenv("ARGOS_CONFIG"); p != "" {
		return p, nil
	}
	home := defaultHome()
	if home == "" {
		return "", errors.New("cannot resolve the home directory")
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("the home directory must be absolute, got %q", home)
	}
	return filepath.Join(home, "config.yaml"), nil
}

// Load reads path and applies the environment over it: the env wins over
// the file and the file wins over the defaults.
//
// A missing file is not an error: it returns the defaults.
func Load(path string) (Config, error) {
	cfg, err := loadFile(path)
	if err != nil {
		return Config{}, err
	}
	applyEnv(&cfg)
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// LoadStored reads path as it is stored: the file wins over the defaults and
// the environment is not applied.
//
// It is what `config set` writes back: a variable that pins a key must not
// be frozen into the file, and the key the user wrote has to be the one
// that stays in the file.
func LoadStored(path string) (Config, error) {
	cfg, err := loadFile(path)
	if err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// loadFile reads path over the defaults, without the environment.
func loadFile(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		// The defaults are a config too: they have to pass the same
		// validation as one read from the disk.
		return cfg, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	if err := decodeStrict(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	// The paths written in the file can use "~": they are resolved here,
	// before the validation that demands absolute paths.
	cfg.Paths.Home = expandTilde(cfg.Paths.Home)
	cfg.Paths.Vault = expandTilde(cfg.Paths.Vault)
	cfg.Paths.Compose = expandTilde(cfg.Paths.Compose)
	// An empty compose in the file means "not set": the default detects the
	// checkout. The file wins over the default everywhere else, so without
	// this a stale empty value would freeze the compose at "no checkout".
	if cfg.Paths.Compose == "" {
		cfg.Paths.Compose = composeDefault()
	}
	return cfg, nil
}

// decodeStrict unmarshals the document rejecting the keys it does not know.
// A typo ("chuncking:" instead of "chunking:") has to fail: silently
// keeping the default makes the user believe they configured something they
// did not.
func decodeStrict(data []byte, cfg *Config) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return nil // an empty file: the defaults stand
		}
		return err
	}
	// A second document in the same file is a mistake, not a merge.
	var extra yaml.Node
	err := dec.Decode(&extra)
	switch {
	case err == nil:
		return errors.New("the config file must contain a single document")
	case errors.Is(err, io.EOF):
		return nil
	default:
		return err
	}
}

// Save writes the config atomically, creating its directory.
func (c Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Validate rejects values that would fail later with a confusing error.
func (c Config) Validate() error {
	if c.Paths.Home == "" {
		return errors.New("paths.home is required")
	}
	if !filepath.IsAbs(c.Paths.Home) {
		return fmt.Errorf("paths.home must be absolute, got %q", c.Paths.Home)
	}
	// The vault is the corpus root: it is read the same way the home is
	// and a relative path would be resolved against whatever directory the
	// binary happens to run in.
	if c.Paths.Vault == "" {
		return errors.New("paths.vault is required")
	}
	if !filepath.IsAbs(c.Paths.Vault) {
		return fmt.Errorf("paths.vault must be absolute, got %q", c.Paths.Vault)
	}
	// An empty compose is legal: it means "no checkout found" and `argosctl
	// init` skips the compose step. A relative one is not.
	if c.Paths.Compose != "" && !filepath.IsAbs(c.Paths.Compose) {
		return fmt.Errorf("paths.compose must be absolute, got %q", c.Paths.Compose)
	}
	switch c.Resources.Mode {
	case "", "auto", "cpu", "gpu", "mixed":
	default:
		return fmt.Errorf("resources.mode %q is not auto|cpu|gpu|mixed", c.Resources.Mode)
	}
	if c.Qdrant.URL == "" {
		return errors.New("qdrant.url is required")
	}
	switch c.Layout.Mode {
	case "", "auto", "always", "never":
	default:
		return fmt.Errorf("layout.mode %q is not auto|always|never", c.Layout.Mode)
	}
	switch c.Index.Quantization {
	case "", "none", "int8":
	default:
		return fmt.Errorf("index.quantization %q is not none|int8", c.Index.Quantization)
	}
	if c.Index.Dims < 0 {
		return fmt.Errorf("index.dims must be >= 0, got %d", c.Index.Dims)
	}
	if c.Index.Dims > maxCatalogDims {
		return fmt.Errorf("index.dims is larger than any catalog model (%d), got %d", maxCatalogDims, c.Index.Dims)
	}
	// A negative batch is a typo, not a tuning: the upsert would never write
	// a point. Zero is legal and means "the default".
	if c.Index.UpsertBatch < 0 {
		return fmt.Errorf("index.upsert_batch must be >= 0, got %d", c.Index.UpsertBatch)
	}
	for name, dev := range map[string]string{"embed": c.Resources.Devices.Embed, "rerank": c.Resources.Devices.Rerank} {
		switch dev {
		case "", "auto", "cpu", "gpu":
		default:
			return fmt.Errorf("resources.devices.%s %q is not auto|cpu|gpu", name, dev)
		}
	}
	if c.Chunking.MaxTokens > 0 {
		if c.Chunking.MinTokens < 0 || c.Chunking.MinTokens > c.Chunking.MaxTokens {
			return fmt.Errorf("chunking.min_tokens must be 0..max_tokens, got %d", c.Chunking.MinTokens)
		}
		if c.Chunking.Overlap < 0 || c.Chunking.Overlap >= c.Chunking.MaxTokens {
			return fmt.Errorf("chunking.overlap must be 0..max_tokens, got %d", c.Chunking.Overlap)
		}
		// A chunk bigger than the model's context can never be embedded.
		if c.Chunking.MaxTokens > defaultEmbeddingMaxTokens {
			return fmt.Errorf("chunking.max_tokens is %d but the default embedding model accepts at most %d", c.Chunking.MaxTokens, defaultEmbeddingMaxTokens)
		}
	}
	if c.Resources.PauseAtPct < 0 || c.Resources.PauseAtPct > 100 {
		return fmt.Errorf("resources.pause_at_pct must be 0-100, got %d", c.Resources.PauseAtPct)
	}
	return nil
}

// Home is the state root: models, runtime, bases and the config file all live
// under it, so one directory holds everything the service needs and a backup
// is a single copy.
//
// It returns "" when the root cannot be resolved, including when ARGOS_HOME
// is relative: a relative root would make every path derived from it depend
// on the working directory.
func Home() string {
	home := defaultHome()
	if !filepath.IsAbs(home) {
		return ""
	}
	return home
}

// defaultHome is the state root the environment asks for: ARGOS_HOME if it
// is set, the fallback of the binary otherwise. It is read before the file:
// it decides where the file is.
func defaultHome() string {
	if dir := os.Getenv("ARGOS_HOME"); dir != "" {
		return expandTilde(dir)
	}
	return homeDefault()
}

// homeDefault is the state root of the binary: ~/Services/argos. It reads no
// environment: Default() is the values of the binary and nothing else.
func homeDefault() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Services", "argos")
	}
	return ""
}

// vaultDefault is the corpus of the binary: ~/Documents/Knowledge. It reads
// no environment: ARGOS_VAULT is an override applied by Load.
func vaultDefault() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "Documents", "Knowledge")
	}
	return ""
}

// expandTilde expands a leading "~" to the user's home directory: "~/x" is
// the natural way to write a path in a config file. A path that does not
// start with "~", or a home that cannot be resolved, is returned unchanged
// (the validator rejects it later with a clear message).
func expandTilde(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// envOr reads an env override, stripping an http:// scheme where the config
// expects host:port.
func envOr(key string) string {
	v := strings.TrimSpace(os.Getenv(key))
	v = strings.TrimPrefix(v, "http://")
	v = strings.TrimPrefix(v, "https://")
	return v
}

// envText reads an env override of a plain value: a blank variable is not
// set and does not override anything.
func envText(key string) string {
	return strings.TrimSpace(firstNonEmpty(os.Getenv(key)))
}

// envPath reads an env override of a path: a blank variable is not set, and
// a leading "~" is expanded like in the file.
func envPath(key string) string {
	v := envText(key)
	if v == "" {
		return ""
	}
	return expandTilde(v)
}

// composeDefault is the checkout of the binary: the first one that holds a
// compose.yaml. It reads no environment: ARGOS_COMPOSE_DIR is an override
// applied by Load.
func composeDefault() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	for _, rel := range composeCandidates {
		dir := filepath.Join(home, rel)
		if isComposeCheckout(dir) {
			return dir
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// composeCandidates are the checkout roots where the stack may live. The
// first one that really holds a compose.yaml wins.
var composeCandidates = []string{
	filepath.Join("Documents", "Github", "Argos", "argos"),
	filepath.Join("Documents", "Github", "argos"),
}

// isComposeCheckout reports whether dir holds the compose file the stack is
// started with. The .env has to live next to the compose.yaml that reads it.
func isComposeCheckout(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "compose.yaml"))
	return err == nil && !info.IsDir()
}
