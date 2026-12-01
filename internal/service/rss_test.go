package service

import (
	"context"
	"testing"
)

// TestParseRSSMB pins the parser of /proc/self/status. The -1 is load-bearing:
// a missing value must never turn into a zero that looks like a measurement.
func TestParseRSSMB(t *testing.T) {
	cases := []struct {
		name   string
		status string
		want   int
	}{
		{"normal", "Name:\targosd\nVmRSS:\t 2048000 kB\nThreads:\t8\n", 2000},
		{"sin VmRSS", "Name:\targosd\n", -1},
		{"basura", "VmRSS:\tnope kB\n", -1},
		{"vacío", "VmRSS:\n", -1},
	}
	for _, c := range cases {
		if got := parseRSSMB(c.status); got != c.want {
			t.Fatalf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// TestRSSDelta never invents a number: if one side is unknown, the delta is
// unknown too.
func TestRSSDelta(t *testing.T) {
	cases := []struct{ before, after, want int }{
		{100, 700, 600},
		{700, 100, 0},
		{-1, 700, -1},
		{100, -1, -1},
		{-1, -1, -1},
	}
	for _, c := range cases {
		if got := rssDelta(c.before, c.after); got != c.want {
			t.Fatalf("delta(%d,%d) = %d, want %d", c.before, c.after, got, c.want)
		}
	}
}

// TestStatusReportsTheProcessRSS: on Linux the process can measure itself, so
// the status carries a real number, not the unknown marker.
func TestStatusReportsTheProcessRSS(t *testing.T) {
	cfg := testConfig(t)
	e := New(cfg, catalog(), &advStore{}, Factories{})
	if got := e.Status(context.Background()).RSSMB; got <= 0 {
		t.Fatalf("rss_mb = %d, want a measured value > 0", got)
	}
}
