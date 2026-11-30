package tools

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Below-Z3R0/argos/internal/runtime"
)

// addTool registers a tool and counts its calls.
//
// The metric carries the name of the tool and how the call ended: con el
// nombre de la tool y el resultado, se sabe qué se usa y qué falla, sin
// inferirlo del texto.
func addTool[I any](s *mcp.Server, d Deps, name string, t *mcp.Tool,
	h func(context.Context, *mcp.CallToolRequest, I) (*mcp.CallToolResult, any, error)) {
	mcp.AddTool(s, t, func(ctx context.Context, req *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		res, out, err := h(ctx, req, in)
		d.count(name, res, err)
		log.Printf("mcp: tool=%s request_id=%s status=%s", name, requestID(req), statusOf(res, err))
		return res, out, err
	})
}

// requestID returns the id of the request that the HTTP layer put in the
// headers, or an empty string when the call did not come from HTTP.
func requestID(req *mcp.CallToolRequest) string {
	if req == nil || req.Extra == nil {
		return ""
	}
	return req.Extra.Header.Get("X-Request-Id")
}

// statusOf says how a call ended.
func statusOf(res *mcp.CallToolResult, err error) string {
	if err != nil || (res != nil && res.IsError) {
		return "error"
	}
	return "ok"
}

// count counts one call of a tool.
func (d Deps) count(name string, res *mcp.CallToolResult, err error) {
	if d.Metrics == nil {
		return
	}
	d.Metrics.Inc("argos_mcp_calls_total", runtime.Labels{"tool": name, "status": statusOf(res, err)})
}

// addVaultResource registers the read-only vault://doc/{+path} template.
//
// The handler delegates to readVaultDoc, which owns every defense; the MCP
// layer only wraps the text and the MIME type.
func addVaultResource(s *mcp.Server, d Deps) {
	s.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: vaultDocTemplate,
		Name:        "vault-doc",
		Title:       "Documento del vault",
		Description: "Lee un .md o .txt del vault por ruta relativa (máximo 1 MiB).",
		MIMEType:    "text/markdown",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		text, mime, err := d.readVaultDoc(req.Params.URI)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
			URI: req.Params.URI, MIMEType: mime, Text: text,
		}}}, nil
	})
}

// heavyJobSlot takes the one heavy job slot of the caller.
//
// One index or eval at a time per token: el resto recibe 429. La ranura se
// libera cuando el job termina, no cuando la tool vuelve: sin `wait` la
// llamada se va enseguida y el job sigue.
func (d Deps) heavyJobSlot(req *mcp.CallToolRequest, jobID string) error {
	key := ""
	if req != nil && req.Extra != nil {
		if id, ok := d.Auth.Authorize(req.Extra.Header); ok {
			key = id.Key
		}
	}
	if !d.Auth.Acquire(key) {
		return fmt.Errorf("429: ya hay un index o un eval corriendo para este token")
	}
	go func() {
		if d.Jobs == nil {
			d.Auth.Release(key)
			return
		}
		for {
			job, ok := d.Jobs.Get(jobID)
			if !ok || job.Done {
				d.Auth.Release(key)
				return
			}
			time.Sleep(time.Second)
		}
	}()
	return nil
}
