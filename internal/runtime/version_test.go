package runtime

import (
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
)

// injectedWithLdflags reports whether this test binary was linked with the
// -X injections of the build. `go test` does not pass them, so the package
// defaults are what the binary carries.
func injectedWithLdflags() bool {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return false
	}
	for _, s := range bi.Settings {
		if s.Key == "-ldflags" && strings.Contains(s.Value, "internal/runtime.") {
			return true
		}
	}
	return false
}

// TestVersionDefaultsWithoutLdflags pins the values a binary carries when it
// was built without -ldflags: dev, none, unknown. Those are the strings the
// image showed before the build metadata was embedded.
func TestVersionDefaultsWithoutLdflags(t *testing.T) {
	if injectedWithLdflags() {
		t.Skip("el binario fue enlazado con -X: los defaults no aplican")
	}
	if Version != "dev" {
		t.Errorf("Version = %q, se esperaba %q", Version, "dev")
	}
	if Commit != "none" {
		t.Errorf("Commit = %q, se esperaba %q", Commit, "none")
	}
	if Date != "unknown" {
		t.Errorf("Date = %q, se esperaba %q", Date, "unknown")
	}
}

// TestStringFormat fixes the shape of the build identifier. The exact values
// are injected, so only the template is asserted.
func TestStringFormat(t *testing.T) {
	got := String()
	re := regexp.MustCompile(`^(.+) \(commit (.+), built (.+)\)$`)
	m := re.FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("formato inesperado: %q", got)
	}
	if m[1] != Version || m[2] != Commit || m[3] != Date {
		t.Fatalf("String() = %q no usa Version/Commit/Date", got)
	}
}
