package config_test

import (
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
