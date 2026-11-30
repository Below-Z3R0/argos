package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/mcp/daemon"
	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
)

// writeFake writes a shell script and returns its path: the double of
// argosctl for the tests that need a specific output.
func writeFake(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "argosctl")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// TestSearchStructuredContentHasTheHits checks that a search over the daemon
// returns the hits as a typed object, not only as text.
func TestSearchStructuredContentHasTheHits(t *testing.T) {
	body := `{"query":"hola","collection":"kb","hits":[{"path":"a.md","heading":"H","text":"hola","score":0.9}]}`
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	defer dsrv.Close()

	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	hits, ok := out["hits"].([]any)
	if !ok || len(hits) != 1 {
		t.Fatalf("hits: %#v", out["hits"])
	}
	hit := hits[0].(map[string]any)
	if hit["path"] != "a.md" {
		t.Fatalf("path: %#v", hit["path"])
	}
	if hit["snippet"] != "hola" {
		t.Fatalf("snippet: %#v", hit["snippet"])
	}
	if out["collection"] != "kb" {
		t.Fatalf("collection: %#v", out["collection"])
	}
}

// TestSearchStructuredContentKeepsTheText checks the compatibility promise:
// the text of the result is still the raw payload of the daemon.
func TestSearchStructuredContentKeepsTheText(t *testing.T) {
	body := `{"hits":[{"path":"a.md","text":"hola"}]}`
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	defer dsrv.Close()

	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	if !strings.Contains(contentText(res), `"path":"a.md"`) {
		t.Fatalf("text: %q", contentText(res))
	}
}

// TestSearchDefaultBudgetIsFiveHits checks the budget: without a k the client
// gets five hits, not the twenty the source had.
func TestSearchDefaultBudgetIsFiveHits(t *testing.T) {
	hits := make([]map[string]any, 0, 20)
	for range 20 {
		hits = append(hits, map[string]any{"path": "a.md", "text": "x"})
	}
	body, _ := json.Marshal(map[string]any{"hits": hits})
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(body)
	}))
	defer dsrv.Close()

	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	out := res.StructuredContent.(map[string]any)
	got := out["hits"].([]any)
	if len(got) != searchKDefault {
		t.Fatalf("hits: %d, want %d", len(got), searchKDefault)
	}
	if out["total"] != float64(20) {
		t.Fatalf("total: %#v", out["total"])
	}
	if out["truncated"] != true {
		t.Fatalf("truncated: %#v", out["truncated"])
	}
}

// TestSearchRefusesMoreThanTwentyHits checks the ceiling: asking for more is
// an error, not a silently smaller answer.
func TestSearchRefusesMoreThanTwentyHits(t *testing.T) {
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola", "k": searchKMax + 1})
	if !res.IsError {
		t.Fatal("asking for more than the maximum must fail")
	}
	if !strings.Contains(contentText(res), "k máximo") {
		t.Fatalf("text: %q", contentText(res))
	}
}

// TestSearchCutsTheSnippetAtFourHundredChars checks the snippet budget.
func TestSearchCutsTheSnippetAtFourHundredChars(t *testing.T) {
	long := strings.Repeat("á", 1000)
	body, _ := json.Marshal(map[string]any{
		"hits": []map[string]any{{"path": "a.md", "text": long}},
	})
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(body)
	}))
	defer dsrv.Close()

	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	out := res.StructuredContent.(map[string]any)
	hit := out["hits"].([]any)[0].(map[string]any)
	snippet := hit["snippet"].(string)
	if len([]rune(snippet)) != snippetMaxChars {
		t.Fatalf("snippet of %d runes, want %d", len([]rune(snippet)), snippetMaxChars)
	}
	if hit["truncated"] != true {
		t.Fatalf("truncated: %#v", hit["truncated"])
	}
}

// TestSearchSnippetNeverCutsARune checks that the cut is on a rune boundary:
// a broken rune is garbage for the model.
func TestSearchSnippetNeverCutsARune(t *testing.T) {
	long := strings.Repeat("é", 1000)
	out := buildSearchOutput(`{"hits":[{"path":"a.md","text":"`+long+`"}]}`, 5)
	snippet := out.Hits[0].Snippet
	if !strings.HasSuffix(snippet, "é") {
		t.Fatalf("the snippet ends in a broken rune: %q", snippet[len(snippet)-6:])
	}
	if len([]rune(snippet)) != snippetMaxChars {
		t.Fatalf("snippet of %d runes", len([]rune(snippet)))
	}
}

// TestSearchWithGarbageHasNoStructure checks the rule: a payload that does not
// parse comes back as text and a warning, never as an invented structure.
func TestSearchWithGarbageHasNoStructure(t *testing.T) {
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("<html>no soy json</html>"))
	}))
	defer dsrv.Close()

	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	if !strings.Contains(contentText(res), "no soy json") {
		t.Fatalf("text: %q", contentText(res))
	}
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	if _, invented := out["hits"]; invented {
		t.Fatalf("the garbage produced hits: %#v", out)
	}
	if out["warning"] == nil || out["warning"] == "" {
		t.Fatalf("no warning: %#v", out)
	}
}

// TestDBListStructuredContent checks the typed output of db_list.
func TestDBListStructuredContent(t *testing.T) {
	bin := writeFake(t, `#!/bin/sh
case "$1" in
  db)
    if [ "$2" = "list" ]; then
      printf 'NOMBRE   MODELO   DIMS   COLECCIÓN   ORIGEN\n'
      printf 'kb       e5-base  768    kb          /srv/kb\n'
    fi
    ;;
esac
`)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "db", map[string]any{"action": "list"})
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	dbs := out["dbs"].([]any)
	if len(dbs) != 1 {
		t.Fatalf("dbs: %#v", out["dbs"])
	}
	db := dbs[0].(map[string]any)
	if db["name"] != "kb" || db["model"] != "e5-base" || db["collection"] != "kb" {
		t.Fatalf("db: %#v", db)
	}
	if db["dims"] != float64(768) {
		t.Fatalf("dims: %#v", db["dims"])
	}
	if db["source"] != "/srv/kb" {
		t.Fatalf("source: %#v", db["source"])
	}
}

// TestDBInfoStructuredContent checks the typed output of db_info.
func TestDBInfoStructuredContent(t *testing.T) {
	bin := writeFake(t, `#!/bin/sh
case "$1" in
  db)
    if [ "$2" = "info" ]; then
      printf 'nombre     kb\n'
      printf 'origen     /srv/kb\n'
      printf 'colección  kb\n'
      printf 'modelo     e5-base (768 dims, quant int8)\n'
      printf 'creada     2026-11-29T12:00:00Z\n'
      printf 'archivos   12\n'
      printf 'chunks     34\n'
    fi
    ;;
esac
`)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "db", map[string]any{"action": "info", "name": "kb"})
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	db := out["db"].(map[string]any)
	if db["name"] != "kb" || db["source"] != "/srv/kb" || db["collection"] != "kb" {
		t.Fatalf("db: %#v", db)
	}
	if db["model"] != "e5-base" || db["dims"] != float64(768) || db["quantization"] != "int8" {
		t.Fatalf("modelo: %#v", db)
	}
	if db["files"] != float64(12) || db["chunks"] != float64(34) {
		t.Fatalf("counters: %#v", db)
	}
}

// TestDBListWithAnUnknownTableHasNoStructure checks that a CLI output the
// parser does not know comes back as text and a warning.
func TestDBListWithAnUnknownTableHasNoStructure(t *testing.T) {
	bin := writeFake(t, "#!/bin/sh\necho 'esto no es una tabla'\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "db", map[string]any{"action": "list"})
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	if _, invented := out["dbs"]; invented {
		t.Fatalf("the garbage produced bases: %#v", out)
	}
	if out["warning"] == nil {
		t.Fatalf("no warning: %#v", out)
	}
}

// TestJobStatusStructuredContent checks the typed output of job_status.
func TestJobStatusStructuredContent(t *testing.T) {
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	job, err := mgr.Start(context.Background(), "doctor")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitJob(t, mgr, job.ID)

	res := callTool(t, cs, "job_status", map[string]any{"id": job.ID})
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	if out["id"] != job.ID {
		t.Fatalf("id: %#v", out["id"])
	}
	if out["done"] != true {
		t.Fatalf("done: %#v", out["done"])
	}
}
