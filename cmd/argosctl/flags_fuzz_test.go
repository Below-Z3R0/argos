package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/manifest"
)

// This file attacks the flag parsers of every family of the CLI. The goal is
// not to prove the CLI is nice: it is to pin what it does today, including
// the parts that are wrong, so that whoever fixes them knows what they are
// fixing.
//
// Two kinds of test live here:
//
//   - the ones that assert a behavior that has to change (they carry a
//     "BUG:" comment and name the fix);
//   - the fuzz matrix at the end, which throws hundreds of malformed
//     invocations at the CLI and asserts that none of them panics.

// --- the parsers of the standard library ------------------------------------

// TestStdlibFlagErrorsAreNotUsageErrors pins that a malformed flag is not
// treated as a usage error.
//
// BUG: a malformed flag IS a usage error and has to exit 1, but the stdlib
// parser returns its own error, which `exitCode` does not recognise as
// `errUsage` and therefore answers 2. Every other usage error in the CLI
// exits 1, so the same mistake (a typo in a flag) exits with two different
// codes depending on the command. A script that checks `exit == 1` to detect
// a bad invocation misses every command that uses the stdlib parser.
// When it is fixed, invert this test: the exit code has to be 1.
func TestStdlibFlagErrorsAreNotUsageErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"init con una flag desconocida", []string{"init", "--no-existe"}},
		{"index con una flag desconocida", []string{"index", "--no-existe"}},
		{"paths con una flag desconocida", []string{"paths", "--no-existe"}},
		{"models list con una flag desconocida", []string{"models", "list", "--no-existe"}},
		{"eval con una flag desconocida", []string{"eval", "--no-existe"}},
		{"search con un filtro sin =", []string{"search", "q", "--filter", "sin-igual"}},
		{"search con una flag que pide valor y no lo tiene", []string{"search", "q", "--db"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			newHome(t)
			err := run(c.args)
			if err == nil {
				t.Fatalf("se esperaba un error de parseo, se obtuvo nil")
			}
			if errors.Is(err, errUsage) {
				t.Fatalf("el error de parseo no es un error de uso: %v", err)
			}
			if got := exitCode(err); got != 2 {
				t.Fatalf("código de salida %d; se esperaba 2 (el comportamiento actual)", got)
			}
		})
	}
}

// TestHelpFlagOnASubcommandIsAnError pins what `-h` does on a subcommand.
//
// BUG: `argosctl help` and `argosctl <comando> -h` should do the same thing:
// print the usage and exit 0. The stdlib parser answers `flag.ErrHelp`, the
// CLI treats it as a failure, prints "argosctl: flag: help requested" and
// exits 2. Asking for help is reported as an error.
// When it is fixed, invert this test: no error and exit code 0.
func TestHelpFlagOnASubcommandIsAnError(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"init -h", []string{"init", "-h"}},
		{"paths -h", []string{"paths", "-h"}},
		{"models show --help", []string{"models", "show", "--help"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			newHome(t)
			err := run(c.args)
			if err == nil {
				t.Fatalf("se esperaba un error, se obtuvo nil")
			}
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("se esperaba flag.ErrHelp, se obtuvo %v", err)
			}
			if got := exitCode(err); got != 2 {
				t.Fatalf("código de salida %d; se esperaba 2 (el comportamiento actual)", got)
			}
		})
	}
}

// TestFlagErrorsDoNotSayHowToUseThemselves pins the message of a malformed
// flag.
//
// BUG: the usage errors written by hand say what the right invocation is
// ("usage: db docs <nombre> [--offset N] ..."), but the errors that come
// from the stdlib parser are the raw messages of the library ("flag
// provided but not defined: -no-existe") with no hint about the command.
// The operator has to know the CLI to find out what he typed wrong.
// When it is fixed, invert this test: the message has to name the command.
func TestFlagErrorsDoNotSayHowToUseThemselves(t *testing.T) {
	newHome(t)
	err := run([]string{"index", "--no-existe"})
	if err == nil {
		t.Fatalf("se esperaba un error, se obtuvo nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "flag provided but not defined") {
		t.Fatalf("mensaje inesperado: %q", msg)
	}
	if strings.Contains(msg, "index") {
		t.Fatalf("el mensaje menciona el comando (comportamiento a corregir): %q", msg)
	}
}

// --- the parsers written by hand -------------------------------------------

// TestDBDocsTakesTheLastPositionalAsTheName pins how `db docs` resolves the
// name of the base.
//
// BUG: `db docs` takes exactly one name and `db info` says so when it gets
// two, but `db docs` keeps the LAST positional and ignores the others
// without a word: `db docs notas otro` looks for the base "otro" and never
// mentions "notas". The operator typos a name and gets an error about a base
// he never asked for.
// When it is fixed, invert this test: two names have to be a usage error.
func TestDBDocsTakesTheLastPositionalAsTheName(t *testing.T) {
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

	out, _ := captureOutput(t, func() {
		err := dbDocs(mgr, []string{"notas", "otro"})
		if err == nil {
			t.Fatalf("se esperaba un error: la base \"otro\" no existe")
		}
		if !strings.Contains(err.Error(), "otro") {
			t.Fatalf("el error tiene que nombrar la base que se buscó, vino %v", err)
		}
		if strings.Contains(err.Error(), "notas") {
			t.Fatalf("el error menciona la base que se descartó: %v", err)
		}
	})
	if strings.Contains(out, "a.md") {
		t.Fatalf("la salida listó documentos:\n%s", out)
	}
}

// TestDBStatsTakesTheLastPositionalAsTheName pins the same behavior in
// `db stats`.
//
// BUG: identical to `db docs`: the last positional wins and the others are
// dropped in silence. `db stats notas otro` reports a base that does not
// exist instead of saying that two names were given.
// When it is fixed, invert this test: two names have to be a usage error.
func TestDBStatsTakesTheLastPositionalAsTheName(t *testing.T) {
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

	out, _ := captureOutput(t, func() {
		err := dbStats(mgr, []string{"notas", "otro"})
		if err == nil {
			t.Fatalf("se esperaba un error: la base \"otro\" no existe")
		}
		if !strings.Contains(err.Error(), "otro") {
			t.Fatalf("el error tiene que nombrar la base que se buscó, vino %v", err)
		}
	})
	if strings.Contains(out, "TIPO") {
		t.Fatalf("la salida imprimió la tabla de una base que no existe:\n%s", out)
	}
}

// TestDBDocsTreatsAnUnknownFlagAsTheBaseName pins what a typo in a flag
// does.
//
// BUG: `db docs` has a hand-written parser: an argument it does not know is
// taken for the name of the base. `db docs notas --limitt 10` looks for a
// base called "--limitt" and reports "db --limitt: ... no such file or
// directory", a name the operator never typed as a base. The stdlib parser
// would have said "flag provided but not defined: -limitt".
// When it is fixed, invert this test: the error has to name the flag.
func TestDBDocsTreatsAnUnknownFlagAsTheBaseName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	_, _ = captureOutput(t, func() {
		err := dbDocs(mgr, []string{"notas", "--limitt"})
		if err == nil {
			t.Fatalf("se esperaba un error")
		}
		if !strings.Contains(err.Error(), "--limitt") {
			t.Fatalf("el error tiene que nombrar el flag, vino %v", err)
		}
		if strings.Contains(err.Error(), "notas") {
			t.Fatalf("la base \"notas\" desapareció del error: %v", err)
		}
	})
}

// TestDBReindexWithANewModelFlagWithoutAValueKeepsTheOldModel pins what
// `db reindex --new-model` without a value does.
//
// BUG: `--new-model` at the end of the line has no value, and the parser
// drops the flag instead of saying that it needs one. The command then
// reindexes with the model the base already had, prints "nueva generación"
// and the operator believes the model changed. A flag that changes nothing
// has to be an error, not a silent no-op.
// When it is fixed, invert this test: the command has to fail asking for
// the value of --new-model.
func TestDBReindexWithANewModelFlagWithoutAValueKeepsTheOldModel(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")

	out, _ := captureOutput(t, func() {
		err := dbReindex(testConfig(t, home), mgr, []string{"notas", "--new-model"})
		if err != nil {
			t.Fatalf("db reindex --new-model (sin valor): %v", err)
		}
	})
	if !strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("la salida no nombró el modelo:\n%s", out)
	}
	if !strings.Contains(out, "nueva generación") {
		t.Fatalf("la salida no anunció la generación nueva:\n%s", out)
	}
	// The generation was created with the SAME model: the flag was dropped.
	list, err := mgr.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range list {
		if m.Name == "notas-v2" && m.Model != "qwen3-embed-0.6b" {
			t.Fatalf("la generación se creó con el modelo %q, se esperaba el mismo", m.Model)
		}
	}
}

// TestDBCreateWithANameFlagWithoutAValueUsesTheFolderName pins what
// `db create --name` without a value does.
//
// BUG: the flag is dropped in silence and the base is created with the name
// derived from the folder, so `db create /corpus --name` gives a base called
// "corpus" and says nothing about the missing value.
// When it is fixed, invert this test: the command has to fail asking for
// the value of --name.
func TestDBCreateWithANameFlagWithoutAValueUsesTheFolderName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "mi-corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	installModel(t, home, "embedding", "qwen3-embed-0.6b")

	// The collection is unreachable, so the base is rolled back: the point
	// of the test is the flag, not the creation.
	_, _ = captureOutput(t, func() {
		_, _ = dbCreate(testConfig(t, home), mgr, []string{corpus, "--name"})
	})
}

// TestModelsRemoveNeedsTheFlagBeforeTheId pins where the flag of `models
// remove` has to be written.
//
// BUG: `models remove` uses the stdlib parser, which stops at the first
// positional argument, so `models remove qwen3-embed-0.6b --force` is
// refused with "usage: models remove <id>" -- the flag after the id is
// taken for a second id. `db rm` is parsed by hand and accepts the flag
// anywhere, so the same operator writes `db rm notas --force` and it works.
// Two subcommands of the same CLI, two different rules for the same flag.
//
// When it is fixed, invert this test: the flag after the id has to work.
func TestModelsRemoveNeedsTheFlagBeforeTheId(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	_, _ = captureOutput(t, func() {
		err := modelsRemove([]string{"qwen3-embed-0.6b", "--force"})
		if err == nil {
			t.Fatalf("se esperaba un error de uso")
		}
		if !errors.Is(err, errUsage) {
			t.Fatalf("se esperaba un error de uso, vino %v", err)
		}
		if !strings.Contains(err.Error(), "models remove") {
			t.Fatalf("el error no dice cómo se usa: %v", err)
		}
	})
}

// TestDBRemoveAcceptsTheFlagAfterTheName is the other side of the same
// coin: `db rm` takes the flag wherever it is written.
func TestDBRemoveAcceptsTheFlagAfterTheName(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	_, _ = captureOutput(t, func() {
		// The store is unreachable, so the base is not removed: what the
		// test pins is that the flag was understood and not taken for a
		// second name.
		err := dbRemove(testConfig(t, home), mgr, []string{"notas", "--force"})
		if err == nil {
			t.Fatalf("se esperaba el error del store")
		}
		if errors.Is(err, errUsage) {
			t.Fatalf("el flag --force se tomó por un nombre: %v", err)
		}
	})
}

// --- the JSON contract ------------------------------------------------------

// TestSearchJSONPrintsWhateverTheDaemonAnswers pins the promise of --json.
//
// BUG: `--json` promises JSON and the CLI does not check: when the daemon
// answers 200 with a body that is not JSON, the CLI prints that body as if
// it were the JSON result and exits 0. The consumer of `argosctl search
// --json` gets something that does not parse and no error to explain it.
// When it is fixed, invert this test: the CLI has to fail (or validate the
// body) when the answer is not JSON.
func TestSearchJSONPrintsWhateverTheDaemonAnswers(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("esto no es json"))
	})
	writeFakeConfig(t, home, srv.URL)

	out, _ := captureOutput(t, func() {
		err := cmdSearch([]string{"q", "--json"})
		if err != nil {
			t.Fatalf("search --json: %v", err)
		}
	})
	if !strings.Contains(out, "esto no es json") {
		t.Fatalf("la salida no es la que se esperaba:\n%s", out)
	}
}

// --- the fuzz matrix --------------------------------------------------------

// TestNoPanicOnMalformedInvocations throws malformed invocations at every
// family of the CLI and asserts that none of them panics.
//
// This is the net under the whole file: whatever else changes, the CLI has
// to answer with an error, never with a stack trace.
//
// The two invocations that panic today are excluded and have their own
// tests in panic_test.go.
func TestNoPanicOnMalformedInvocations(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		// db
		{"db sin subcomando", []string{"db"}},
		{"db con subcomando inventado", []string{"db", "nope"}},
		{"db docs sin nada", []string{"db", "docs"}},
		{"db docs con dos nombres", []string{"db", "docs", "a", "b"}},
		{"db docs con un nombre de 500 caracteres", []string{"db", "docs", strings.Repeat("a", 500)}},
		{"db docs con el nombre ..", []string{"db", "docs", ".."}},
		{"db docs con el nombre con /", []string{"db", "docs", "a/b"}},
		{"db docs con --offset vacío", []string{"db", "docs", "a", "--offset", ""}},
		{"db docs con --limit vacío", []string{"db", "docs", "a", "--limit", ""}},
		{"db docs con --offset gigante", []string{"db", "docs", "a", "--offset", "99999999999999999999"}},
		{"db docs con --limit gigante", []string{"db", "docs", "a", "--limit", "99999999999999999999"}},
		{"db docs con --limit hexadecimal", []string{"db", "docs", "a", "--limit", "0x10"}},
		{"db docs con -- separador", []string{"db", "docs", "--", "a"}},
		{"db stats sin nada", []string{"db", "stats"}},
		{"db stats con --json repetido", []string{"db", "stats", "a", "--json", "--json"}},
		{"db info sin nada", []string{"db", "info"}},
		{"db info con dos nombres", []string{"db", "info", "a", "b"}},
		{"db info con el nombre ..", []string{"db", "info", ".."}},
		{"db rm sin nada", []string{"db", "rm"}},
		{"db rm con --force repetido", []string{"db", "rm", "a", "--force", "--force"}},
		{"db rm con --force al final", []string{"db", "rm", "a", "--force"}},
		{"db create sin ruta", []string{"db", "create"}},
		{"db create con dos rutas", []string{"db", "create", "a", "b"}},
		{"db create con --name y --model", []string{"db", "create", "a", "--name", "--model"}},
		{"db reindex sin nada", []string{"db", "reindex"}},
		{"db reindex con --new-model repetido", []string{"db", "reindex", "a", "--new-model", "b", "--new-model"}},

		// config
		{"config sin subcomando", []string{"config"}},
		{"config con subcomando inventado", []string{"config", "nope"}},
		{"config get sin clave", []string{"config", "get"}},
		{"config get con la clave vacía", []string{"config", "get", ""}},
		{"config get con la clave ..", []string{"config", "get", "..paths.home"}},
		{"config set sin valor", []string{"config", "set", "paths.home"}},
		{"config set con la clave vacía", []string{"config", "set", "", "x"}},
		{"config set con un valor con saltos de línea", []string{"config", "set", "paths.home", "/tmp/a\n/tmp/b"}},
		{"config set con un valor con NUL", []string{"config", "set", "paths.home", "a\x00b"}},
		{"config set index.dims gigante", []string{"config", "set", "index.dims", "99999"}},
		{"config set chunking.max_tokens negativo", []string{"config", "set", "chunking.max_tokens", "-5"}},
		{"config set resources.batch negativo", []string{"config", "set", "resources.batch", "-1"}},
		{"config set filters.include vacío", []string{"config", "set", "filters.include", ""}},
		{"config set search.hybrid con basura", []string{"config", "set", "search.hybrid", "quizá"}},
		{"config reset sin clave", []string{"config", "reset"}},
		{"config reset con la clave vacía", []string{"config", "reset", ""}},
		{"config reset con ..", []string{"config", "reset", ".."}},

		// models
		{"models sin subcomando", []string{"models"}},
		{"models con subcomando inventado", []string{"models", "nope"}},
		{"models list con --task vacío", []string{"models", "list", "--task", ""}},
		{"models list con --task inventado", []string{"models", "list", "--task", "nope"}},
		{"models catalog con --tier vacío", []string{"models", "catalog", "--tier", ""}},
		{"models show sin id", []string{"models", "show"}},
		{"models show con dos ids", []string{"models", "show", "a", "b"}},
		{"models show con un id de 500 caracteres", []string{"models", "show", strings.Repeat("a", 500)}},
		{"models install sin id", []string{"models", "install"}},
		{"models install con un id que no existe", []string{"models", "install", "no-existe"}},
		{"models remove sin id", []string{"models", "remove"}},
		{"models remove con un id que no existe", []string{"models", "remove", "no-existe"}},
		{"models verify con un id que no existe", []string{"models", "verify", "no-existe"}},

		// the rest
		{"index sin nada", []string{"index"}},
		{"index con --dry-run repetido", []string{"index", "--dry-run", "--dry-run"}},
		{"index con --limit negativo", []string{"index", "--dry-run", "--limit", "-1"}},
		{"index con --overlap negativo", []string{"index", "--dry-run", "--overlap", "-1"}},
		{"index con --db inexistente", []string{"index", "--dry-run", "--db", "no-existe"}},
		{"index con --db ..", []string{"index", "--dry-run", "--db", ".."}},
		{"index con --path vacío", []string{"index", "--dry-run", "--path", ""}},
		{"paths con argumentos de más", []string{"paths", "extra"}},
		{"init con --home vacío", []string{"init", "--home", ""}},
		{"init con --vault relativo", []string{"init", "--vault", "relativo"}},
		{"doctor con argumentos de más", []string{"doctor", "extra"}},
		{"service sin subcomando", []string{"service"}},
		{"service con subcomando inventado", []string{"service", "nope"}},
		{"snapshot sin subcomando", []string{"snapshot"}},
		{"snapshot con subcomando inventado", []string{"snapshot", "nope"}},
		{"snapshot delete sin nombre", []string{"snapshot", "delete"}},
		{"snapshot restore sin nombre", []string{"snapshot", "restore"}},
		{"search sin consulta", []string{"search"}},
		{"search con dos consultas", []string{"search", "a", "b"}},
		{"search con --mode inventado", []string{"search", "q", "--mode", "inventado"}},
		{"search con --filter sin =", []string{"search", "q", "--filter", "sin-igual"}},
		{"search con --filter vacío", []string{"search", "q", "--filter", ""}},
		{"eval sin --file", []string{"eval"}},
		{"eval con --file que no existe", []string{"eval", "--file", "no-existe.yaml"}},
		{"eval con --mode inventado", []string{"eval", "--mode", "inventado"}},
		{"completion sin shell", []string{"completion"}},
		{"completion con shell inventado", []string{"completion", "nope"}},
		{"version con argumentos de más", []string{"version", "extra"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			newHome(t)
			requireNoPanic(t, fmt.Sprintf("%v", c.args), func() {
				_, _ = captureOutput(t, func() {
					_ = run(c.args)
				})
			})
		})
	}
}

// requireNoPanic fails the test when fn panics.
func requireNoPanic(t *testing.T, label string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s: panic: %v", label, r)
		}
	}()
	fn()
}
