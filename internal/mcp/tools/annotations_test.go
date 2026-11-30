package tools

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
)

// listToolsOverMCP registers the tools in a server and asks a client for the
// catalog, the way a real MCP client sees it.
func listToolsOverMCP(t *testing.T) []*mcp.Tool {
	t.Helper()
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	return list.Tools
}

// TestEveryToolHasAnnotations checks that no tool ships without annotations:
// the four hints are what let a client tell a read from a destructive write.
func TestEveryToolHasAnnotations(t *testing.T) {
	for _, tool := range listToolsOverMCP(t) {
		if tool.Annotations == nil {
			t.Fatalf("tool %q has no annotations", tool.Name)
		}
		if tool.Annotations.Title == "" {
			t.Fatalf("tool %q has no annotation title", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint && tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint {
			t.Fatalf("tool %q is read-only and destructive at the same time", tool.Name)
		}
		if tool.Annotations.OpenWorldHint == nil {
			t.Fatalf("tool %q does not declare openWorldHint", tool.Name)
		}
	}
}

// TestReadOnlyToolsAreMarkedAsSuch pins the read-only set: a client that
// auto-approves reads must not be asked to approve one of these.
func TestReadOnlyToolsAreMarkedAsSuch(t *testing.T) {
	reads := []string{
		"search", "service_status", "db_list", "db_info", "models_catalog",
		"job_status", "job_list", "doctor", "paths", "config_get",
		"snapshot_list", "eval",
	}
	byName := toolMap(t)
	for _, name := range reads {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("tool %q is not registered", name)
		}
		if !tool.Annotations.ReadOnlyHint {
			t.Fatalf("tool %q must be read-only", name)
		}
		if tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
			t.Fatalf("tool %q must declare openWorldHint=false", name)
		}
	}
}

// TestWriteToolsAreNotMarkedAsReadOnly is the other half: the writes must not
// look like reads, or a client would auto-approve them.
func TestWriteToolsAreNotMarkedAsReadOnly(t *testing.T) {
	writes := []string{
		"db_create", "db_rm", "config_set", "models_install", "models_use",
		"models_load", "models_unload", "index", "snapshot_create",
		"snapshot_delete", "snapshot_restore", "job_cancel",
	}
	byName := toolMap(t)
	for _, name := range writes {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("tool %q is not registered", name)
		}
		if tool.Annotations.ReadOnlyHint {
			t.Fatalf("tool %q writes and must not be read-only", name)
		}
	}
}

// TestDestructiveToolsAreMarked pins the four tools that destroy data: a
// client asks the user before calling them.
func TestDestructiveToolsAreMarked(t *testing.T) {
	destructive := []string{"db_rm", "snapshot_delete", "snapshot_restore", "config_set"}
	byName := toolMap(t)
	for _, name := range destructive {
		tool := byName[name]
		if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
			t.Fatalf("tool %q must declare destructiveHint=true", name)
		}
	}
	for name, tool := range byName {
		if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
			continue
		}
		found := false
		for _, want := range destructive {
			if want == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("tool %q declares destructiveHint but is not in the destructive set", name)
		}
	}
}

// TestIdempotentToolsAreMarked pins the tools that can be called twice with
// the same effect.
func TestIdempotentToolsAreMarked(t *testing.T) {
	idempotent := []string{"models_load", "config_get", "config_set", "job_cancel"}
	byName := toolMap(t)
	for _, name := range idempotent {
		if !byName[name].Annotations.IdempotentHint {
			t.Fatalf("tool %q must declare idempotentHint=true", name)
		}
	}
}

// toolMap indexes the catalog by tool name.
func toolMap(t *testing.T) map[string]*mcp.Tool {
	t.Helper()
	out := map[string]*mcp.Tool{}
	for _, tool := range listToolsOverMCP(t) {
		out[tool.Name] = tool
	}
	return out
}
