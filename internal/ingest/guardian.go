package ingest

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// guardianMaxRetries is how many times the guardian waits before it gives up.
//
// It is a package variable so the tests can lower it, and the environment
// variable ARGOS_PAUSE_MAX_RETRIES lowers it for an end-to-end run: the
// abort has to be reachable without waiting five minutes.
var guardianMaxRetries = envInt("ARGOS_PAUSE_MAX_RETRIES", 150)

// guardianRetryDelay is how long the guardian waits between two measurements.
const guardianRetryDelay = 2 * time.Second

// guardian stops the admission of files when the resident memory of the
// process passes a percentage of the total RAM.
//
// It measures before each file, never in the middle of one: a file that is
// being embedded is not interruptible, and the point of the guard is to stop
// the admission of the next file, not to kill the one already running.
type guardian struct {
	pct     int
	rssMB   func() (int, error)
	totalMB func() (int, error)
	sleep   func(time.Duration)
	log     io.Writer
	off     bool // the measurement failed: the guardian stops measuring
}

// newGuardian builds the guardian of a run from the options of that run.
//
// A nil gauge means the real implementation and a nil writer means stderr.
func newGuardian(opts Options) *guardian {
	g := &guardian{
		pct:     opts.PauseAtPct,
		rssMB:   opts.RSSMB,
		totalMB: opts.TotalRAMMB,
		sleep:   opts.Sleep,
		log:     opts.Log,
	}
	if g.rssMB == nil {
		g.rssMB = rssMB
	}
	if g.totalMB == nil {
		g.totalMB = totalRAMMB
	}
	if g.sleep == nil {
		g.sleep = time.Sleep
	}
	if g.log == nil {
		g.log = os.Stderr
	}
	return g
}

// admit tells whether the next file may be processed.
//
// It returns an error when the memory stays above the threshold for too
// long: the run stops there instead of dying of OOM. pending is how many
// files are still waiting, and it goes into the error.
func (g *guardian) admit(pending int) error {
	if g.off || g.pct <= 0 {
		return nil
	}
	for attempt := 0; ; attempt++ {
		rss, err := g.rssMB()
		if err != nil {
			g.disable(err)
			return nil
		}
		total, err := g.totalMB()
		if err != nil {
			g.disable(err)
			return nil
		}
		pct := memoryPct(rss, total)
		if pct <= g.pct {
			return nil
		}
		if attempt >= guardianMaxRetries {
			return fmt.Errorf("ingest: la memoria sigue arriba: RSS %s/%s GB (%d%%) > %d%% después de %d intentos; %d archivo(s) sin procesar",
				formatGB(rss), formatGB(total), pct, g.pct, attempt, pending)
		}
		fmt.Fprintf(g.log, "index: RSS %s/%s GB (%d%%) > %d%%, esperando…\n",
			formatGB(rss), formatGB(total), pct, g.pct)
		g.sleep(guardianRetryDelay)
	}
}

// disable turns the guardian off after a failed measurement.
//
// A machine whose /proc cannot be read must not stop the indexing: the
// warning says so once and the run continues without the guard.
func (g *guardian) disable(err error) {
	if g.off {
		return
	}
	g.off = true
	fmt.Fprintln(g.log, "index: no pude medir la memoria; guardián desactivado")
	fmt.Fprintf(g.log, "  %v\n", err)
}

// formatGB writes megabytes as gigabytes with one decimal and a comma.
func formatGB(mb int) string {
	return strings.Replace(fmt.Sprintf("%.1f", float64(mb)/1024), ".", ",", 1)
}

// envInt reads an integer from the environment, or returns the default.
func envInt(name string, def int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}
