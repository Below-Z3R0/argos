package parse

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// DOCX reads the OOXML body and recovers the heading hierarchy from paragraph
// styles (Heading1..Heading6, and the Spanish ids Ttulo1..Ttulo6).
type DOCX struct{}

// Extensions implements Parser.
func (DOCX) Extensions() []string { return []string{".docx"} }

// docxTable is a Word table: its paragraphs live one level below the body,
// so a struct that only matches the direct children of <w:body> never saw
// them (BUG-06).
type docxTable struct {
	Rows []docxRow `xml:"tr"`
}

type docxRow struct {
	Cells []docxCell `xml:"tc"`
}

type docxCell struct {
	Paragraphs []docxParagraph `xml:"p"`
}

type docxParagraph struct {
	Style struct {
		Val string `xml:"val,attr"`
	} `xml:"pPr>pStyle"`
	Runs []struct {
		Text string `xml:"t"`
	} `xml:"r"`
	// Text inside hyperlinks lives in a nested run list; without this, any
	// link in a Word document disappears from the index.
	Links []struct {
		Runs []struct {
			Text string `xml:"t"`
		} `xml:"r"`
	} `xml:"hyperlink"`
}

var headingStyle = regexp.MustCompile(`(?i)^(heading|t[ií]?tulo|title)\s*([1-6])?$`)

// Parse implements Parser.
func (DOCX) Parse(ctx context.Context, path, rel string) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return Document{}, err
	}
	defer zr.Close()

	var body io.ReadCloser
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			body, err = f.Open()
			if err != nil {
				return Document{}, err
			}
			break
		}
	}
	if body == nil {
		return Document{}, fmt.Errorf("docx %s: missing word/document.xml", rel)
	}
	defer body.Close()

	var sections []Section
	var stack []Section
	var current *Section
	flush := func() {
		if current != nil {
			sections = append(sections, *current)
			current = nil
		}
	}
	start := func(level int, text string) {
		flush()
		for len(stack) > 0 && stack[len(stack)-1].Level >= level {
			stack = stack[:len(stack)-1]
		}
		path := text
		if len(stack) > 0 {
			path = stack[len(stack)-1].Path + " > " + text
		}
		stack = append(stack, Section{Level: level, Heading: text, Path: path})
		current = &Section{Level: level, Heading: text, Path: path}
	}

	appendLine := func(line string) {
		if current == nil {
			current = &Section{}
		}
		current.Lines = append(current.Lines, line)
	}

	// The body is walked element by element instead of being decoded into a
	// struct: `xml:"p"` only matches the paragraphs that are direct children
	// of <w:body>, so the content of the tables was lost (BUG-06).
	dec := xml.NewDecoder(body)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Document{}, fmt.Errorf("docx %s: %w", rel, err)
		}
		open, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch open.Name.Local {
		case "p":
			var p docxParagraph
			if err := dec.DecodeElement(&p, &open); err != nil {
				return Document{}, fmt.Errorf("docx %s: %w", rel, err)
			}
			value := paragraphText(p)
			if level, heading, ok := headingFromStyle(p.Style.Val); ok {
				start(level, firstNonEmpty(heading, value))
				continue
			}
			if value == "" {
				if current != nil {
					current.Lines = append(current.Lines, "")
				}
				continue
			}
			appendLine(value)
		case "tbl":
			var tbl docxTable
			if err := dec.DecodeElement(&tbl, &open); err != nil {
				return Document{}, fmt.Errorf("docx %s: %w", rel, err)
			}
			for _, row := range tbl.Rows {
				cells := make([]string, 0, len(row.Cells))
				for _, cell := range row.Cells {
					parts := make([]string, 0, len(cell.Paragraphs))
					for _, p := range cell.Paragraphs {
						if v := paragraphText(p); v != "" {
							parts = append(parts, v)
						}
					}
					if len(parts) > 0 {
						cells = append(cells, strings.Join(parts, " "))
					}
				}
				if len(cells) == 0 {
					continue
				}
				appendLine(strings.Join(cells, " | "))
			}
		}
	}
	flush()

	title := strings.TrimSuffix(baseName(rel), extOf(rel))
	if len(sections) > 0 && sections[0].Level == 1 && sections[0].Heading != "" {
		title = sections[0].Heading
	}
	return Document{Path: path, Rel: rel, Title: title, Meta: map[string]string{}, Sections: sections}, nil
}

// paragraphText joins the runs and the hyperlinks of a paragraph.
func paragraphText(p docxParagraph) string {
	var text strings.Builder
	for _, r := range p.Runs {
		text.WriteString(r.Text)
	}
	for _, link := range p.Links {
		for _, r := range link.Runs {
			text.WriteString(r.Text)
		}
	}
	return strings.TrimSpace(text.String())
}

func headingFromStyle(style string) (int, string, bool) {
	m := headingStyle.FindStringSubmatch(strings.TrimSpace(style))
	if m == nil {
		return 0, "", false
	}
	level := 1
	if len(m) > 2 && m[2] != "" {
		level = int(m[2][0] - '0')
	}
	if level < 1 || level > 6 {
		level = 1
	}
	return level, "", true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
