package registry

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// helper: writes a models.yaml in a temp dir and returns its path.
func writeUserCatalog(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "models.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write user catalogue: %v", err)
	}
	return path
}

// swapEmbedded replaces the embedded catalogue for the duration of a test.
// The embedded bytes are a package var, so a test can inject a broken one
// without touching production code.
func swapEmbedded(t *testing.T, body string) {
	t.Helper()
	saved := embedded
	embedded = []byte(body)
	t.Cleanup(func() { embedded = saved })
}

// --- Marshal ---------------------------------------------------------------

func TestMarshalRoundTrip(t *testing.T) {
	src := Catalog{
		Version: 1,
		Updated: "2026-11-05",
		Models: []Model{{
			ID: "m", Name: "Model", Task: TaskEmbedding, Tier: "balanced", Default: true,
			Specs: Specs{Dims: 1024, DefaultDims: 512, RAMMB: 1600, MRL: true},
			Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx", SizeMB: 585, SizeBytes: 613347328, SHA256: "abc"}},
		}},
	}
	data, err := Marshal(src)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got Catalog
	if err := yaml.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal the marshalled catalogue: %v", err)
	}
	if got.Version != src.Version || got.Updated != src.Updated {
		t.Fatalf("header lost: %+v", got)
	}
	if len(got.Models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(got.Models))
	}
	m := got.Models[0]
	if m.ID != "m" || m.Name != "Model" || !m.Default {
		t.Fatalf("identity lost: %+v", m)
	}
	if m.Specs.Dims != 1024 || m.Specs.DefaultDims != 512 || !m.Specs.MRL {
		t.Fatalf("specs lost: %+v", m.Specs)
	}
	if len(m.Files) != 1 || m.Files[0].SHA256 != "abc" || m.Files[0].SizeBytes != 613347328 {
		t.Fatalf("files lost: %+v", m.Files)
	}
}

func TestMarshalEmptyCatalog(t *testing.T) {
	data, err := Marshal(Catalog{})
	if err != nil {
		t.Fatalf("Marshal of an empty catalogue must not fail: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Marshal returned nothing")
	}
}

// --- Load: the embedded catalogue can be broken ----------------------------

func TestLoadFailsWhenEmbeddedDoesNotParse(t *testing.T) {
	swapEmbedded(t, "models: [oops\n")
	_, err := Load()
	if err == nil {
		t.Fatal("expected an error for an unparseable embedded catalogue")
	}
	if !strings.Contains(err.Error(), "parse embedded catalogue") {
		t.Fatalf("error should name the embedded catalogue, got %v", err)
	}
}

func TestLoadFailsWhenEmbeddedIsInvalid(t *testing.T) {
	// Valid YAML, but two entries with the same id: Validate must reject it.
	swapEmbedded(t, `
models:
  - id: dup
    name: One
    task: embedding
    tier: balanced
    files:
      - url: https://example.com/m.onnx
        dest: model.onnx
  - id: dup
    name: Two
    task: embedding
    tier: balanced
    files:
      - url: https://example.com/m.onnx
        dest: model.onnx
`)
	_, err := Load()
	if err == nil {
		t.Fatal("expected a validation error for a duplicated embedded id")
	}
	if !strings.Contains(err.Error(), "duplicate model id") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// --- LoadFile --------------------------------------------------------------

func TestLoadFileMissing(t *testing.T) {
	_, err := LoadFile(filepath.Join(t.TempDir(), "nope.yaml"))
	if err == nil {
		t.Fatal("expected an error for a missing file")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
}

func TestLoadFileInvalidYAML(t *testing.T) {
	// BUG-1: invalid YAML in the user file is not fatal. The embedded
	// catalogue is served and the file is ignored with a warning.
	path := writeUserCatalog(t, "models: [unterminated\n")
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("invalid YAML must not fail the load: %v", err)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("expected the embedded catalogue (%d models), got %d", len(base.Models), len(got.Models))
	}
}

func TestLoadFileEmptyFileKeepsEmbedded(t *testing.T) {
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	path := writeUserCatalog(t, "")
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("an empty user catalogue must be accepted: %v", err)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("an empty catalogue must not change the model count: %d vs %d", len(got.Models), len(base.Models))
	}
}

func TestLoadFileUnknownIDIsAppended(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: my-custom-model
    name: My Custom Model
    task: embedding
    tier: light
    specs:
      params: "1B"
      dims: 512
      default_dims: 256
      ram_mb: 900
    files:
      - url: https://example.com/custom.onnx
        dest: model.onnx
        size_mb: 100
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("a new model must be accepted: %v", err)
	}
	m, err := got.Get("my-custom-model")
	if err != nil {
		t.Fatalf("the new model must be in the catalogue: %v", err)
	}
	if m.Name != "My Custom Model" || m.Tier != "light" {
		t.Fatalf("the new entry was not taken verbatim: %+v", m)
	}
	if m.EffectiveDims() != 256 {
		t.Fatalf("EffectiveDims() = %d, want 256", m.EffectiveDims())
	}
	// The embedded entries must still be there.
	if _, err := got.Get("qwen3-embed-0.6b"); err != nil {
		t.Fatalf("the embedded catalogue must survive the merge: %v", err)
	}
}

func TestLoadFileExistingIDOnlyTakesPins(t *testing.T) {
	// This is the documented behaviour of Merge: for an id that already
	// exists, only the file pins (sha256, size_bytes) are taken.
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := base.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	path := writeUserCatalog(t, `
models:
  - id: qwen3-embed-0.6b
    name: Stale Name
    task: reranker
    tier: light
    default: false
    specs:
      dims: 32
      default_dims: 16
      ram_mb: 1
    files:
      - url: https://example.com/other.onnx
        dest: model.onnx
        sha256: "0123456789abcdef"
        size_bytes: 42
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != ref.Name {
		t.Fatalf("the stale name leaked: %q", m.Name)
	}
	if m.Task != ref.Task {
		t.Fatalf("the stale task leaked: %q", m.Task)
	}
	if m.Tier != ref.Tier || !m.Default {
		t.Fatalf("the stale tier/default leaked: %+v", m)
	}
	if m.Specs != ref.Specs {
		t.Fatalf("the stale specs leaked: %+v", m.Specs)
	}
	if m.EffectiveDims() != ref.EffectiveDims() {
		t.Fatalf("EffectiveDims() = %d, want %d", m.EffectiveDims(), ref.EffectiveDims())
	}
	// The pins must have been applied, and the embedded URLs must survive.
	// Merge never adds or removes files for an existing id, so the two
	// slices stay aligned.
	if len(m.Files) != len(ref.Files) {
		t.Fatalf("the file list changed: %d files, want %d", len(m.Files), len(ref.Files))
	}
	var pinned bool
	for i, f := range m.Files {
		if f.Dest != ref.Files[i].Dest {
			t.Fatalf("file %d: dest %q, want %q", i, f.Dest, ref.Files[i].Dest)
		}
		if f.URL != ref.Files[i].URL {
			t.Fatalf("the user replaced the catalogue URL: %s", f.URL)
		}
		if f.Dest != "model.onnx" {
			continue
		}
		pinned = true
		if f.SHA256 != "0123456789abcdef" {
			t.Fatalf("the sha256 pin was not applied: %+v", f)
		}
		if f.SizeBytes != 42 {
			t.Fatalf("the size pin was not applied: %+v", f)
		}
	}
	if !pinned {
		t.Fatal("model.onnx not found in the merged entry")
	}
}

func TestLoadFileDuplicateNewIDKeepsTheFirstEntry(t *testing.T) {
	// BUG-3: two entries with the same unknown id used to collapse in
	// silence, and the result was a mixture: the metadata of the first
	// entry with the pins of the last one. Now the first entry wins whole
	// and the duplicate is reported.
	path := writeUserCatalog(t, `
models:
  - id: twice
    name: First
    task: embedding
    tier: light
    specs:
      dims: 111
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
        sha256: "aaa"
  - id: twice
    name: Second
    task: reranker
    tier: quality
    specs:
      dims: 222
    files:
      - url: https://example.com/b.onnx
        dest: model.onnx
        sha256: "bbb"
`)
	var got *Catalog
	var err error
	out := captureStderr(t, func() {
		got, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("a duplicated id must not break the load: %v", err)
	}
	if !strings.Contains(out, "twice") {
		t.Fatalf("the duplicated id must be reported, got %q", out)
	}
	var found []Model
	for _, m := range got.Models {
		if m.ID == "twice" {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected exactly one 'twice' entry, got %d", len(found))
	}
	m := found[0]
	if m.Name != "First" || m.Task != TaskEmbedding || m.Tier != "light" {
		t.Fatalf("the first entry should win on metadata: %+v", m)
	}
	if m.Specs.Dims != 111 {
		t.Fatalf("the first entry should win on specs: %+v", m.Specs)
	}
	if len(m.Files) != 1 || m.Files[0].URL != "https://example.com/a.onnx" {
		t.Fatalf("the first entry should win on files: %+v", m.Files)
	}
	if m.Files[0].SHA256 != "aaa" {
		t.Fatalf("the first entry should win on pins too: %+v", m.Files[0])
	}
}

func TestLoadFileDuplicateExistingIDKeepsTheFirstEntry(t *testing.T) {
	// The same id as an embedded entry, twice in the user file: the first
	// entry's pins win and the duplicate is reported (BUG-3).
	path := writeUserCatalog(t, `
models:
  - id: bge-m3
    name: Stale
    task: embedding
    tier: light
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
        sha256: "aaaa"
  - id: bge-m3
    name: Stale
    task: embedding
    tier: light
    files:
      - url: https://example.com/b.onnx
        dest: model.onnx
        sha256: "bbbb"
`)
	var got *Catalog
	var err error
	out := captureStderr(t, func() {
		got, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("a repeated existing id must not break the load: %v", err)
	}
	if !strings.Contains(out, "bge-m3") {
		t.Fatalf("the duplicated id must be reported, got %q", out)
	}
	m, err := got.Get("bge-m3")
	if err != nil {
		t.Fatal(err)
	}
	// The first entry wins: its pin, not the last one.
	for _, f := range m.Files {
		if f.Dest == "model.onnx" && f.SHA256 != "aaaa" {
			t.Fatalf("expected the first pin to win, got %+v", f)
		}
	}
}

func TestLoadFileInvalidEntryFallsBackToEmbedded(t *testing.T) {
	// BUG-1: a user entry without a name is invalid, so the whole user file
	// is ignored (all or nothing) and the embedded catalogue is served.
	path := writeUserCatalog(t, `
models:
  - id: nameless
    task: embedding
    tier: light
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
`)
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("an invalid user entry must not fail the load: %v", err)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("expected the embedded catalogue (%d models), got %d", len(base.Models), len(got.Models))
	}
}

func TestLoadFileUnknownTaskFallsBackToEmbedded(t *testing.T) {
	// BUG-1: an unknown task is invalid, so the user file is ignored and the
	// embedded catalogue is served.
	path := writeUserCatalog(t, `
models:
  - id: weird
    name: Weird
    task: vision
    tier: light
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
`)
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("an unknown task must not fail the load: %v", err)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("expected the embedded catalogue (%d models), got %d", len(base.Models), len(got.Models))
	}
}

func TestLoadFileDropsAnEntryWithDefaultDimsAboveTheNativeDims(t *testing.T) {
	// BUG-7: un default_dims mayor que las dims nativas es imposible: el
	// modelo no produce más dimensiones de las que declara. La entrada se
	// avisa y se descarta; el resto del archivo sigue sirviendo.
	path := writeUserCatalog(t, `
models:
  - id: too-wide
    name: Too Wide
    task: embedding
    tier: light
    specs:
      dims: 1024
      default_dims: 4096
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
`)
	var got *Catalog
	var err error
	out := captureStderr(t, func() {
		got, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("one bad entry must not fail the load: %v", err)
	}
	if _, err := got.Get("too-wide"); err == nil {
		t.Fatal("the entry with default_dims above its native dims must not be in the catalogue")
	}
	if !strings.Contains(out, "too-wide") {
		t.Fatalf("the warning must name the model, got %q", out)
	}
	if !strings.Contains(out, "default_dims") {
		t.Fatalf("the warning must name the field, got %q", out)
	}
}

func TestLoadFileIgnoresUnknownFields(t *testing.T) {
	// yaml.Unmarshal without KnownFields drops the typo silently.
	path := writeUserCatalog(t, `
models:
  - id: typo
    name: Typo
    task: embedding
    tier: light
    specs:
      dims: 1024
      default_dimss: 512
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Get("typo")
	if err != nil {
		t.Fatal(err)
	}
	if m.Specs.DefaultDims != 0 {
		t.Fatalf("the misspelled field should have been dropped, got %d", m.Specs.DefaultDims)
	}
	if m.EffectiveDims() != 1024 {
		t.Fatalf("EffectiveDims() = %d, want the native 1024", m.EffectiveDims())
	}
}

// --- Merge -----------------------------------------------------------------

func TestMergeAppendsUnknownID(t *testing.T) {
	c := Catalog{Models: []Model{{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/a.onnx", Dest: "model.onnx"}}}}}
	c.Merge(Catalog{Models: []Model{{ID: "b", Name: "B", Task: TaskEmbedding, Tier: "light",
		Files: []File{{URL: "https://example.com/b.onnx", Dest: "model.onnx"}}}}})
	if len(c.Models) != 2 {
		t.Fatalf("the unknown id was not appended: %+v", c.Models)
	}
	if c.Models[1].ID != "b" || c.Models[1].Name != "B" {
		t.Fatalf("the appended entry is wrong: %+v", c.Models[1])
	}
}

func TestMergeIgnoresUnknownDest(t *testing.T) {
	// A pin for a file that the base entry does not have is dropped.
	c := Catalog{Models: []Model{{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/a.onnx", Dest: "model.onnx", SHA256: "keep"}}}}}
	c.Merge(Catalog{Models: []Model{{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/x.onnx", Dest: "other.onnx", SHA256: "drop"}}}}})
	if len(c.Models[0].Files) != 1 {
		t.Fatalf("an unknown dest must not add a file: %+v", c.Models[0].Files)
	}
	if c.Models[0].Files[0].SHA256 != "keep" {
		t.Fatalf("the base pin was touched: %+v", c.Models[0].Files[0])
	}
}

func TestMergeKeepsBaseWhenPinIsEmpty(t *testing.T) {
	// An empty sha256 or a zero size must not wipe the base value.
	c := Catalog{Models: []Model{{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/a.onnx", Dest: "model.onnx", SHA256: "keep", SizeBytes: 99}}}}}
	c.Merge(Catalog{Models: []Model{{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/a.onnx", Dest: "model.onnx", SHA256: "", SizeBytes: 0}}}}})
	f := c.Models[0].Files[0]
	if f.SHA256 != "keep" || f.SizeBytes != 99 {
		t.Fatalf("an empty pin wiped the base value: %+v", f)
	}
}

// --- Validate --------------------------------------------------------------

func TestValidateRejectsEmptyID(t *testing.T) {
	c := Catalog{Models: []Model{{
		Name: "X", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected an error for an entry without id")
	}
	if !strings.Contains(err.Error(), "without id") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateRejectsEmptyName(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "x", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected an error for an entry without name")
	}
	if !strings.Contains(err.Error(), "no name") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateAcceptsEmptyCatalogue(t *testing.T) {
	c := Catalog{}
	if err := c.Validate(); err != nil {
		t.Fatalf("an empty catalogue must be valid: %v", err)
	}
}

func TestLoadFileFailsWhenEmbeddedIsBroken(t *testing.T) {
	// The embedded catalogue is broken: LoadFile must fail even if the user
	// file is perfect, because the merge starts from the embedded one.
	swapEmbedded(t, "models: [oops\n")
	path := writeUserCatalog(t, "models: []\n")
	_, err := LoadFile(path)
	if err == nil {
		t.Fatal("expected an error when the embedded catalogue does not parse")
	}
	if !strings.Contains(err.Error(), "parse embedded catalogue") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateRejectsFileWithoutDest(t *testing.T) {
	// A file with an https URL but no destination.
	c := Catalog{Models: []Model{{
		ID: "x", Name: "X", Task: TaskEmbedding, Tier: "balanced",
		Files: []File{{URL: "https://example.com/m.onnx"}},
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected an error for a file without destination")
	}
	if !strings.Contains(err.Error(), "without destination") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// --- Get / Default / ByTask / Tasks ---------------------------------------

func TestDefaultNotFound(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Default("translation")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestGetReturnsACopy(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	m.Name = "mutated"
	again, err := c.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	if again.Name == "mutated" {
		t.Fatal("Get must return a copy, not a reference into the catalogue")
	}
}

func TestByTaskEmptyReturnsEveryModel(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	all := c.ByTask("")
	if len(all) != len(c.Models) {
		t.Fatalf("ByTask(\"\") returned %d models, want %d", len(all), len(c.Models))
	}
	if len(all) == 0 {
		t.Fatal("the embedded catalogue is empty")
	}
}

func TestByTaskOrdersByTierThenRAM(t *testing.T) {
	c := Catalog{Models: []Model{
		{ID: "a", Task: TaskEmbedding, Tier: "quality", Specs: Specs{RAMMB: 100}},
		{ID: "b", Task: TaskEmbedding, Tier: "fast", Specs: Specs{RAMMB: 900}},
		{ID: "c", Task: TaskEmbedding, Tier: "fast", Specs: Specs{RAMMB: 100}},
		{ID: "d", Task: TaskEmbedding, Tier: "balanced", Specs: Specs{RAMMB: 500}},
	}}
	got := c.ByTask(TaskEmbedding)
	want := []string{"d", "c", "b", "a"}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("position %d: got %s, want %s", i, got[i].ID, id)
		}
	}
}

func TestByTaskFiltersByTask(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.ByTask(TaskReranker) {
		if m.Task != TaskReranker {
			t.Fatalf("ByTask leaked a %s model", m.Task)
		}
	}
}

func TestTasks(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	got := c.Tasks()
	want := []string{TaskEmbedding, TaskReranker}
	if len(got) != len(want) {
		t.Fatalf("Tasks() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Tasks() = %v, want %v (sorted)", got, want)
		}
	}
}

func TestTasksIsEmptyForAnEmptyCatalogue(t *testing.T) {
	c := Catalog{}
	if got := c.Tasks(); len(got) != 0 {
		t.Fatalf("Tasks() = %v, want empty", got)
	}
}

// --- EffectiveDims ---------------------------------------------------------

// The branch matrix (default wins / no default falls back to native) is
// already covered by the table in catalog_test.go. What is not covered there
// is the degenerate input: no specs at all, and a negative default.
func TestEffectiveDimsDegenerate(t *testing.T) {
	cases := []struct {
		name string
		m    Model
		want int
	}{
		{"no specs", Model{}, 0},
		{"negative default falls back to native", Model{Specs: Specs{Dims: 768, DefaultDims: -1}}, 768},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.m.EffectiveDims(); got != tc.want {
				t.Fatalf("EffectiveDims() = %d, want %d", got, tc.want)
			}
		})
	}
}

// --- UserCatalogPath -------------------------------------------------------

func TestUserCatalogPathFollowsArgosHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARGOS_HOME", dir)
	got, err := UserCatalogPath()
	if err != nil {
		t.Fatalf("UserCatalogPath: %v", err)
	}
	want := filepath.Join(dir, "models.yaml")
	if got != want {
		t.Fatalf("UserCatalogPath() = %q, want %q", got, want)
	}
}

func TestUserCatalogPathChangesWithTheEnvironment(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()

	t.Setenv("ARGOS_HOME", first)
	a, err := UserCatalogPath()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGOS_HOME", second)
	b, err := UserCatalogPath()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("UserCatalogPath must follow ARGOS_HOME")
	}
	if a != filepath.Join(first, "models.yaml") || b != filepath.Join(second, "models.yaml") {
		t.Fatalf("unexpected paths: %q %q", a, b)
	}
}

func TestUserCatalogPathFailsWithoutHome(t *testing.T) {
	t.Setenv("ARGOS_HOME", "")
	t.Setenv("HOME", "")
	_, err := UserCatalogPath()
	if err == nil {
		t.Fatal("expected an error when the home directory cannot be resolved")
	}
	if !strings.Contains(err.Error(), "home directory") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUserCatalogPathPointsAtALoadableCatalogue(t *testing.T) {
	// End to end: write the file where UserCatalogPath says, then load it.
	dir := t.TempDir()
	t.Setenv("ARGOS_HOME", dir)

	path, err := UserCatalogPath()
	if err != nil {
		t.Fatal(err)
	}
	body := `
models:
  - id: local-model
    name: Local Model
    task: embedding
    tier: light
    specs:
      dims: 512
    files:
      - url: https://example.com/local.onnx
        dest: model.onnx
        sha256: "cafe"
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Get("local-model")
	if err != nil {
		t.Fatalf("the model from %s is missing: %v", path, err)
	}
	if m.Specs.Dims != 512 {
		t.Fatalf("dims lost: %+v", m.Specs)
	}
}
