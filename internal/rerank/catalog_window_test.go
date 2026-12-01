package rerank

// The window of a pair has to be the one the catalogue declares for the
// rerankers: the exported models have their position embeddings
// dimensioned for that many positions, and a longer sequence goes out of
// range.
//
// The catalogue lives in internal/registry, which imports internal/config;
// this test lives in the package of the module so the constant can be read
// without exporting it. See bugs.md, BUG-4.

import (
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// TestDefaultWindowMatchesTheCatalog pins the default window of the module
// to the catalogue. If a reranker changes its max_tokens, this test says
// so instead of the module quietly truncating (or overflowing).
func TestDefaultWindowMatchesTheCatalog(t *testing.T) {
	cat, err := registry.Load()
	if err != nil {
		t.Fatalf("load catalogue: %v", err)
	}
	found := 0
	for _, m := range cat.Models {
		if m.Task != registry.TaskReranker {
			continue
		}
		found++
		if m.Specs.MaxTokens != defaultWindow {
			t.Errorf("model %q declares max_tokens %d, the module works with %d",
				m.ID, m.Specs.MaxTokens, defaultWindow)
		}
	}
	if found == 0 {
		t.Fatal("the catalogue has no reranker")
	}
}
