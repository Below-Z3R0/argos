package rerank

// Tests of the defaults of the module: the window a pair works with comes
// from the catalogue, not from a constant that drifted away from it.

import "testing"

// TestApplyDefaultsUsesTheCatalogueWindow: with no explicit options the
// module works with the window the catalogue declares for the rerankers,
// and PairTokens follows MaxTokens.
func TestApplyDefaultsUsesTheCatalogueWindow(t *testing.T) {
	opts := applyDefaults(Options{})
	if opts.MaxTokens != defaultWindow {
		t.Fatalf("MaxTokens %d, want %d", opts.MaxTokens, defaultWindow)
	}
	if opts.PairTokens != opts.MaxTokens {
		t.Fatalf("PairTokens %d, want MaxTokens (%d)", opts.PairTokens, opts.MaxTokens)
	}
	if opts.BatchSize <= 0 {
		t.Fatalf("BatchSize %d", opts.BatchSize)
	}
}

// TestApplyDefaultsKeepsAnExplicitPairBudget: a caller that pins the
// budget of a pair keeps it.
func TestApplyDefaultsKeepsAnExplicitPairBudget(t *testing.T) {
	opts := applyDefaults(Options{MaxTokens: 4096, PairTokens: 256})
	if opts.PairTokens != 256 {
		t.Fatalf("PairTokens %d, want 256", opts.PairTokens)
	}
	if opts.MaxTokens != 4096 {
		t.Fatalf("MaxTokens %d, want 4096", opts.MaxTokens)
	}
}
