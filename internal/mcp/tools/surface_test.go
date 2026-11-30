package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
)

// namesOf returns the names of the tools a server publishes.
func namesOf(t *testing.T, groups Groups) []string {
	t.Helper()
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Groups: groups})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	out := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		out = append(out, tool.Name)
	}
	return out
}

// TestAllGroupsPublishEveryTool checks the default surface: 13 tools.
func TestAllGroupsPublishEveryTool(t *testing.T) {
	names := namesOf(t, AllGroups())
	if len(names) != 13 {
		t.Fatalf("%d tools, want 13: %v", len(names), names)
	}
	want := []string{
		"search", "service_status", "job_status", "job_list", "job_cancel",
		"db", "config", "models", "snapshot", "index", "eval", "doctor", "paths",
	}
	for _, name := range want {
		found := false
		for _, got := range names {
			if got == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("the tool %q is missing: %v", name, names)
		}
	}
}

// TestTheRemoteProfilePublishesFiveTools checks the surface that a remote
// client pays for: search, status and the jobs.
func TestTheRemoteProfilePublishesFiveTools(t *testing.T) {
	groups, err := ParseGroups("search,status,jobs")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	names := namesOf(t, groups)
	want := []string{"search", "service_status", "job_status", "job_list", "job_cancel"}
	if len(names) != len(want) {
		t.Fatalf("%d tools, want %d: %v", len(names), len(want), names)
	}
	for _, name := range want {
		found := false
		for _, got := range names {
			if got == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("the tool %q is missing: %v", name, names)
		}
	}
}

// TestNilGroupsMeansEverything checks that the zero value of Deps keeps
// publishing the whole surface.
func TestNilGroupsMeansEverything(t *testing.T) {
	if len(namesOf(t, nil)) != 13 {
		t.Fatalf("a nil Groups must publish every tool")
	}
}

// TestParseGroupsRejectsAnUnknownFamily checks that a typo does not silently
// publish less than what was asked.
func TestParseGroupsRejectsAnUnknownFamily(t *testing.T) {
	_, err := ParseGroups("search,busqueda")
	if err == nil {
		t.Fatal("an unknown family must fail")
	}
	if !strings.Contains(err.Error(), "busqueda") {
		t.Fatalf("the error does not name the family: %v", err)
	}
}

// TestParseGroupsRejectsAnEmptySpec checks that an empty flag fails instead of
// publishing nothing.
func TestParseGroupsRejectsAnEmptySpec(t *testing.T) {
	if _, err := ParseGroups(""); err == nil {
		t.Fatal("an empty spec must fail")
	}
}

// TestParseGroupsAllIsEveryFamily checks the "all" alias.
func TestParseGroupsAllIsEveryFamily(t *testing.T) {
	groups, err := ParseGroups("all")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(groups) != len(allGroups) {
		t.Fatalf("%d families, want %d", len(groups), len(allGroups))
	}
}

// TestTheCollapsedToolsCarryTheirAction checks that the CRUD families became
// one tool each with an action.
func TestTheCollapsedToolsCarryTheirAction(t *testing.T) {
	groups, err := ParseGroups("db,config,models,snapshot")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	names := namesOf(t, groups)
	if len(names) != 4 {
		t.Fatalf("%d tools, want 4: %v", len(names), names)
	}
	for _, name := range names {
		switch name {
		case "db", "config", "models", "snapshot":
		default:
			t.Fatalf("unexpected tool %q", name)
		}
	}
}

// TestTheActionEnumIsInTheSchema checks that the client sees the actions it
// can call.
func TestTheActionEnumIsInTheSchema(t *testing.T) {
	r := runner.New(fakeArgosctl(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	for _, tool := range list.Tools {
		if tool.Name != "db" {
			continue
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("the input schema of db is not an object: %#v", tool.InputSchema)
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("the schema of db has no properties: %#v", schema)
		}
		action, ok := props["action"].(map[string]any)
		if !ok {
			t.Fatalf("the schema of db has no action: %#v", props)
		}
		desc, _ := action["description"].(string)
		if !strings.Contains(desc, "list") || !strings.Contains(desc, "rm") {
			t.Fatalf("the action does not list the actions: %q", desc)
		}
		return
	}
	t.Fatal("the db tool is not published")
}
