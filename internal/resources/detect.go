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
func (g GPU) Dedicated() bool { return g.Vendor == "nvidia" || g.Vendor == "amd" }

// Detect scans /sys/class/drm for cards.
func Detect() []GPU { return detectIn("/sys/class/drm") }

func detectIn(root string) []GPU {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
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
		out = append(out, GPU{
			Index:  idx,
			Vendor: vendor,
			Name:   readTrim(filepath.Join(device, "product_name")),
			Driver: driverOf(readTrim(filepath.Join(device, "uevent"))),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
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
	if limit, used, ok := cgroupMemoryMB(cg2Max, cg2Current, cg1Limit, cg1Usage); ok {
		free := limit - used
		if free < 0 {
			free = 0 // agotado de verdad, no desconocido
		}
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

// cgroupMemoryMB returns the cgroup memory limit and usage in megabytes.
// cgroup v2 is tried first (memory.max), then v1. A limit of "max" or a v1
// value that is effectively infinite means "no limit".
//
// The third return value is false when the cgroup cannot be measured at all:
// no limit file, or a limit whose usage file is unreadable. "No usage" is not
// "no usage": reporting the whole limit as free is the most optimistic
// possible answer to an I/O error (BUG-13).
func cgroupMemoryMB(cg2Max, cg2Current, cg1Limit, cg1Usage string) (int, int, bool) {
	if limit, ok := readBytes(cg2Max); ok {
		used, useOK := readBytes(cg2Current)
		if !useOK {
			// No pude leer el uso: no puedo decir cuánto queda libre.
			return 0, 0, false
		}
		return int(limit / (1 << 20)), int(used / (1 << 20)), true
	}
	if limit, ok := readBytes(cg1Limit); ok && limit < 1<<60 {
		used, useOK := readBytes(cg1Usage)
		if !useOK {
			// No pude leer el uso: no puedo decir cuánto queda libre.
			return 0, 0, false
		}
		return int(limit / (1 << 20)), int(used / (1 << 20)), true
	}
	return 0, 0, false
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
