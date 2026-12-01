package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
)

// memRow is one line of the memory report.
type memRow struct {
	Component string `json:"component"`
	Kind      string `json:"kind"`   // proceso | modelo | contenedor
	RSSMB     int    `json:"rss_mb"` // -1 means "not measured", never a zero
	Detail    string `json:"detail,omitempty"`
}

type memReport struct {
	Process     memRow   `json:"process"`
	Models      []memRow `json:"models"`
	Containers  []memRow `json:"containers"`
	TotalMB     int      `json:"total_mb"`
	HostUsedMB  int      `json:"host_used_mb"`
	HostTotalMB int      `json:"host_total_mb"`
}

// cmdDoctorMem prints where the memory goes. The process number is exact; the
// per-model number is a delta measured at load (the models live inside the
// process, so they are not added to the total again).
func cmdDoctorMem(cfg config.Config, asJSON bool) error {
	rep := collectMem(cfg)
	if asJSON {
		out, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}
	printMem(os.Stdout, rep)
	return nil
}

func collectMem(cfg config.Config) memReport {
	rep := memReport{Process: memRow{Component: "argosd", Kind: "proceso", RSSMB: -1}}
	if st, ok := fetchStatus(cfg); ok {
		rep.Process.RSSMB = st.RSSMB
		rep.Process.Detail = "VmRSS del proceso"
		for _, m := range st.Models {
			if m.State != "ready" {
				continue
			}
			rep.Models = append(rep.Models, memRow{Component: "  " + m.Key, Kind: "modelo", RSSMB: m.RSSMB, Detail: "delta al cargar"})
		}
	} else {
		rep.Process.Detail = "no responde"
	}
	rep.Containers = dockerMem()
	rep.HostUsedMB, rep.HostTotalMB = hostMem()
	// Nothing measured is not a zero: it is unknown.
	rep.TotalMB = -1
	measured := false
	for _, r := range append([]memRow{rep.Process}, rep.Containers...) {
		if r.RSSMB < 0 {
			continue
		}
		if !measured {
			rep.TotalMB = 0
			measured = true
		}
		rep.TotalMB += r.RSSMB
	}
	return rep
}

type statusMem struct {
	RSSMB  int `json:"rss_mb"`
	Models []struct {
		Key   string `json:"key"`
		State string `json:"state"`
		RSSMB int    `json:"rss_mb"`
	} `json:"models"`
}

func fetchStatus(cfg config.Config) (statusMem, bool) {
	var st statusMem
	if cfg.Service.URL == "" {
		return st, false
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(strings.TrimSuffix(cfg.Service.URL, "/") + "/v1/status")
	if err != nil {
		return st, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return st, false
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return st, false
	}
	return st, true
}

// dockerMem reads the memory of the Argos containers. Without docker the list
// is empty and the total does not include them.
func dockerMem() []memRow {
	out, err := exec.Command("docker", "stats", "--no-stream", "--format", "{{.Name}}\t{{.MemUsage}}").Output()
	if err != nil {
		return nil
	}
	var rows []memRow
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, usage, ok := strings.Cut(line, "\t")
		if !ok || !strings.HasPrefix(name, "argos") {
			continue
		}
		mb, ok := memUsageMB(usage)
		row := memRow{Component: name, Kind: "contenedor", RSSMB: -1, Detail: "cgroup memory.current"}
		if ok {
			row.RSSMB = mb
		}
		rows = append(rows, row)
	}
	return rows
}

// memUsageMB parses the "210MiB / 2GiB" of docker stats.
func memUsageMB(usage string) (int, bool) {
	first, _, _ := strings.Cut(usage, "/")
	fields := strings.Fields(strings.TrimSpace(first))
	if len(fields) != 1 {
		return 0, false
	}
	return sizeMB(fields[0])
}

func sizeMB(s string) (int, bool) {
	units := []struct {
		suffix string
		factor float64
	}{
		{"GiB", 1024}, {"MiB", 1}, {"KiB", 1.0 / 1024},
		{"GB", 1000}, {"MB", 1}, {"kB", 1.0 / 1000}, {"B", 1.0 / (1 << 20)},
	}
	for _, u := range units {
		rest, ok := strings.CutSuffix(s, u.suffix)
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(rest, 64)
		if err != nil {
			return 0, false
		}
		return int(v * u.factor), true
	}
	return 0, false
}

// hostMem returns used and total memory of the machine in MB, from meminfo.
func hostMem() (used, total int) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1, -1
	}
	var totalKB, availKB int = -1, -1
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = v
		case "MemAvailable:":
			availKB = v
		}
	}
	if totalKB < 0 || availKB < 0 {
		return -1, -1
	}
	return (totalKB - availKB) / 1024, totalKB / 1024
}

func printMem(out io.Writer, rep memReport) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "COMPONENTE\tTIPO\tRSS\tDETALLE")
	fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", rep.Process.Component, rep.Process.Kind, mb(rep.Process.RSSMB), rep.Process.Detail)
	for _, m := range rep.Models {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", m.Component, m.Kind, "+"+mb(m.RSSMB), m.Detail)
	}
	for _, c := range rep.Containers {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", c.Component, c.Kind, mb(c.RSSMB), c.Detail)
	}
	w.Flush()
	fmt.Fprintln(out, "─────────────────────────────────────────────────────────")
	fmt.Fprintf(out, "TOTAL ARGOS   %s\n", mb(rep.TotalMB))
	if rep.HostTotalMB > 0 {
		pct := 0
		if rep.HostTotalMB > 0 {
			pct = rep.HostUsedMB * 100 / rep.HostTotalMB
		}
		fmt.Fprintf(out, "host          %d / %d MB en uso (%d%%)\n", rep.HostUsedMB, rep.HostTotalMB, pct)
	}
	fmt.Fprintln(out, "\nLos modelos viven dentro de argosd: su RSS es un delta y no se suma aparte.")
}

// mb formats a measurement: unknown is "---", never a zero.
func mb(v int) string {
	if v < 0 {
		return "---"
	}
	if v >= 1024 {
		return fmt.Sprintf("%.1f GB", float64(v)/1024)
	}
	return fmt.Sprintf("%d MB", v)
}
