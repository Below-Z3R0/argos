package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
)

// goldenPath is the snapshot of the catalog.
const goldenPath = "testdata/tools_list.golden.json"

// goldenSchemaGrowth is how much the schema may grow before the test fails.
// A tool that entra sin revisar su costo rompe el snapshot.
const goldenSchemaGrowth = 1.20

// golden is the snapshot of the catalog: the names, the annotations and the
// size of the schema.
type golden struct {
	Tools       []goldenTool `json:"tools"`
	SchemaBytes int          `json:"schema_bytes"`
}

// goldenTool is one tool of the snapshot.
type goldenTool struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	ReadOnly    bool   `json:"readOnly"`
	Destructive bool   `json:"destructive"`
	Idempotent  bool   `json:"idempotent"`
	OpenWorld   bool   `json:"openWorld"`
}

// catalog returns the published catalog and the size of its schema.
func catalog(t *testing.T) (*golden, int) {
	t.Helper()
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})
	ctx := contextWithTimeout(t)
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	raw, err := json.Marshal(list.Tools)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	out := &golden{}
	for _, tool := range list.Tools {
		entry := goldenTool{Name: tool.Name}
		if tool.Annotations != nil {
			entry.Title = tool.Annotations.Title
			entry.ReadOnly = tool.Annotations.ReadOnlyHint
			entry.Idempotent = tool.Annotations.IdempotentHint
			if tool.Annotations.DestructiveHint != nil {
				entry.Destructive = *tool.Annotations.DestructiveHint
			}
			if tool.Annotations.OpenWorldHint != nil {
				entry.OpenWorld = *tool.Annotations.OpenWorldHint
			}
		}
		out.Tools = append(out.Tools, entry)
	}
	return out, len(raw)
}

// contextWithTimeout is the deadline of the catalog calls.
func contextWithTimeout(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return c
}

// TestToolsListMatchesTheGolden pins the catalog: the names and the
// annotations of cada tool.
//
// A tool that enters without review changes the file and fails the test: that
// is the point of the snapshot.
func TestToolsListMatchesTheGolden(t *testing.T) {
	current, bytes := catalog(t)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		writeGolden(t, current, bytes)
		return
	}
	want := readGolden(t)
	if len(current.Tools) != len(want.Tools) {
		t.Fatalf("the catalog has %d tools, the golden has %d", len(current.Tools), len(want.Tools))
	}
	for i, tool := range current.Tools {
		if tool != want.Tools[i] {
			t.Fatalf("the tool %q changed:\n got %+v\nwant %+v", tool.Name, tool, want.Tools[i])
		}
	}
}

// TestTheSchemaDoesNotGrowWithoutReview checks the budget of the catalog: the
// schema may not grow more than 20% without the golden being updated.
func TestTheSchemaDoesNotGrowWithoutReview(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		t.Skip("the golden is being written")
	}
	want := readGolden(t)
	_, bytes := catalog(t)
	limit := int(float64(want.SchemaBytes) * goldenSchemaGrowth)
	if bytes > limit {
		t.Fatalf("the schema is %d bytes, the golden allows %d (%d + %d%%): a tool entered without review",
			bytes, limit, want.SchemaBytes, int((goldenSchemaGrowth-1)*100))
	}
}

// readGolden loads the snapshot.
func readGolden(t *testing.T) golden {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(goldenPath))
	if err != nil {
		t.Fatalf("read golden: %v (run the test with UPDATE_GOLDEN=1 to write it)", err)
	}
	var out golden
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	return out
}

// writeGolden saves the snapshot.
func writeGolden(t *testing.T, g *golden, bytes int) {
	t.Helper()
	g.SchemaBytes = bytes
	raw, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(goldenPath, append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("write golden: %v", err)
	}
	t.Logf("the golden was written: %d tools, %d bytes", len(g.Tools), bytes)
}
