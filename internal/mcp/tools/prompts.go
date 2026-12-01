package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// buscarYCitarPrompt is the name of the prompt that turns a topic into a
// grounded, cited answer over the vault.
const buscarYCitarPrompt = "buscar-y-citar"

// buildBuscarYCitar builds the prompt messages for a topic.
//
// The text is the contract with the model: search first, cite path + heading,
// and say when there is nothing instead of inventing it.
func buildBuscarYCitar(args map[string]string) (*mcp.GetPromptResult, error) {
	tema := strings.TrimSpace(args["tema"])
	if tema == "" {
		return nil, fmt.Errorf("falta el argumento requerido %q", "tema")
	}
	where := ""
	if db := strings.TrimSpace(args["db"]); db != "" {
		where = fmt.Sprintf(" en la base %q (db=%q)", db, db)
	}
	text := fmt.Sprintf(`Buscá en el vault de Argos sobre: %s

Usá la tool search%s para encontrar los pasajes. Después respondé con estas reglas:

1. Citá cada afirmación con el path del pasaje y, si existe, su heading (path#heading).
2. Usá sólo lo que devuelvan los pasajes: no inventes citas, paths ni headings.
3. Si search no devuelve resultados, decilo explícitamente y no completes con conocimiento propio.
4. Si los pasajes no alcanzan para responder, decí qué falta en lugar de suponer.`, tema, where)
	return &mcp.GetPromptResult{
		Description: "Busca en el vault y responde citando path y heading.",
		Messages: []*mcp.PromptMessage{{
			Role:    mcp.Role("user"),
			Content: &mcp.TextContent{Text: text},
		}},
	}, nil
}

// addBuscarYCitar registers the prompt that searches and cites.
func addBuscarYCitar(s *mcp.Server) {
	s.AddPrompt(&mcp.Prompt{
		Name:        buscarYCitarPrompt,
		Title:       "Buscar y citar",
		Description: "Busca un tema en el vault y responde citando path y heading.",
		Arguments: []*mcp.PromptArgument{
			{Name: "tema", Description: "tema a buscar y citar", Required: true},
			{Name: "db", Description: "base a consultar (opcional)"},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return buildBuscarYCitar(req.Params.Arguments)
	})
}
