package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/parse"
)

// rssSequence returns a gauge that answers with the given values in order.
//
// The last value repeats when the sequence runs out: a run that measures
// more times than the test planned must not panic.
func rssSequence(values ...int) func() (int, error) {
	i := 0
	return func() (int, error) {
		if i >= len(values) {
			i = len(values) - 1
		}
		v := values[i]
		i++
		return v, nil
	}
}

// totalGauge answers with a fixed total RAM.
func totalGauge(total int) func() (int, error) {
	return func() (int, error) { return total, nil }
}

// noSleep records the waits without sleeping.
func noSleep(waits *[]time.Duration) func(time.Duration) {
	return func(d time.Duration) { *waits = append(*waits, d) }
}

// The guardian waits while the memory is above the threshold and lets the
// run continue when it drops: the sequence 95, 95, 50 with a threshold of
// 90 waits twice and then admits the file.
func TestTheGuardianWaitsUntilTheMemoryDropsAndThenContinues(t *testing.T) {
	_, files, man := fixture(t)
	var waits []time.Duration
	log := &strings.Builder{}
	opts := Options{
		Collection: "c",
		Model:      "m",
		PauseAtPct: 90,
		RSSMB:      rssSequence(95, 95, 50),
		TotalRAMMB: totalGauge(100),
		Sleep:      noSleep(&waits),
		Log:        log,
	}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(waits) != 2 {
		t.Fatalf("the guardian waited %d times, want 2", len(waits))
	}
	if waits[0] != guardianRetryDelay {
		t.Fatalf("the wait was %v, want %v", waits[0], guardianRetryDelay)
	}
	if stats.Added != 2 {
		t.Fatalf("stats %+v", stats)
	}
	if !strings.Contains(log.String(), "index: RSS 0,1/0,1 GB (95%) > 90%, esperando…") {
		t.Fatalf("the warning is missing:\n%s", log.String())
	}
}

// The guardian gives up after the maximum number of retries: the error says
// the percentage, the RSS, the total and how many files were left pending.
func TestTheGuardianAbortsWhenTheMemoryNeverDrops(t *testing.T) {
	_, files, man := fixture(t)
	var waits []time.Duration
	log := &strings.Builder{}
	old := guardianMaxRetries
	guardianMaxRetries = 3
	t.Cleanup(func() { guardianMaxRetries = old })

	opts := Options{
		Collection: "c",
		Model:      "m",
		PauseAtPct: 90,
		RSSMB:      rssSequence(95),
		TotalRAMMB: totalGauge(100),
		Sleep:      noSleep(&waits),
		Log:        log,
	}
	_, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, opts)
	if err == nil {
		t.Fatal("the run should have been aborted")
	}
	if len(waits) != 3 {
		t.Fatalf("the guardian waited %d times, want 3", len(waits))
	}
	msg := err.Error()
	for _, want := range []string{"95%", "RSS", "archivo(s) sin procesar"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("the error does not mention %q: %s", want, msg)
		}
	}
	if !strings.Contains(msg, "2 archivo(s) sin procesar") {
		t.Fatalf("the error does not say how many files were left: %s", msg)
	}
}

// A measurement that fails must not block the run: the guardian says so
// once and the files are indexed anyway.
func TestTheGuardianDoesNotBlockWhenTheMemoryCannotBeMeasured(t *testing.T) {
	_, files, man := fixture(t)
	log := &strings.Builder{}
	opts := Options{
		Collection: "c",
		Model:      "m",
		PauseAtPct: 90,
		RSSMB:      func() (int, error) { return 0, errors.New("no /proc") },
		TotalRAMMB: totalGauge(100),
		Sleep:      func(time.Duration) { t.Fatal("the guardian should not sleep") },
		Log:        log,
	}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stats.Added != 2 {
		t.Fatalf("stats %+v", stats)
	}
	if n := strings.Count(log.String(), "no pude medir la memoria"); n != 1 {
		t.Fatalf("the warning went out %d times, want 1:\n%s", n, log.String())
	}
}

// A total that cannot be measured also does not block: the guardian says so
// once and the run continues.
func TestTheGuardianDoesNotBlockWhenTheTotalCannotBeMeasured(t *testing.T) {
	_, files, man := fixture(t)
	log := &strings.Builder{}
	opts := Options{
		Collection: "c",
		Model:      "m",
		PauseAtPct: 90,
		RSSMB:      rssSequence(95),
		TotalRAMMB: func() (int, error) { return 0, errors.New("no /proc/meminfo") },
		Sleep:      func(time.Duration) { t.Fatal("the guardian should not sleep") },
		Log:        log,
	}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stats.Added != 2 {
		t.Fatalf("stats %+v", stats)
	}
	if n := strings.Count(log.String(), "no pude medir la memoria"); n != 1 {
		t.Fatalf("the warning went out %d times, want 1:\n%s", n, log.String())
	}
}

// The real gauges fail with a message when /proc is not there.
func TestTheGaugesFailWhenTheFileIsNotThere(t *testing.T) {
	oldStatus, oldMeminfo := procSelfStatus, procMeminfo
	procSelfStatus = filepath.Join(t.TempDir(), "no-status")
	procMeminfo = filepath.Join(t.TempDir(), "no-meminfo")
	t.Cleanup(func() { procSelfStatus, procMeminfo = oldStatus, oldMeminfo })

	if _, err := rssMB(); err == nil {
		t.Fatal("a missing /proc/self/status should fail")
	}
	if _, err := totalRAMMB(); err == nil {
		t.Fatal("a missing /proc/meminfo should fail")
	}
}

// The warning of a failed measurement goes out only once, even when the
// guardian is asked again.
func TestTheWarningOfAFailedMeasurementGoesOutOnce(t *testing.T) {
	log := &strings.Builder{}
	g := newGuardian(Options{PauseAtPct: 90, Log: log})
	g.disable(errors.New("no /proc"))
	g.disable(errors.New("no /proc"))
	if n := strings.Count(log.String(), "no pude medir la memoria"); n != 1 {
		t.Fatalf("the warning went out %d times, want 1:\n%s", n, log.String())
	}
}

// The threshold of zero disables the guardian: the gauges are never read.
func TestTheGuardianIsOffWhenTheThresholdIsZero(t *testing.T) {
	_, files, man := fixture(t)
	opts := Options{
		Collection: "c",
		Model:      "m",
		PauseAtPct: 0,
		RSSMB:      func() (int, error) { t.Fatal("the gauge should not be read"); return 0, nil },
		TotalRAMMB: func() (int, error) { t.Fatal("the gauge should not be read"); return 0, nil },
	}
	stats, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if stats.Added != 2 {
		t.Fatalf("stats %+v", stats)
	}
}

// The real gauges read /proc: the RSS of the process is positive and the
// total RAM of the machine is bigger than a megabyte.
func TestTheRealGaugesReadTheMemoryOfTheMachine(t *testing.T) {
	rss, err := rssMB()
	if err != nil {
		t.Skipf("/proc/self/status is not readable here: %v", err)
	}
	if rss <= 0 {
		t.Fatalf("the RSS of this process is %d MB", rss)
	}
	total, err := totalRAMMB()
	if err != nil {
		t.Skipf("/proc/meminfo is not readable here: %v", err)
	}
	if total < 1024 {
		t.Fatalf("the total RAM is %d MB", total)
	}
	if pct := memoryPct(rss, total); pct < 0 || pct > 100 {
		t.Fatalf("the percentage is %d", pct)
	}
}

// The parsers read the two lines of /proc that matter and reject the rest.
func TestTheParsersReadTheLinesTheyNeed(t *testing.T) {
	rss, err := parseRSSMB("Name:\targos\nVmRSS:\t  123456 kB\nVmHWM:\t999 kB\n")
	if err != nil {
		t.Fatal(err)
	}
	if rss != 120 {
		t.Fatalf("the RSS is %d MB, want 120", rss)
	}
	if _, err := parseRSSMB("Name:\targos\n"); err == nil {
		t.Fatal("a status without VmRSS should fail")
	}
	if _, err := parseRSSMB("VmRSS:\n"); err == nil {
		t.Fatal("a VmRSS without a value should fail")
	}
	if _, err := parseRSSMB("VmRSS:\t abc kB\n"); err == nil {
		t.Fatal("a VmRSS that is not a number should fail")
	}

	total, err := parseMemTotal("MemTotal:       7806716 kB\nMemFree:        100 kB\n")
	if err != nil {
		t.Fatal(err)
	}
	if total != 7623 {
		t.Fatalf("the total RAM is %d MB, want 7623", total)
	}
	if _, err := parseMemTotal("MemFree: 100 kB\n"); err == nil {
		t.Fatal("a meminfo without MemTotal should fail")
	}
	if _, err := parseMemTotal("MemTotal:\n"); err == nil {
		t.Fatal("a MemTotal without a value should fail")
	}
	if _, err := parseMemTotal("MemTotal:\t abc kB\n"); err == nil {
		t.Fatal("a MemTotal that is not a number should fail")
	}
}

// The percentage is the share of the total RAM and an unknown total is 0.
func TestThePercentageIsTheShareOfTheTotal(t *testing.T) {
	if got := memoryPct(50, 100); got != 50 {
		t.Fatalf("50 of 100 is %d%%", got)
	}
	if got := memoryPct(95, 100); got != 95 {
		t.Fatalf("95 of 100 is %d%%", got)
	}
	if got := memoryPct(1, 0); got != 0 {
		t.Fatalf("an unknown total is %d%%", got)
	}
}

// The bytes are written in gigabytes with one decimal and a comma.
func TestTheBytesAreWrittenInGigabytes(t *testing.T) {
	if got := formatGB(7168); got != "7,0" {
		t.Fatalf("7168 MB is %q", got)
	}
	if got := formatGB(1536); got != "1,5" {
		t.Fatalf("1536 MB is %q", got)
	}
}

// The default of the maximum retries is 150: five minutes at two seconds.
func TestTheDefaultBudgetIsFiveMinutes(t *testing.T) {
	if guardianMaxRetries != 150 {
		t.Fatalf("the default is %d retries", guardianMaxRetries)
	}
	if guardianRetryDelay != 2*time.Second {
		t.Fatalf("the wait is %v", guardianRetryDelay)
	}
}

// The environment variable lowers the budget of the end-to-end run.
func TestTheEnvironmentVariableLowersTheBudget(t *testing.T) {
	t.Setenv("ARGOS_PAUSE_MAX_RETRIES", "7")
	if got := envInt("ARGOS_PAUSE_MAX_RETRIES", 150); got != 7 {
		t.Fatalf("the budget is %d", got)
	}
	t.Setenv("ARGOS_PAUSE_MAX_RETRIES", "no")
	if got := envInt("ARGOS_PAUSE_MAX_RETRIES", 150); got != 150 {
		t.Fatalf("a broken value gives %d", got)
	}
	t.Setenv("ARGOS_PAUSE_MAX_RETRIES", "-3")
	if got := envInt("ARGOS_PAUSE_MAX_RETRIES", 150); got != 150 {
		t.Fatalf("a negative value gives %d", got)
	}
	if got := envInt("ARGOS_PAUSE_NOT_SET", 150); got != 150 {
		t.Fatalf("the fallback is %d", got)
	}
}

// The guardian measures before each file and never in the middle of one.
func TestTheGuardianMeasuresBeforeEachFile(t *testing.T) {
	_, files, man := fixture(t)
	measures := 0
	opts := Options{
		Collection: "c",
		Model:      "m",
		PauseAtPct: 90,
		RSSMB: func() (int, error) {
			measures++
			return 50, nil
		},
		TotalRAMMB: totalGauge(100),
		Log:        &strings.Builder{},
	}
	if _, err := Run(context.Background(), files, parse.DefaultRegistry(), splitter(), &fakeEmbedder{dim: 4}, newFakeStore(), man, opts); err != nil {
		t.Fatalf("run: %v", err)
	}
	if measures != len(files) {
		t.Fatalf("the guardian measured %d times for %d files", measures, len(files))
	}
}

// The guardian writes to stderr when the run does not say where.
func TestTheGuardianWritesToStderrByDefault(t *testing.T) {
	g := newGuardian(Options{PauseAtPct: 90})
	if g.log != os.Stderr {
		t.Fatal("the guardian should write to stderr")
	}
	if g.rssMB == nil || g.totalMB == nil || g.sleep == nil {
		t.Fatal("the default gauges should be the real ones")
	}
}
