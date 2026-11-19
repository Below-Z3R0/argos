package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Below-Z3R0/argos/internal/service"
)

// The engine double lives in server_contract_test.go: stubEngine implements
// every method of the interface and its defaults match what these tests expect.

func TestSearchOK(t *testing.T) {
	eng := &stubEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := post(t, srv, "/v1/search", `{"query":"hola","db":"notas","k":3}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out service.SearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Hits) != 1 || out.Hits[0].Path != "a.md" {
		t.Fatalf("out %+v", out)
	}
	if eng.lastReq.DB != "notas" || eng.lastReq.K != 3 {
		t.Fatalf("request not forwarded: %+v", eng.lastReq)
	}
}

func TestSearchRejectsEmptyQuery(t *testing.T) {
	srv := httptest.NewServer(New(&stubEngine{}).Handler())
	defer srv.Close()
	resp := post(t, srv, "/v1/search", `{"query":"  "}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestSearchRejectsBadJSON(t *testing.T) {
	srv := httptest.NewServer(New(&stubEngine{}).Handler())
	defer srv.Close()
	resp := post(t, srv, "/v1/search", `{`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestSearchRejectsGET(t *testing.T) {
	srv := httptest.NewServer(New(&stubEngine{}).Handler())
	defer srv.Close()
	resp := get(t, srv, "/v1/search")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestStatusAndHealth(t *testing.T) {
	srv := httptest.NewServer(New(&stubEngine{}).Handler())
	defer srv.Close()

	resp := get(t, srv, "/v1/status")
	var st service.Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Model != "embed" {
		t.Fatalf("status %+v", st)
	}

	if health := get(t, srv, "/healthz"); health.StatusCode != http.StatusOK {
		t.Fatalf("health %d", health.StatusCode)
	}
}
