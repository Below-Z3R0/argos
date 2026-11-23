package parse

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/net/html"
)

// HTML extracts headings (h1-h3) and text from an HTML document.
type HTML struct{}

// Extensions implements Parser.
func (HTML) Extensions() []string { return []string{".html", ".htm"} }

// Parse implements Parser.
func (HTML) Parse(ctx context.Context, path, rel string) (Document, error) {
	if err := ctx.Err(); err != nil {
		return Document{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Document{}, err
	}
	defer f.Close()

	sections, htmlTitle, err := sectionsFromHTML(f)
	if err != nil {
		return Document{}, fmt.Errorf("parse %s: %w", rel, err)
	}
	title := strings.TrimSuffix(baseName(rel), extOf(rel))
	if htmlTitle != "" {
		title = htmlTitle
	} else if len(sections) > 0 && sections[0].Level == 1 && sections[0].Heading != "" {
		title = sections[0].Heading
	}
	return Document{
		Path:     path,
		Rel:      rel,
		Title:    title,
		Meta:     map[string]string{},
		Sections: sections,
	}, nil
}

// sectionsFromHTML walks the token stream, turning h1-h3 into sections.
// Script and style content is ignored: it is not prose. Nav, header and
// footer are ignored too: the boilerplate of a site repeats on every page
// and is noise inside the embedding (BUG-05).
//
// The content of <title> comes back apart: it is the title of the document
// and not body text, and indexing it twice pollutes the embedding (BUG-04).
func sectionsFromHTML(r io.Reader) ([]Section, string, error) {
	z := html.NewTokenizer(r)
	var sections []Section
	var stack []Section
	var current *Section
	inHeading := 0
	inSkip := 0
	inTitle := false
	var heading strings.Builder
	var titleText strings.Builder

	flush := func() {
		if current != nil {
			current.Lines = trimLines(current.Lines)
			if strings.TrimSpace(current.Body()) != "" || current.Heading != "" {
				sections = append(sections, *current)
			}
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

	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			flush()
			if z.Err() != nil && z.Err().Error() != "EOF" {
				return sections, "", z.Err()
			}
			return sections, collapseSpace(titleText.String()), nil
		case html.StartTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch tag {
			case "script", "style", "nav", "header", "footer":
				inSkip++
			case "title":
				inTitle = true
				titleText.Reset()
			case "h1", "h2", "h3", "h4", "h5", "h6":
				inHeading = int(tag[1] - '0')
				heading.Reset()
			case "p", "br", "div", "li", "tr":
				if current != nil {
					current.Lines = append(current.Lines, "")
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch tag {
			case "script", "style", "nav", "header", "footer":
				if inSkip > 0 {
					inSkip--
				}
			case "title":
				inTitle = false
			case "h1", "h2", "h3", "h4", "h5", "h6":
				if inHeading > 0 {
					start(inHeading, strings.TrimSpace(heading.String()))
					inHeading = 0
				}
			}
		case html.TextToken:
			if inSkip > 0 {
				continue
			}
			if inTitle {
				titleText.WriteString(string(z.Text()))
				continue
			}
			text := strings.TrimSpace(string(z.Text()))
			if text == "" {
				continue
			}
			if inHeading > 0 {
				heading.WriteString(" ")
				heading.WriteString(text)
				continue
			}
			if current == nil {
				current = &Section{}
			}
			current.Lines = append(current.Lines, text)
		}
	}
}

// collapseSpace joins the words of a title with single spaces.
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func trimLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	blank := true
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			if blank {
				continue
			}
			blank = true
			out = append(out, "")
			continue
		}
		blank = false
		out = append(out, l)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func baseName(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[i+1:]
	}
	return rel
}

func extOf(rel string) string {
	name := baseName(rel)
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i:]
	}
	return ""
}
