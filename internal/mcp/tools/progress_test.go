package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
)

// progressSession wires the tools to a client that records the progress
// notifications it receives.
func progressSession(t *testing.T, d Deps) (*mcp.ClientSession, func() []string) {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	Register(srv, d)
	ctx := context.Background()
	clientT, serverT := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, serverT, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	var mu sync.Mutex
	var seen []string
	client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "0"},
		&mcp.ClientOptions{
			ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
				mu.Lock()
				seen = append(seen, req.Params.Message)
				mu.Unlock()
			},
		})
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		cs.Close()
		ss.Close()
	})
	return cs, func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, len(seen))
		copy(out, seen)
		return out
	}
}

// TestIndexWithWaitSendsProgressNotifications checks the progress path: a
// client that asks for progress gets notifications while the job runs.
func TestIndexWithWaitSendsProgressNotifications(t *testing.T) {
	old := progressInterval
	progressInterval = 200 * time.Millisecond
	defer func() { progressInterval = old }()
	bin := writeFake(t, "#!/bin/sh\nsleep 12\necho indexado\n")
	r := runner.New(bin, 30*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs, seen := progressSession(t, Deps{Runner: r, Jobs: mgr})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	params := &mcp.CallToolParams{
		Name:      "index",
		Arguments: map[string]any{"wait": true},
	}
	params.SetProgressToken("tok-1")
	go func() {
		// The call is canceled at the end of the test: its error is not a
		// failure of the server.
		_, _ = cs.CallTool(ctx, params)
	}()

	// The notification goes out every 10 s; wait for the first one.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if len(seen()) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := seen()
	if len(got) == 0 {
		t.Fatal("the client received no progress notification")
	}
	if !strings.Contains(got[0], "en curso") {
		t.Fatalf("the notification says nothing about the job: %q", got[0])
	}
	cancel()
}

// TestIndexWithWaitReturnsTheFinishedJob checks that waiting returns the
// state of the job, not the state of the moment it started.
func TestIndexWithWaitReturnsTheFinishedJob(t *testing.T) {
	bin := writeFake(t, "#!/bin/sh\necho indexado\n")
	r := runner.New(bin, 60*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs, _ := progressSession(t, Deps{Runner: r, Jobs: mgr})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "index",
		Arguments: map[string]any{"wait": true},
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if res.IsError {
		t.Fatalf("the call failed: %q", contentText(res))
	}
	out, ok := res.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("no structured content: %#v", res.StructuredContent)
	}
	if out["done"] != true {
		t.Fatalf("the job is not done: %#v", out)
	}
}

// TestIndexWithoutWaitReturnsImmediately checks that the default keeps the
// old behavior: the job id comes back at once.
func TestIndexWithoutWaitReturnsImmediately(t *testing.T) {
	bin := writeFake(t, "#!/bin/sh\nsleep 15\n")
	r := runner.New(bin, 30*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs, _ := progressSession(t, Deps{Runner: r, Jobs: mgr})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "index"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the call waited for the job")
	}
	if res.IsError {
		t.Fatalf("the call failed: %q", contentText(res))
	}
}

// TestCancellingTheCallCancelsTheJob checks the mapping of
// notifications/cancelled: the client cancels the call and the job stops.
func TestCancellingTheCallCancelsTheJob(t *testing.T) {
	bin := writeFake(t, "#!/bin/sh\nsleep 20\n")
	r := runner.New(bin, 30*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs, _ := progressSession(t, Deps{Runner: r, Jobs: mgr})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      "index",
			Arguments: map[string]any{"wait": true},
		})
	}()
	// The client goes away while the job runs.
	time.Sleep(500 * time.Millisecond)
	cs.Close()

	// The job must not survive the cancel.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		for _, job := range mgr.List() {
			if job.Done {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, job := range mgr.List() {
		if !job.Done {
			t.Fatalf("the job %s is still running after the cancel", job.ID)
		}
	}
	t.Fatal("the job did not stop")
}
