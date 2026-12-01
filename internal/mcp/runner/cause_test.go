package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRunTimesOutWithoutASignal: el deadline del runner marca TimedOut y deja
// Canceled en false; la señal de la muerte interna no se reporta.
func TestRunTimesOutWithoutASignal(t *testing.T) {
	res, err := New(fakeBin(t, "exec sleep 5"), 150*time.Millisecond, 1024).Run(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || res.Canceled {
		t.Fatalf("timed_out=%v canceled=%v, want true/false", res.TimedOut, res.Canceled)
	}
	if res.Signal != "" {
		t.Fatalf("signal = %q, want empty (the kill was ours)", res.Signal)
	}
	if res.ExitCode != -1 {
		t.Fatalf("exit = %d, want -1", res.ExitCode)
	}
}

// TestRunCanceledIsNotATimeout: cancelar el contexto marca Canceled y no
// TimedOut, aunque el proceso muera con la misma señal que en el timeout.
func TestRunCanceledIsNotATimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	res, err := New(fakeBin(t, "exec sleep 5"), 10*time.Second, 1024).Run(ctx, "index")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Canceled || res.TimedOut {
		t.Fatalf("canceled=%v timed_out=%v, want true/false", res.Canceled, res.TimedOut)
	}
	if res.Signal != "" {
		t.Fatalf("signal = %q, want empty (the kill was ours)", res.Signal)
	}
	if res.ExitCode != -1 {
		t.Fatalf("exit = %d, want -1", res.ExitCode)
	}
}

// TestRunReportsAnExternalSignal: un SIGKILL que no viene del contexto deja
// el número de la señal en Signal y no se confunde con un timeout ni con una
// cancelación.
func TestRunReportsAnExternalSignal(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	bin := fakeBin(t, fmt.Sprintf("echo $$ > %s\nexec sleep 5", pidFile))
	done := make(chan struct{})
	var res Result
	var err error
	go func() {
		res, err = New(bin, 10*time.Second, 1024).Run(context.Background(), "index")
		close(done)
	}()

	var pid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, rerr := os.ReadFile(pidFile)
		if rerr == nil && len(data) > 1 {
			fmt.Sscanf(string(data), "%d", &pid)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the child never wrote its pid")
	}
	time.Sleep(100 * time.Millisecond)
	proc, perr := os.FindProcess(pid)
	if perr != nil {
		t.Fatal(perr)
	}
	if kerr := proc.Kill(); kerr != nil {
		t.Fatalf("kill: %v", kerr)
	}
	<-done

	if err != nil {
		t.Fatal(err)
	}
	if res.Canceled || res.TimedOut {
		t.Fatalf("canceled=%v timed_out=%v, want false/false", res.Canceled, res.TimedOut)
	}
	if res.Signal != "9" {
		t.Fatalf("signal = %q, want \"9\" (SIGKILL)", res.Signal)
	}
	if res.ExitCode != -1 {
		t.Fatalf("exit = %d, want -1", res.ExitCode)
	}
}
