package ingest

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// procSelfStatus and procMeminfo are the files the gauges read.
//
// They are variables so a test can point them at a file that does not exist:
// the error path of a gauge is as important as the happy one.
var (
	procSelfStatus = "/proc/self/status"
	procMeminfo    = "/proc/meminfo"
)

// rssMB reports the resident memory of this process in MB.
//
// The parser is duplicated here on purpose: internal/service has its own copy
// for `doctor --mem` and this package must not depend on it.
func rssMB() (int, error) {
	data, err := os.ReadFile(procSelfStatus)
	if err != nil {
		return 0, fmt.Errorf("leer %s: %w", procSelfStatus, err)
	}
	return parseRSSMB(string(data))
}

// parseRSSMB reads VmRSS out of the text of /proc/self/status.
func parseRSSMB(status string) (int, error) {
	for _, line := range strings.Split(status, "\n") {
		rest, ok := strings.CutPrefix(line, "VmRSS:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, fmt.Errorf("VmRSS sin valor")
		}
		kb, err := strconv.Atoi(fields[0])
		if err != nil {
			return 0, fmt.Errorf("VmRSS ilegible %q: %w", fields[0], err)
		}
		return kb / 1024, nil
	}
	return 0, fmt.Errorf("VmRSS no está en /proc/self/status")
}

// totalRAMMB reports the total RAM of the machine in MB.
func totalRAMMB() (int, error) {
	data, err := os.ReadFile(procMeminfo)
	if err != nil {
		return 0, fmt.Errorf("leer %s: %w", procMeminfo, err)
	}
	return parseMemTotal(string(data))
}

// parseMemTotal reads MemTotal out of the text of /proc/meminfo.
func parseMemTotal(info string) (int, error) {
	for _, line := range strings.Split(info, "\n") {
		rest, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, fmt.Errorf("MemTotal sin valor")
		}
		kb, err := strconv.Atoi(fields[0])
		if err != nil {
			return 0, fmt.Errorf("MemTotal ilegible %q: %w", fields[0], err)
		}
		return kb / 1024, nil
	}
	return 0, fmt.Errorf("MemTotal no está en /proc/meminfo")
}

// memoryPct is the share of the total RAM that the RSS represents.
func memoryPct(rss, total int) int {
	if total <= 0 {
		return 0
	}
	return rss * 100 / total
}
