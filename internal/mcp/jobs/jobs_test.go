package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/mcp/runner"
)

func fakeRunner(t *testing.T) *runner.Runner {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake")
	script := "#!/bin/sh\nsleep 0.2\necho \"hecho: $@\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// Ver el comentario de advBin: ETXTBSY sobre un script recién escrito.
	time.Sleep(20 * time.Millisecond)
	return runner.New(bin, 10*time.Second, 1<<20)
}

func TestStartAndPoll(t *testing.T) {
	m := New(fakeRunner(t), 5)
	job, err := m.Start(context.Background(), "index", "--db", "knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if job.ID == "" || job.Done {
		t.Fatalf("job %+v", job)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := m.Get(job.ID)
		if !ok {
			t.Fatal("job disappeared")
		}
		if got.Done {
			if !strings.Contains(got.Output, "index --db knowledge") {
				t.Fatalf("output %q", got.Output)
			}
			if got.ExitCode != 0 {
				t.Fatalf("exit %d", got.ExitCode)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job never finished")
}

func TestListAndEviction(t *testing.T) {
	m := New(fakeRunner(t), 2)
	for i := 0; i < 3; i++ {
		if _, err := m.Start(context.Background(), "doctor"); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(600 * time.Millisecond)
	list := m.List()
	if len(list) > 2 {
		t.Fatalf("eviction failed: %d jobs", len(list))
	}
	if len(list) == 0 || !list[0].Done {
		t.Fatalf("list %+v", list)
	}
}

func TestCancelRunningJob(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "slow")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 5\necho done\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := New(runner.New(bin, 10*time.Second, 1<<20), 2)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Cancel(job.ID) {
		t.Fatal("Cancel returned false for a running job")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := m.Get(job.ID)
		if ok && got.Done {
			if !got.Canceled {
				t.Fatalf("job finished without the canceled flag: %+v", got)
			}
			if m.Cancel(job.ID) {
				t.Fatal("Cancel returned true for a finished job")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("canceled job never finished")
}

func TestUnknownJob(t *testing.T) {
	m := New(fakeRunner(t), 2)
	if _, ok := m.Get("nope"); ok {
		t.Fatal("unexpected job")
	}
}

func TestGetWindowPaginatesOutput(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "long")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '0123456789'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := New(runner.New(bin, 10*time.Second, 1<<20), 2)
	job, err := m.Start(context.Background(), "doctor")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := m.GetWindow(job.ID, 0, 0)
		if ok && got.Done {
			if got.TotalBytes != 10 {
				t.Fatalf("total bytes %d", got.TotalBytes)
			}
			if got.Output != "0123456789" {
				t.Fatalf("output %q", got.Output)
			}
			if got.More {
				t.Fatal("unexpected more flag on the full window")
			}
			half, ok := m.GetWindow(job.ID, 0, 4)
			if !ok {
				t.Fatal("window not found")
			}
			if half.Output != "0123" || half.TotalBytes != 10 || !half.More {
				t.Fatalf("half window %+v", half)
			}
			tail, _ := m.GetWindow(job.ID, 4, 100)
			if tail.Output != "456789" || tail.More {
				t.Fatalf("tail window %+v", tail)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job never finished")
}

func TestGetWindowClampsOffsetAndLimit(t *testing.T) {
	m := New(fakeRunner(t), 2)
	job, err := m.Start(context.Background(), "doctor")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.GetWindow("nope", 0, 0); ok {
		t.Fatal("unexpected window")
	}
	// A negative offset clamps to the start and a negative limit falls back to
	// the default window; neither may panic.
	got, ok := m.GetWindow(job.ID, -5, -1)
	if !ok {
		t.Fatal("window not found")
	}
	if got.Offset != 0 {
		t.Fatalf("offset %d", got.Offset)
	}
}
