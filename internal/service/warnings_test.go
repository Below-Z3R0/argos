package service

import (
	"context"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// TestStatusWarnsWhenTheSameModelIsResidentAtTwoDims is the warning the user
// asked for: the cache is keyed by model+dims, so the same weights can be
// resident twice and nobody notices until the RAM is gone.
func TestStatusWarnsWhenTheSameModelIsResidentAtTwoDims(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &advStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	for _, dims := range []int{1, 2} {
		if _, err := e.embedderFor(Target{ModelID: "embed", Dims: dims}); err != nil {
			t.Fatalf("load at %d dims: %v", dims, err)
		}
	}
	st := e.Status(context.Background())
	if len(st.Warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", st.Warnings)
	}
	want := "embed está cargado dos veces: 1 y 2 (dos sesiones, dos veces los pesos)"
	if st.Warnings[0] != want {
		t.Fatalf("warning = %q, want %q", st.Warnings[0], want)
	}
}

// TestStatusDoesNotWarnWithASingleDims keeps the warning quiet in the normal
// case: one model, one width.
func TestStatusDoesNotWarnWithASingleDims(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &advStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	if _, err := e.embedderFor(Target{ModelID: "embed", Dims: 2}); err != nil {
		t.Fatal(err)
	}
	if st := e.Status(context.Background()); len(st.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none", st.Warnings)
	}
}

// TestSplitEmbedKey pins the parser the warning depends on.
func TestSplitEmbedKey(t *testing.T) {
	cases := []struct {
		key     string
		model   string
		dims    int
		wantErr bool
	}{
		{"embed:qwen3-embed-0.6b/512", "qwen3-embed-0.6b", 512, false},
		{"embed:a/1", "a", 1, false},
		{"rerank:rr", "", 0, true},
		{"embed:nosin", "", 0, true},
		{"embed:x/abc", "", 0, true},
	}
	for _, c := range cases {
		model, dims, ok := splitEmbedKey(c.key)
		if c.wantErr {
			if ok {
				t.Fatalf("%q: parsed as %q/%d, want error", c.key, model, dims)
			}
			continue
		}
		if !ok || model != c.model || dims != c.dims {
			t.Fatalf("%q: got %q/%d/%v", c.key, model, dims, ok)
		}
	}
}
