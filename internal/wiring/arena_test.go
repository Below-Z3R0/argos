package wiring

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
)

// TestCpuArenaProviderFollowsTheFile is the "en caliente" half of the setting:
// the value is read when a session is created, so editing the file changes the
// next load without restarting the daemon.
func TestCpuArenaProviderFollowsTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	t.Setenv("ARGOS_CONFIG", path)
	write := func(body string) {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.Resources.CpuArena = false
	arena := cpuArenaProvider(cfg)

	write("resources:\n    cpu_arena: true\n")
	if !arena() {
		t.Fatal("cpu_arena: true in the file did not reach the provider")
	}
	write("resources:\n    cpu_arena: false\n")
	if arena() {
		t.Fatal("cpu_arena: false in the file did not reach the provider")
	}
}

// TestCpuArenaProviderKeepsTheLastGoodValue: a broken file must not take the
// daemon down when the next model loads.
func TestCpuArenaProviderKeepsTheLastGoodValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	t.Setenv("ARGOS_CONFIG", path)

	cfg := config.Default()
	arena := cpuArenaProvider(cfg)

	if err := os.WriteFile(path, []byte("resources:\n    cpu_arena: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !arena() {
		t.Fatal("cpu_arena: true in the file, want true")
	}
	if err := os.WriteFile(path, []byte("resources: [esto no es un mapa\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !arena() {
		t.Fatal("a broken file changed the value; the last good one has to stay")
	}
}
