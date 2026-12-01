package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/manifest"
)

// This file holds the panics that are reachable today.
//
// The rules of the house: the panic is NOT fixed here. Each test catches it
// with a recover() and asserts that it happens, so the suite stays green
// and the bug does not disappear between the reds. When the bug is fixed,
// the test has to be inverted: the recover() has to see nothing and the
// command has to answer with an error.

// TestDBDocsDoesNotPanicWhenTheWindowOverflows is the fix of BUG-2.
//
// `db docs` validates that --limit and --offset are integers >= 0, but the
// sum `offset + limit` used to overflow when limit was MaxInt and the slice
// panicked with "slice bounds out of range". The end is now computed without
// adding when the window runs past the end anyway.
//
// The window has to clamp to the corpus: whole list, no panic, no error.
func TestDBDocsDoesNotPanicWhenTheWindowOverflows(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
		{Rel: "b.md", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}}},
	})

	const maxInt64 = "9223372036854775807"
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"la ventana de texto se desborda", []string{"notas", "--offset", "1", "--limit", maxInt64}, "1 de 2 documentos"},
		{"la ventana de JSON se desborda", []string{"notas", "--json", "--offset", "1", "--limit", maxInt64}, "\"total\": 2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var recovered any
			var out string
			func() {
				defer func() { recovered = recover() }()
				out, _ = captureOutput(t, func() {
					if err := dbDocs(mgr, c.args); err != nil {
						t.Fatalf("db docs %v: %v", c.args, err)
					}
				})
			}()
			if recovered != nil {
				t.Fatalf("db docs %v: panic con la ventana desbordada: %v", c.args, recovered)
			}
			if !strings.Contains(out, c.want) {
				t.Fatalf("db docs %v: salida = %q, want %q", c.args, out, c.want)
			}
		})
	}
}

// TestDBDocsDoesNotPanicWhenTheWindowIsInRange is the other side of the
// same coin: the borders that are legal have to keep working.
//
// The overflow needs the sum to exceed the biggest int. This test pins the
// biggest window that does not overflow: the answer is the whole corpus,
// and no panic.
func TestDBDocsDoesNotPanicWhenTheWindowIsInRange(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
	})

	// The biggest limit that does not overflow when added to an offset of 1.
	out, _ := captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas", "--offset", "1", "--limit", "9223372036854775806"}); err != nil {
			t.Fatalf("db docs: %v", err)
		}
	})
	if !strings.Contains(out, "0 de 1 documentos") {
		t.Fatalf("la ventana vacía no se contó:\n%s", out)
	}
}

// TestModelsShowPanicsWithAShortPin is the second panic reachable from the
// command line.
//
// BUG: `models show` prints the first 12 characters of the sha256 of every
// file with `f.SHA256[:12]`, and the slice does not check the length. The
// pins come from the user's catalogue (the file `models sync` writes), and
// nothing validates their length, so a pin that is shorter than 12
// characters crashes the command with "slice bounds out of range [:12] with
// length 4".
//
// How to reproduce: put a short pin in the user catalogue and ask for the
// model:
//
//	models:
//	  - id: qwen3-embed-0.6b
//	    files:
//	      - dest: model.onnx
//	        sha256: "cafe"
//
// then run `argosctl models show qwen3-embed-0.6b`.
//
// Impact: the operator cannot inspect the model. The crash is in the
// command that was supposed to explain the state of the installation.
//
// When it is fixed, invert this test: the command has to print the pin that
// is there (or a placeholder) and the recover() has to see nothing.
func TestModelsShowDoesNotPanicWithAShortPin(t *testing.T) {
	home := newHome(t)
	body := `models:
  - id: qwen3-embed-0.6b
    files:
      - dest: model.onnx
        sha256: "cafe"
`
	if err := os.WriteFile(filepath.Join(home, "models.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	var recovered any
	var out string
	func() {
		defer func() { recovered = recover() }()
		out, _ = captureOutput(t, func() {
			if err := modelsShow([]string{"qwen3-embed-0.6b"}); err != nil {
				t.Fatalf("models show: %v", err)
			}
		})
	}()
	if recovered != nil {
		t.Fatalf("models show: panic con un pin corto: %v", recovered)
	}
	// El pin corto se imprime tal cual: es un pin, no un error.
	if !strings.Contains(out, "cafe") {
		t.Fatalf("models show: la salida no muestra el pin corto:\n%s", out)
	}
}

// TestModelsShowPanicsWithAShortPinInAnOverride pins the same bug through
// the other door of the user catalogue: the "overrides" section.
//
// The two sections of the catalogue are different on purpose ("models" adds
// entries and pins, "overrides" changes the metadata), and both end in the
// same slice. This test says that the fix has to cover both.
func TestModelsShowDoesNotPanicWithAShortPinInAnOverride(t *testing.T) {
	home := newHome(t)
	body := `overrides:
  - id: qwen3-embed-0.6b
    files:
      - dest: model.onnx
        sha256: "cafe"
`
	if err := os.WriteFile(filepath.Join(home, "models.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = captureOutput(t, func() {
			if err := modelsShow([]string{"qwen3-embed-0.6b"}); err != nil {
				t.Fatalf("models show: %v", err)
			}
		})
	}()
	if recovered != nil {
		t.Fatalf("models show: panic con un pin corto en overrides: %v", recovered)
	}
}

// TestModelsShowWithAWholePinDoesNotPanic pins the other side: a pin of the
// length the catalogue uses has to print fine.
func TestModelsShowWithAWholePinDoesNotPanic(t *testing.T) {
	home := newHome(t)
	body := `models:
  - id: qwen3-embed-0.6b
    files:
      - dest: model.onnx
        sha256: "6d0ea863f78b4a84afa3c7fcba1ec341572b5e28121aef77b7092b1dfdf679c7"
`
	if err := os.WriteFile(filepath.Join(home, "models.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := modelsShow([]string{"qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("models show: %v", err)
		}
	})
	if !strings.Contains(out, "6d0ea863f78b") {
		t.Fatalf("la salida no tiene el pin:\n%s", out)
	}
}

// TestIndexWithABaseNamedAllLoopsOverItself pins the third failure: the
// recursion of `index --db all`.
//
// BUG: `index --db all` walks every base and calls itself once per base
// with `--db <name>`. The name "all" is reserved for the recursion, but
// nothing stops a base from being called "all": `db create --name all` is
// a legal name. The command then re-enters itself with "--db all", prints
// "== all ==" once per level and never stops: the recursion ends when the
// goroutine stack overflows, which kills the process with a fatal error.
//
// The test runs the real binary in a subprocess: the failure it documents
// is a fatal error, and a fatal error inside the test binary would take the
// whole suite down with it.
//
// How to reproduce: create a base called "all" and run `argosctl index --db
// all --dry-run`.
//
// Impact: the CLI does not finish. It fills the terminal and has to be
// interrupted; with a real index it would re-index the same corpus over and
// over.
//
// When it is fixed, invert this test: the recursion has to treat the base
// called "all" as a base, not as the recursion trigger.
func TestIndexWithABaseNamedAllFailsInsteadOfRecursing(t *testing.T) {
	home := newHome(t)
	dbs := filepath.Join(home, "dbs", "all")
	if err := os.MkdirAll(dbs, 0o755); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	meta := fmt.Sprintf(`{"name":"all","source":%q,"collection":"argos_all","model":"qwen3-embed-0.6b","dims":512,"quantization":"int8","created":"2026-01-01T00:00:00Z"}`, vault)
	if err := os.WriteFile(filepath.Join(dbs, "meta.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(t.TempDir(), "argosctl")
	build := exec.Command("go", "build", "-o", bin, "./cmd/argosctl")
	build.Dir = repoRoot(t)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	// La base con el nombre reservado tiene que fallar antes de recursar: si
	// recursiona, el proceso muere por desbordamiento de pila y no hay salida
	// que leer.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "index", "--db", "all", "--dry-run")
	cmd.Env = append(os.Environ(), "ARGOS_HOME="+home, "ARGOS_CONFIG="+filepath.Join(home, "config.yaml"))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("index --db all con una base llamada all: se esperaba error, salida=\n%s", out)
	}
	if ctx.Err() != nil {
		t.Fatalf("index --db all no terminó: sigue recursando (BUG-4)")
	}
	if !strings.Contains(string(out), "reservado") {
		t.Fatalf("el error no menciona el nombre reservado:\n%s", out)
	}
}

// repoRoot is the directory of the module, where `go build ./cmd/argosctl`
// has to run.
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// The test runs in cmd/argosctl: the module is two levels up.
	return filepath.Dir(filepath.Dir(wd))
}
