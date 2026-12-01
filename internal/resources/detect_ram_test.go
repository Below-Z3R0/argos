package resources

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ramDriftKB is how far MemAvailable may move between two reads.
//
// The kernel recomputes MemAvailable on every read and it moves in both
// directions, so the value a call returns can land below a reading taken
// before it. The tolerance is far larger than the drift observed in
// practice (a couple of MB) and far smaller than any real defect: a wrong
// divisor is off by 1024x, a wrong field by gigabytes.
const ramDriftKB = 8 * 1024

// cgroupDriftKB is the slack allowed around a cgroup figure.
//
// The module truncates the limit and the usage to whole MB before
// subtracting them, and the usage moves while the test itself runs (the
// test binary is a process of the cgroup it is measuring).
const cgroupDriftKB = 4 * 1024

// meminfo reads /proc/meminfo directly, the same way AvailableRAMMB does, but
// returns the raw key/value pairs in kB so a test can assert invariants
// without hardcoding any amount of RAM.
func meminfo(t *testing.T) map[string]int {
	t.Helper()
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		t.Skipf("/proc/meminfo not readable: %v", err)
	}
	out := map[string]int{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		kb, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		out[key] = kb
	}
	return out
}

// ramWindow is a range of kB that AvailableRAMMB() may legitimately report,
// together with the measurement it comes from.
type ramWindow struct {
	kind string // "host" | "cgroup"
	lo   int
	hi   int
	why  string
}

func (w ramWindow) contains(kb int) bool { return kb >= w.lo && kb <= w.hi }

func (w ramWindow) String() string {
	return fmt.Sprintf("%s [%d, %d] kB (%s)", w.kind, w.lo, w.hi, w.why)
}

// cgroupPath is the pair of files that describe the memory limit of one
// cgroup: the limit and the current usage.
type cgroupPath struct {
	limit string
	used  string
	why   string
}

// cgroupPaths lists the cgroups whose limit can apply to this process.
//
// Two of them matter:
//
//   - the ROOT of the hierarchy, which is what the module read before
//     BUG-10 was fixed (`/sys/fs/cgroup/memory.max`). Inside a container the
//     namespace root IS the container's own cgroup, so this is the limit
//     that applies there.
//   - the cgroup OF THE PROCESS, named by `/proc/self/cgroup`. On a systemd
//     host the root has no `memory.max` at all and this is the limit that
//     applies (BUG-10).
//
// The ancestors of the process's cgroup are listed too, one entry each: a
// limit in a parent slice bounds every child, so the module takes the
// SMALLEST limit along the chain and the usage of that same level.
//
// A test that only knows about one of them is red in exactly the deployment
// it does not know about, so the helper lists them all.
func cgroupPaths(t *testing.T) []cgroupPath {
	t.Helper()
	out := []cgroupPath{
		{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory.current", "cgroup v2 de la raíz"},
		{"/sys/fs/cgroup/memory/memory.limit_in_bytes", "/sys/fs/cgroup/memory/memory.usage_in_bytes", "cgroup v1 de la raíz"},
	}
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		controller, path := parts[1], parts[2]
		switch {
		case controller == "" && path != "/":
			// Unified (v2) line: "0::/user.slice/.../app.scope".
			for _, dir := range cgroupAncestors(path) {
				out = append(out, cgroupPath{
					filepath.Join("/sys/fs/cgroup", dir, "memory.max"),
					filepath.Join("/sys/fs/cgroup", dir, "memory.current"),
					"cgroup v2 del proceso",
				})
			}
		case controller == "memory" && path != "/":
			// Legacy (v1) line: "5:memory:/docker/abc".
			for _, dir := range cgroupAncestors(path) {
				out = append(out, cgroupPath{
					filepath.Join("/sys/fs/cgroup/memory", dir, "memory.limit_in_bytes"),
					filepath.Join("/sys/fs/cgroup/memory", dir, "memory.usage_in_bytes"),
					"cgroup v1 del proceso",
				})
			}
		}
	}
	return out
}

// cgroupFreeKB reads how much memory is left in one cgroup, in kB.
//
// It reports false when the cgroup has no limit, no usage, or a limit so
// large that it is really "no limit": there is no figure to compare with.
//
// The reclaimable page cache is added back, exactly like the module does:
// `memory.current` counts it as used and `MemAvailable` counts it as
// available, so a window that did not account for it would be narrower than
// the module's own answer (BUG-14).
func cgroupFreeKB(limitPath, usedPath string) (int, bool) {
	limit, ok := readBytes(limitPath)
	if !ok || limit >= 1<<60 {
		return 0, false
	}
	used, ok := readBytes(usedPath)
	if !ok {
		return 0, false
	}
	free := limit - used + reclaimableBytes(limitPath)
	if free < 0 {
		free = 0
	}
	return int(free / 1024), true
}

// ramWindows measures, around the given call, every figure that
// AvailableRAMMB() is allowed to report in this environment.
//
// The module reports the MINIMUM of two magnitudes: the host's MemAvailable
// and the free memory of the cgroup that limits the process. Which one wins
// depends on the deployment — on a bare host there is no limit, inside a
// container with `--memory` the cgroup is the stricter one. A test that
// hardcodes the host figure is therefore red in exactly the deployment the
// module was written for (BUG-16).
//
// So each branch gets its own window, measured around the call, and the
// caller checks that the value lands in at least one of them.
func ramWindows(t *testing.T, call func() int) ([]ramWindow, int) {
	t.Helper()
	paths := cgroupPaths(t)

	beforeCG := make([]int, len(paths))
	for i, c := range paths {
		free, ok := cgroupFreeKB(c.limit, c.used)
		if !ok {
			free = -1
		}
		beforeCG[i] = free
	}

	before := meminfo(t)
	got := call()
	after := meminfo(t)

	var windows []ramWindow

	lo, hi := before["MemAvailable"], after["MemAvailable"]
	if hi < lo {
		lo, hi = hi, lo
	}
	// The truncation can leave up to 1 MB unaccounted for.
	windows = append(windows, ramWindow{
		kind: "host",
		lo:   lo - ramDriftKB - 1023,
		hi:   hi + ramDriftKB,
		why:  "MemAvailable del host",
	})

	for i, c := range paths {
		if beforeCG[i] < 0 {
			continue
		}
		after, ok := cgroupFreeKB(c.limit, c.used)
		if !ok {
			continue
		}
		lo, hi := beforeCG[i], after
		if hi < lo {
			lo, hi = hi, lo
		}
		windows = append(windows, ramWindow{
			kind: "cgroup",
			lo:   lo - cgroupDriftKB,
			hi:   hi + cgroupDriftKB,
			why:  c.why,
		})
	}
	return windows, got
}

// inAnyWindow reports whether the value lands in at least one window.
func inAnyWindow(windows []ramWindow, kb int) bool {
	for _, w := range windows {
		if w.contains(kb) {
			return true
		}
	}
	return false
}

// explainedByCgroup reports whether the value is accounted for by a cgroup
// limit (as opposed to the host's MemAvailable).
func explainedByCgroup(windows []ramWindow, kb int) bool {
	for _, w := range windows {
		if w.kind == "cgroup" && w.contains(kb) {
			return true
		}
	}
	return false
}

// describeWindows renders the windows for a failure message.
func describeWindows(windows []ramWindow) string {
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		parts = append(parts, w.String())
	}
	return strings.Join(parts, ", ")
}

// TestAvailableRAMMBContract fixes the contract of AvailableRAMMB:
//
//   - when the platform does not expose MemAvailable the answer is
//     UnknownRAMMB (-1), which the caller (internal/service) reads as
//     "unknown, do not block";
//   - when it does expose it, the answer is the MINIMUM of the host's
//     MemAvailable (in MB) and the free memory of the cgroup that limits
//     this process, never more than the total RAM of the machine.
//
// The assertions are invariants, never a number: the test fails on a machine
// with 2 GB as readily as on one with 128 GB, and it passes the same way on
// a bare host as inside a container with `--memory` (BUG-16).
func TestAvailableRAMMBContract(t *testing.T) {
	if _, err := os.ReadFile("/proc/meminfo"); err != nil {
		// No /proc/meminfo: the documented answer is UnknownRAMMB (-1),
		// and the caller treats it as "unknown, do not block".
		if got := AvailableRAMMB(); got != UnknownRAMMB {
			t.Fatalf("AvailableRAMMB() = %d without /proc/meminfo, want %d", got, UnknownRAMMB)
		}
		return
	}

	data := meminfo(t)
	if _, hasAvail := data["MemAvailable"]; !hasAvail {
		// Kernel without MemAvailable (pre 3.14): UnknownRAMMB, same
		// contract.
		if got := AvailableRAMMB(); got != UnknownRAMMB {
			t.Fatalf("AvailableRAMMB() = %d without MemAvailable, want %d", got, UnknownRAMMB)
		}
		return
	}

	windows, got := ramWindows(t, AvailableRAMMB)
	if got < 0 {
		t.Fatalf("AvailableRAMMB() = %d, want >= 0", got)
	}
	if total, ok := data["MemTotal"]; ok && got > total/1024 {
		t.Fatalf("AvailableRAMMB() = %d exceeds total RAM %d MB", got, total/1024)
	}
	// The number is the minimum of two magnitudes, so it can never be
	// above the host's MemAvailable: the module does not invent memory.
	for _, w := range windows {
		if w.kind == "host" && got*1024 > w.hi {
			t.Fatalf("AvailableRAMMB() = %d MB (%d kB) is above the host's MemAvailable (%d kB)",
				got, got*1024, w.hi)
		}
	}
	if !inAnyWindow(windows, got*1024) {
		t.Fatalf("AvailableRAMMB() = %d MB (%d kB) is outside every measured window: %s",
			got, got*1024, describeWindows(windows))
	}
}

// TestAvailableRAMMBIsStableAcrossCalls checks the value is a live snapshot
// of the system, not a random number or a constant cached at init time. Both
// calls have to land inside a measured window.
func TestAvailableRAMMBIsStableAcrossCalls(t *testing.T) {
	meminfo(t) // skips the test when /proc/meminfo is absent

	var first, second int
	windows, _ := ramWindows(t, func() int {
		first = AvailableRAMMB()
		second = AvailableRAMMB()
		return second
	})
	for i, got := range []int{first, second} {
		if got < 0 {
			t.Fatalf("call %d returned %d, want >= 0", i+1, got)
		}
		if !inAnyWindow(windows, got*1024) {
			t.Fatalf("call %d returned %d MB (%d kB), outside every measured window: %s",
				i+1, got, got*1024, describeWindows(windows))
		}
	}
}

// TestAvailableRAMMBCountsCacheAsAvailable documents what the number is: the
// host's MemAvailable counts the reclaimable page cache as available, so the
// figure is never meaningfully below MemFree. It knows nothing about swap.
//
// The cgroup branch does not have that property: it subtracts
// `memory.current`, and the page cache is inside that number. Which branch
// wins depends on the deployment, so the assertion below is inverted: the
// figure has to be at least MemFree when the HOST is the branch that won,
// and it is allowed to be below MemFree when a cgroup limit is the branch
// that won (BUG-16).
func TestAvailableRAMMBCountsCacheAsAvailable(t *testing.T) {
	data := meminfo(t)
	windows, got := ramWindows(t, AvailableRAMMB)
	if total, ok := data["MemTotal"]; ok && got > total/1024 {
		t.Fatalf("AvailableRAMMB() = %d exceeds MemTotal %d MB", got, total/1024)
	}
	// MemAvailable counts the reclaimable cache on top of MemFree, so it is
	// never meaningfully below it. The tolerance absorbs the kernel's
	// reserve pages, which the estimate subtracts.
	if free, ok := data["MemFree"]; ok && got*1024 < free-64*1024 {
		if explainedByCgroup(windows, got*1024) {
			// The cgroup won: its figure counts the page cache as used,
			// so being below MemFree is correct, not a defect.
			t.Logf("the cgroup branch won: %d MB is below the host's MemFree %d kB, as it must be", got, free)
			return
		}
		t.Fatalf("AvailableRAMMB() = %d MB is below MemFree %d kB: it must count cache as available", got, free)
	}
}
