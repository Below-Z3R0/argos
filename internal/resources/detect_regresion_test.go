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
// branch subtracted memory.current, which includes reclaimable file-backed
// page cache, while the host branch (MemAvailable) counts that same cache as
// available. The two branches measured different things and the module kept
// the smaller one, so the cgroup branch won and the number was pessimistic.
//
// The figures are the ones measured on this machine: anon 630 MiB, file 678
// MiB, kernel 209 MiB out of a 1.55 GiB memory.current.
//
// Closed: the reclaimable page cache is added back (from memory.stat, next
// to the limit file), so both branches answer the same question. The
// assertion was inverted: the expected value went from 466 MB (the cache
// counted as used) to 1144 MB (the cache counted as available).
func TestRegresionCgroupCountsPageCacheAsUsed(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n")     // 2 GiB
	cgCur := write(t, dir, "memory.current", "1659469824\n") // 1.55 GiB, 678 MiB de ellos cache
	missing := filepath.Join(dir, "nope")

	// La cache reclamable se cuenta como disponible, igual que en la rama
	// del host: 2048 - 1582 + 677 = 1143 MB (la conversion a MB trunca).
	write(t, dir, "memory.stat", "anon 630000000\nfile 710000000\nshmem 0\nkernel 209000000\n")

	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 1143 {
		t.Fatalf("availableRAMMB = %d MB, want 1143 (la cache reclamable cuenta como disponible)", got)
	}
}

// TestRegresionCgroupWithoutMemoryStatStaysConservative pins the other half
// of BUG-14's fix: without a readable memory.stat there is no way to know
// how much of the usage is reclaimable cache, so the module does NOT invent
// memory and keeps the pessimistic figure.
func TestRegresionCgroupWithoutMemoryStatStaysConservative(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n")     // 2 GiB
	cgCur := write(t, dir, "memory.current", "1659469824\n") // 1.55 GiB
	missing := filepath.Join(dir, "nope")

	// Sin memory.stat: 2048 - 1582 = 466 MB, sin inventar memoria.
	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 466 {
		t.Fatalf("availableRAMMB = %d MB, want 466 (sin memory.stat el módulo es conservador)", got)
	}
}

// TestRegresionCgroupSubtractsShmemFromReclaimable pins that the tmpfs is
// NOT counted as available: it is page cache by name, but the kernel cannot
// drop it without swapping it out.
func TestRegresionCgroupSubtractsShmemFromReclaimable(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n")     // 2 GiB
	cgCur := write(t, dir, "memory.current", "1659469824\n") // 1.55 GiB
	missing := filepath.Join(dir, "nope")

	// file = 710000000 (677 MiB), shmem = 100000000 (95 MiB): solo los
	// 581 MiB de cache de archivo son reclamables.
	write(t, dir, "memory.stat", "anon 630000000\nfile 710000000\nshmem 100000000\n")

	// 2048 - 1582 + 581 = 1047 MB.
	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 1047 {
		t.Fatalf("availableRAMMB = %d MB, want 1047 (el tmpfs no es reclamable)", got)
	}
}

// TestRegresionModuleReadsTheCgroupOfTheProcess pins BUG-10 (HIGH).
//
// AvailableRAMMB used to read the cgroup files at the ROOT of the hierarchy
// (/sys/fs/cgroup/memory.max), but the limit that governs this process lives
// at the path named by /proc/self/cgroup. On a systemd host the root has no
// memory.max at all — the kernel only exposes the limit files on non-root
// cgroups — so the limit of the unit was never read and the module reported
// the host.
//
// The test asserts the CURRENT behaviour: the module reads the cgroup of the
// PROCESS (and the smallest limit along its chain of ancestors), so the
// number never exceeds that limit.
//
// Closed: the module resolves /proc/self/cgroup and honours the limit of
// the cgroup it lands in. The assertion was inverted: before the fix the
// module returned the host figure, which is bigger than the limit.
func TestRegresionModuleReadsTheCgroupOfTheProcess(t *testing.T) {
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

	// The limit that governs this process: the smallest one along the
	// chain of ancestors (a limit in a parent slice bounds every child).
	limitPath, ok := cgroupLimitFile(cgroupRoot, own, "memory.max")
	if !ok {
		// No limit anywhere in the chain: the host figure is the answer.
		if got := AvailableRAMMB(); got <= 0 {
			t.Fatalf("AvailableRAMMB = %d, want the host figure (> 0)", got)
		}
		return
	}
	limit, ok := readLimit(limitPath)
	if !ok {
		t.Fatalf("the limit %s is not readable as a limit", limitPath)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(limitPath), "memory.current")); err != nil {
		t.Skipf("no memory.current next to the limit %s: %v", limitPath, err)
	}

	// The number can never be above the limit that governs the process.
	if got := AvailableRAMMB(); got > int(limit/(1<<20)) {
		t.Fatalf("AvailableRAMMB = %d MB, want <= %d MB (el límite de su propio cgroup, %s)",
			got, int(limit/(1<<20)), limitPath)
	}
}
