package resources

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeProcEnv tells the child process it is the one that has to run inside
// the fake /proc. fakeProcResultEnv carries the path where the child writes
// the value AvailableRAMMB returned for each case.
const (
	fakeProcEnv       = "ARGOS_RESOURCES_FAKE_PROC"
	fakeProcResultEnv = "ARGOS_RESOURCES_FAKE_PROC_RESULT"
)

// fakeProcCase is one /proc/meminfo the child installs and the answer
// AvailableRAMMB must give for it.
type fakeProcCase struct {
	name string
	// content is what /proc/meminfo holds; empty means the file is absent.
	content string
	want    int
}

// fakeProcCases covers the three error branches a normal process cannot
// reach, plus the happy path and the near-miss field.
//
// The error branches expect UnknownRAMMB (-1) and not 0: "I could not
// measure" is a different fact from "there is not a single byte left"
// (BUG-08 and BUG-11 are the same hole). Before the fix all of them
// returned 0 and the caller read that 0 as "unknown, do not block".
var fakeProcCases = []fakeProcCase{
	{"missing", "", -1}, // read error -> unknown
	{"nofield", "MemTotal:        2097152 kB\n", -1},                        // no MemAvailable line -> unknown
	{"badvalue", "MemTotal: 2097152 kB\nMemAvailable: notanumber kB\n", -1}, // not a number -> unknown
	{"ok", "MemTotal:        2097152 kB\nMemFree:          1048576 kB\nMemAvailable:    1572864 kB\n", 1536},
	{"wrongfield", "MemTotal:        2097152 kB\nMemAvailableX:   1572864 kB\n", -1}, // exact match only
}

// TestAvailableRAMMBInFakeProc is the child half of
// TestAvailableRAMMBErrorPaths. It runs with /proc replaced by an empty
// tmpfs, so it can create, mutate and delete /proc/meminfo at will and
// exercise the error branches of AvailableRAMMB that are unreachable from a
// normal process.
//
// It is not a test by itself: the parent runs it inside a user namespace.
// When it is executed directly (without the env var) it skips.
func TestAvailableRAMMBInFakeProc(t *testing.T) {
	resultPath := os.Getenv(fakeProcResultEnv)
	if os.Getenv(fakeProcEnv) == "" || resultPath == "" {
		t.Skip("helper process: run through TestAvailableRAMMBErrorPaths")
	}

	var lines []string
	for _, c := range fakeProcCases {
		path := "/proc/meminfo"
		if c.content == "" {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Errorf("remove %s: %v", path, err)
				continue
			}
		} else if err := os.WriteFile(path, []byte(c.content), 0o644); err != nil {
			t.Errorf("write %s: %v", path, err)
			continue
		}
		lines = append(lines, fmt.Sprintf("%s=%d", c.name, AvailableRAMMB()))
	}

	// Written even when a case failed, so the parent can tell "the sandbox
	// never ran" from "the code returned the wrong number".
	if err := os.WriteFile(resultPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write results: %v", err)
	}
}

// TestAvailableRAMMBErrorPaths covers the three error branches of
// AvailableRAMMB that a normal process cannot reach, because /proc/meminfo
// always exists and always holds a numeric MemAvailable:
//
//   - the file is missing (minimal container, no /proc mounted);
//   - the file has no MemAvailable line (kernel older than 3.14);
//   - the MemAvailable value does not parse as a number.
//
// The child runs in a user namespace with an empty tmpfs mounted on /proc,
// so it can create and delete /proc/meminfo freely. When the namespace is
// not available (no unprivileged user namespaces, no unshare binary) the
// test skips instead of failing: the behaviour under test is the
// production code's, not the sandbox's.
func TestAvailableRAMMBErrorPaths(t *testing.T) {
	if os.Getenv(fakeProcEnv) != "" {
		t.Skip("parent half: run by the child")
	}
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skipf("unshare not available: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("cannot locate the test binary: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	resultPath := filepath.Join(t.TempDir(), "cases.txt")
	// The child is the same instrumented binary. Pointing it at the same
	// GOCOVERDIR lets its counters merge into the parent profile, so the
	// error branches it exercises are counted as covered.
	childArgs := "-test.run=TestAvailableRAMMBInFakeProc -test.v"
	if gocoverdir := os.Getenv("GOCOVERDIR"); gocoverdir != "" {
		childArgs += " -test.gocoverdir=" + gocoverdir
	}
	// A wedged namespace must not wedge the suite.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "unshare", "-Urm", "--propagation", "private", "sh", "-c",
		`mount -t tmpfs none /proc && exec "$0" `+childArgs,
		exe)
	cmd.Env = append(os.Environ(), fakeProcEnv+"=1", fakeProcResultEnv+"="+resultPath)
	out, err := cmd.CombinedOutput()

	results, readErr := os.ReadFile(resultPath)
	if readErr != nil {
		// The child never produced results: the sandbox is what failed,
		// not the code. A wrong answer would still have been reported.
		if ctx.Err() != nil {
			t.Skipf("fake /proc namespace timed out: %v", ctx.Err())
		}
		t.Skipf("user namespace with a fake /proc not available: %v (%s)", err, out)
	}

	got := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(results)), "\n") {
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			t.Fatalf("malformed result line %q", line)
		}
		n, convErr := strconv.Atoi(value)
		if convErr != nil {
			t.Fatalf("malformed result value %q: %v", value, convErr)
		}
		got[name] = n
	}

	for _, c := range fakeProcCases {
		value, ok := got[c.name]
		if !ok {
			t.Fatalf("child did not report case %q; output:\n%s", c.name, out)
		}
		if value != c.want {
			t.Errorf("case %q: AvailableRAMMB() = %d, want %d", c.name, value, c.want)
		}
	}
}
