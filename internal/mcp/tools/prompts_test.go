package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestBuscarYCitarPromptIsListed: the prompt is published with its required
// argument.
func TestBuscarYCitarPromptIsListed(t *testing.T) {
	cs := newToolSession(t, Deps{})
	res, err := cs.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var found *mcp.Prompt
	for _, p := range res.Prompts {
		if p.Name == "buscar-y-citar" {
			found = p
		}
	}
	if found == nil {
		t.Fatalf("buscar-y-citar is not listed: %+v", res.Prompts)
	}
	required := map[string]bool{}
	optional := map[string]bool{}
	for _, a := range found.Arguments {
		if a.Required {
			required[a.Name] = true
		} else {
			optional[a.Name] = true
		}
	}
	if !required["tema"] {
		t.Fatalf("tema must be required: %+v", found.Arguments)
	}
	if !optional["db"] {
		t.Fatalf("db must be optional: %+v", found.Arguments)
	}
}

// TestBuscarYCitarBuildsGroundedInstructions: the text tells the model to
// search, cite path + heading and admit when there are no results.
func TestBuscarYCitarBuildsGroundedInstructions(t *testing.T) {
	cs := newToolSession(t, Deps{})
	res, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "buscar-y-citar",
		Arguments: map[string]string{"tema": "path traversal", "db": "knowledge"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(res.Messages))
	}
	txt, ok := res.Messages[0].Content.(*mcp.TextContent)
	if !ok {
		t.Fatalf("content %T, want text", res.Messages[0].Content)
	}
	for _, want := range []string{"path traversal", "knowledge", "search", "path", "heading", "no devuelve resultados"} {
		if !strings.Contains(txt.Text, want) {
			t.Fatalf("prompt text does not mention %q:\n%s", want, txt.Text)
		}
	}
}

// TestBuscarYCitarNeedsTema: the required argument is enforced by the server,
// not just advertised in the schema.
func TestBuscarYCitarNeedsTema(t *testing.T) {
	cs := newToolSession(t, Deps{})
	if _, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "buscar-y-citar"}); err == nil {
		t.Fatal("expected an error without tema")
	}
	if _, err := cs.GetPrompt(context.Background(), &mcp.GetPromptParams{
		Name:      "buscar-y-citar",
		Arguments: map[string]string{"tema": "   "},
	}); err == nil {
		t.Fatal("expected an error with a blank tema")
	}
}
