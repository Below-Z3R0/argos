package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestSizeMB parses what docker stats prints. A unit it does not know is not a
// number: the caller has to mark it unknown.
func TestSizeMB(t *testing.T) {
	cases := []struct {
		in   string
		want int
		ok   bool
	}{
		{"210MiB", 210, true},
		{"1.5GiB", 1536, true},
		{"512", 0, false},
		{"abcMiB", 0, false},
	}
	for _, c := range cases {
		got, ok := sizeMB(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Fatalf("sizeMB(%q) = %d,%v want %d,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestMemUsageMB takes the first half of "210MiB / 2GiB".
func TestMemUsageMB(t *testing.T) {
	if got, ok := memUsageMB("210MiB / 2GiB"); !ok || got != 210 {
		t.Fatalf("got %d,%v", got, ok)
	}
	if _, ok := memUsageMB("-- / --"); ok {
		t.Fatal("a dash is not a measurement")
	}
}

// TestMBNeverPrintsAZeroForUnknown is the honesty rule of the report.
func TestMBNeverPrintsAZeroForUnknown(t *testing.T) {
	if got := mb(-1); got != "---" {
		t.Fatalf("mb(-1) = %q, want ---", got)
	}
	if got := mb(0); got != "0 MB" {
		t.Fatalf("mb(0) = %q, want 0 MB", got)
	}
	if got := mb(2048); got != "2.0 GB" {
		t.Fatalf("mb(2048) = %q", got)
	}
}

// TestPrintMemNestsTheModelsUnderTheProcess: the models live inside argosd, so
// the report shows them with a delta and the total does not add them twice.
func TestPrintMemNestsTheModelsUnderTheProcess(t *testing.T) {
	rep := memReport{
		Process:    memRow{Component: "argosd", Kind: "proceso", RSSMB: 1900, Detail: "VmRSS del proceso"},
		Models:     []memRow{{Component: "  embed:qwen3/512", Kind: "modelo", RSSMB: 612, Detail: "delta al cargar"}},
		Containers: []memRow{{Component: "argos-qdrant", Kind: "contenedor", RSSMB: 210, Detail: "cgroup memory.current"}},
		TotalMB:    2110,
	}
	var buf bytes.Buffer
	printMem(&buf, rep)
	out := buf.String()
	for _, want := range []string{"TOTAL ARGOS", "1.9 GB", "+612 MB", "argos-qdrant", "no se suma"} {
		if !strings.Contains(out, want) {
			t.Fatalf("la tabla no contiene %q:\n%s", want, out)
		}
	}
}
