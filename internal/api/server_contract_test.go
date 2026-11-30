package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/service"
)

// stubEngine is a fully programmable double of the Engine interface. It records
// every call so the tests can assert what did NOT happen (e.g. the engine is not
// called when the query is empty).
type stubEngine struct {
	searchErr   error
	searchCalls int
	lastReq     service.SearchRequest
	searchTime  time.Duration // remaining time on the deadline the handler set
	searchHasDL bool

	statusVal  service.Status
	statusSet  bool
	metricsVal string
	readyErr   error
	readyTime  time.Duration
	readyHasDL bool

	loadErr        error
	loadKind       string
	loadModelErr   error
	loadModelID    string
	loadTime       time.Duration
	loadHasDL      bool
	unloadModelErr error
	unloaded       []string
	unloadedModels []string

	readyCalls int
}

func (s *stubEngine) Search(ctx context.Context, req service.SearchRequest) (service.SearchResponse, error) {
	s.searchCalls++
	s.lastReq = req
	if dl, ok := ctx.Deadline(); ok {
		s.searchHasDL = true
		s.searchTime = time.Until(dl)
	}
	if s.searchErr != nil {
		return service.SearchResponse{}, s.searchErr
	}
	return service.SearchResponse{
		Query:      req.Query,
		Collection: "c",
		Hits:       []service.Hit{{Path: "a.md", Score: 0.9}},
	}, nil
}

func (s *stubEngine) Status(context.Context) service.Status {
	if !s.statusSet {
		return service.Status{Collection: "c", Model: "embed"}
	}
	return s.statusVal
}

func (s *stubEngine) Metrics() string {
	if s.metricsVal == "" {
		return "argos_search_total 1\n"
	}
	return s.metricsVal
}

func (s *stubEngine) Ready(ctx context.Context) error {
	s.readyCalls++
	if dl, ok := ctx.Deadline(); ok {
		s.readyHasDL = true
		s.readyTime = time.Until(dl)
	}
	return s.readyErr
}

func (s *stubEngine) Load(ctx context.Context, kind string) error {
	s.loadKind = kind
	if dl, ok := ctx.Deadline(); ok {
		s.loadHasDL = true
		s.loadTime = time.Until(dl)
	}
	return s.loadErr
}

func (s *stubEngine) LoadModel(ctx context.Context, id string) error {
	s.loadModelID = id
	return s.loadModelErr
}

func (s *stubEngine) Unload(kind string) { s.unloaded = append(s.unloaded, kind) }

func (s *stubEngine) UnloadModel(id string) error {
	s.unloadedModels = append(s.unloadedModels, id)
	return s.unloadModelErr
}

// post sends a POST with a JSON body to the test server.
func post(t *testing.T, srv *httptest.Server, path, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func get(t *testing.T, srv *httptest.Server, path string) *http.Response {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func body(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// --- The error table: server.go:70-82 -------------------------------------
//
// This is the contract with argosctl and the MCP tool. Every row is pinned.

func TestSearchErrorTable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
		code string
	}{
		{"invalid request", service.ErrInvalidRequest, http.StatusBadRequest, "invalid_request"},
		{"invalid request wrapped", fmt.Errorf("search: %w", service.ErrInvalidRequest), http.StatusBadRequest, "invalid_request"},
		{"collection not found", service.ErrCollectionNotFound, http.StatusNotFound, "collection_not_found"},
		{"collection not found wrapped", fmt.Errorf("search: %w", service.ErrCollectionNotFound), http.StatusNotFound, "collection_not_found"},
		{"model unavailable", service.ErrModelUnavailable, http.StatusServiceUnavailable, "model_unavailable"},
		{"model unavailable wrapped", fmt.Errorf("embed: %w", service.ErrModelUnavailable), http.StatusServiceUnavailable, "model_unavailable"},
		{"store unavailable", service.ErrStoreUnavailable, http.StatusBadGateway, "store_unavailable"},
		{"store unavailable wrapped", fmt.Errorf("qdrant: %w", service.ErrStoreUnavailable), http.StatusBadGateway, "store_unavailable"},
		{"context canceled", context.Canceled, http.StatusGatewayTimeout, "timeout"},
		{"context canceled wrapped", fmt.Errorf("ctx: %w", context.Canceled), http.StatusGatewayTimeout, "timeout"},
		{"deadline exceeded", context.DeadlineExceeded, http.StatusGatewayTimeout, "timeout"},
		{"deadline exceeded wrapped", fmt.Errorf("ctx: %w", context.DeadlineExceeded), http.StatusGatewayTimeout, "timeout"},
		{"unknown error", errors.New("boom"), http.StatusInternalServerError, "internal_error"},
		{"unknown wrapped error", fmt.Errorf("boom: %w", errors.New("root cause")), http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := &stubEngine{searchErr: tc.err}
			srv := httptest.NewServer(New(eng).Handler())
			defer srv.Close()

			resp := post(t, srv, "/v1/search", `{"query":"hola"}`)
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d (err %v)", resp.StatusCode, tc.want, tc.err)
			}
			// The body carries the error text verbatim.
			got := body(t, resp)
			if !strings.Contains(got, tc.err.Error()) {
				t.Fatalf("body %q does not mention %q", got, tc.err.Error())
			}
			// Every error is the same envelope, with a code a client can
			// branch on.
			if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
				t.Fatalf("content-type = %q, want application/json", ct)
			}
			var out struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(got), &out); err != nil {
				t.Fatalf("body %q is not JSON: %v", got, err)
			}
			if out.Error.Code != tc.code {
				t.Fatalf("code = %q, want %q", out.Error.Code, tc.code)
			}
			if !strings.Contains(out.Error.Message, tc.err.Error()) {
				t.Fatalf("message %q does not mention %q", out.Error.Message, tc.err.Error())
			}
		})
	}
}

// TestSearchWithAMissingCollectionIsA404 pins that una colección que no
// existe es un 404 con su código: no es un 503 (reintentar no la hace
// aparecer) ni un 500 (el motor no falló).
func TestSearchWithAMissingCollectionIsA404(t *testing.T) {
	eng := &stubEngine{searchErr: &service.CollectionNotFoundError{Collection: "argos_vault"}}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/search", `{"query":"hola"}`)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404", resp.StatusCode)
	}
	var out struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Error.Code != "collection_not_found" {
		t.Fatalf("code = %q, want collection_not_found", out.Error.Code)
	}
	if !strings.Contains(out.Error.Message, "no existe") {
		t.Fatalf("message = %q, want the missing-collection message", out.Error.Message)
	}
}

// TestSearchErrorTablePrecedence pins the order of the switch: a wrapped
// ErrModelUnavailable that also wraps ErrStoreUnavailable is a 503, because
// the model check comes first.
func TestSearchErrorTablePrecedence(t *testing.T) {
	both := fmt.Errorf("%w / %w", service.ErrModelUnavailable, service.ErrStoreUnavailable)
	eng := &stubEngine{searchErr: both}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/search", `{"query":"hola"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

// --- Routes ---------------------------------------------------------------

func TestSearchForwardsWholeRequest(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	payload := `{"query":"hola","db":"notas","dbs":["a","b"],"model":"m","exclude_dbs":["x"],` +
		`"k":3,"max_per_file":2,"min_score":0.25,"rerank":"off","mode":"hybrid",` +
		`"rerank_depth":50,"filter":{"tag":"go"}}`
	resp := post(t, srv, "/v1/search", payload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q, want application/json", ct)
	}
	var out service.SearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Hits) != 1 || out.Hits[0].Path != "a.md" {
		t.Fatalf("out %+v", out)
	}
	got := eng.lastReq
	if got.DB != "notas" || got.K != 3 || got.Mode != "hybrid" || got.Rerank != "off" ||
		got.RerankDepth != 50 || got.MinScore != 0.25 || got.MaxPerFile != 2 ||
		got.Model != "m" || len(got.DBs) != 2 || len(got.ExcludeDBs) != 1 ||
		got.Filter["tag"] != "go" {
		t.Fatalf("request not forwarded verbatim: %+v", got)
	}
}

func TestSearchPathPrefixBecomesTheDirsFilter(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/search", `{"query":"hola","path_prefix":"/work/"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := eng.lastReq.Filter["dirs"]; got != "work" {
		t.Fatalf("filter.dirs = %q, want work", got)
	}
}

func TestSearchPathPrefixWinsOverTheDirsFilter(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/search", `{"query":"hola","path_prefix":"work","filter":{"dirs":"learning","lang":"es"}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := eng.lastReq.Filter["dirs"]; got != "work" {
		t.Fatalf("filter.dirs = %q, path_prefix must win", got)
	}
	if got := eng.lastReq.Filter["lang"]; got != "es" {
		t.Fatalf("the other filters must survive, got %q", got)
	}
}

func TestSearchWithoutPathPrefixKeepsTheDirsFilter(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/search", `{"query":"hola","filter":{"dirs":"learning"}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := eng.lastReq.Filter["dirs"]; got != "learning" {
		t.Fatalf("filter.dirs = %q, want learning", got)
	}
}

func TestSearchSetsTwoMinuteTimeout(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	post(t, srv, "/v1/search", `{"query":"hola"}`)
	if !eng.searchHasDL {
		t.Fatal("search context has no deadline")
	}
	if eng.searchTime < 110*time.Second || eng.searchTime > 120*time.Second {
		t.Fatalf("search deadline in %v, want ~2m", eng.searchTime)
	}
}

func TestSearchRejectsBodyOverOneMiB(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	// 1 MiB of payload plus the JSON envelope: over the 1<<20 limit.
	big := `{"query":"` + strings.Repeat("a", 1<<20) + `"}`
	resp := post(t, srv, "/v1/search", big)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
	if eng.searchCalls != 0 {
		t.Fatalf("engine called %d times, want 0", eng.searchCalls)
	}
	if !strings.Contains(body(t, resp), "too large") {
		t.Fatalf("body %q does not report the size limit", body(t, resp))
	}
}

// TestSearchDistinguishesTooLargeFromInvalidJSON pins BUG-003. A body over the
// limit is NOT invalid JSON: the JSON was fine, it was just huge. The two
// cases get two different messages. The status code stays 400 for both:
// answering 413 would change the contract (see bugs.md, BUG-003).
func TestSearchDistinguishesTooLargeFromInvalidJSON(t *testing.T) {
	cases := []struct {
		name       string
		path       string
		body       string
		wantTooBig bool
	}{
		{"search too large", "/v1/search", `{"query":"` + strings.Repeat("a", 1<<20) + `"}`, true},
		{"search invalid json", "/v1/search", `{`, false},
		{"load too large", "/v1/models/load", `{"model":"` + strings.Repeat("a", 1<<16) + `"}`, true},
		{"load invalid json", "/v1/models/load", `{`, false},
	}
	for _, tc := range cases {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())

		resp := post(t, srv, tc.path, tc.body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", tc.name, resp.StatusCode)
		}
		got := body(t, resp)
		if tc.wantTooBig {
			if strings.Contains(got, "JSON inválido") {
				t.Fatalf("%s: body %q calls a valid JSON invalid", tc.name, got)
			}
			if !strings.Contains(got, "too large") {
				t.Fatalf("%s: body %q does not report the size limit", tc.name, got)
			}
		} else {
			if !strings.Contains(got, "JSON inválido") {
				t.Fatalf("%s: body %q does not report invalid JSON", tc.name, got)
			}
			if strings.Contains(got, "too large") {
				t.Fatalf("%s: body %q reports a size problem on a small body", tc.name, got)
			}
		}
		if eng.searchCalls != 0 || eng.loadKind != "" || eng.loadModelID != "" {
			t.Fatalf("%s: engine touched", tc.name)
		}
		srv.Close()
	}
}

func TestSearchEmptyQueryNeverReachesEngine(t *testing.T) {
	for _, q := range []string{`{"query":""}`, `{"query":"   "}`, `{"query":"\t\n "}`} {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())
		resp := post(t, srv, "/v1/search", q)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", q, resp.StatusCode)
		}
		if eng.searchCalls != 0 {
			t.Fatalf("%s: engine called %d times, want 0", q, eng.searchCalls)
		}
		srv.Close()
	}
}

func TestSearchRejectsNonPostMethods(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead} {
		req, err := http.NewRequest(m, srv.URL+"/v1/search", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s: status %d, want 405", m, resp.StatusCode)
		}
	}
	if eng.searchCalls != 0 {
		t.Fatalf("engine called %d times, want 0", eng.searchCalls)
	}
}

func TestStatusReturnsJSON(t *testing.T) {
	eng := &stubEngine{statusSet: true, statusVal: service.Status{
		Collection: "col", Model: "embed", Provider: "onnx", Ready: true,
		Embedders: []string{"e1"}, Rerankers: []string{"r1"},
	}}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/v1/status")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type = %q, want application/json", ct)
	}
	var st service.Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Collection != "col" || st.Model != "embed" || st.Provider != "onnx" || !st.Ready {
		t.Fatalf("status %+v", st)
	}
}

// TestStatusStays200WhenEngineIsNotReady pins the current contract of
// /v1/status: it always answers 200 and reports the readiness IN THE BODY
// (ready:false). The endpoint that answers 503 is /readyz. See bugs.md,
// BUG-004 — changing this is a proposal, not a fix.
func TestStatusStays200WhenEngineIsNotReady(t *testing.T) {
	eng := &stubEngine{statusSet: true, statusVal: service.Status{
		Collection: "col", Model: "embed", Provider: "onnx", Ready: false,
	}}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/v1/status")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200 (readiness travels in the body)", resp.StatusCode)
	}
	var st service.Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Ready {
		t.Fatalf("status reports ready: %+v", st)
	}

	// /readyz is the one that refuses.
	eng.readyErr = errors.New("qdrant caido")
	ready := get(t, srv, "/readyz")
	if ready.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("readyz status %d, want 503", ready.StatusCode)
	}
}

func TestMetricsReturnsPlainText(t *testing.T) {
	eng := &stubEngine{metricsVal: "argos_search_total 7\n"}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/metrics")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; version=0.0.4" {
		t.Fatalf("content-type = %q", ct)
	}
	if got := body(t, resp); got != "argos_search_total 7\n" {
		t.Fatalf("body %q", got)
	}
}

func TestReadyOKAndNotReady(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/readyz")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := body(t, resp); got != "ready\n" {
		t.Fatalf("body %q", got)
	}
	if !eng.readyHasDL {
		t.Fatal("readyz context has no deadline")
	}
	if eng.readyTime < time.Second || eng.readyTime > 2*time.Second {
		t.Fatalf("readyz deadline in %v, want ~2s", eng.readyTime)
	}

	eng.readyErr = errors.New("qdrant caido")
	resp2 := get(t, srv, "/readyz")
	if resp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", resp2.StatusCode)
	}
	if got := body(t, resp2); !strings.Contains(got, "no listo") || !strings.Contains(got, "qdrant caido") {
		t.Fatalf("body %q", got)
	}
}

func TestHealthzNeverTouchesEngine(t *testing.T) {
	eng := &stubEngine{
		searchErr:    errors.New("should not be called"),
		readyErr:     errors.New("should not be called"),
		loadErr:      errors.New("should not be called"),
		loadModelErr: errors.New("should not be called"),
	}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/healthz")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := body(t, resp); got != "ok\n" {
		t.Fatalf("body %q", got)
	}
	// Nothing on the engine was touched.
	if eng.searchCalls != 0 || eng.readyCalls != 0 || eng.loadKind != "" ||
		eng.loadModelID != "" || len(eng.unloaded) != 0 || len(eng.unloadedModels) != 0 {
		t.Fatalf("healthz touched the engine: %+v", eng)
	}
}

// --- /v1/models/load and /v1/models/unload ---------------------------------

func TestModelLoadRoutesToTheRightEngineCall(t *testing.T) {
	cases := []struct {
		model      string
		wantKind   string
		wantModelI string
	}{
		{"embed", "embed", ""},
		{"rerank", "rerank", ""},
		{"all", "all", ""},
		{"nomic-embed-text", "", "nomic-embed-text"},
	}
	for _, tc := range cases {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())

		resp := post(t, srv, "/v1/models/load", fmt.Sprintf(`{"model":%q}`, tc.model))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", tc.model, resp.StatusCode)
		}
		if eng.loadKind != tc.wantKind || eng.loadModelID != tc.wantModelI {
			t.Fatalf("%s: Load(%q)/LoadModel(%q)", tc.model, eng.loadKind, eng.loadModelID)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["model"] != tc.model || out["loaded"] != true {
			t.Fatalf("%s: body %v", tc.model, out)
		}
		srv.Close()
	}
}

// TestModelLoadDefaultsToAll pins the fix for BUG-010. The assertion of the
// old test is inverted: only the EXACTLY empty string became "all". A model
// of spaces ("  ") passed the == "" check and fell through to LoadModel("  "),
// which the engine cannot find in the catalogue. Now the model is trimmed
// first, so spaces mean "all".
func TestModelLoadDefaultsToAll(t *testing.T) {
	payloads := []string{`{}`, `{"model":""}`, `{"model":"  "}`}
	// A model made of a tab, a newline and a space. The encoder
	// escapes it, so the payload is valid JSON.
	if b, err := json.Marshal(map[string]string{"model": string([]byte{9, 10, 32})}); err == nil {
		payloads = append(payloads, string(b))
	}
	for _, payload := range payloads {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())

		resp := post(t, srv, "/v1/models/load", payload)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", payload, resp.StatusCode)
		}
		if eng.loadKind != "all" {
			t.Fatalf("%s: Load(%q), want all", payload, eng.loadKind)
		}
		if eng.loadModelID != "" {
			t.Fatalf("%s: LoadModel(%q), want no id", payload, eng.loadModelID)
		}
		// The answer echoes the resolved model, not the whitespace.
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["model"] != "all" {
			t.Fatalf("%s: body %v", payload, out)
		}
		srv.Close()
	}
}

// TestModelLoadTrimsTheModelID pins the other half of BUG-010: a real model
// id with padding around it is trimmed before it is looked up, so
// " nomic-embed-text " reaches the catalogue as "nomic-embed-text".
func TestModelLoadTrimsTheModelID(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/models/load", `{"model":"  nomic-embed-text  "}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if eng.loadModelID != "nomic-embed-text" {
		t.Fatalf("LoadModel(%q)", eng.loadModelID)
	}
	if eng.loadKind != "" {
		t.Fatalf("Load(%q), want no kind", eng.loadKind)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["model"] != "nomic-embed-text" {
		t.Fatalf("body %v", out)
	}
}

func TestModelLoadSetsFiveMinuteTimeout(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	post(t, srv, "/v1/models/load", `{"model":"embed"}`)
	if !eng.loadHasDL {
		t.Fatal("load context has no deadline")
	}
	if eng.loadTime < 290*time.Second || eng.loadTime > 300*time.Second {
		t.Fatalf("load deadline in %v, want ~5m", eng.loadTime)
	}
}

func TestModelLoadErrorIs503(t *testing.T) {
	eng := &stubEngine{loadErr: errors.New("sin RAM")}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/models/load", `{"model":"embed"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", resp.StatusCode)
	}
	if !strings.Contains(body(t, resp), "sin RAM") {
		t.Fatalf("body %q", body(t, resp))
	}
}

// TestModelLoadInvalidRequestIs400 pins BUG-002. An unknown model id is the
// client's mistake: the answer must be 400 ("your request is wrong, do not
// retry"), not 503 ("come back later"). A client with exponential backoff on
// 503 would retry a bad id forever. Both engine calls can report it: Load
// (embed|rerank|all) and LoadModel (a catalogue id).
func TestModelLoadInvalidRequestIs400(t *testing.T) {
	cases := []struct {
		name  string
		model string
		err   error
		want  int
	}{
		{"load by kind", "embed", service.ErrInvalidRequest, http.StatusBadRequest},
		{"load by kind wrapped", "embed", fmt.Errorf("load: %w", service.ErrInvalidRequest), http.StatusBadRequest},
		{"load by id", "no-existe", service.ErrInvalidRequest, http.StatusBadRequest},
		{"load by id wrapped", "no-existe", fmt.Errorf("catalogo: %w", service.ErrInvalidRequest), http.StatusBadRequest},
		// ErrInvalidRequest wins over ErrModelUnavailable, the same
		// precedence the search table has (server.go) and the same one the
		// engine uses (internal/service/engine.go:737 returns the
		// ErrInvalidRequest unwrapped instead of wrapping it).
		{"invalid request wins", "embed", fmt.Errorf("%w: %w", service.ErrModelUnavailable, service.ErrInvalidRequest), http.StatusBadRequest},
		// A model that is simply not available is not the client's fault:
		// 503, "come back later".
		{"model unavailable", "embed", service.ErrModelUnavailable, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		eng := &stubEngine{loadErr: tc.err, loadModelErr: tc.err}
		srv := httptest.NewServer(New(eng).Handler())
		resp := post(t, srv, "/v1/models/load", fmt.Sprintf(`{"model":%q}`, tc.model))
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: status %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
		if got := body(t, resp); !strings.Contains(got, tc.err.Error()) {
			t.Fatalf("%s: body %q", tc.name, got)
		}
		srv.Close()
	}
}

// TestModelUnloadInvalidRequestIs400 is the symmetric case: unload already
// answers 400 for the same sentinel, and it keeps doing so.
func TestModelUnloadInvalidRequestIs400(t *testing.T) {
	eng := &stubEngine{unloadModelErr: fmt.Errorf("unload: %w", service.ErrInvalidRequest)}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/models/unload", `{"model":"no-existe"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
	if got := body(t, resp); !strings.Contains(got, service.ErrInvalidRequest.Error()) {
		t.Fatalf("body %q", got)
	}
}

func TestModelUnloadRoutesToTheRightEngineCall(t *testing.T) {
	cases := []struct {
		model string
		kind  string
		id    string
	}{
		{"embed", "embed", ""},
		{"rerank", "rerank", ""},
		{"all", "all", ""},
		{"nomic-embed-text", "", "nomic-embed-text"},
	}
	for _, tc := range cases {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())

		resp := post(t, srv, "/v1/models/unload", fmt.Sprintf(`{"model":%q}`, tc.model))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", tc.model, resp.StatusCode)
		}
		gotKind, gotID := "", ""
		if len(eng.unloaded) == 1 {
			gotKind = eng.unloaded[0]
		}
		if len(eng.unloadedModels) == 1 {
			gotID = eng.unloadedModels[0]
		}
		if gotKind != tc.kind || gotID != tc.id {
			t.Fatalf("%s: Unload(%v) UnloadModel(%v)", tc.model, eng.unloaded, eng.unloadedModels)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if out["model"] != tc.model || out["loaded"] != false {
			t.Fatalf("%s: body %v", tc.model, out)
		}
		srv.Close()
	}
}

func TestModelUnloadModelErrorIs400(t *testing.T) {
	eng := &stubEngine{unloadModelErr: errors.New("model desconocido")}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/models/unload", `{"model":"nope"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
	if !strings.Contains(body(t, resp), "model desconocido") {
		t.Fatalf("body %q", body(t, resp))
	}
}

func TestModelRoutesRejectNonPost(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	for _, path := range []string{"/v1/models/load", "/v1/models/unload"} {
		resp := get(t, srv, path)
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s: status %d, want 405", path, resp.StatusCode)
		}
	}
	if eng.loadKind != "" || eng.loadModelID != "" || len(eng.unloaded) != 0 || len(eng.unloadedModels) != 0 {
		t.Fatalf("engine touched: %+v", eng)
	}
}

func TestModelRoutesRejectBadJSON(t *testing.T) {
	for _, path := range []string{"/v1/models/load", "/v1/models/unload"} {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())
		resp := post(t, srv, path, `{`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", path, resp.StatusCode)
		}
		if eng.loadKind != "" || eng.loadModelID != "" || len(eng.unloaded) != 0 {
			t.Fatalf("%s: engine touched", path)
		}
		srv.Close()
	}
}

func TestModelRoutesRejectBodyOver64KiB(t *testing.T) {
	for _, path := range []string{"/v1/models/load", "/v1/models/unload"} {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())
		big := `{"model":"` + strings.Repeat("a", 1<<16) + `"}`
		resp := post(t, srv, path, big)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", path, resp.StatusCode)
		}
		if eng.loadKind != "" || eng.loadModelID != "" || len(eng.unloaded) != 0 {
			t.Fatalf("%s: engine touched", path)
		}
		srv.Close()
	}
}

// --- Misc ------------------------------------------------------------------

func TestUnknownRouteIs404(t *testing.T) {
	srv := httptest.NewServer(New(&stubEngine{}).Handler())
	defer srv.Close()

	resp := get(t, srv, "/v1/nope")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404", resp.StatusCode)
	}
}

// TestSearchRejectsTrailingGarbage pins the fix for BUG-006. The assertion of
// the old test is inverted: the decoder read ONE JSON value and never looked
// at what followed, so `{"query":"x"} <basura>` was accepted with 200 and the
// garbage was dropped on the floor. Now the body has to be exactly one JSON
// value: trailing data is a 400 and the engine is never called.
func TestSearchRejectsTrailingGarbage(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"trailing garbage", `{"query":"hola"} basura que no es json`},
		{"trailing json object", `{"query":"hola"} {"query":"otro"}`},
		{"trailing number", `{"query":"hola"} 42`},
		{"trailing whitespace is fine", `{"query":"hola"}   `},
	}
	for _, tc := range cases {
		eng := &stubEngine{}
		srv := httptest.NewServer(New(eng).Handler())

		resp := post(t, srv, "/v1/search", tc.body)
		want := http.StatusBadRequest
		if tc.name == "trailing whitespace is fine" {
			want = http.StatusOK
		}
		if resp.StatusCode != want {
			t.Fatalf("%s: status %d, want %d", tc.name, resp.StatusCode, want)
		}
		if want == http.StatusBadRequest {
			if eng.searchCalls != 0 {
				t.Fatalf("%s: engine called %d times, want 0", tc.name, eng.searchCalls)
			}
		} else if eng.lastReq.Query != "hola" {
			t.Fatalf("%s: query %q", tc.name, eng.lastReq.Query)
		}
		srv.Close()
	}
}

// TestReadOnlyEndpointsRejectWriteMethods pins the fix for BUG-007. The
// assertion of the old test is inverted: only /v1/search and /v1/models/*
// enforced their method, so the read-only routes answered 200 to a POST, PUT
// or DELETE. Now they answer 405 like every other route.
func TestReadOnlyEndpointsRejectWriteMethods(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	for _, path := range []string{"/v1/status", "/metrics", "/readyz", "/healthz"} {
		for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			req, err := http.NewRequest(m, srv.URL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s: status %d, want 405", m, path, resp.StatusCode)
			}
		}
		// GET keeps working, and the engine is only touched by /readyz.
		resp := get(t, srv, path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d, want 200", path, resp.StatusCode)
		}
	}
	if eng.searchCalls != 0 || eng.loadKind != "" || eng.loadModelID != "" ||
		len(eng.unloaded) != 0 || len(eng.unloadedModels) != 0 {
		t.Fatalf("engine touched: %+v", eng)
	}
}

// TestPanicInHandlerReturns500 pins the fix for BUG-001. The assertion of the
// old test is inverted: before the fix a panic closed the connection with no
// response at all, so the client saw a transport error and could not tell a
// one-off failure from a dead daemon. Now the middleware turns the panic into
// a 500 with a neutral body, and the panic is logged with its stack.
func TestPanicInHandlerReturns500(t *testing.T) {
	eng := &panicEngine{}
	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	srv := httptest.NewServer(New(eng).Handler())
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/search", "application/json", strings.NewReader(`{"query":"x"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", resp.StatusCode)
	}
	got := body(t, resp)
	if strings.Contains(got, "boom") {
		t.Fatalf("body leaks the panic value: %q", got)
	}

	// The panic is registered, with the route that blew up.
	if !strings.Contains(logged.String(), "/v1/search") {
		t.Fatalf("log %q does not mention the route", logged.String())
	}

	// The server is still alive and serving.
	ok := get(t, srv, "/healthz")
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("status %d after panic, want 200", ok.StatusCode)
	}
}

// panicEngine panics on Search.
type panicEngine struct{ stubEngine }

func (p *panicEngine) Search(context.Context, service.SearchRequest) (service.SearchResponse, error) {
	panic("boom")
}
