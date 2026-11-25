package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeUserOverlay writes body where UserCatalogPath says the user
// catalogue lives. It is the file both entry points have to agree on.
func writeUserOverlay(t *testing.T, body string) {
	t.Helper()
	path, err := UserCatalogPath()
	if err != nil {
		t.Fatalf("UserCatalogPath: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write user catalogue: %v", err)
	}
}

// isolateHome points the state root at an empty directory so the test does
// not see the catalogue of the machine that runs it.
func isolateHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ARGOS_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	return dir
}

// TestLoadEffectiveWithoutAUserFileIsTheEmbeddedCatalogue: with no overlay
// the effective catalogue is the embedded one, entry point after entry point.
func TestLoadEffectiveWithoutAUserFileIsTheEmbeddedCatalogue(t *testing.T) {
	isolateHome(t)

	base, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got, err := LoadEffective()
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("the effective catalogue has %d models, the embedded one %d", len(got.Models), len(base.Models))
	}
	for i, m := range got.Models {
		if m.ID != base.Models[i].ID {
			t.Fatalf("model %d is %q, the embedded one has %q", i, m.ID, base.Models[i].ID)
		}
		if m.EffectiveDims() != base.Models[i].EffectiveDims() {
			t.Fatalf("model %q: EffectiveDims() = %d, want %d", m.ID, m.EffectiveDims(), base.Models[i].EffectiveDims())
		}
	}
}

// TestLoadEffectiveAppliesTheUserOverlay: the override the user writes has to
// reach the catalogue that answers the searches. Before this existed the
// daemon read the embedded catalogue and ignored it.
func TestLoadEffectiveAppliesTheUserOverlay(t *testing.T) {
	isolateHome(t)
	writeUserOverlay(t, `
overrides:
  - id: qwen3-embed-0.6b
    specs:
      default_dims: 384
`)

	got, err := LoadEffective()
	if err != nil {
		t.Fatalf("LoadEffective: %v", err)
	}
	m, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatalf("the model must be in the catalogue: %v", err)
	}
	if m.Specs.DefaultDims != 384 {
		t.Fatalf("the override did not reach the catalogue: default_dims = %d, want 384", m.Specs.DefaultDims)
	}
	if m.EffectiveDims() != 384 {
		t.Fatalf("EffectiveDims() = %d, want 384", m.EffectiveDims())
	}
}

// TestLoadEffectiveSurvivesABrokenUserFile: a broken overlay is not fatal.
// The embedded catalogue cannot fail at runtime and a service that does not
// start is worse than one that serves the catalogue it ships with.
func TestLoadEffectiveSurvivesABrokenUserFile(t *testing.T) {
	isolateHome(t)
	writeUserOverlay(t, "models: [unterminated\n")

	base, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var got *Catalog
	var err2 error
	out := captureStderr(t, func() {
		got, err2 = LoadEffective()
	})
	if err2 != nil {
		t.Fatalf("a broken user catalogue must not fail the load: %v", err2)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("the embedded catalogue must survive: %d models, want %d", len(got.Models), len(base.Models))
	}
	if !strings.Contains(out, "aviso") {
		t.Fatalf("the user must be told the file was ignored, got %q", out)
	}
}

// TestLoadEffectiveFailsWithoutAHome: without a state root there is no
// catalogue to serve, and the caller has to know it.
func TestLoadEffectiveFailsWithoutAHome(t *testing.T) {
	t.Setenv("ARGOS_HOME", "")
	t.Setenv("HOME", "")

	if _, err := LoadEffective(); err == nil {
		t.Fatal("expected an error when the home directory cannot be resolved")
	}
}

// TestLoadEffectiveIgnoresAnUnreadableUserCatalogue: a catalogue that cannot
// even be stat-ed is ignored with a warning, not with a failed load.
func TestLoadEffectiveIgnoresAnUnreadableUserCatalogue(t *testing.T) {
	// The state root is a regular file: the catalogue path below it cannot
	// be stat-ed, and the error is not "does not exist".
	root := filepath.Join(t.TempDir(), "root")
	if err := os.WriteFile(root, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("write root: %v", err)
	}
	t.Setenv("ARGOS_HOME", root)
	t.Setenv("HOME", root)

	base, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var got *Catalog
	var err2 error
	out := captureStderr(t, func() {
		got, err2 = LoadEffective()
	})
	if err2 != nil {
		t.Fatalf("an unreadable user catalogue must not fail the load: %v", err2)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("the embedded catalogue must survive: %d models, want %d", len(got.Models), len(base.Models))
	}
	if !strings.Contains(out, "aviso") {
		t.Fatalf("the user must be told the file was ignored, got %q", out)
	}
}
