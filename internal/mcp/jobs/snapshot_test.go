package jobs

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

// TestStartReturnsASnapshotNotTheLiveJob covers the race: the goroutine that
// runs the command keeps writing to the job, so the pointer Start returns must
// not be the one the manager mutates.
func TestStartReturnsASnapshotNotTheLiveJob(t *testing.T) {
	m := advManager(t, "sleep 0.05\necho listo\n", 5)

	job, err := m.Start(context.Background(), "echo", "hola")
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	// Marshaling the returned job while the job runs is what used to race.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if _, err := json.Marshal(job); err != nil {
				t.Errorf("marshal: %v", err)
				return
			}
		}
	}()
	waitDone(t, m, job.ID)
	wg.Wait()
}

// TestStartSnapshotDoesNotChangeWhileTheJobRuns checks that the snapshot is
// frozen at start: the fields that only exist at the end stay empty.
func TestStartSnapshotDoesNotChangeWhileTheJobRuns(t *testing.T) {
	m := advManager(t, "sleep 0.05\necho listo\n", 5)

	job, err := m.Start(context.Background(), "echo", "hola")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if job.Done {
		t.Fatal("a job that just started is not done")
	}
	if job.ID == "" {
		t.Fatal("the job has no id")
	}

	waitDone(t, m, job.ID)

	live, _ := m.Get(job.ID)
	if !live.Done {
		t.Fatal("the job did not finish")
	}
	if job.Done {
		t.Fatal("the snapshot must not follow the live job")
	}
}

// TestGetReturnsACopy checks that the accessor hands out a copy too: a caller
// that mutates what it got must not corrupt the manager's state.
func TestGetReturnsACopy(t *testing.T) {
	m := advManager(t, "echo listo\n", 5)
	job, err := m.Start(context.Background(), "echo", "hola")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitDone(t, m, job.ID)

	live, ok := m.Get(job.ID)
	if !ok {
		t.Fatal("job not found")
	}
	live.Output = "cambiado"

	after, _ := m.Get(job.ID)
	if after.Output == "cambiado" {
		t.Fatal("Get must return a copy, not the live job")
	}
}
