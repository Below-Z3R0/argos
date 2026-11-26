package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/manifest"
)

// This file holds the panics that are reachable today.
//
// The rules of the house: the panic is NOT fixed here. Each test catches it
// with a recover() and asserts that it happens, so the suite stays green
// and the bug does not disappear between the reds. When the bug is fixed,
// the test has to be inverted: the recover() has to see nothing and the
// command has to answer with an error.

// TestDBDocsPanicsWhenTheWindowOverflows is the first panic reachable from
// the command line.
//
// BUG: `db docs` validates that --limit and --offset are integers >= 0, but
// it adds them without checking the sum: `end = offset + limit` overflows
// the int and becomes negative, and `all[offset:end]` panics with "slice
// bounds out of range". The validation of BUG-1 (the negative values) closed
// one door and left the arithmetic unchecked.
//
// How to reproduce: `argosctl db docs <base> --offset 1 --limit
// 9223372036854775807` (the biggest int64). The offset has to be at least 1
// for the sum to overflow: with offset 0 the sum is the limit itself and
// the slice is empty.
//
// Impact: the operator loses the terminal and reads a stack trace instead of
// a message. It is a crash of the CLI, not of the data.
//
// When it is fixed, invert this test: the command has to answer with a usage
// error and the recover() has to see nothing.
func TestDBDocsPanicsWhenTheWindowOverflows(t *testing.T) {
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
		{
			"la ventana de texto se desborda",
			[]string{"notas", "--offset", "1", "--limit", maxInt64},
			"slice bounds out of range",
		},
		{
			"la ventana de JSON se desborda",
			[]string{"notas", "--json", "--offset", "1", "--limit", maxInt64},
			"cap out of range",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = captureOutput(t, func() {
					_ = dbDocs(mgr, c.args)
				})
			}()
			if recovered == nil {
				t.Fatalf("db docs %v: se esperaba un panic (BUG-2) y no hubo ninguno", c.args)
			}
			msg := fmt.Sprintf("%v", recovered)
			if !strings.Contains(msg, c.want) {
				t.Fatalf("db docs %v: panic inesperado: %v", c.args, recovered)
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
func TestModelsShowPanicsWithAShortPin(t *testing.T) {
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
	func() {
		defer func() { recovered = recover() }()
		_, _ = captureOutput(t, func() {
			_ = modelsShow([]string{"qwen3-embed-0.6b"})
		})
	}()
	if recovered == nil {
		t.Fatalf("se esperaba un panic (BUG-3) y no hubo ninguno")
	}
	msg := fmt.Sprintf("%v", recovered)
	if !strings.Contains(msg, "slice bounds out of range") {
		t.Fatalf("panic inesperado: %v", recovered)
	}
	if !strings.Contains(msg, "[:12]") {
		t.Fatalf("el panic no es el del slice del pin: %v", recovered)
	}
}

// TestModelsShowPanicsWithAShortPinInAnOverride pins the same bug through
// the other door of the user catalogue: the "overrides" section.
//
// The two sections of the catalogue are different on purpose ("models" adds
// entries and pins, "overrides" changes the metadata), and both end in the
// same slice. This test says that the fix has to cover both.
func TestModelsShowPanicsWithAShortPinInAnOverride(t *testing.T) {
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
			_ = modelsShow([]string{"qwen3-embed-0.6b"})
		})
	}()
	if recovered == nil {
		t.Fatalf("se esperaba un panic (BUG-3) y no hubo ninguno")
	}
	if msg := fmt.Sprintf("%v", recovered); !strings.Contains(msg, "slice bounds out of range") {
		t.Fatalf("panic inesperado: %v", recovered)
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
func TestIndexWithABaseNamedAllLoopsOverItself(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "a.md"), []byte("# H\n\nhola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A base called "all": the name the recursion reserves.
	dbs := filepath.Join(home, "dbs", "all")
	if err := os.MkdirAll(dbs, 0o755); err != nil {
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

	// The output is read while the command runs: the test stops the process
	// as soon as the loop shows itself, so it does not wait for the stack to
	// overflow (a fatal error would kill the test binary).
	cmd := exec.Command(bin, "index", "--db", "all", "--dry-run")
	cmd.Env = append(os.Environ(), "ARGOS_HOME="+home, "ARGOS_CONFIG="+filepath.Join(home, "config.yaml"))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	headers := 0
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "== all ==") {
			headers++
			if headers == 2 {
				break // the loop showed itself: enough to prove it
			}
		}
	}
	if headers < 2 {
		t.Fatalf("la base \"all\" se recorrió %d veces: el bug fue arreglado, hay que invertir este test (BUG-4)", headers)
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
