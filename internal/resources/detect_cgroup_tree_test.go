package resources

import (
	"os"
	"path/filepath"
	"testing"
)

// writeTree writes a file inside a fake tree, creating the directories it
// needs on the way.
func writeTree(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setCgroupSeams points the module at a fake tree and returns the function
// that restores the real paths.
func setCgroupSeams(t *testing.T, proc, root, meminfo string) {
	t.Helper()
	oldProc, oldRoot, oldMem := procSelfCgroupPath, cgroupRoot, meminfoPath
	procSelfCgroupPath, cgroupRoot, meminfoPath = proc, root, meminfo
	t.Cleanup(func() {
		procSelfCgroupPath, cgroupRoot, meminfoPath = oldProc, oldRoot, oldMem
	})
}

// fakeCgroupTree builds a cgroup tree whose ROOT has no limit and whose
// LEAF (the cgroup of the process) does.
//
//	meminfo                 -> 7812 MB available (the host is NOT the winner)
//	proc/self/cgroup        -> "0::/user.slice/x.scope"
//	cgroup/memory.max       -> "max"          (the root: no limit)
//	cgroup/user.slice/...   -> 500 MiB        (the parent slice)
//	cgroup/user.slice/x.scope/... -> 256 MiB  (the process's own cgroup)
//
// The root is what the module used to read, and it has no limit: that is
// exactly the deployment where the guard was blind (BUG-10).
func fakeCgroupTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, "meminfo", "MemTotal: 16000000 kB\nMemAvailable: 8000000 kB\n")
	writeTree(t, root, "proc/self/cgroup", "0::/user.slice/x.scope\n")
	writeTree(t, root, "sys/fs/cgroup/memory.max", "max\n")
	writeTree(t, root, "sys/fs/cgroup/user.slice/memory.max", "524288000\n")
	writeTree(t, root, "sys/fs/cgroup/user.slice/x.scope/memory.max", "268435456\n")
	writeTree(t, root, "sys/fs/cgroup/user.slice/x.scope/memory.current", "134217728\n")
	return root
}

// TestCgroupTreeReadsTheLimitOfTheProcessCgroup pins BUG-10 (HIGH): the
// module has to read the cgroup of the PROCESS, not the root of the
// hierarchy.
//
// The tree has no limit at the root (the systemd host case) and a 256 MiB
// limit at the cgroup of the process, with 128 MiB used: the answer is
// 128 MB, not the 7812 MB of the host.
func TestCgroupTreeReadsTheLimitOfTheProcessCgroup(t *testing.T) {
	root := fakeCgroupTree(t)
	setCgroupSeams(t,
		filepath.Join(root, "proc/self/cgroup"),
		filepath.Join(root, "sys/fs/cgroup"),
		filepath.Join(root, "meminfo"),
	)

	got := AvailableRAMMB()
	if got != 128 {
		t.Fatalf("AvailableRAMMB() = %d MB, want 128 (256 MiB de límite menos 128 MiB de uso)", got)
	}
}

// TestCgroupTreeHonoursALimitInAParentSlice pins the second half of BUG-10:
// a limit in a PARENT slice bounds every child, so it is the effective one
// even when the cgroup of the process has none.
//
// Here the process's own cgroup says "max" (no limit) and the parent slice
// says 500 MiB: the answer is 500 - 128 = 372 MB.
func TestCgroupTreeHonoursALimitInAParentSlice(t *testing.T) {
	root := fakeCgroupTree(t)
	writeTree(t, root, "sys/fs/cgroup/user.slice/x.scope/memory.max", "max\n")
	setCgroupSeams(t,
		filepath.Join(root, "proc/self/cgroup"),
		filepath.Join(root, "sys/fs/cgroup"),
		filepath.Join(root, "meminfo"),
	)

	got := AvailableRAMMB()
	if got != 372 {
		t.Fatalf("AvailableRAMMB() = %d MB, want 372 (500 MiB del slice padre menos 128 MiB de uso)", got)
	}
}

// TestCgroupTreeTakesTheSmallestLimitInTheChain pins that the MINIMUM wins,
// not the first one found: the root of the hierarchy can be tighter than the
// cgroup of the process (and the other way round).
func TestCgroupTreeTakesTheSmallestLimitInTheChain(t *testing.T) {
	root := fakeCgroupTree(t)
	writeTree(t, root, "sys/fs/cgroup/memory.max", "104857600\n")                       // 100 MiB
	writeTree(t, root, "sys/fs/cgroup/user.slice/x.scope/memory.current", "52428800\n") // 50 MiB
	setCgroupSeams(t,
		filepath.Join(root, "proc/self/cgroup"),
		filepath.Join(root, "sys/fs/cgroup"),
		filepath.Join(root, "meminfo"),
	)

	got := AvailableRAMMB()
	if got != 50 {
		t.Fatalf("AvailableRAMMB() = %d MB, want 50 (el límite más chico de la cadena: 100 MiB del root)", got)
	}
}

// TestCgroupTreeFallsBackToTheRootWithoutProcSelfCgroup pins the fallback:
// when /proc/self/cgroup cannot be read the module reads the root of the
// hierarchy, which is the historical behavior (and the only option inside a
// container without cgroup namespaces).
func TestCgroupTreeFallsBackToTheRootWithoutProcSelfCgroup(t *testing.T) {
	root := fakeCgroupTree(t)
	setCgroupSeams(t,
		filepath.Join(root, "proc/self/cgroup-missing"),
		filepath.Join(root, "sys/fs/cgroup"),
		filepath.Join(root, "meminfo"),
	)

	// The root of the fake tree says "max": no limit, so the host wins.
	if got := AvailableRAMMB(); got != 7812 {
		t.Fatalf("AvailableRAMMB() = %d MB, want 7812 (sin /proc/self/cgroup: la raíz, sin límite)", got)
	}
}

// TestProcessCgroupDirsResolvesBothHierarchies pins the parser of
// /proc/self/cgroup: the unified (v2) line and the legacy (v1) memory
// controller line, with the trailing slash trimmed.
func TestProcessCgroupDirsResolvesBothHierarchies(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "proc/self/cgroup",
		"0::/user.slice/app.slice/app.service\n"+
			"5:memory:/docker/abc123\n"+
			"garbage\n")
	setCgroupSeams(t,
		filepath.Join(root, "proc/self/cgroup"),
		filepath.Join(root, "sys/fs/cgroup"),
		filepath.Join(root, "meminfo"),
	)

	v2, v1 := processCgroupDirs()
	if v2 != "/user.slice/app.slice/app.service" {
		t.Fatalf("v2 = %q, want %q", v2, "/user.slice/app.slice/app.service")
	}
	if v1 != "/docker/abc123" {
		t.Fatalf("v1 = %q, want %q", v1, "/docker/abc123")
	}
}

// TestProcessCgroupDirsIsEmptyWithoutProcSelfCgroup pins the "unresolved"
// case: both hierarchies are "" and the caller reads the root.
func TestProcessCgroupDirsIsEmptyWithoutProcSelfCgroup(t *testing.T) {
	root := t.TempDir()
	setCgroupSeams(t,
		filepath.Join(root, "proc/self/cgroup-missing"),
		filepath.Join(root, "sys/fs/cgroup"),
		filepath.Join(root, "meminfo"),
	)

	v2, v1 := processCgroupDirs()
	if v2 != "" || v1 != "" {
		t.Fatalf("processCgroupDirs() = (%q, %q), want (\"\", \"\")", v2, v1)
	}
}

// TestCgroupLimitFilePicksTheSmallestLimit pins the resolver of the limit
// file: the smallest limit between the cgroup of the process and the root
// of the hierarchy, ignoring "max" (no limit).
func TestCgroupLimitFilePicksTheSmallestLimit(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "memory.max", "max\n")
	writeTree(t, root, "user.slice/memory.max", "524288000\n")
	writeTree(t, root, "user.slice/x.scope/memory.max", "268435456\n")

	got, ok := cgroupLimitFile(root, "/user.slice/x.scope", "memory.max")
	if !ok {
		t.Fatal("cgroupLimitFile found no limit, want the one of the cgroup of the process")
	}
	want := filepath.Join(root, "user.slice/x.scope/memory.max")
	if got != want {
		t.Fatalf("cgroupLimitFile = %q, want %q", got, want)
	}
}

// TestCgroupLimitFileIsEmptyWithoutAnyLimit pins the "no limit anywhere"
// case: the caller has to fall back to the host figure.
func TestCgroupLimitFileIsEmptyWithoutAnyLimit(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "memory.max", "max\n")
	writeTree(t, root, "user.slice/memory.max", "max\n")

	if got, ok := cgroupLimitFile(root, "/user.slice", "memory.max"); ok {
		t.Fatalf("cgroupLimitFile = %q, want no limit", got)
	}
}

// TestAvailableRAMMBReportsTheNumber logs the value the module returns, so
// the same command inside and outside a systemd scope can be compared.
func TestAvailableRAMMBReportsTheNumber(t *testing.T) {
	t.Logf("AvailableRAMMB() = %d MB", AvailableRAMMB())
}
