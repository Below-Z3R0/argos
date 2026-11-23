package parse

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Markdown parses frontmatter and the heading hierarchy.
type Markdown struct{}

// Extensions implements Parser.
func (Markdown) Extensions() []string { return []string{".md", ".markdown"} }

// Parse reads a Markdown file into sections.
//
// The heading hierarchy becomes Section.Path, so a chunk can carry
// "Notas > Docker > Redes" even when the body never repeats it.
func (Markdown) Parse(ctx context.Context, path, rel string) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Document{}, err
	}
	defer f.Close()

	var lines []string
	// BUG-13: the scanner aborted the whole file when one line was longer
	// than 8 MiB ("token too long"). A reader has no line limit: the long
	// line is kept and the file is indexed.
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			lines = append(lines, line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return Document{}, fmt.Errorf("parse %s: %w", rel, err)
		}
	}

	return parseMarkdownLines(lines, path, rel)
}

// MarkdownString parses Markdown already in memory, used by the layout/OCR
// converter which returns Markdown instead of writing a file.
func MarkdownString(text, rel string) (Document, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	return parseMarkdownLines(lines, "", rel)
}

func parseMarkdownLines(lines []string, path, rel string) (Document, error) {
	if path == "" {
		path = rel
	}
	doc := Document{Path: path, Rel: rel, Meta: map[string]string{}}
	// BUG-12: invalid UTF-8 used to be copied verbatim into the chunk body.
	// A tokenizer that cannot decode the input returns a vector that does
	// not represent the content, so the broken bytes are replaced here.
	for i, line := range lines {
		lines[i] = strings.ToValidUTF8(line, "\uFFFD")
	}
	lines, meta := splitFrontmatter(lines)
	for k, v := range meta {
		doc.Meta[k] = fmt.Sprint(v)
	}
	if t, ok := meta["title"]; ok {
		doc.Title = fmt.Sprint(t)
	}
	if l, ok := meta["lang"]; ok {
		doc.Lang = fmt.Sprint(l)
	}
	doc.Tags = stringSlice(meta["tags"])

	doc.Sections = splitSections(lines)
	if doc.Title == "" {
		doc.Title = firstHeading(doc.Sections)
	}
	if doc.Title == "" {
		doc.Title = strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	}
	return doc, nil
}

// splitFrontmatter removes a leading YAML block and returns its fields.
//
// The opening "---" is looked up in the first non-empty line and a BOM is
// tolerated: the frontmatter used to be detected only on the very first
// line, so one blank line or one BOM left the YAML inside the body, where
// it contaminates the embedding (BUG-03).
func splitFrontmatter(lines []string) ([]string, map[string]any) {
	meta := map[string]any{}
	if len(lines) == 0 {
		return lines, meta
	}
	if strings.HasPrefix(lines[0], "\ufeff") {
		stripped := make([]string, len(lines))
		copy(stripped, lines)
		stripped[0] = strings.TrimPrefix(stripped[0], "\ufeff")
		lines = stripped
	}
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start >= len(lines) || strings.TrimSpace(lines[start]) != "---" {
		return lines, meta
	}
	end := -1
	for i := start + 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return lines, meta
	}
	block := strings.Join(lines[start+1:end], "\n")
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(block), &parsed); err != nil {
		// BUG-01: the error used to be dropped with `_`. The document is
		// still indexed, but the operator has to see that the frontmatter
		// was not parsed, so the reason travels in the metadata.
		meta["frontmatter_error"] = err.Error()
		// BUG-02: the block used to be dropped even when it was not YAML,
		// so a thematic break at the top of the file ate the body. An
		// unparsable block is text: it stays where it is.
		return lines, meta
	}
	for k, v := range parsed {
		meta[k] = v
	}
	out := make([]string, 0, len(lines))
	out = append(out, lines[:start]...)
	out = append(out, lines[end+1:]...)
	return out, meta
}

// splitSections builds the heading tree. Content before the first heading
// becomes a level-0 section so nothing is silently dropped.
func splitSections(lines []string) []Section {
	var sections []Section
	var stack []Section // open headings, used for the breadcrumb
	var current *Section

	flush := func() {
		if current != nil {
			sections = append(sections, *current)
			current = nil
		}
	}

	start := func(level int, heading string) {
		flush()
		for len(stack) > 0 && stack[len(stack)-1].Level >= level {
			stack = stack[:len(stack)-1]
		}
		path := heading
		if len(stack) > 0 {
			path = stack[len(stack)-1].Path + " > " + heading
		}
		stack = append(stack, Section{Level: level, Heading: heading, Path: path})
		current = &Section{Level: level, Heading: heading, Path: path}
	}

	inFence := false
	var fenceMarker string
	for _, line := range lines {
		// A line starting with ``` or ~~~ toggles a code block. Inside it,
		// "# comentario" is shell code, not a heading.
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if !inFence {
				inFence, fenceMarker = true, marker
			} else if marker == fenceMarker {
				inFence, fenceMarker = false, ""
			}
			if current == nil {
				current = &Section{}
			}
			current.Lines = append(current.Lines, line)
			continue
		}
		if inFence {
			if current == nil {
				current = &Section{}
			}
			current.Lines = append(current.Lines, line)
			continue
		}
		if level, heading, ok := headingOf(line); ok {
			start(level, heading)
			continue
		}
		if current == nil {
			current = &Section{}
		}
		current.Lines = append(current.Lines, line)
	}
	flush()

	// Drop empty preamble sections, keep the rest in order.
	out := sections[:0]
	for _, s := range sections {
		if s.Level == 0 && strings.TrimSpace(s.Body()) == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// headingOf returns the level and text of an ATX heading.
func headingOf(line string) (int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, "", false // indented code block
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(trimmed[level+1:]), true
}

func firstHeading(sections []Section) string {
	for _, s := range sections {
		if s.Level == 1 && s.Heading != "" {
			return s.Heading
		}
	}
	return ""
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			out = append(out, fmt.Sprint(x))
		}
		return out
	case string:
		if t == "" {
			return nil
		}
		return []string{t}
	default:
		return nil
	}
}
