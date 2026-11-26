package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// TestStatusIsDegradedWhenTheStoreAnswersWithoutAnEmbedder: el store
// responde y no hay embedder cargado: la búsqueda no tiene con qué
// trabajar, así que el estado lo dice.
func TestStatusIsDegradedWhenTheStoreAnswersWithoutAnEmbedder(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{})
	st := e.Status(context.Background())
	if !st.Ready {
		t.Fatalf("ready = false, want true (el store responde)")
	}
	if !st.Degraded {
		t.Fatalf("degraded = false, want true: %+v", st)
	}
	if st.DegradedReason != "embedder no cargado" {
		t.Fatalf("degraded_reason = %q", st.DegradedReason)
	}
}

// TestStatusIsNotDegradedWithAnEmbedderLoaded: con el embedder cargado
// no hay degradación.
func TestStatusIsNotDegradedWithAnEmbedderLoaded(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &fakeEmbedder{}, nil },
	})
	if _, err := e.embedderFor(Target{ModelID: "embed", Dims: 2}); err != nil {
		t.Fatal(err)
	}
	st := e.Status(context.Background())
	if st.Degraded {
		t.Fatalf("degraded = true con el embedder cargado: %+v", st)
	}
	if st.DegradedReason != "" {
		t.Fatalf("degraded_reason = %q, want vacío", st.DegradedReason)
	}
}

// TestStatusIsNotDegradedWhenTheStoreIsDown: si Qdrant no responde, el
// estado es «no listo» y no «degradado»: la degradación es del embedder.
func TestStatusIsNotDegradedWhenTheStoreIsDown(t *testing.T) {
	cfg := testConfig(t)
	down := &errStore{healthErr: errors.New("qdrant caido")}
	e := New(cfg, catalog(), down, Factories{})
	st := e.Status(context.Background())
	if st.Ready {
		t.Fatal("ready = true con el store caído")
	}
	if st.Degraded {
		t.Fatalf("degraded = true con el store caído: %+v", st)
	}
}
