package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// recorder captures the last request the fake argosd received.
type recorder struct {
	mu     sync.Mutex
	path   string
	method string
	body   string
}

func (r *recorder) set(path, method, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.path, r.method, r.body = path, method, body
}

func (r *recorder) get() (path, method, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.path, r.method, r.body
}

func fakeDaemon(t *testing.T, status int, body string) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec.set(r.URL.Path, r.Method, string(b))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func TestNewEmptyBaseURLDisablesClient(t *testing.T) {
	if New("") != nil {
		t.Fatal("expected a nil client for an empty base URL")
	}
	if New("   ") != nil {
		t.Fatal("expected a nil client for a blank base URL")
	}
	if New("http://127.0.0.1:7712/") == nil {
		t.Fatal("expected a client for a real base URL")
	}
}

func TestSearchPostsToDaemon(t *testing.T) {
	srv, rec := fakeDaemon(t, http.StatusOK, `{"collection":"c","hits":[{"path":"a.md"}]}`)
	c := New(srv.URL)

	raw, err := c.Search(context.Background(), map[string]any{"query": "hola", "k": 3})
	if err != nil {
		t.Fatal(err)
	}
	path, method, body := rec.get()
	if path != "/v1/search" {
		t.Fatalf("path %q", path)
	}
	if method != http.MethodPost {
		t.Fatalf("method %q", method)
	}
	if !strings.Contains(body, `"query":"hola"`) {
		t.Fatalf("body %q", body)
	}
	if !strings.Contains(string(raw), "a.md") {
		t.Fatalf("raw %q", raw)
	}
}

func TestLoadAndUnloadPostTheModel(t *testing.T) {
	srv, rec := fakeDaemon(t, http.StatusOK, `{"ok":true}`)
	c := New(srv.URL)

	if _, err := c.Load(context.Background(), "embed"); err != nil {
		t.Fatal(err)
	}
	path, method, body := rec.get()
	if path != "/v1/models/load" || method != http.MethodPost {
		t.Fatalf("%s %s", method, path)
	}
	if !strings.Contains(body, `"model":"embed"`) {
		t.Fatalf("body %q", body)
	}

	if _, err := c.Unload(context.Background(), "all"); err != nil {
		t.Fatal(err)
	}
	path, _, body = rec.get()
	if path != "/v1/models/unload" {
		t.Fatalf("path %q", path)
	}
	if !strings.Contains(body, `"model":"all"`) {
		t.Fatalf("body %q", body)
	}
}

func TestStatusGetsStatus(t *testing.T) {
	srv, rec := fakeDaemon(t, http.StatusOK, `{"collection":"argos_knowledge","loaded":["embed"]}`)
	c := New(srv.URL)

	raw, err := c.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	path, method, _ := rec.get()
	if path != "/v1/status" {
		t.Fatalf("path %q", path)
	}
	if method != http.MethodGet {
		t.Fatalf("method %q", method)
	}
	if !strings.Contains(string(raw), "argos_knowledge") {
		t.Fatalf("raw %q", raw)
	}
}

func TestNonOKStatusBecomesError(t *testing.T) {
	srv, _ := fakeDaemon(t, http.StatusBadGateway, "store unavailable: collection doesn't exist")
	c := New(srv.URL)

	_, err := c.Status(context.Background())
	if err == nil {
		t.Fatal("expected an error for a non-200 response")
	}
	if !strings.Contains(err.Error(), "502") {
		t.Fatalf("error %q does not carry the status", err)
	}
	if !strings.Contains(err.Error(), "collection doesn't exist") {
		t.Fatalf("error %q does not carry the body", err)
	}
}

func TestUnreachableDaemonBecomesError(t *testing.T) {
	srv, _ := fakeDaemon(t, http.StatusOK, "{}")
	url := srv.URL
	srv.Close() // nobody is listening anymore

	c := New(url)
	_, err := c.Status(context.Background())
	if err == nil {
		t.Fatal("expected an error against a dead daemon")
	}
	if !strings.Contains(err.Error(), "argosd:") {
		t.Fatalf("error %q is not tagged as an argosd failure", err)
	}
}
