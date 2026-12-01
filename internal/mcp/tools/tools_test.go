package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Below-Z3R0/argos/internal/mcp/daemon"
	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

func fakeArgosctl(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "argosctl")
	script := `#!/bin/sh
case "$1" in
  search) echo '{"hits":[{"path":"a.md","score":0.9}]}' ;;
  doctor) echo "todo en orden" ;;
  config) if [ "$2" = "get" ]; then echo "valor"; else echo "configurado $3"; fi ;;
  *) echo "argosctl: $@" ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// recordingArgosctl returns a fake argosctl that appends every invocation's
// argv to a file (one argument per line, invocations separated by a
// ---CALL--- marker) plus the path of that file. The script prints "ok" on
// stdout so tools that return the CLI output have something to return.
func recordingArgosctl(t *testing.T) (bin string, argvFile string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "argosctl")
	argvFile = filepath.Join(dir, "argv.txt")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' '---CALL---' >> '" + argvFile + "'\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\" >> '" + argvFile + "'; done\n" +
		"echo 'ok'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argvFile
}

// calls parses the argv file into one slice of arguments per invocation.
func calls(t *testing.T, path string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out [][]string
	var cur []string
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "---CALL---" {
			if len(cur) > 0 {
				out = append(out, cur)
			}
			cur = nil
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// newToolSession wires the tools to an in-process MCP client.
func newToolSession(t *testing.T, d Deps) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(srv, d)
	ctx := context.Background()
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, serverT, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	// The cleanup runs before the temp dir is removed: a job still writing
	// into it makes the removal fail with "directory not empty".
	if d.Jobs != nil {
		t.Cleanup(func() { waitJobs(t, d.Jobs) })
	}
	t.Cleanup(func() {
		cs.Close()
		ss.Close()
	})
	return cs
}

// waitJobs waits for the jobs of a manager to finish, bounded by the runner
// timeout, so the test does not tear down its temp dir under a live child.
func waitJobs(t *testing.T, m *jobs.Manager) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		busy := false
		for _, job := range m.List() {
			if !job.Done {
				busy = true
				break
			}
		}
		if !busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// callTool invokes a tool and returns its result.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	return res
}

// waitJob blocks until the job finishes.
func waitJob(t *testing.T, mgr *jobs.Manager, id string) jobs.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		job, ok := mgr.Get(id)
		if ok && job.Done {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s never finished", id)
	return jobs.Job{}
}

// daemonStub is a fake argosd that records the last request.
type daemonStub struct {
	mu     sync.Mutex
	path   string
	method string
	body   string
}

func (s *daemonStub) record(path, method, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path, s.method, s.body = path, method, body
}

func (s *daemonStub) get() (path, method, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.path, s.method, s.body
}

func TestToolsOverMCP(t *testing.T) {
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(srv, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) < 10 {
		t.Fatalf("expected the full tool set, got %d", len(tools.Tools))
	}

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "search",
		Arguments: map[string]any{"query": "hola", "db": "knowledge", "k": 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	text := contentText(res)
	if !strings.Contains(text, "a.md") {
		t.Fatalf("search result: %q", text)
	}

	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "doctor"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(contentText(res), "todo en orden") {
		t.Fatalf("doctor result: %q", contentText(res))
	}
}

func TestReadOnlyBlocksWrites(t *testing.T) {
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(srv, Deps{Runner: r, Jobs: jobs.New(r, 5), ReadOnly: true})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "config",
		Arguments: map[string]any{"action": "set", "key": "index.dims", "value": "512"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(contentText(res), "solo lectura") {
		t.Fatalf("expected read-only error, got %+v", res)
	}
}

func TestConfigSetActionRejectsUnknownKey(t *testing.T) {
	if allowedKey("some.unknown") {
		t.Fatal("unknown key allowed")
	}
	if !allowedKey("index.dims") {
		t.Fatal("known key rejected")
	}
}

func contentText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func TestSearchUsesDaemonWhenAvailable(t *testing.T) {
	daemonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/search" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"collection":"c","hits":[{"path":"desde-argosd.md"}]}`))
	}))
	defer daemonSrv.Close()

	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(srv, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(daemonSrv.URL)})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search", Arguments: map[string]any{"query": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(contentText(res), "desde-argosd.md") {
		t.Fatalf("daemon not used: %s", contentText(res))
	}
}

// --- argument assembly -----------------------------------------------------

// TestToolArgumentAssembly checks the exact argv each tool hands to argosctl.
// The filter map has a single key on purpose: Go randomizes map iteration,
// so more than one key would make the expected argv non-deterministic.
func TestToolArgumentAssembly(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args map[string]any
		want []string
	}{
		{
			name: "search arma todos los flags",
			tool: "search",
			args: map[string]any{
				"query": "hola", "db": "knowledge", "model": "m1",
				"exclude_dbs": []string{"a", "b"}, "k": 3, "max_per_file": 2,
				"min_score": 0.5, "rerank": "on", "mode": "hybrid", "rerank_depth": 4,
				"filter": map[string]any{"lang": "es"}, "path_prefix": "work",
			},
			want: []string{
				"search", "hola", "--json", "--local",
				"--db", "knowledge",
				"--model", "m1",
				"--exclude-db", "a,b",
				"--k", "3",
				"--max-per-file", "2",
				"--min-score", "0.5",
				"--rerank", "on",
				"--mode", "hybrid",
				"--rerank-depth", "4",
				"--filter", "lang=es",
				"--path-prefix", "work",
			},
		},
		{
			name: "search sin opcionales omite los flags",
			tool: "search",
			args: map[string]any{"query": "hola"},
			want: []string{"search", "hola", "--json", "--local"},
		},
		{
			name: "db list",
			tool: "db",
			args: map[string]any{"action": "list"},
			want: []string{"db", "list"},
		},
		{
			name: "db info",
			tool: "db",
			args: map[string]any{"action": "info", "name": "kb"},
			want: []string{"db", "info", "kb"},
		},
		{
			name: "db create",
			tool: "db",
			args: map[string]any{"action": "create", "path": "/tmp/x", "name": "kb", "model": "m1"},
			want: []string{"db", "create", "/tmp/x", "--name", "kb", "--model", "m1"},
		},
		{
			name: "db_create sin nombre ni modelo",
			tool: "db",
			args: map[string]any{"action": "create", "path": "/tmp/x"},
			want: []string{"db", "create", "/tmp/x"},
		},
		{
			name: "db_rm siempre lleva force",
			tool: "db",
			args: map[string]any{"action": "rm", "name": "kb", "force": true},
			want: []string{"db", "rm", "kb", "--force"},
		},
		{
			name: "models install",
			tool: "models",
			args: map[string]any{"action": "install", "id": "m1"},
			want: []string{"models", "install", "--yes", "m1"},
		},
		{
			name: "models use",
			tool: "models",
			args: map[string]any{"action": "use", "id": "m1"},
			want: []string{"models", "use", "m1"},
		},
		{
			name: "models catalog",
			tool: "models",
			args: map[string]any{"action": "catalog", "task": "embedding"},
			want: []string{"models", "catalog", "--task", "embedding"},
		},
		{
			name: "config get",
			tool: "config",
			args: map[string]any{"action": "get", "key": "index.dims"},
			want: []string{"config", "get", "index.dims"},
		},
		{
			name: "config set",
			tool: "config",
			args: map[string]any{"action": "set", "key": "index.dims", "value": "512"},
			want: []string{"config", "set", "index.dims", "512"},
		},
		{
			name: "snapshot create",
			tool: "snapshot",
			args: map[string]any{"action": "create", "db": "kb"},
			want: []string{"snapshot", "create", "--db", "kb"},
		},
		{
			name: "snapshot_create sin base",
			tool: "snapshot",
			args: map[string]any{"action": "create"},
			want: []string{"snapshot", "create"},
		},
		{
			name: "snapshot list",
			tool: "snapshot",
			args: map[string]any{"action": "list", "db": "kb"},
			want: []string{"snapshot", "list", "--db", "kb"},
		},
		{
			name: "snapshot delete",
			tool: "snapshot",
			args: map[string]any{"action": "delete", "db": "kb", "name": "snap1"},
			want: []string{"snapshot", "delete", "snap1", "--db", "kb"},
		},
		{
			name: "snapshot restore",
			tool: "snapshot",
			args: map[string]any{"action": "restore", "db": "kb", "name": "snap1"},
			want: []string{"snapshot", "restore", "snap1", "--db", "kb"},
		},
		{
			name: "doctor",
			tool: "doctor",
			want: []string{"doctor"},
		},
		{
			name: "paths",
			tool: "paths",
			want: []string{"paths"},
		},
		{
			name: "index en dry_run es síncrono",
			tool: "index",
			args: map[string]any{
				"db": "kb", "path": "/tmp/x", "full": true, "dry_run": true, "count_chunks": true,
			},
			want: []string{"index", "--db", "kb", "--path", "/tmp/x", "--full", "--dry-run", "--chunks"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, argvFile := recordingArgosctl(t)
			r := runner.New(bin, 5*time.Second, 1<<20)
			cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

			res := callTool(t, cs, tc.tool, tc.args)
			if res.IsError {
				t.Fatalf("tool error: %s", contentText(res))
			}
			got := calls(t, argvFile)
			if len(got) != 1 {
				t.Fatalf("expected exactly 1 call to argosctl, got %d: %v", len(got), got)
			}
			if !reflect.DeepEqual(got[0], tc.want) {
				t.Fatalf("argv mismatch\n got: %#v\nwant: %#v", got[0], tc.want)
			}
		})
	}
}

func TestIndexWithoutDryRunRunsAsJob(t *testing.T) {
	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "index", map[string]any{"db": "kb", "path": "/tmp/x", "full": true})
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	var job jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
		t.Fatalf("job json: %v (%s)", err, contentText(res))
	}
	if job.ID == "" {
		t.Fatalf("no job id in %s", contentText(res))
	}
	waitJob(t, mgr, job.ID)

	got := calls(t, argvFile)
	want := []string{"index", "--db", "kb", "--path", "/tmp/x", "--full"}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("argv mismatch\n got: %#v\nwant: %#v", got, want)
	}
}

func TestEvalRunsAsJob(t *testing.T) {
	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "eval", map[string]any{
		"db": "kb", "file": "q.yaml", "k": 5, "rerank": "off", "mode": "dense",
	})
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	var job jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
		t.Fatalf("job json: %v (%s)", err, contentText(res))
	}
	waitJob(t, mgr, job.ID)

	got := calls(t, argvFile)
	want := []string{"eval", "--file", "q.yaml", "--db", "kb", "--k", "5", "--rerank", "off", "--mode", "dense"}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("argv mismatch\n got: %#v\nwant: %#v", got, want)
	}
}

// --- daemon path -----------------------------------------------------------

func TestModelsLoadActionUsesDaemonNotRunner(t *testing.T) {
	stub := &daemonStub{}
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		stub.record(r.URL.Path, r.Method, string(b))
		w.Write([]byte(`{"loaded":["embed"]}`))
	}))
	defer dsrv.Close()

	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "models", map[string]any{"action": "load", "model": "embed"})
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	path, method, body := stub.get()
	if path != "/v1/models/load" {
		t.Fatalf("daemon path %q", path)
	}
	if method != http.MethodPost {
		t.Fatalf("daemon method %q", method)
	}
	if !strings.Contains(body, `"model":"embed"`) {
		t.Fatalf("daemon body %q", body)
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("models load must not shell out to argosctl: %v", got)
	}
}

func TestModelsUnloadActionUsesDaemonNotRunner(t *testing.T) {
	stub := &daemonStub{}
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		stub.record(r.URL.Path, r.Method, string(b))
		w.Write([]byte(`{"unloaded":["embed"]}`))
	}))
	defer dsrv.Close()

	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "models", map[string]any{"action": "unload", "model": "embed"})
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	path, _, body := stub.get()
	if path != "/v1/models/unload" {
		t.Fatalf("daemon path %q", path)
	}
	if !strings.Contains(body, `"model":"embed"`) {
		t.Fatalf("daemon body %q", body)
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("models unload must not shell out to argosctl: %v", got)
	}
}

func TestServiceStatusUsesDaemon(t *testing.T) {
	stub := &daemonStub{}
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stub.record(r.URL.Path, r.Method, "")
		w.Write([]byte(`{"collection":"argos_knowledge"}`))
	}))
	defer dsrv.Close()

	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "service_status", nil)
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	if !strings.Contains(contentText(res), "argos_knowledge") {
		t.Fatalf("status %q", contentText(res))
	}
	path, method, _ := stub.get()
	if path != "/v1/status" || method != http.MethodGet {
		t.Fatalf("%s %s", method, path)
	}
}

func TestDaemonErrorIsReportedForStatus(t *testing.T) {
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte("store unavailable: collection doesn't exist"))
	}))
	defer dsrv.Close()

	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "service_status", nil)
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "argosd:") {
		t.Fatalf("error %q does not mention argosd", contentText(res))
	}
}

// TestSearchPropagatesDaemonErrorWhenDaemonAnswers closes BUG-01 (bugs.md):
// when argosd answers with an error, its answer IS the response. Falling back
// to the local CLI there replaced the real cause ("la colección no existe")
// with a model load, and the client got the wrong error.
func TestSearchPropagatesDaemonErrorWhenDaemonAnswers(t *testing.T) {
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte("Collection `argos_knowledge` doesn't exist!"))
	}))
	defer dsrv.Close()

	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	if !res.IsError {
		t.Fatalf("expected the daemon error to reach the client, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "doesn't exist") {
		t.Fatalf("error %q does not carry the daemon body", contentText(res))
	}
	if !strings.Contains(contentText(res), "502") {
		t.Fatalf("error %q does not carry the status", contentText(res))
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("the CLI must not run when the daemon answered: %v", got)
	}
}

// TestSearchFallsBackToCLIWhenDaemonIsUnreachable keeps the fallback for the
// only case where it is legitimate: argosd does not answer at all (transport).
// Then the CLI is the only path left, and it must work.
func TestSearchFallsBackToCLIWhenDaemonIsUnreachable(t *testing.T) {
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := dsrv.URL
	dsrv.Close() // nobody is listening anymore

	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(url)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	if res.IsError {
		t.Fatalf("the CLI fallback should have worked: %s", contentText(res))
	}
	got := calls(t, argvFile)
	if len(got) != 1 {
		t.Fatalf("expected the CLI fallback, got %v", got)
	}
	if got[0][0] != "search" {
		t.Fatalf("argv %v", got[0])
	}
}

// --- error mapping ---------------------------------------------------------

func TestRunnerExitCodeBecomesToolError(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "argosctl")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'boom' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "doctor", nil)
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "boom") {
		t.Fatalf("error text %q does not carry the CLI output", contentText(res))
	}
}

func TestRunnerFailureBecomesToolError(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "does-not-exist")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "doctor", nil)
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "runner:") {
		t.Fatalf("error text %q is not the runner failure", contentText(res))
	}
}

func TestMissingDaemonIsReported(t *testing.T) {
	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	// service_status takes no arguments; the model tools take "model".
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"service_status", nil},
		{"models", map[string]any{"action": "load", "model": "embed"}},
		{"models", map[string]any{"action": "unload", "model": "embed"}},
	}
	for _, tc := range cases {
		res := callTool(t, cs, tc.tool, tc.args)
		if !res.IsError || !strings.Contains(contentText(res), "argosd") {
			t.Fatalf("%s: expected a missing-daemon error, got %+v", tc.tool, res)
		}
	}
}

// --- guards ----------------------------------------------------------------

func TestReadOnlyBlocksEveryWriteTool(t *testing.T) {
	cases := []struct {
		tool string
		args map[string]any
	}{
		{"db", map[string]any{"action": "create", "path": "/tmp/x"}},
		{"db", map[string]any{"action": "rm", "name": "kb", "force": true}},
		{"models", map[string]any{"action": "install", "id": "m1"}},
		{"models", map[string]any{"action": "use", "id": "m1"}},
		{"config", map[string]any{"action": "set", "key": "index.dims", "value": "512"}},
		{"snapshot", map[string]any{"action": "create", "db": "kb"}},
		{"snapshot", map[string]any{"action": "delete", "db": "kb", "name": "snap1"}},
		{"snapshot", map[string]any{"action": "restore", "db": "kb", "name": "snap1"}},
		{"index", map[string]any{"db": "kb"}},
		{"eval", map[string]any{"db": "kb"}},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			bin, argvFile := recordingArgosctl(t)
			r := runner.New(bin, 5*time.Second, 1<<20)
			cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), ReadOnly: true})

			res := callTool(t, cs, tc.tool, tc.args)
			if !res.IsError || !strings.Contains(contentText(res), "solo lectura") {
				t.Fatalf("expected a read-only error, got %+v", res)
			}
			if got := calls(t, argvFile); len(got) != 0 {
				t.Fatalf("%s must not run in read-only mode: %v", tc.tool, got)
			}
		})
	}
}

func TestReadOnlyAllowsIndexDryRun(t *testing.T) {
	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), ReadOnly: true})

	res := callTool(t, cs, "index", map[string]any{"db": "kb", "dry_run": true})
	if res.IsError {
		t.Fatalf("dry-run must be allowed in read-only mode: %s", contentText(res))
	}
	got := calls(t, argvFile)
	if len(got) != 1 || !reflect.DeepEqual(got[0], []string{"index", "--db", "kb", "--dry-run"}) {
		t.Fatalf("argv mismatch: %v", got)
	}
}

func TestDbRmActionRequiresForce(t *testing.T) {
	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "db", map[string]any{"action": "rm", "name": "kb", "force": false})
	if !res.IsError || !strings.Contains(contentText(res), "force=true") {
		t.Fatalf("expected a force error, got %+v", res)
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("db rm must not run without force: %v", got)
	}
}

func TestConfigSetActionRejectsUnknownKeyOverMCP(t *testing.T) {
	bin, argvFile := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "config", map[string]any{"action": "set", "key": "unknown.key", "value": "1"})
	if !res.IsError || !strings.Contains(contentText(res), "no permitida") {
		t.Fatalf("expected a rejected-key error, got %+v", res)
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("config set must not run with a rejected key: %v", got)
	}
}

// --- job tools -------------------------------------------------------------

func TestJobTools(t *testing.T) {
	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "job_status", map[string]any{"id": "nope"})
	if !res.IsError || !strings.Contains(contentText(res), "no existe") {
		t.Fatalf("expected a missing-job error, got %+v", res)
	}

	res = callTool(t, cs, "job_cancel", map[string]any{"id": "nope"})
	if !res.IsError || !strings.Contains(contentText(res), "no existe") {
		t.Fatalf("expected a missing-job error, got %+v", res)
	}

	res = callTool(t, cs, "job_list", nil)
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	var list []jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &list); err != nil {
		t.Fatalf("job_list json: %v (%s)", err, contentText(res))
	}
	if len(list) != 0 {
		t.Fatalf("expected no jobs, got %d", len(list))
	}
}

func TestJobStatusReturnsTheJob(t *testing.T) {
	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "index", map[string]any{"db": "kb"})
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	var started jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &started); err != nil {
		t.Fatal(err)
	}
	waitJob(t, mgr, started.ID)

	res = callTool(t, cs, "job_status", map[string]any{"id": started.ID})
	if res.IsError {
		t.Fatalf("tool error: %s", contentText(res))
	}
	var job jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
		t.Fatal(err)
	}
	if !job.Done || job.ID != started.ID {
		t.Fatalf("job %+v", job)
	}
}

// --- metrics ---------------------------------------------------------------

func TestMetricsCountCalls(t *testing.T) {
	reg := runtime.New()
	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Metrics: reg})

	callTool(t, cs, "doctor", nil)
	callTool(t, cs, "db", map[string]any{"action": "rm", "name": "kb", "force": false}) // error

	out := reg.Render()
	if !strings.Contains(out, `argos_mcp_calls_total{status="ok",tool="doctor"} 1`) {
		t.Fatalf("no ok counter in:\n%s", out)
	}
	if !strings.Contains(out, `argos_mcp_calls_total{status="error",tool="db"} 1`) {
		t.Fatalf("no error counter in:\n%s", out)
	}
}

func TestMetricsCountDaemonSearch(t *testing.T) {
	reg := runtime.New()
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"hits":[]}`))
	}))
	defer dsrv.Close()

	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{
		Runner:  r,
		Jobs:    jobs.New(r, 5),
		Daemon:  daemon.New(dsrv.URL),
		Metrics: reg,
	})

	callTool(t, cs, "search", map[string]any{"query": "hola"})
	out := reg.Render()
	if !strings.Contains(out, `argos_mcp_search_total{source="daemon"} 1`) {
		t.Fatalf("no daemon search counter in:\n%s", out)
	}
}

// TestMetricsCountCLISearch covers the other half of the search counter: a
// search that ends up on the local CLI must be visible as source="cli", so
// the expensive path is observable instead of invisible (BUG-01).
func TestMetricsCountCLISearch(t *testing.T) {
	reg := runtime.New()
	dsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := dsrv.URL
	dsrv.Close() // the daemon does not answer: the search goes to the CLI

	bin, _ := recordingArgosctl(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{
		Runner:  r,
		Jobs:    jobs.New(r, 5),
		Daemon:  daemon.New(url),
		Metrics: reg,
	})

	callTool(t, cs, "search", map[string]any{"query": "hola"})
	out := reg.Render()
	if !strings.Contains(out, `argos_mcp_search_total{source="cli"} 1`) {
		t.Fatalf("no cli search counter in:\n%s", out)
	}
	if strings.Contains(out, `source="daemon"`) {
		t.Fatalf("a search that went to the CLI must not count as daemon:\n%s", out)
	}
}

// --- pure helpers ----------------------------------------------------------

func TestSnapshotArgs(t *testing.T) {
	cases := []struct {
		action, db, name string
		want             []string
	}{
		{"create", "", "", []string{"snapshot", "create"}},
		{"create", "kb", "", []string{"snapshot", "create", "--db", "kb"}},
		{"list", "kb", "", []string{"snapshot", "list", "--db", "kb"}},
		{"delete", "kb", "s1", []string{"snapshot", "delete", "s1", "--db", "kb"}},
		{"restore", "", "s1", []string{"snapshot", "restore", "s1"}},
	}
	for _, tc := range cases {
		if got := snapshotArgs(tc.action, tc.db, tc.name); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("snapshotArgs(%q,%q,%q) = %v, want %v", tc.action, tc.db, tc.name, got, tc.want)
		}
	}
}

func TestAllowedKeyPrefixes(t *testing.T) {
	allowed := []string{
		"paths.home", "defaults.embed", "filters.lang", "chunking.size",
		"resources.devices.embed", "qdrant.url", "index.dims", "layout.layout",
	}
	for _, key := range allowed {
		if !allowedKey(key) {
			t.Fatalf("%q should be allowed", key)
		}
	}
	rejected := []string{"", "unknown", "some.unknown", "indexx.dims", "PATH.home"}
	for _, key := range rejected {
		if allowedKey(key) {
			t.Fatalf("%q should be rejected", key)
		}
	}
}
