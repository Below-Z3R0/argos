package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Below-Z3R0/argos/internal/service"
)

// TestStatusCarriesTheDegradedFlag pins the new contract of /v1/status:
// the code stays 200 and the body says whether the engine is degraded
// (the store answers but there is no embedder to search with).
func TestStatusCarriesTheDegradedFlag(t *testing.T) {
	eng := &stubEngine{statusSet: true, statusVal: service.Status{
		Collection: "col", Model: "embed", Provider: "onnx", Ready: true,
		Degraded: true, DegradedReason: "embedder no cargado",
	}}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/v1/status")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200 (la degradación viaja en el cuerpo)", resp.StatusCode)
	}
	var st service.Status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if !st.Degraded {
		t.Fatalf("degraded = false: %+v", st)
	}
	if st.DegradedReason != "embedder no cargado" {
		t.Fatalf("degraded_reason = %q", st.DegradedReason)
	}
}

// TestStatusSaysWhenItIsNotDegraded: sin embedder no hay degradación y el
// motivo no aparece en el JSON.
func TestStatusSaysWhenItIsNotDegraded(t *testing.T) {
	eng := &stubEngine{statusSet: true, statusVal: service.Status{
		Collection: "col", Model: "embed", Provider: "onnx", Ready: true,
		Embedders: []string{"embed:embed/2"},
	}}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp := get(t, srv, "/v1/status")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
	var raw map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	if degraded, ok := raw["degraded"].(bool); !ok || degraded {
		t.Fatalf("degraded = %v, want false", raw["degraded"])
	}
	if _, ok := raw["degraded_reason"]; ok {
		t.Fatalf("degraded_reason no debería estar sin degradación: %v", raw)
	}
}
