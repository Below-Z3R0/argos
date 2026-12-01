// Package registry owns the model catalogue: what exists, what it costs, and
// which entry is the default for each task.
//
// The catalogue is data, not code. It ships embedded so the binary works
// offline, and a user file can override entries without recompiling.
package registry

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed catalog.yaml
var embedded []byte

// Task values. A task is what the model does, and it also selects the store
// directory: embeddings/ or rerankers/.
const (
	TaskEmbedding = "embedding"
	TaskReranker  = "reranker"
)

// ErrNotFound is returned when an id is not in the catalogue.
var ErrNotFound = errors.New("model not found")

// Catalog is the parsed catalogue.
type Catalog struct {
	Version int     `yaml:"version"`
	Updated string  `yaml:"updated"`
	Models  []Model `yaml:"models"`
}

// Model is one catalogue entry.
type Model struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	Task     string `yaml:"task"`
	Tier     string `yaml:"tier"`
	Default  bool   `yaml:"default"`
	Family   string `yaml:"family"`
	License  string `yaml:"license"`
	Homepage string `yaml:"homepage"`
	Notes    string `yaml:"notes"`

	QueryInstruction string `yaml:"query_instruction"`
	// RerankFormat selects the input template: empty/xlmr is the BGE pair,
	// qwen3 is the ChatML prompt used by the sequence-classification export.
	RerankFormat string   `yaml:"rerank_format"`
	Prefixes     Prefixes `yaml:"prefixes"`
	Specs        Specs    `yaml:"specs"`
	Files        []File   `yaml:"files"`
}

// Prefixes are the asymmetric prefixes some families require (E5, Gemma).
type Prefixes struct {
	Query   string `yaml:"query"`
	Passage string `yaml:"passage"`
}

// Specs are the numbers a user needs to choose a model.
type Specs struct {
	Params string `yaml:"params"`
	Dims   int    `yaml:"dims"`
	// DefaultDims is the size Argos uses when index.dims is not set. It is
	// the native size for models without Matryoshka, and the tested
	// truncation for models that support it.
	DefaultDims   int    `yaml:"default_dims"`
	MaxTokens     int    `yaml:"max_tokens"`
	Pooling       string `yaml:"pooling"`
	Quant         string `yaml:"quant"`
	RAMMB         int    `yaml:"ram_mb"`
	DiskMB        int    `yaml:"disk_mb"`
	DecoderLayers int    `yaml:"decoder_layers"`
	Languages     int    `yaml:"languages"`
	Translation   bool   `yaml:"translation"`
	MRL           bool   `yaml:"mrl"`
}

// EffectiveDims is the vector size a new collection should use when the user
// did not override index.dims.
//
// It returns 0 for a model that does not produce vectors: the rerankers
// score pairs and emit none. Every embedding model of a validated catalogue
// declares its dims, so a 0 means "this model produces no vectors" and never
// "the catalogue does not know".
func (m Model) EffectiveDims() int {
	if m.Specs.DefaultDims > 0 {
		return m.Specs.DefaultDims
	}
	return m.Specs.Dims
}

// missingDims reports whether an embedding entry declares no native dims.
//
// A model without dims cannot produce vectors: EffectiveDims would be 0 and
// the indexer would have nothing to index. The catalogue is not the place
// where that is discovered.
func missingDims(m Model) bool {
	return m.Task == TaskEmbedding && m.Specs.Dims <= 0
}

// defaultDimsReason says why the default dims of an entry cannot be used,
// or returns "" when they can.
//
// A default_dims bigger than the native dims is impossible: the model does
// not emit more dimensions than it declares, so EffectiveDims would hand the
// embedder a size the encoder never produces and the collection would be
// created with the wrong width. A negative value is not a size at all.
//
// A default_dims smaller than the native dims is legal: it is the MRL
// truncation, a subspace the model was trained to support.
func defaultDimsReason(m Model) string {
	if m.Specs.DefaultDims < 0 {
		return fmt.Sprintf("default_dims no puede ser negativo (%d)", m.Specs.DefaultDims)
	}
	if m.Specs.DefaultDims > 0 && m.Specs.Dims > 0 && m.Specs.DefaultDims > m.Specs.Dims {
		return fmt.Sprintf("default_dims (%d) no puede superar dims (%d)", m.Specs.DefaultDims, m.Specs.Dims)
	}
	return ""
}

// ProducesVectors reports whether the model emits vectors.
//
// It is the explicit form of the question that EffectiveDims() == 0 used to
// answer ambiguously: a reranker scores pairs and emits none, and an
// embedding model always has dims. A consumer that has to decide a
// collection dimension asks this instead of parsing a 0.
func (m Model) ProducesVectors() bool {
	return m.Task == TaskEmbedding
}

// File is one downloadable artifact.
type File struct {
	URL       string `yaml:"url"`
	Dest      string `yaml:"dest"`
	SizeMB    int    `yaml:"size_mb"`
	SizeBytes int64  `yaml:"size_bytes"`
	SHA256    string `yaml:"sha256"`
}

// tierOrder decides how a list is shown: the entry most people should pick
// comes first, then the ones chosen for a specific reason.
var tierOrder = map[string]int{
	"balanced": 0,
	"fast":     1,
	"quality":  2,
	"compat":   3,
	"light":    4,
	"max":      5,
	"minimal":  6,
}

// Marshal renders a catalogue as YAML, used when writing user overrides.
func Marshal(c Catalog) ([]byte, error) {
	return yaml.Marshal(c)
}

// Load parses the embedded catalogue and validates it.
func Load() (*Catalog, error) {
	var c Catalog
	if err := yaml.Unmarshal(embedded, &c); err != nil {
		return nil, fmt.Errorf("parse embedded catalogue: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// LoadFile parses an external catalogue and replaces embedded entries by id.
//
// The embedded catalogue is the source of truth and it cannot fail at
// runtime. The user catalogue is an optional overlay, so a broken one is
// never fatal: the embedded catalogue is returned and a warning names the
// file and the reason. Only a missing file is an error: the caller asked for
// a path that is not there and deserves to know.
func LoadFile(path string) (*Catalog, error) {
	cat, warns, err := loadUserFile(path)
	for _, w := range warns {
		fmt.Fprintf(os.Stderr, "aviso: %s\n", w)
	}
	if err == nil {
		return cat, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	base, lerr := Load()
	if lerr != nil {
		return nil, lerr
	}
	fmt.Fprintf(os.Stderr, "aviso: %s ignorado: %v\n", path, err)
	return base, nil
}

// LoadEffective is the catalogue the process should use: the embedded one
// with the optional user overlay applied.
//
// Every entry point has to agree on this. When the daemon loaded only the
// embedded catalogue and the CLI applied the overlay, the two disagreed about
// which models exist and the user's overrides were silently ignored by the
// service that answers the searches.
func LoadEffective() (*Catalog, error) {
	path, err := UserCatalogPath()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "aviso: catálogo del usuario %s ignorado: %v\n", path, err)
		}
		return Load()
	}
	return LoadFile(path)
}

// Merge applies user overrides.
//
// For an id that already exists, only the file pins (sha256 and size) are
// taken: a stale copy of the catalogue must not resurrect old tiers, RAM
// budgets or defaults. An unknown id is appended as a full entry.
//
// A new entry that asks for the default of a task takes it: the entry that
// held it loses the flag, so the catalogue keeps exactly one default per
// task. Two entries asking for the same task: the first one wins and the
// second is left without the flag.
func (c *Catalog) Merge(other Catalog) {
	claims := newDefaultClaims()
	c.merge(other, claims)
	c.applyDefaultClaims(claims)
}

// merge is Merge with the default claims carried across the sections of the
// user file.
func (c *Catalog) merge(other Catalog, claims *defaultClaims) {
	seen := make(map[string]bool, len(other.Models))
	for _, m := range other.Models {
		if m.ID != "" {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
		}
		idx := -1
		for i := range c.Models {
			if c.Models[i].ID == m.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			// A new id is the user's own model, not a copy of the
			// catalogue: it can claim the default of its task.
			if m.Default && !claims.claimModel(m.Task, m.ID) {
				m.Default = false
			}
			c.Models = append(c.Models, m)
			continue
		}
		base := &c.Models[idx]
		for _, f := range m.Files {
			for j := range base.Files {
				if base.Files[j].Dest != f.Dest {
					continue
				}
				if f.SHA256 != "" {
					base.Files[j].SHA256 = f.SHA256
				}
				if f.SizeBytes != 0 {
					base.Files[j].SizeBytes = f.SizeBytes
				}
			}
		}
	}
}

// Validate catches catalogue mistakes at load time, not at install time.
func (c *Catalog) Validate() error {
	seen := map[string]bool{}
	defaults := map[string]int{}
	for _, m := range c.Models {
		if m.ID == "" {
			return errors.New("catalogue entry without id")
		}
		if seen[m.ID] {
			return fmt.Errorf("duplicate model id %q", m.ID)
		}
		seen[m.ID] = true
		if err := checkModel(m); err != nil {
			return err
		}
		if m.Default {
			defaults[m.Task]++
		}
	}
	// The dims are checked after the rest: a duplicate id is a worse
	// mistake than a missing dims and the user deserves to hear about it
	// first.
	for _, m := range c.Models {
		if missingDims(m) {
			return fmt.Errorf("model %q has no dims: an embedding model must declare specs.dims", m.ID)
		}
		if reason := defaultDimsReason(m); reason != "" {
			return fmt.Errorf("model %q: %s", m.ID, reason)
		}
	}
	// One default per task: Default(task) has to have an answer, and it
	// has to be unambiguous.
	for _, task := range c.Tasks() {
		switch defaults[task] {
		case 1:
		case 0:
			return fmt.Errorf("task %q has no default model", task)
		default:
			return fmt.Errorf("task %q has %d default models", task, defaults[task])
		}
	}
	return nil
}

// checkModel checks everything about an entry except its dims.
//
// The dims are checked apart because a user file can be repaired: an entry
// without dims is dropped instead of taking the whole file down.
func checkModel(m Model) error {
	if m.Task != TaskEmbedding && m.Task != TaskReranker {
		return fmt.Errorf("model %q has unknown task %q", m.ID, m.Task)
	}
	if m.Name == "" {
		return fmt.Errorf("model %q has no name", m.ID)
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("model %q has no files", m.ID)
	}
	if _, ok := tierOrder[m.Tier]; !ok {
		return fmt.Errorf("model %q has unknown tier %q", m.ID, m.Tier)
	}
	for _, f := range m.Files {
		if !strings.HasPrefix(f.URL, "https://") {
			return fmt.Errorf("model %q file %q must be https", m.ID, f.Dest)
		}
		if f.Dest == "" {
			return fmt.Errorf("model %q has a file without destination", m.ID)
		}
	}
	return nil
}

// Get returns the entry with that id.
func (c *Catalog) Get(id string) (Model, error) {
	for _, m := range c.Models {
		if m.ID == id {
			return m, nil
		}
	}
	return Model{}, fmt.Errorf("%w: %s", ErrNotFound, id)
}

// Default returns the default entry for a task.
func (c *Catalog) Default(task string) (Model, error) {
	for _, m := range c.Models {
		if m.Task == task && m.Default {
			return m, nil
		}
	}
	return Model{}, fmt.Errorf("%w: no default for task %s", ErrNotFound, task)
}

// ByTask returns the models of a task ordered for display.
func (c *Catalog) ByTask(task string) []Model {
	var out []Model
	for _, m := range c.Models {
		if task == "" || m.Task == task {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Task != out[j].Task {
			return out[i].Task < out[j].Task
		}
		ti, tj := tierOrder[out[i].Tier], tierOrder[out[j].Tier]
		if ti != tj {
			return ti < tj
		}
		return out[i].Specs.RAMMB < out[j].Specs.RAMMB
	})
	return out
}

// Tasks lists the tasks present in the catalogue.
func (c *Catalog) Tasks() []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range c.Models {
		if !seen[m.Task] {
			seen[m.Task] = true
			out = append(out, m.Task)
		}
	}
	sort.Strings(out)
	return out
}

// StoreDir maps a task to its directory under the models root.
func StoreDir(task string) (string, error) {
	switch task {
	case TaskEmbedding:
		return "embeddings", nil
	case TaskReranker:
		return "rerankers", nil
	default:
		return "", fmt.Errorf("unknown task %q", task)
	}
}
