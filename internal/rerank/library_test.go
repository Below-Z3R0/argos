package rerank

// Tests of how the module resolves the ONNX Runtime shared library.
//
// The system package can be older than the API the Go binding asks for
// (ORT 1.29 against a binding that wants API 31), so the copy that Argos
// bundles has to win. See bugs.md, BUG-3.

import (
	"os"
	"path/filepath"
	"testing"
)

// bundledRuntime creates a fake bundled runtime under a fake home and
// returns the path of the library.
func bundledRuntime(t *testing.T, home string) string {
	t.Helper()
	lib := filepath.Join(home, "runtime", "onnxruntime-linux-x64-9.9.9", "lib", "libonnxruntime.so")
	if err := os.MkdirAll(filepath.Dir(lib), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte{}, 0o644); err != nil {
		t.Fatal(err)
	}
	return lib
}

// TestResolveLibraryPrefersTheBundledRuntime: with no explicit path, the
// module resolves the runtime the same way the rest of the app does: the
// copy under the Argos home, not the one of the system.
func TestResolveLibraryPrefersTheBundledRuntime(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "")
	home := t.TempDir()
	want := bundledRuntime(t, home)
	t.Setenv("ARGOS_HOME", home)

	if got := resolveLibrary(""); got != want {
		t.Fatalf("library %q, want %q", got, want)
	}
}

// TestResolveLibraryKeepsTheExplicitPath: an explicit path always wins, so
// a caller can pin a runtime.
func TestResolveLibraryKeepsTheExplicitPath(t *testing.T) {
	const explicit = "/opt/ort/libonnxruntime.so"
	t.Setenv("ARGOS_HOME", t.TempDir())

	if got := resolveLibrary(explicit); got != explicit {
		t.Fatalf("library %q, want %q", got, explicit)
	}
}

// TestResolveLibraryFallsBackToTheSystemPath: with nothing bundled, the
// system path is the last resort. It is the one that can be too old, but
// it is the only one left.
func TestResolveLibraryFallsBackToTheSystemPath(t *testing.T) {
	t.Setenv("ARGOS_ORT_LIB", "")
	t.Setenv("ARGOS_HOME", t.TempDir())

	if got := resolveLibrary(""); got != "/usr/lib/libonnxruntime.so" {
		t.Fatalf("library %q, want the system one", got)
	}
}

// TestResolveLibraryHonorsTheEnvOverride: ARGOS_ORT_LIB pins the runtime
// for whoever asks.
func TestResolveLibraryHonorsTheEnvOverride(t *testing.T) {
	const pinned = "/opt/pinned/libonnxruntime.so"
	t.Setenv("ARGOS_ORT_LIB", pinned)
	t.Setenv("ARGOS_HOME", t.TempDir())

	if got := resolveLibrary(""); got != pinned {
		t.Fatalf("library %q, want %q", got, pinned)
	}
}
