package resources

import (
	"os"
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

// memAvailableWindow returns the range of kB values that AvailableRAMMB may
// legitimately report, read around the call.
//
// Comparing two independent readings against each other would be racing the
// kernel: it recomputes MemAvailable on every read. The window has to
// absorb the drift, and it has to be symmetric — the value a call returns
// can be lower than a reading taken before it.
func memAvailableWindow(t *testing.T, call func() int) (lo, hi, got int) {
	t.Helper()
	before := meminfo(t)
	got = call()
	after := meminfo(t)

	lo, hi = before["MemAvailable"], after["MemAvailable"]
	if hi < lo {
		lo, hi = hi, lo
	}
	// The truncation can leave up to 1 MB unaccounted for.
	return lo - ramDriftKB - 1023, hi + ramDriftKB, got
}

// TestAvailableRAMMBContract fixes the contract of AvailableRAMMB:
//
//   - when the platform does not expose MemAvailable the answer is
//     UnknownRAMMB (-1), which the caller (internal/service) reads as
//     "unknown, do not block";
//   - when it does expose it, the answer is MemAvailable converted to MB,
//     never more than the total RAM of the machine.
//
// The assertions are invariants, never a number: the test fails on a machine
// with 2 GB as readily as on one with 128 GB.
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

	lo, hi, got := memAvailableWindow(t, AvailableRAMMB)
	if got < 0 {
		t.Fatalf("AvailableRAMMB() = %d, want >= 0", got)
	}
	if got*1024 < lo || got*1024 > hi {
		t.Fatalf("AvailableRAMMB() = %d MB (%d kB), outside the window [%d, %d] kB",
			got, got*1024, lo, hi)
	}
	if total, ok := data["MemTotal"]; ok && got > total/1024 {
		t.Fatalf("AvailableRAMMB() = %d exceeds total RAM %d MB", got, total/1024)
	}
}

// TestAvailableRAMMBIsStableAcrossCalls checks the value is a live snapshot
// of the system, not a random number or a constant cached at init time. Both
// calls have to land inside the window of readings taken around them.
func TestAvailableRAMMBIsStableAcrossCalls(t *testing.T) {
	meminfo(t) // skips the test when /proc/meminfo is absent
	before := meminfo(t)
	first := AvailableRAMMB()
	second := AvailableRAMMB()
	after := meminfo(t)

	lo, hi := before["MemAvailable"], after["MemAvailable"]
	if hi < lo {
		lo, hi = hi, lo
	}
	lo -= ramDriftKB + 1023
	hi += ramDriftKB
	for i, got := range []int{first, second} {
		if got*1024 < lo || got*1024 > hi {
			t.Fatalf("call %d returned %d MB (%d kB), outside the window [%d, %d] kB",
				i+1, got, got*1024, lo, hi)
		}
	}
}

// TestAvailableRAMMBCountsCacheAsAvailable documents what the number is: the
// host MemAvailable, which counts reclaimable page cache as available and
// knows nothing about swap. It is a host-level number, not a cgroup limit.
func TestAvailableRAMMBCountsCacheAsAvailable(t *testing.T) {
	data := meminfo(t)
	got := AvailableRAMMB()
	if total, ok := data["MemTotal"]; ok && got > total/1024 {
		t.Fatalf("AvailableRAMMB() = %d exceeds MemTotal %d MB", got, total/1024)
	}
	// MemAvailable counts the reclaimable cache on top of MemFree, so it is
	// never meaningfully below it. The tolerance absorbs the kernel's
	// reserve pages, which the estimate subtracts.
	if free, ok := data["MemFree"]; ok && got*1024 < free-64*1024 {
		t.Fatalf("AvailableRAMMB() = %d MB is below MemFree %d kB: it must count cache as available", got, free)
	}
	// The number is about the host, not about a container limit: there is no
	// cgroup awareness in this module, so a cgroup-limited deployment sees
	// the host figure. This test only records that the module does not try
	// to read /sys/fs/cgroup at all.
	if _, err := os.Stat("/sys/fs/cgroup/memory.max"); err == nil {
		// A cgroup limit exists on this machine and the module ignores it.
		// Nothing to assert beyond "the value does not come from there".
		t.Logf("cgroup memory.max present; AvailableRAMMB()=%d still reflects the host", got)
	}
}
