package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/manifest"
	"github.com/Below-Z3R0/argos/internal/wiring"
	"gopkg.in/yaml.v3"
)

// newFakeDaemon starts an HTTP server that stands in for argosd.
//
// The CLI talks to the daemon over HTTP, so the double is an httptest server:
// no daemon, no port to reserve, and the answer is written by the test.
// Every request is recorded so a test can assert what the CLI asked for.
func newFakeDaemon(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

// writeFakeConfig writes a configuration whose service.url points at the
// fake daemon and whose qdrant.url is a port nobody listens on.
//
// The environment wins over the file, so the daemon URL goes into the
// variable: that is what the CLI ends up using.
func writeFakeConfig(t *testing.T, home, serviceURL string) {
	t.Helper()
	t.Setenv("ARGOS_SERVICE_URL", serviceURL)
	cfg := config.Default()
	cfg.Paths.Home = home
	cfg.Paths.Vault = filepath.Join(home, "vault")
	cfg.Service.URL = serviceURL
	cfg.Qdrant.URL = "127.0.0.1:1"
	// La colección por defecto está vacía (no hay base todavía); estos
	// tests son de otras cosas, así que la config tiene una.
	cfg.Index.Collection = "mi_coleccion"
	if err := os.MkdirAll(cfg.Paths.Vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(filepath.Join(home, "config.yaml")); err != nil {
		t.Fatal(err)
	}
}

// fakeSearchBody is the answer of the daemon for a search: one hit.
const fakeSearchBody = `{"db":"notas","collection":"argos_notas","mode":"dense","elapsed_ms":7,` +
	`"warnings":[],"hits":[{"db":"notas","path":"a.md","heading":"H","score":0.5,"tokens":3,"chunk_index":0}]}`

// TestSearchJSONPrintsValidJSONWhenTheDaemonAnswersJSON pins the happy path
// of `--json`: the output has to be JSON that parses.
func TestSearchJSONPrintsValidJSONWhenTheDaemonAnswersJSON(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fakeSearchBody))
	})
	writeFakeConfig(t, home, srv.URL)

	out, _ := captureOutput(t, func() {
		if err := cmdSearch([]string{"q", "--json"}); err != nil {
			t.Fatalf("search --json: %v", err)
		}
	})
	if !json.Valid([]byte(out)) {
		t.Fatalf("la salida de --json no es JSON válido:\n%s", out)
	}
}

// TestSearchTableShowsTheHitsOfTheDaemon pins the table output: the score,
// the path and the heading of every hit.
func TestSearchTableShowsTheHitsOfTheDaemon(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fakeSearchBody))
	})
	writeFakeConfig(t, home, srv.URL)

	out, _ := captureOutput(t, func() {
		if err := cmdSearch([]string{"q"}); err != nil {
			t.Fatalf("search: %v", err)
		}
	})
	for _, want := range []string{"SCORE", "a.md", "H", "0.500"} {
		if !strings.Contains(out, want) {
			t.Fatalf("la salida no tiene %q:\n%s", want, out)
		}
	}
}

// TestSearchSendsTheQueryToTheDaemon pins what the CLI asks for: the
// query, the base and the number of passages.
func TestSearchSendsTheQueryToTheDaemon(t *testing.T) {
	home := newHome(t)
	var got map[string]any
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fakeSearchBody))
	})
	writeFakeConfig(t, home, srv.URL)

	_, _ = captureOutput(t, func() {
		if err := cmdSearch([]string{"mi consulta", "--db", "notas", "--k", "3"}); err != nil {
			t.Fatalf("search: %v", err)
		}
	})
	if got["query"] != "mi consulta" {
		t.Fatalf("la consulta no llegó al daemon: %v", got)
	}
	if got["db"] != "notas" {
		t.Fatalf("la base no llegó al daemon: %v", got)
	}
	if got["k"] != float64(3) {
		t.Fatalf("el número de pasajes no llegó al daemon: %v", got)
	}
}

// TestSearchSwallowsTheFlagAfterAFlagWithAValue pins what `search q --db
// --json` does.
//
// BUG: the parser that lets the query come before the flags knows which
// flags take a value, and it takes the next word whatever it is: `--db`
// swallows "--json" as the name of the base. The search then runs against a
// base called "--json" and the JSON output the operator asked for never
// happens: the table is printed instead, without a word about it.
//
// When it is fixed, invert this test: the flag that follows another flag
// has to be parsed as a flag, and the output has to be JSON.
func TestSearchSwallowsTheFlagAfterAFlagWithAValue(t *testing.T) {
	home := newHome(t)
	var got map[string]any
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fakeSearchBody))
	})
	writeFakeConfig(t, home, srv.URL)

	out, _ := captureOutput(t, func() {
		if err := cmdSearch([]string{"q", "--db", "--json"}); err != nil {
			t.Fatalf("search: %v", err)
		}
	})
	if got["db"] != "--json" {
		t.Fatalf("la base no es la que se tragó el flag: %v", got)
	}
	if json.Valid([]byte(out)) {
		t.Fatalf("la salida es JSON: el flag --json se aplicó (comportamiento a corregir):\n%s", out)
	}
	if !strings.Contains(out, "SCORE") {
		t.Fatalf("la salida no es la tabla:\n%s", out)
	}
}

// TestServiceStatusPrintsTheStatusOfTheDaemon pins `service status`: the
// answer of the daemon, pretty-printed.
func TestServiceStatusPrintsTheStatusOfTheDaemon(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"key":"embed:qwen3","state":"loaded"}]}`))
	})
	writeFakeConfig(t, home, srv.URL)

	out, _ := captureOutput(t, func() {
		if err := cmdService([]string{"status"}); err != nil {
			t.Fatalf("service status: %v", err)
		}
	})
	if !json.Valid([]byte(out)) {
		t.Fatalf("la salida de service status no es JSON válido:\n%s", out)
	}
	if !strings.Contains(out, "qwen3") {
		t.Fatalf("la salida no tiene el modelo cargado:\n%s", out)
	}
}

// TestServiceLoadAndUnloadAskTheDaemon pins that `service load` and
// `service unload` talk to the daemon with the model that was asked for.
func TestServiceLoadAndUnloadAskTheDaemon(t *testing.T) {
	home := newHome(t)
	var paths []string
	var bodies []string
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		raw := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(raw)
		bodies = append(bodies, string(raw))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	writeFakeConfig(t, home, srv.URL)

	_, _ = captureOutput(t, func() {
		if err := cmdService([]string{"load", "embed"}); err != nil {
			t.Fatalf("service load: %v", err)
		}
		if err := cmdService([]string{"unload"}); err != nil {
			t.Fatalf("service unload: %v", err)
		}
	})
	if len(paths) != 2 {
		t.Fatalf("se esperaban 2 llamadas al daemon, hubo %d: %v", len(paths), paths)
	}
	if paths[0] != "/v1/models/load" || paths[1] != "/v1/models/unload" {
		t.Fatalf("rutas inesperadas: %v", paths)
	}
	if !strings.Contains(bodies[0], "embed") {
		t.Fatalf("el modelo no llegó al daemon: %s", bodies[0])
	}
}

// TestServiceStatusFailsWhenTheDaemonIsDown pins the error of a daemon that
// does not answer: the CLI has to say so and not hang.
func TestServiceStatusFailsWhenTheDaemonIsDown(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")

	_, _ = captureOutput(t, func() {
		err := cmdService([]string{"status"})
		if err == nil {
			t.Fatalf("se esperaba un error: el daemon no está")
		}
		if !strings.Contains(err.Error(), "argosd no responde") {
			t.Fatalf("mensaje inesperado: %v", err)
		}
	})
}

// TestEvalMeasuresRecallAndMRR pins `eval`: the set of queries goes through
// the daemon and the report says how many were found and where.
func TestEvalMeasuresRecallAndMRR(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fakeSearchBody))
	})
	writeFakeConfig(t, home, srv.URL)

	evalFile := filepath.Join(home, "eval.yaml")
	body := "queries:\n  - query: hola\n    path: a.md\n  - query: adios\n    path: b.md\n"
	if err := os.WriteFile(evalFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := cmdEval([]string{"--file", evalFile}); err != nil {
			t.Fatalf("eval: %v", err)
		}
	})
	if !strings.Contains(out, "recall@8: 1/2 = 50.0%") {
		t.Fatalf("el recall no es el esperado:\n%s", out)
	}
	if !strings.Contains(out, "MRR: 0.500") {
		t.Fatalf("el MRR no es el esperado:\n%s", out)
	}
}

// TestEvalFailsOnAnEmptySet pins that a set without queries is an error and
// not a division by zero.
func TestEvalFailsOnAnEmptySet(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fakeSearchBody))
	})
	writeFakeConfig(t, home, srv.URL)

	evalFile := filepath.Join(home, "eval.yaml")
	if err := os.WriteFile(evalFile, []byte("queries: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = captureOutput(t, func() {
		err := cmdEval([]string{"--file", evalFile})
		if err == nil {
			t.Fatalf("se esperaba un error: el set no tiene consultas")
		}
		if !strings.Contains(err.Error(), "no tiene consultas") {
			t.Fatalf("mensaje inesperado: %v", err)
		}
	})
}

// TestIndexDryRunListsTheVaultWithoutTouchingTheStore pins `index
// --dry-run`: it reports what would be indexed and stops there, without a
// model, a daemon or a vector store.
func TestIndexDryRunListsTheVaultWithoutTouchingTheStore(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(filepath.Join(vault, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "a.md"), []byte("# H\n\nhola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "sub", "b.md"), []byte("# H\n\nadios\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := cmdIndex([]string{"--dry-run"}); err != nil {
			t.Fatalf("index --dry-run: %v", err)
		}
	})
	for _, want := range []string{"vault", ".md", "total", "2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("la salida no tiene %q:\n%s", want, out)
		}
	}
}

// TestIndexDryRunWithAPathFilterListsOnlyThatPath pins `--path`: the filter
// narrows the corpus and the report says so.
func TestIndexDryRunWithAPathFilterListsOnlyThatPath(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(filepath.Join(vault, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "a.md"), []byte("# H\n\nhola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "sub", "b.md"), []byte("# H\n\nadios\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := cmdIndex([]string{"--dry-run", "--path", filepath.Join(vault, "sub")}); err != nil {
			t.Fatalf("index --dry-run --path: %v", err)
		}
	})
	if !strings.Contains(normalizeSpaces(out), "total 1") {
		t.Fatalf("el filtro no se aplicó:\n%s", out)
	}
}

// TestIndexDryRunWithAPathThatMatchesNothingFails pins that a filter that
// matches no file is an error: the operator asked for something that is not
// there and has to be told.
func TestIndexDryRunWithAPathThatMatchesNothingFails(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "a.md"), []byte("# H\n\nhola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = captureOutput(t, func() {
		err := cmdIndex([]string{"--dry-run", "--path", filepath.Join(vault, "no-existe")})
		if err == nil {
			t.Fatalf("se esperaba un error: el filtro no matchea nada")
		}
		if !strings.Contains(err.Error(), "no hay archivos que coincidan") {
			t.Fatalf("mensaje inesperado: %v", err)
		}
	})
}

// TestSnapshotFailsWhenTheStoreIsDown pins that a snapshot against a Qdrant
// that is not there fails with the error of the store and not with a panic.
func TestSnapshotFailsWhenTheStoreIsDown(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	for _, action := range []string{"create", "list"} {
		t.Run(action, func(t *testing.T) {
			_, _ = captureOutput(t, func() {
				err := cmdSnapshot([]string{action})
				if err == nil {
					t.Fatalf("se esperaba un error: el store no está")
				}
				if !strings.Contains(err.Error(), "qdrant") {
					t.Fatalf("mensaje inesperado: %v", err)
				}
			})
		})
	}
}

// TestSnapshotWithAnUnknownActionIsAUsageError pins that an unknown action
// is refused before the store is opened.
func TestSnapshotWithAnUnknownActionIsAUsageError(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	_, _ = captureOutput(t, func() {
		err := cmdSnapshot([]string{"inventado"})
		if err == nil {
			t.Fatalf("se esperaba un error de uso")
		}
		if !errors.Is(err, errUsage) {
			t.Fatalf("se esperaba un error de uso, vino %v", err)
		}
	})
}

// TestModelsInstallOfAnInstalledModelDoesNothing pins `models install` over
// a model that is already there: it says so and does not touch the network.
func TestModelsInstallOfAnInstalledModelDoesNothing(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	out, _ := captureOutput(t, func() {
		if err := modelsInstall([]string{"qwen3-embed-0.6b"}, false); err != nil {
			t.Fatalf("models install: %v", err)
		}
	})
	if !strings.Contains(out, "ya instalado") {
		t.Fatalf("la salida no dice que ya estaba:\n%s", out)
	}
}

// TestModelsUseSetsTheDefault pins `models use`: the default of the task
// changes and the configuration says so.
func TestModelsUseSetsTheDefault(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	out, _ := captureOutput(t, func() {
		if err := modelsInstall([]string{"qwen3-embed-0.6b"}, true); err != nil {
			t.Fatalf("models use: %v", err)
		}
	})
	if !strings.Contains(out, "default embedding") {
		t.Fatalf("la salida no anuncia el default:\n%s", out)
	}
	cfg, _, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.Embedding != "qwen3-embed-0.6b" {
		t.Fatalf("el default no cambió: %q", cfg.Defaults.Embedding)
	}
}

// TestModelsVerifyReportsTheFilesThatAreMissing pins `models verify`: a
// model whose files are not there is reported, and the command still says
// which ones are fine.
func TestModelsVerifyReportsTheFilesThatAreMissing(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	out, _ := captureOutput(t, func() {
		if err := modelsVerify([]string{"qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("models verify: %v", err)
		}
	})
	if !strings.Contains(out, "model.onnx") {
		t.Fatalf("la salida no nombra el archivo que falta:\n%s", out)
	}
}

// TestModelsRemoveDeletesTheModel pins `models remove`: the model leaves
// the store.
func TestModelsRemoveDeletesTheModel(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	out, _ := captureOutput(t, func() {
		if err := modelsRemove([]string{"--force", "qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("models remove: %v", err)
		}
	})
	if !strings.Contains(out, "eliminado") {
		t.Fatalf("la salida no confirma el borrado:\n%s", out)
	}
	if _, ok := storeStatus(t, home, "embedding", "qwen3-embed-0.6b"); ok {
		t.Fatalf("el modelo sigue instalado")
	}
}

// TestModelsRemoveRefusesTheDefaultWithoutForce pins that the default of a
// task is protected unless the operator insists.
func TestModelsRemoveRefusesTheDefaultWithoutForce(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	_, _ = captureOutput(t, func() {
		err := modelsRemove([]string{"qwen3-embed-0.6b"})
		if err == nil {
			t.Fatalf("se esperaba un error: el modelo es el default")
		}
		if !strings.Contains(err.Error(), "default") {
			t.Fatalf("mensaje inesperado: %v", err)
		}
	})
}

// TestModelsSyncWithoutTargetsIsAUsageError pins that `models sync` without
// a model says how to use it, instead of syncing everything.
func TestModelsSyncWithoutTargetsIsAUsageError(t *testing.T) {
	newHome(t)
	_, _ = captureOutput(t, func() {
		err := modelsSync([]string{})
		if err == nil {
			t.Fatalf("se esperaba un error de uso")
		}
		if !errors.Is(err, errUsage) {
			t.Fatalf("se esperaba un error de uso, vino %v", err)
		}
	})
}

// TestModelsSyncWithAnUnknownModelIsAnError pins that `models sync` over a
// model that does not exist says so.
func TestModelsSyncWithAnUnknownModelIsAnError(t *testing.T) {
	newHome(t)
	_, _ = captureOutput(t, func() {
		err := modelsSync([]string{"no-existe"})
		if err == nil {
			t.Fatalf("se esperaba un error: el modelo no existe")
		}
	})
}

// TestDBDocsJSONIsValidJSON pins the JSON contract of `db docs --json`: the
// output has to be JSON that parses.
func TestDBDocsJSONIsValidJSON(t *testing.T) {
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
		if err := dbDocs(mgr, []string{"notas", "--json"}); err != nil {
			t.Fatalf("db docs --json: %v", err)
		}
	})
	if !json.Valid([]byte(out)) {
		t.Fatalf("la salida de --json no es JSON válido:\n%s", out)
	}
}

// TestDBStatsJSONIsValidJSON pins the same contract for `db stats --json`.
func TestDBStatsJSONIsValidJSON(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
		{Rel: "b.pdf", Hash: "h2", Chunks: []manifest.ChunkRef{{ID: "c2", Hash: "h2"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbStats(mgr, []string{"notas", "--json"}); err != nil {
			t.Fatalf("db stats --json: %v", err)
		}
	})
	if !json.Valid([]byte(out)) {
		t.Fatalf("la salida de --json no es JSON válido:\n%s", out)
	}
}

// TestConfigListIsYAMLThatParses pins that `config list` prints a
// configuration that can be read back.
func TestConfigListIsYAMLThatParses(t *testing.T) {
	newHome(t)
	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"list"}); err != nil {
			t.Fatalf("config list: %v", err)
		}
	})
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("la salida de config list no es YAML válido: %v\n%s", err, out)
	}
	if _, ok := doc["paths"]; !ok {
		t.Fatalf("la configuración no tiene la sección paths:\n%s", out)
	}
}

// TestConfigSetWithAValueThatHasNewlines pins what a value with line
// breaks does: it is written and read back as it was.
//
// The YAML writer quotes the value, so the file stays valid and the value
// survives the round trip.
func TestConfigSetWithAValueThatHasNewlines(t *testing.T) {
	newHome(t)
	value := "/tmp/a\n/tmp/b"
	_, _ = captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "qdrant.snapshots_path", value}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	out, _ := captureOutput(t, func() {
		if err := cmdConfig([]string{"get", "qdrant.snapshots_path"}); err != nil {
			t.Fatalf("config get: %v", err)
		}
	})
	if strings.TrimSpace(out) != value {
		t.Fatalf("el valor no sobrevivió el viaje: %q", out)
	}
}

// TestConfigSetOnEveryDocumentedKeySurvivesTheRoundTrip pins that every key
// the CLI documents can be written and read back.
//
// The round trip is over the *file*: the environment wins over it, so what
// `config get` shows is the variable's when there is one.
func TestConfigSetOnEveryDocumentedKeySurvivesTheRoundTrip(t *testing.T) {
	home := newHome(t)
	values := map[string]string{
		"paths.home":               "/tmp/h",
		"paths.vault":              "/tmp/v",
		"paths.compose":            "/tmp/c",
		"defaults.embedding":       "qwen3-embed-0.6b",
		"defaults.reranker":        "bge-reranker-v2-m3-int8",
		"filters.include":          ".md,.pdf",
		"filters.exclude":          ".png",
		"filters.exclude_dirs":     ".git,.obsidian",
		"chunking.max_tokens":      "512",
		"chunking.min_tokens":      "256",
		"chunking.overlap":         "64",
		"resources.mode":           "cpu",
		"resources.devices.embed":  "cpu",
		"resources.devices.rerank": "cpu",
		"resources.threads":        "2",
		"resources.batch":          "1",
		"qdrant.url":               "127.0.0.1:6334",
		"qdrant.rest_url":          "http://127.0.0.1:6333",
		"qdrant.snapshots_path":    "/qdrant/snapshots",
		"search.hybrid":            "false",
		"service.url":              "http://127.0.0.1:7712",
		"index.collection":         "mi_coleccion",
		"index.dims":               "512",
		"index.quantization":       "none",
		"index.upsert_batch":       "32",
		"layout.url":               "http://127.0.0.1:5001",
		"layout.mode":              "never",
	}
	for key, value := range values {
		t.Run(key, func(t *testing.T) {
			_, _ = captureOutput(t, func() {
				if err := cmdConfig([]string{"set", key, value}); err != nil {
					t.Fatalf("config set %s: %v", key, err)
				}
			})
			stored, err := config.LoadStored(configPath(t, home))
			if err != nil {
				t.Fatalf("releer la config: %v", err)
			}
			got, err := getKey(stored, key)
			if err != nil {
				t.Fatalf("config get %s: %v", key, err)
			}
			if got != value {
				t.Fatalf("el archivo guarda %s = %q, se esperaba %q", key, got, value)
			}
		})
	}
}

// normalizeSpaces squeezes the runs of spaces into one, so a test can
// compare a table without depending on the padding of the tabwriter.
func normalizeSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// storeStatus reports whether the model store has the model installed.
func storeStatus(t *testing.T, home, task, id string) (any, bool) {
	t.Helper()
	cfg := config.Default()
	cfg.Paths.Home = home
	store := wiring.OpenModels(cfg)
	rec, ok := store.Status(task, id)
	return rec, ok
}
