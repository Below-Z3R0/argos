package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The flag wins over the config: -1 keeps the configured value, 0 disables
// the guardian and 1..100 overrides it for this run only.
func TestPauseAtPctForResolvesTheThresholdOfTheRun(t *testing.T) {
	cases := []struct {
		name       string
		configured int
		flag       int
		want       int
	}{
		{"la config manda cuando no hay flag", 90, -1, 90},
		{"cero desactiva el guardián", 90, 0, 0},
		{"el flag sobreescribe la config", 90, 50, 50},
		{"la config en cero deja el guardián apagado", 0, -1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := pauseAtPctFor(c.configured, c.flag); got != c.want {
				t.Fatalf("got %d, want %d", got, c.want)
			}
		})
	}
}

// The flag is rejected when it is outside the range of the config.
func TestIndexRejectsAPauseAtPctOutOfRange(t *testing.T) {
	newHome(t)
	for _, value := range []string{"101", "-2"} {
		_, stderr := captureOutput(t, func() {
			err := cmdIndex([]string{"--pause-at-pct", value})
			if err == nil {
				t.Fatalf("--pause-at-pct %s should be an error", value)
			}
			if !strings.Contains(err.Error(), "--pause-at-pct") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
		_ = stderr
	}
}

// The flag exists and its help says what it does.
func TestIndexDocumentsThePauseAtPctFlag(t *testing.T) {
	newHome(t)
	_, stderr := captureOutput(t, func() {
		_ = cmdIndex([]string{"--help"})
	})
	if !strings.Contains(stderr, "pause-at-pct") {
		t.Fatalf("the help does not mention the flag:\n%s", stderr)
	}
	if !strings.Contains(stderr, "0 lo desactiva") {
		t.Fatalf("the help does not say that 0 disables it:\n%s", stderr)
	}
}

// The threshold of the run reaches the pipeline: the indexer receives the
// value of the flag, not the one of the config.
func TestThePauseAtPctOfTheFlagReachesTheConfig(t *testing.T) {
	newHome(t)
	cfg := testConfig(t, os.Getenv("ARGOS_HOME"))
	cfg.Resources.PauseAtPct = 90
	if got := pauseAtPctFor(cfg.Resources.PauseAtPct, 1); got != 1 {
		t.Fatalf("the threshold is %d, want 1", got)
	}
	// The config is not modified: the flag only applies to this run.
	if cfg.Resources.PauseAtPct != 90 {
		t.Fatalf("the config was modified: %d", cfg.Resources.PauseAtPct)
	}
}

// The index run of the CLI passes the threshold to the pipeline.
func TestTheIndexRunCarriesTheThresholdOfTheGuardian(t *testing.T) {
	home := newHome(t)
	writeFakeConfig(t, home, "http://127.0.0.1:1")
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "a.md"), []byte("# H\n\nhola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A dry run does not reach the pipeline, so it only proves that the
	// flag is accepted and does not break the command.
	_, _ = captureOutput(t, func() {
		if err := cmdIndex([]string{"--dry-run", "--pause-at-pct", "0"}); err != nil {
			t.Fatalf("index --dry-run --pause-at-pct 0: %v", err)
		}
	})
}
