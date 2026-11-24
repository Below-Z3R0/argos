// Package resources detects the hardware Argos can use.
//
// The point is the execution provider: an NVIDIA card wants CUDA, an AMD card
// ROCm, an Intel GPU OpenVINO, and everything else CPU. Detection is explicit
// so `auto` never silently picks a device that does not exist.
package resources

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// GPU is one detected graphics device.
type GPU struct {
	Index  int
	Vendor string // nvidia | amd | intel | unknown
	Name   string
	Driver string

	// discrete is what the HARDWARE says, not what the vendor says.
	// hasEvidence is false when the driver published nothing at all: then
	// there is no evidence and Dedicated() falls back to the vendor rule.
	discrete    bool
	hasEvidence bool
}

// Provider maps a vendor to the ONNX Runtime execution provider.
func (g GPU) Provider() string {
	switch g.Vendor {
	case "nvidia":
		return "CUDA"
	case "amd":
		return "ROCM"
	case "intel":
		return "OpenVINO"
	default:
		return "CPU"
	}
}

// Dedicated reports whether the card is a discrete GPU.
//
// The answer comes from the hardware when the driver published the size of
// the dedicated VRAM: a discrete card has VRAM of its own, an APU
// integrated in the CPU has none. Deciding by vendor alone was wrong for
// AMD APUs, which are integrated and were counted as discrete (BUG-05).
//
// When the driver published nothing there is no evidence — a card that was
// never scanned, or a driver with no VRAM attribute — and the vendor rule
// is the fallback.
func (g GPU) Dedicated() bool {
	if g.hasEvidence {
		return g.discrete
	}
	return g.Vendor == "nvidia" || g.Vendor == "amd"
}

// Detect scans /sys/class/drm for cards.
//
// It cannot tell "this machine has no GPU" from "I could not look": every
// failure of the scan comes back as an empty list. Use DetectWithError when
// that difference matters (BUG-09).
func Detect() []GPU {
	gpus, _ := detectInWithError("/sys/class/drm")
	return gpus
}

// DetectWithError scans /sys/class/drm for cards and says what happened.
//
// An empty list with a nil error means "there is no GPU here". A non-nil
// error means "I could not look" — /sys is not mounted, permissions, a
// platform that is not Linux. The two are different facts and the caller
// should not have to guess which one it got (BUG-09).
func DetectWithError() ([]GPU, error) { return detectInWithError("/sys/class/drm") }

// detectInWithError is the testable core: every source is a path.
func detectInWithError(root string) ([]GPU, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []GPU
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "card") || strings.Contains(name, "-") {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimPrefix(name, "card"))
		if err != nil {
			continue
		}
		device := filepath.Join(root, name, "device")
		vendor := vendorOf(readTrim(filepath.Join(device, "vendor")))
		if vendor == "unknown" {
			continue
		}
		uevent := readTrim(filepath.Join(device, "uevent"))
		discrete, hasEvidence := discreteFromVRAM(device)
		out = append(out, GPU{
			Index:       idx,
			Vendor:      vendor,
			Name:        gpuName(device, uevent),
			Driver:      driverOf(uevent),
			discrete:    discrete,
			hasEvidence: hasEvidence,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

// detectIn is the old entry point: it keeps swallowing the error so the
// callers of Detect() do not change.
func detectIn(root string) []GPU {
	gpus, _ := detectInWithError(root)
	return gpus
}

// gpuName returns the most specific name the hardware offers.
//
// `product_name` is the first choice, but in practice it only exists on some
// amdgpu server cards. The NVIDIA driver publishes the real model name in
// /proc/driver/nvidia/gpus/<slot>/information, and the PCI id is the last
// resort: it is not a marketing name, but it identifies the card (BUG-17).
//
// A card with no name source at all keeps an empty name: the module does
// not invent strings.
func gpuName(device, uevent string) string {
	if name := readTrim(filepath.Join(device, "product_name")); name != "" {
		return name
	}
	if name := nvidiaModel(uevent); name != "" {
		return name
	}
	return pciID(uevent)
}

// nvidiaInfoRoot is where the NVIDIA driver publishes one directory per
// GPU. It is a variable so the tests can point it at a fake tree.
var nvidiaInfoRoot = "/proc/driver/nvidia/gpus"

// setNvidiaInfoRoot points the NVIDIA lookup at another directory and
// returns the function that restores it.
func setNvidiaInfoRoot(root string) func() {
	previous := nvidiaInfoRoot
	nvidiaInfoRoot = root
	return func() { nvidiaInfoRoot = previous }
}

// nvidiaModel reads the model name the NVIDIA driver publishes for the
// card, or "" when the driver publishes none.
func nvidiaModel(uevent string) string {
	slot := ueventField(uevent, "PCI_SLOT_NAME")
	if slot == "" {
		return ""
	}
	for _, line := range strings.Split(readTrim(filepath.Join(nvidiaInfoRoot, slot, "information")), "\n") {
		if value, ok := strings.CutPrefix(line, "Model:"); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// pciID reads the PCI id the uevent publishes ("8086:46A3"), or "".
func pciID(uevent string) string { return ueventField(uevent, "PCI_ID") }

// ueventField returns the value of a KEY= line of the uevent file.
func ueventField(uevent, key string) string {
	for _, line := range strings.Split(uevent, "\n") {
		if value, ok := strings.CutPrefix(line, key+"="); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// discreteFromVRAM reads the size of the dedicated VRAM the driver
// publishes in mem_info_vram.
//
// A discrete card has VRAM of its own and the driver says how much; an APU
// integrated in the CPU reports zero. The second return value is false when
// the driver published nothing usable: that is "I don't know", not
// "integrated", and the caller keeps the vendor rule as the fallback.
func discreteFromVRAM(device string) (bool, bool) {
	raw := readTrim(filepath.Join(device, "mem_info_vram"))
	if raw == "" {
		return false, false
	}
	bytes, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return false, false
	}
	return bytes > 0, true
}

func vendorOf(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "0x10de":
		return "nvidia"
	case "0x1002":
		return "amd"
	case "0x8086":
		return "intel"
	default:
		return "unknown"
	}
}

func driverOf(uevent string) string {
	for _, line := range strings.Split(uevent, "\n") {
		if strings.HasPrefix(line, "DRIVER=") {
			return strings.TrimPrefix(line, "DRIVER=")
		}
	}
	return ""
}

func readTrim(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// UnknownRAMMB is the sentinel for "I could not measure". It is not 0: zero
// means the memory is exhausted, and confusing the two cases disables the
// guard exactly when it has to block.
const UnknownRAMMB = -1

// AvailableRAMMB returns the memory this process can still use.
//
// In a container /proc/meminfo still reports the host: a 7 GB laptop with a
// 2 GB cgroup limit would look like 7 GB and the loader would approve a model
// that the kernel then OOM-kills. The cgroup limit wins whenever it is lower.
//
// It returns UnknownRAMMB (-1) when the memory could not be measured, and 0
// only when there is genuinely no memory left.
func AvailableRAMMB() int {
	return availableRAMMB(
		"/proc/meminfo",
		"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory.current",
		"/sys/fs/cgroup/memory/memory.limit_in_bytes", "/sys/fs/cgroup/memory/memory.usage_in_bytes",
	)
}

// availableRAMMB is the testable core: every source is a path.
func availableRAMMB(meminfo, cg2Max, cg2Current, cg1Limit, cg1Usage string) int {
	host := memAvailableMB(meminfo)
	if free, ok := cgroupFreeMB(cg2Max, cg2Current, cg1Limit, cg1Usage); ok {
		if host < 0 || free < host {
			return free
		}
	}
	return host
}

// memAvailableMB reads MemAvailable from /proc/meminfo, in megabytes.
//
// Every failure returns UnknownRAMMB: "I could not measure" is a different
// fact from "there is no memory left", and the caller has to be able to tell
// them apart.
func memAvailableMB(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return UnknownRAMMB
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "MemAvailable:" {
			continue
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			return UnknownRAMMB
		}
		return int(kb / 1024)
	}
	return UnknownRAMMB
}

// cgroupFreeMB returns the free memory of the cgroup, in megabytes.
//
// BOTH hierarchies are read when both are measurable: in a hybrid system
// (v2 for cpu/io, v1 for memory) the two limit the same process and the
// effective limit is the minimum, not "the first one that exists" (BUG-12).
// "max" (v2) and a v1 value that is effectively infinite mean "no limit" and
// do not count.
//
// The two branches have to measure the SAME magnitude. `memory.current`
// includes the reclaimable page cache, while the host's MemAvailable counts
// that cache as AVAILABLE: comparing them as they come would make the
// cgroup branch look stricter than it is and produce a false "RAM
// insuficiente" (BUG-14). The reclaimable page cache of the cgroup is
// therefore added back, from `memory.stat`, so both branches answer "how
// much memory can be handed out without going to swap".
//
// A hierarchy whose limit is readable but whose usage is NOT is unmeasurable
// and contributes nothing: reporting the whole limit as free is the most
// optimistic possible answer to an I/O error (BUG-13). When no hierarchy is
// measurable the second return value is false and the caller falls back to
// the host.
//
// A negative free is clamped to 0: that is "exhausted for real", not
// "unknown" (BUG-11).
func cgroupFreeMB(cg2Max, cg2Current, cg1Limit, cg1Usage string) (int, bool) {
	free, ok := 0, false
	for _, h := range []struct{ limit, used string }{
		{cg2Max, cg2Current},
		{cg1Limit, cg1Usage},
	} {
		l, readable := readLimit(h.limit)
		if !readable {
			continue
		}
		u, readable := readBytes(h.used)
		if !readable {
			// No pude leer el uso: no puedo decir cuánto queda libre.
			continue
		}
		f := int(l/(1<<20)) - int(u/(1<<20))
		f += int(reclaimableBytes(h.limit) / (1 << 20))
		if f < 0 {
			f = 0 // agotado de verdad, no desconocido
		}
		if !ok || f < free {
			free, ok = f, true
		}
	}
	return free, ok
}

// reclaimableBytes returns the reclaimable page cache of a cgroup, in bytes.
//
// The file lives next to the limit file (`memory.stat` beside `memory.max`,
// or beside `memory.limit_in_bytes`), so the path comes from the limit's
// directory.
//
// v2 names it "file" (page cache and tmpfs) and v1 names it "cache"; both
// are the figure the host's MemAvailable counts as available. The tmpfs
// ("shmem") is subtracted: it is page cache by name but the kernel cannot
// drop it without swapping it out, so it is not memory that can be handed
// out.
//
// When the file is missing or unreadable the answer is 0: the cgroup branch
// then stays conservative instead of inventing memory.
func reclaimableBytes(limitPath string) int64 {
	stat := filepath.Join(filepath.Dir(limitPath), "memory.stat")
	data, err := os.ReadFile(stat)
	if err != nil {
		return 0
	}
	values := map[string]int64{}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		n, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		values[fields[0]] = n
	}
	if file, ok := values["file"]; ok {
		return file - values["shmem"]
	}
	if cache, ok := values["cache"]; ok {
		return cache
	}
	return 0
}

// readLimit reads a cgroup limit, rejecting the "no limit" values.
//
// v2 spells them "max" and v1 spells them with a number so large that it
// means the same thing. Both hierarchies are filtered the same way: the
// asymmetry was a latent bug (the v1 branch had the guard, the v2 branch
// did not).
func readLimit(path string) (int64, bool) {
	n, ok := readBytes(path)
	if !ok || n >= 1<<60 {
		return 0, false
	}
	return n, true
}

func readBytes(path string) (int64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	s := strings.TrimSpace(string(data))
	if s == "" || s == "max" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// Best picks the device for `auto`: a discrete GPU first, then the integrated
// one, then nothing (CPU).
func Best(gpus []GPU) (GPU, bool) {
	for _, g := range gpus {
		if g.Dedicated() {
			return g, true
		}
	}
	if len(gpus) > 0 {
		return gpus[0], true
	}
	return GPU{}, false
}
