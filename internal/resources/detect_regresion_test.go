package resources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file documents the behaviour of the findings in bugs.md ("Revisión
// 2026-11-19"). Every test asserts the CURRENT behaviour, including the
// buggy one: when the bug is fixed, the test has to change. The comment on
// each test says which finding it pins down.
//
// Nothing here touches production code. The tests read the module through
// availableRAMMB (the injectable core) or through the real filesystem.
//
// The fake cgroup files reuse the write() helper of detect_cgroup_test.go.

// TestRegresionCgroupExhaustedReturnsZero pins BUG-11 (HIGH): a cgroup whose
// usage has reached its limit yields free == 0, and availableRAMMB returns 0.
// The 0 used to be ambiguous with "unknown, do not block" (engine.go,
// `available > 0 && ...`), so the guard silently stopped protecting exactly
// when the OOM killer was about to fire.
//
// Closed: 0 now means "exhausted, for real" and the caller blocks on it
// (`available >= 0 && ...`); "unknown" moved to UnknownRAMMB (-1).
func TestRegresionCgroupExhaustedReturnsZero(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n")     // 2 GiB
	cgCur := write(t, dir, "memory.current", "2147483648\n") // 2 GiB used
	missing := filepath.Join(dir, "nope")

	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 0 {
		t.Fatalf("availableRAMMB = %d MB, want 0 (cgroup agotado de verdad)", got)
	}
}

// TestRegresionCgroupLimitUnderOneMegabyteReturnsZero pins the second half
// of BUG-11 (HIGH): int(limit / (1 << 20)) truncates, so any limit below
// 1 MiB becomes 0 MB. memory.max = 0 is a legal cgroup v2 value meaning
// "zero bytes allowed".
//
// Closed: 0 no longer means "unknown" (that is UnknownRAMMB, -1); 0 means
// "exhausted" and the caller blocks on it.
func TestRegresionCgroupLimitUnderOneMegabyteReturnsZero(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgCur := write(t, dir, "memory.current", "0\n")
	missing := filepath.Join(dir, "nope")

	for _, limit := range []string{"0", "1", "1048575"} {
		cgMax := write(t, dir, "memory.max", limit+"\n")
		if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 0 {
			t.Errorf("memory.max=%s: availableRAMMB = %d MB, want 0", limit, got)
		}
	}
	// The first value that survives the truncation is 1 MiB.
	cgMax := write(t, dir, "memory.max", "1048576\n")
	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 1 {
		t.Errorf("memory.max=1048576: availableRAMMB = %d MB, want 1", got)
	}
}

// TestRegresionStricterHierarchyWins pins BUG-12 (MEDIUM): when both
// hierarchies are readable, the module used to take v2 and never look at v1,
// even when the v1 limit was the stricter one. On a hybrid cgroup setup the
// effective limit is the minimum of the two.
//
// Closed: both hierarchies are read and the STRICTER one wins. The assertion
// was inverted: the expected value is the v1 limit (512 MB), not the host
// figure (3012 MB).
func TestRegresionStricterHierarchyWins(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "4294967296\n") // v2: 4 GiB
	cgCur := write(t, dir, "memory.current", "0\n")
	v1Limit := write(t, dir, "limit_in_bytes", "536870912\n") // v1: 512 MiB (estricto)
	v1Usage := write(t, dir, "usage_in_bytes", "0\n")

	// Las dos jerarquías limitan al mismo proceso: gana la más estricta.
	if got := availableRAMMB(meminfo, cgMax, cgCur, v1Limit, v1Usage); got != 512 {
		t.Fatalf("availableRAMMB = %d MB, want 512 (la jerarquía más estricta manda)", got)
	}
}

// TestRegresionUnreadableUsageFallsBackToTheHost pins BUG-13 (MEDIUM): when
// memory.current cannot be read, the module used to assume the cgroup was
// unused and report the whole limit as free — the most optimistic possible
// answer to an I/O error.
//
// Closed: the cgroup is now reported as "not measurable" and the module
// falls back to the host figure instead of inventing free memory. The
// residual gap — the host figure can be larger than the cgroup limit — stays
// tracked in bugs.md.
func TestRegresionUnreadableUsageFallsBackToTheHost(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n") // 2 GiB
	missing := filepath.Join(dir, "nope")

	if got := availableRAMMB(meminfo, cgMax, missing, missing, missing); got != 3012 {
		t.Fatalf("availableRAMMB = %d MB, want 3012 (usage ilegible: cae al host)", got)
	}
}

// TestRegresionCgroupCountsPageCacheAsUsed pins BUG-14 (MEDIUM): the cgroup
// branch subtracts memory.current, which includes reclaimable file-backed
// page cache, while the host branch (MemAvailable) counts that same cache as
// available. The two branches measure different things and the module keeps
// the smaller one, so the cgroup branch wins and the number is pessimistic.
//
// The figures are the ones measured on this machine: anon 630 MiB, file 678
// MiB, kernel 209 MiB out of a 1.55 GiB memory.current.
//
// When BUG-14 is fixed, this test must change.
func TestRegresionCgroupCountsPageCacheAsUsed(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n")     // 2 GiB
	cgCur := write(t, dir, "memory.current", "1659469824\n") // 1.55 GiB, 678 MiB de ellos cache
	missing := filepath.Join(dir, "nope")

	// 2048 - 1582 = 466 MB, aunque ~1,4 GB eran asignables.
	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 466 {
		t.Fatalf("availableRAMMB = %d MB, want 466 (la cache reclamable se cuenta como usada)", got)
	}
}

// TestRegresionModuleReadsHierarchyRootNotOwnCgroup pins BUG-10 (HIGH):
// AvailableRAMMB reads the cgroup files at the ROOT of the hierarchy
// (/sys/fs/cgroup/memory.max), but the limit that governs this process lives
// at the path named by /proc/self/cgroup. On a systemd host the root has no
// memory.max at all — the kernel only exposes the limit files on non-root
// cgroups — so the limit is never read and the module reports the host.
//
// The test asserts the current behaviour: the module's own path is absent
// while the process's own cgroup does have a limit. It skips inside a
// container, where the namespace root IS the process's cgroup and the two
// paths coincide (which is why the bug hides in Docker).
//
// When BUG-10 is fixed, this test must change: the module should read the
// process's own cgroup and the limit should be honoured.
func TestRegresionModuleReadsHierarchyRootNotOwnCgroup(t *testing.T) {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Skipf("/proc/self/cgroup unreadable: %v", err)
	}

	// Own cgroup path from the unified (v2) line "0::<path>".
	own := ""
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.HasPrefix(line, "0::") {
			own = strings.TrimPrefix(line, "0::")
			break
		}
	}
	if own == "" {
		t.Skip("no unified cgroup line in /proc/self/cgroup")
	}
	if own == "/" {
		t.Skip("running at the cgroup namespace root (container): the bug does not show here")
	}

	ownMax := filepath.Join("/sys/fs/cgroup", own, "memory.max")
	if _, err := os.Stat(ownMax); err != nil {
		t.Skipf("no memory.max in the own cgroup: %v", err)
	}

	// The path the module actually reads.
	rootMax := "/sys/fs/cgroup/memory.max"
	if _, err := os.Stat(rootMax); err == nil {
		t.Skip("the hierarchy root has memory.max on this machine: the bug does not show here")
	}

	// The own cgroup has a limit the module never sees.
	limit, err := os.ReadFile(ownMax)
	if err != nil {
		t.Skipf("own memory.max unreadable: %v", err)
	}
	if strings.TrimSpace(string(limit)) == "max" {
		t.Skip("the own cgroup has no limit: there is nothing to miss")
	}

	// Current behaviour: the module returns the host figure, because the
	// cgroup limit at the root path does not exist.
	if got := AvailableRAMMB(); got <= 0 {
		t.Fatalf("AvailableRAMMB = %d, want the host figure (> 0)", got)
	}
}
