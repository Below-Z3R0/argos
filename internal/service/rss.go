package service

import (
	"os"
	"strconv"
	"strings"
)

// rssMB reports the resident memory of this process in MB, or -1 when it
// cannot be measured. The -1 is load-bearing: a zero reads like "no memory"
// and the whole point is not to invent a number.
func rssMB() int {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return -1
	}
	return parseRSSMB(string(data))
}

// parseRSSMB reads VmRSS out of the text of /proc/self/status.
func parseRSSMB(status string) int {
	for _, line := range strings.Split(status, "\n") {
		rest, ok := strings.CutPrefix(line, "VmRSS:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 1 {
			return -1
		}
		kb, err := strconv.Atoi(fields[0])
		if err != nil || kb < 0 {
			return -1
		}
		return kb / 1024
	}
	return -1
}

// rssDelta is the RSS growth between two measurements. If either side is
// unknown, the delta is unknown: a delta computed against a missing value is
// a made-up number.
func rssDelta(before, after int) int {
	if before < 0 || after < 0 {
		return -1
	}
	if after < before {
		return 0
	}
	return after - before
}
