package parse

import (
	"context"
	"strings"
	"testing"
)

const wikilinkBody = `---
title: Con wikilinks
tags: [a, b]
---

Ver [[Otra Nota]] y [[Con Alias|alias]].

# Sección

| columna | valor |
|---|---|
| a | 1 |
`

// TestFrontmatterIsStrippedFromBody is the load-bearing test of the module:
// the YAML block must NOT reach the chunk text, or it contaminates the
// embedding of every one of the 6737 markdown files of the vault.
func TestFrontmatterIsStrippedFromBody(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, wikilinkBody), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range doc.Sections {
		body := sec.Body()
		for _, leak := range []string{"title:", "tags:", "Con wikilinks"} {
			if strings.Contains(body, leak) {
				t.Fatalf("frontmatter leaked into the body (%q): %q", leak, body)
			}
		}
		if strings.HasPrefix(strings.TrimSpace(body), "---") {
			t.Fatalf("the frontmatter delimiter reached the body: %q", body)
		}
	}
	if doc.Title != "Con wikilinks" {
		t.Fatalf("title = %q", doc.Title)
	}
	if len(doc.Tags) != 2 || doc.Tags[0] != "a" || doc.Tags[1] != "b" {
		t.Fatalf("tags = %v", doc.Tags)
	}
}

func TestWikilinksArePreservedVerbatim(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, wikilinkBody), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	var body string
	for _, sec := range doc.Sections {
		body += sec.Body() + "\n"
	}
	for _, want := range []string{"[[Otra Nota]]", "[[Con Alias|alias]]"} {
		if !strings.Contains(body, want) {
			t.Fatalf("wikilink %q lost: %q", want, body)
		}
	}
}

func TestMarkdownTablesAndListsArePreserved(t *testing.T) {
	body := "| a | b |\n|---|---|\n| 1 | 2 |\n\n- uno\n- dos\n"
	doc, err := Markdown{}.Parse(context.Background(), write(t, body), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Sections[0].Body(), "| a | b |") {
		t.Fatalf("table lost: %q", doc.Sections[0].Body())
	}
	if !strings.Contains(doc.Sections[0].Body(), "- dos") {
		t.Fatalf("list lost: %q", doc.Sections[0].Body())
	}
}

func TestMarkdownStringParsesInMemory(t *testing.T) {
	doc, err := MarkdownString("---\ntitle: Del sidecar\n---\n\n# H\n\ncuerpo\n", "x.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Del sidecar" {
		t.Fatalf("title = %q", doc.Title)
	}
	if doc.Path != "x.md" {
		t.Fatalf("path = %q", doc.Path)
	}
	if len(doc.Sections) != 1 || !strings.Contains(doc.Sections[0].Body(), "cuerpo") {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if strings.Contains(doc.Sections[0].Body(), "title:") {
		t.Fatalf("frontmatter leaked: %q", doc.Sections[0].Body())
	}
}

func TestMarkdownStringNormalizesCRLF(t *testing.T) {
	doc, err := MarkdownString("# H\r\n\r\nlinea\r\n", "x.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.Sections[0].Body(), "\r") {
		t.Fatalf("CR left in the body: %q", doc.Sections[0].Body())
	}
}

// BUG-03: el frontmatter se detecta despues de una linea en blanco: el YAML
// no puede quedar en el cuerpo, que contamina el embedding.
func TestFrontmatterAfterBlankLineIsFrontmatter(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "\n---\ntitle: x\n---\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "x" {
		t.Fatalf("title = %q, the frontmatter was not detected", doc.Title)
	}
	if strings.Contains(doc.Sections[0].Body(), "title: x") {
		t.Fatalf("the frontmatter leaked into the body: %q", doc.Sections[0].Body())
	}
}

// BUG-01: un frontmatter con YAML invalido no puede perder su error en
// silencio: el documento se indexaba sin title, lang ni tags y sin aviso.
func TestInvalidYAMLFrontmatterIsReported(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "---\n: : :\n	bad\n---\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta["frontmatter_error"] == "" {
		t.Fatalf("the YAML error was dropped: meta = %v", doc.Meta)
	}
	if doc.Title != "n" {
		t.Fatalf("title = %q, the metadata was lost", doc.Title)
	}
	// BUG-02: a block that is not valid YAML is not frontmatter, so it stays
	// in the body instead of disappearing from the index.
	if !strings.Contains(doc.Sections[0].Body(), "bad") {
		t.Fatalf("the invalid block must stay in the body: %q", doc.Sections[0].Body())
	}
}

// BUG-02: un `---` al principio del archivo no puede comerse el cuerpo. Si
// el bloque entre los dos `---` no es YAML valido, es texto y se queda.
func TestHorizontalRuleAtTheTopKeepsTheBody(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "---\n\nPARRAFO PERDIDO\n\n---\n\ndespues\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	var body string
	for _, sec := range doc.Sections {
		body += sec.Body() + "\n"
	}
	if !strings.Contains(body, "PARRAFO PERDIDO") {
		t.Fatalf("the paragraph was swallowed: %q", body)
	}
}

func TestFrontmatterWithNestedFields(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "---\ntitle: T\nnumero: 3\nmeta:\n  autor: yo\n---\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta["numero"] != "3" {
		t.Fatalf("meta = %v", doc.Meta)
	}
	// A nested map is stringified as a whole: the sub-keys are not flattened.
	if doc.Meta["meta"] != "map[autor:yo]" {
		t.Fatalf("meta = %v", doc.Meta)
	}
}

func TestFrontmatterTagsAsScalarString(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "---\ntags: uno\n---\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Tags) != 1 || doc.Tags[0] != "uno" {
		t.Fatalf("tags = %v", doc.Tags)
	}
}

func TestFrontmatterTagsAsInvalidType(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "---\ntags:\n  k: v\n---\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Tags != nil {
		t.Fatalf("tags = %v, want nil", doc.Tags)
	}
}

func TestFrontmatterLangIsRead(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "---\nlang: es\n---\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Lang != "es" {
		t.Fatalf("lang = %q", doc.Lang)
	}
}

func TestHeadingLevelsAboveSixAreNotHeadings(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "####### siete\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Level != 0 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
}

func TestIndentedHeadingIsCodeBlock(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "    # codigo\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Level != 0 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
}

func TestEmptyHeadingKeepsTheSection(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "#\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 1 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
}

func TestFenceInsideFenceDoesNotClose(t *testing.T) {
	body := "~~~\n```\n# sigue siendo codigo\n```\n### final\n~~~\n\n## Seccion\n"
	doc, err := Markdown{}.Parse(context.Background(), write(t, body), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, sec := range doc.Sections {
		if strings.Contains(sec.Heading, "sigue siendo codigo") {
			t.Fatalf("fence closed early: %+v", sec)
		}
	}
	if !strings.Contains(doc.Sections[0].Body(), "```") {
		t.Fatalf("the fence markers should stay in the body: %q", doc.Sections[0].Body())
	}
}

func TestPreambleIsDroppedWhenEmpty(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "\n\n# H\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Level != 1 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
}

func TestHeadingLineNeverEntersTheBody(t *testing.T) {
	doc, err := Markdown{}.Parse(context.Background(), write(t, "# H\n\ncuerpo\n"), "n.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.Sections[0].Body(), "# H") {
		t.Fatalf("heading leaked: %q", doc.Sections[0].Body())
	}
}
