package tools

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
)

// The response budget: how much a read is allowed to cost the agent.
//
// The tools/list schema is not the only context an agent pays: the answer of
// a read is. A search that returns 20 passages of 2000 characters each is
// 40 000 characters the model has to read before it can answer.
const (
	// searchKDefault is how many hits a search returns when the client
	// does not ask for a number.
	searchKDefault = 5
	// searchKMax is the most hits a client may ask for.
	searchKMax = 20
	// snippetMaxChars is the most characters of the text of one hit.
	snippetMaxChars = 400
)

// SearchOutput is the structured payload of the search tool.
type SearchOutput struct {
	Query      string `json:"query,omitempty"`
	DB         string `json:"db,omitempty"`
	Collection string `json:"collection,omitempty"`
	Model      string `json:"model,omitempty"`
	Mode       string `json:"mode,omitempty"`
	ElapsedMS  int64  `json:"elapsed_ms,omitempty"`
	// Total is how many hits the source had, before the budget cut them.
	Total int `json:"total,omitempty"`
	// Truncated is true when the budget cut hits or a snippet.
	Truncated bool        `json:"truncated,omitempty"`
	Hits      []SearchHit `json:"hits,omitempty"`
	Warnings  []string    `json:"warnings,omitempty"`
	// Warning says why there is no structure: the payload was not JSON.
	Warning string `json:"warning,omitempty"`
}

// SearchHit is one result, with its text already cut to the budget.
type SearchHit struct {
	DB      string  `json:"db,omitempty"`
	Path    string  `json:"path"`
	Heading string  `json:"heading,omitempty"`
	Score   float64 `json:"score"`
	// Snippet is the text of the hit, cut to the budget.
	Snippet string `json:"snippet"`
	// Truncated is true when the snippet lost its tail.
	Truncated  bool `json:"truncated,omitempty"`
	Tokens     int  `json:"tokens,omitempty"`
	ChunkIndex int  `json:"chunk_index,omitempty"`
}

// DBOutput is the structured payload of the db tool.
type DBOutput struct {
	Action string   `json:"action,omitempty"`
	DBs    []DBMeta `json:"dbs,omitempty"`
	DB     *DBMeta  `json:"db,omitempty"`
	// Warning says why there is no structure: the CLI output was not the
	// table this parser knows.
	Warning string `json:"warning,omitempty"`
}

// DBMeta is one base: what the CLI prints in its table and in its detail.
type DBMeta struct {
	Name       string `json:"name"`
	Model      string `json:"model,omitempty"`
	Dims       int    `json:"dims,omitempty"`
	Collection string `json:"collection,omitempty"`
	Source     string `json:"source,omitempty"`
	Created    string `json:"created,omitempty"`
	Files      int    `json:"files,omitempty"`
	Chunks     int    `json:"chunks,omitempty"`
	Quant      string `json:"quantization,omitempty"`
}

// JobOutput is the structured payload of the job_status tool.
type JobOutput struct {
	ID         string `json:"id"`
	Command    string `json:"command,omitempty"`
	Done       bool   `json:"done"`
	Canceled   bool   `json:"canceled,omitempty"`
	ExitCode   int    `json:"exit_code"`
	Started    string `json:"started,omitempty"`
	Finished   string `json:"finished,omitempty"`
	Output     string `json:"output,omitempty"`
	Error      string `json:"error,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	TotalBytes int    `json:"total_bytes,omitempty"`
	More       bool   `json:"more,omitempty"`
}

// jobOutput turns a job into the structured payload of job_status.
func jobOutput(job jobs.Job) JobOutput {
	out := JobOutput{
		ID:         job.ID,
		Command:    job.Command,
		Done:       job.Done,
		Canceled:   job.Canceled,
		ExitCode:   job.ExitCode,
		Output:     job.Output,
		Error:      job.Error,
		Offset:     job.Offset,
		Limit:      job.Limit,
		TotalBytes: job.TotalBytes,
		More:       job.More,
	}
	if !job.Started.IsZero() {
		out.Started = job.Started.Format(time.RFC3339)
	}
	if !job.Finished.IsZero() {
		out.Finished = job.Finished.Format(time.RFC3339)
	}
	return out
}

// searchWire is the JSON that argosd (and the CLI with --json) return.
type searchWire struct {
	Query      string          `json:"query"`
	DB         string          `json:"db"`
	Collection string          `json:"collection"`
	Model      string          `json:"model"`
	Mode       string          `json:"mode"`
	ElapsedMS  int64           `json:"elapsed_ms"`
	Hits       []searchHitWire `json:"hits"`
	Warnings   []string        `json:"warnings"`
}

// searchHitWire is one hit as it comes from the source.
type searchHitWire struct {
	DB         string  `json:"db"`
	Path       string  `json:"path"`
	Heading    string  `json:"heading"`
	Text       string  `json:"text"`
	Score      float64 `json:"score"`
	Tokens     int     `json:"tokens"`
	ChunkIndex int     `json:"chunk_index"`
}

// buildSearchOutput decodes the raw JSON of a search and applies the budget.
//
// A payload that does not parse comes back as a warning and nothing else:
// inventing a structure the source did not send is worse than saying nothing.
func buildSearchOutput(raw string, k int) SearchOutput {
	var wire searchWire
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		return SearchOutput{Warning: "la respuesta no es JSON válido: " + err.Error()}
	}
	limit := k
	if limit <= 0 {
		limit = searchKDefault
	}
	out := SearchOutput{
		Query:      wire.Query,
		DB:         wire.DB,
		Collection: wire.Collection,
		Model:      wire.Model,
		Mode:       wire.Mode,
		ElapsedMS:  wire.ElapsedMS,
		Total:      len(wire.Hits),
		Warnings:   wire.Warnings,
	}
	for i, hit := range wire.Hits {
		if i >= limit {
			out.Truncated = true
			break
		}
		snippet, cut := cutSnippet(hit.Text)
		if cut {
			out.Truncated = true
		}
		out.Hits = append(out.Hits, SearchHit{
			DB:         hit.DB,
			Path:       hit.Path,
			Heading:    hit.Heading,
			Score:      hit.Score,
			Snippet:    snippet,
			Truncated:  cut,
			Tokens:     hit.Tokens,
			ChunkIndex: hit.ChunkIndex,
		})
	}
	return out
}

// cutSnippet cuts the text to the budget. The cut is on a rune boundary: a
// broken rune in the middle of a passage is garbage for the model.
func cutSnippet(s string) (string, bool) {
	runes := []rune(s)
	if len(runes) <= snippetMaxChars {
		return s, false
	}
	return string(runes[:snippetMaxChars]), true
}

// dbListHeader is the header that `argosctl db list` prints.
var dbListHeader = []string{"NOMBRE", "MODELO", "DIMS", "COLECCIÓN", "ORIGEN"}

// parseDBList reads the table that `argosctl db list` prints.
//
// The table is aligned with spaces, so the columns are split on runs of two
// or more spaces. A row that does not have the five columns makes the whole
// parse fail: a half table is worse than none.
func parseDBList(raw string) ([]DBMeta, error) {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return []DBMeta{}, nil
	}
	// The CLI says so when there is nothing to list.
	if strings.HasPrefix(lines[0], "(sin bases") {
		return []DBMeta{}, nil
	}
	head := strings.Fields(lines[0])
	if len(head) != len(dbListHeader) {
		return nil, fmt.Errorf("la tabla de db list no tiene las columnas esperadas: %q", lines[0])
	}
	for i, col := range dbListHeader {
		if head[i] != col {
			return nil, fmt.Errorf("la tabla de db list no tiene las columnas esperadas: %q", lines[0])
		}
	}
	out := []DBMeta{}
	for _, line := range lines[1:] {
		fields := splitColumns(line, len(dbListHeader))
		if len(fields) != len(dbListHeader) {
			return nil, fmt.Errorf("fila de db list incompleta: %q", line)
		}
		dims, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("la fila de db list no tiene dims numéricos: %q", line)
		}
		out = append(out, DBMeta{
			Name:       fields[0],
			Model:      fields[1],
			Dims:       dims,
			Collection: fields[3],
			Source:     fields[4],
		})
	}
	return out, nil
}

// dbInfoKeys are the keys that `argosctl db info` prints.
var dbInfoKeys = map[string]bool{
	"nombre": true, "origen": true, "colección": true, "modelo": true,
	"creada": true, "archivos": true, "chunks": true,
}

// modeloRe splits "e5-base (768 dims, quant int8)" into its three parts.
var modeloRe = regexp.MustCompile(`^(.*?)\s*\((\d+)\s+dims,\s*quant\s+([^)]*)\)$`)

// parseDBInfo reads the detail that `argosctl db info` prints: one
// "clave   valor" per line.
func parseDBInfo(raw string) (DBMeta, error) {
	out := DBMeta{}
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return out, fmt.Errorf("db info no devolvió nada")
	}
	for _, line := range lines {
		key, value, ok := splitKeyValue(line)
		if !ok {
			return out, fmt.Errorf("línea de db info que no es clave/valor: %q", line)
		}
		if !dbInfoKeys[key] {
			return out, fmt.Errorf("clave de db info desconocida: %q", key)
		}
		switch key {
		case "nombre":
			out.Name = value
		case "origen":
			out.Source = value
		case "colección":
			out.Collection = value
		case "creada":
			out.Created = value
		case "modelo":
			if m := modeloRe.FindStringSubmatch(value); m != nil {
				out.Model = strings.TrimSpace(m[1])
				out.Dims, _ = strconv.Atoi(m[2])
				out.Quant = strings.TrimSpace(m[3])
			} else {
				out.Model = value
			}
		case "archivos":
			out.Files, _ = strconv.Atoi(value)
		case "chunks":
			out.Chunks, _ = strconv.Atoi(value)
		}
	}
	if out.Name == "" {
		return out, fmt.Errorf("db info no devolvió el nombre de la base")
	}
	return out, nil
}

// nonEmptyLines splits the text into the lines that say something.
func nonEmptyLines(raw string) []string {
	out := []string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// splitColumns splits an aligned row into its columns. The last column keeps
// everything that is left: a path with spaces stays whole.
func splitColumns(line string, want int) []string {
	fields := []string{}
	rest := line
	for len(fields) < want-1 {
		idx := strings.Index(rest, "  ")
		if idx < 0 {
			break
		}
		fields = append(fields, strings.TrimSpace(rest[:idx]))
		rest = strings.TrimLeft(rest[idx:], " ")
	}
	fields = append(fields, strings.TrimSpace(rest))
	return fields
}

// splitKeyValue splits "clave   valor" into its two halves.
func splitKeyValue(line string) (string, string, bool) {
	idx := strings.Index(line, "  ")
	if idx < 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:idx]), strings.TrimSpace(line[idx:]), true
}

// textOf concatenates the text blocks of a result.
func textOf(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}
