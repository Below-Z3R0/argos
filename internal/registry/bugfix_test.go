package registry

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- BUG-1: un models.yaml roto no puede dejar al usuario sin catálogo ------
//
// El catálogo embebido es la fuente de verdad y no puede fallar en runtime.
// La capa del usuario es opcional: si está rota se ignora con un aviso y el
// catálogo embebido sigue sirviendo.

func TestLoadFileCorruptUserFileKeepsEmbedded(t *testing.T) {
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	path := writeUserCatalog(t, "models: [unterminated\n")
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("a corrupt user catalogue must not fail the load: %v", err)
	}
	if got == nil {
		t.Fatal("no catalogue returned")
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("expected the embedded catalogue (%d models), got %d", len(base.Models), len(got.Models))
	}
	if _, err := got.Get("qwen3-embed-0.6b"); err != nil {
		t.Fatalf("the embedded catalogue must survive: %v", err)
	}
}

func TestLoadFileInvalidUserEntryKeepsEmbedded(t *testing.T) {
	base, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// A user entry without a name is invalid: the file is ignored as a whole.
	path := writeUserCatalog(t, `
models:
  - id: nameless
    task: embedding
    tier: light
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("an invalid user catalogue must not fail the load: %v", err)
	}
	if len(got.Models) != len(base.Models) {
		t.Fatalf("expected the embedded catalogue (%d models), got %d", len(base.Models), len(got.Models))
	}
}

func TestLoadFileValidUserFileIsMerged(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: my-model
    name: My Model
    task: embedding
    tier: light
    specs:
      dims: 512
    files:
      - url: https://example.com/m.onnx
        dest: model.onnx
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("a valid user catalogue must load: %v", err)
	}
	if _, err := got.Get("my-model"); err != nil {
		t.Fatalf("the user model must be in the catalogue: %v", err)
	}
}

func TestLoadFileMissingFileIsAnError(t *testing.T) {
	// A missing file is not corruption: the caller asked for a path that is
	// not there and deserves to know.
	path := filepath.Join(t.TempDir(), "models.yaml")
	_, err := LoadFile(path)
	if err == nil {
		t.Fatal("expected an error for a missing file")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
	if !strings.Contains(err.Error(), "models.yaml") {
		t.Fatalf("the error must name the file, got %v", err)
	}
}

func TestBrokenUserFileIsReportedWithItsPath(t *testing.T) {
	// The warning the user sees must name the file and the reason.
	path := writeUserCatalog(t, "models: [unterminated\n")
	_, _, err := loadUserFile(path)
	if err == nil {
		t.Fatal("expected an error from the internal loader")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("the error must name the file, got %v", err)
	}
}

// captureStderr runs fn with os.Stderr redirected and returns what was
// written. The warning the user sees is part of the fix: it must name the
// file that was ignored.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	saved := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	fn()
	os.Stderr = saved
	_ = w.Close()
	out := <-done
	_ = r.Close()
	return out
}

func TestLoadFileWarnsWhenTheUserFileIsIgnored(t *testing.T) {
	path := writeUserCatalog(t, "models: [unterminated\n")
	var err error
	out := captureStderr(t, func() {
		_, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("invalid YAML must not fail the load: %v", err)
	}
	if !strings.Contains(out, path) {
		t.Fatalf("the warning must name the file, got %q", out)
	}
	if !strings.Contains(out, "aviso") {
		t.Fatalf("the warning must be marked as such, got %q", out)
	}
}
