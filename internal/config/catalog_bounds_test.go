package config_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/registry"
)

// catalogMaxDims is the biggest vector size any model of the catalogue can
// produce. The catalogue lives in internal/registry, which imports
// internal/config, so this check cannot live in the internal test package:
// it would be an import cycle. It lives here, in the external test package.
func catalogMaxDims(t *testing.T) int {
	t.Helper()
	cat, err := registry.Load()
	if err != nil {
		t.Fatalf("load catalogue: %v", err)
	}
	max := 0
	for _, m := range cat.Models {
		if m.Specs.Dims > max {
			max = m.Specs.Dims
		}
	}
	if max == 0 {
		t.Fatal("the catalogue has no model with dims")
	}
	return max
}

// TestDefaultEmbeddingIsCoherentWithTheCatalog pins the relation between the
// shipped defaults: index.dims = 0 means "the dims of the model", so the
// default embedding has to exist in the catalogue, has to be an embedding,
// and its effective dims have to fit inside the ceiling the validator
// enforces. Without this, changing defaults.embedding to a model of another
// size would only be noticed when the collection is created.
//
// BUG-12.
func TestDefaultEmbeddingIsCoherentWithTheCatalog(t *testing.T) {
	cfg := config.Default()
	if cfg.Index.Dims != 0 {
		t.Fatalf("index.dims = %d, want 0 (the dims of the model)", cfg.Index.Dims)
	}
	cat, err := registry.Load()
	if err != nil {
		t.Fatalf("load catalogue: %v", err)
	}
	m, err := cat.Get(cfg.Defaults.Embedding)
	if err != nil {
		t.Fatalf("the default embedding %q is not in the catalogue: %v", cfg.Defaults.Embedding, err)
	}
	if m.Task != registry.TaskEmbedding {
		t.Fatalf("the default embedding %q has task %q", m.ID, m.Task)
	}
	if got, max := m.EffectiveDims(), catalogMaxDims(t); got <= 0 || got > max {
		t.Fatalf("the default embedding %q produces %d dims, outside 1..%d", m.ID, got, max)
	}
}

// TestValidateRejectsDimsAboveTheCatalogMax ties the ceiling of the
// validator to the catalogue: a dims the catalogue cannot produce must be
// rejected here, and not three layers down at EnsureCollection.
//
// BUG-11.
func TestValidateRejectsDimsAboveTheCatalogMax(t *testing.T) {
	max := catalogMaxDims(t)

	cfg := config.Default()
	cfg.Paths.Home = t.TempDir()
	cfg.Index.Dims = max
	if err := cfg.Validate(); err != nil {
		t.Fatalf("dims = %d (the catalogue maximum) must be accepted: %v", max, err)
	}

	cfg.Index.Dims = max + 1
	if err := cfg.Validate(); err == nil {
		t.Fatalf("dims = %d (above the catalogue maximum %d) must be rejected", max+1, max)
	}
}

// TestValidateRejectsChunkingAboveTheDefaultModelMaxTokens ties the chunking
// ceiling to the catalogue: a chunk bigger than the context of the default
// embedding model can never be embedded. The message has to name both
// numbers, because the user only wrote one of them.
func TestValidateRejectsChunkingAboveTheDefaultModelMaxTokens(t *testing.T) {
	cat, err := registry.Load()
	if err != nil {
		t.Fatalf("load catalogue: %v", err)
	}
	m, err := cat.Default(registry.TaskEmbedding)
	if err != nil {
		t.Fatalf("default embedding: %v", err)
	}
	limit := m.Specs.MaxTokens
	if limit <= 0 {
		t.Fatalf("the default embedding %q declares max_tokens %d", m.ID, limit)
	}

	cfg := config.Default()
	cfg.Paths.Home = t.TempDir()
	cfg.Chunking.MaxTokens = limit
	if err := cfg.Validate(); err != nil {
		t.Fatalf("chunking.max_tokens = %d (the model limit) must be accepted: %v", limit, err)
	}

	cfg.Chunking.MaxTokens = limit + 1
	err = cfg.Validate()
	if err == nil {
		t.Fatalf("chunking.max_tokens = %d (above the model limit %d) must be rejected", limit+1, limit)
	}
	msg := err.Error()
	if !strings.Contains(msg, fmt.Sprint(limit+1)) || !strings.Contains(msg, fmt.Sprint(limit)) {
		t.Fatalf("error = %q, want both numbers %d and %d", msg, limit+1, limit)
	}
}
