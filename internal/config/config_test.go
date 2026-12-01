package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("HOME", t.TempDir())
	cfg := Default()
	if cfg.Paths.Home == "" {
		t.Fatal("default home is empty")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config invalid: %v", err)
	}
	if cfg.Defaults.Embedding == "" || cfg.Defaults.Reranker == "" {
		t.Fatal("defaults must pin one model per task")
	}
}

func TestLoadMissingReturnsDefaults(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("HOME", t.TempDir())
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatalf("missing file must not fail: %v", err)
	}
	if cfg.Resources.Batch != Default().Resources.Batch {
		t.Fatalf("expected defaults, got batch=%d", cfg.Resources.Batch)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.yaml")
	cfg := Default()
	cfg.Paths.Home = t.TempDir()
	cfg.Paths.Vault = t.TempDir()
	cfg.Defaults.Reranker = "qwen3-reranker-0.6b"
	cfg.Resources.Mode = "cpu"
	if err := cfg.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Defaults.Reranker != cfg.Defaults.Reranker || got.Resources.Mode != "cpu" {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}

func TestValidateRejectsBadValues(t *testing.T) {
	cases := map[string]func(*Config){
		"relative home": func(c *Config) { c.Paths.Home = "relative/path" },
		"empty home":    func(c *Config) { c.Paths.Home = "" },
		"unknown mode":  func(c *Config) { c.Resources.Mode = "turbo" },
		"bad pause pct": func(c *Config) { c.Resources.PauseAtPct = 150 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := Default()
			cfg.Paths.Home = t.TempDir()
			mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error")
			}
		})
	}
}

func TestDefaultUpsertBatchIsSixtyFour(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("HOME", t.TempDir())
	cfg := Default()
	if cfg.Index.UpsertBatch != 64 {
		t.Fatalf("index.upsert_batch = %d, want 64", cfg.Index.UpsertBatch)
	}
	if DefaultUpsertBatch != 64 {
		t.Fatalf("DefaultUpsertBatch = %d, want 64", DefaultUpsertBatch)
	}
}

func TestUpsertBatchOrDefaultFallsBackToTheDefault(t *testing.T) {
	if got := (Index{UpsertBatch: 0}).UpsertBatchOrDefault(); got != DefaultUpsertBatch {
		t.Fatalf("upsert batch 0 resolved to %d, want %d", got, DefaultUpsertBatch)
	}
	if got := (Index{UpsertBatch: 32}).UpsertBatchOrDefault(); got != 32 {
		t.Fatalf("upsert batch 32 resolved to %d, want 32", got)
	}
}

func TestValidateRejectsANegativeUpsertBatch(t *testing.T) {
	cfg := Default()
	cfg.Paths.Home = t.TempDir()
	cfg.Index.UpsertBatch = -1
	err := cfg.Validate()
	if err == nil {
		t.Fatal("a negative upsert batch must not validate")
	}
	if !strings.Contains(err.Error(), "index.upsert_batch") {
		t.Fatalf("the error has to name the key: %v", err)
	}
}

func TestSaveIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg := Default()
	cfg.Paths.Home = dir
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "config.yaml" {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}
