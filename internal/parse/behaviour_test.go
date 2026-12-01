package parse

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// This file pins the behaviour documented in bugs.md. Each test asserts what
// the code does TODAY, so a future fix has to change the test on purpose.
//
// They are named TestBehaviour* and not TestBug* on purpose: a bug that gets
// fixed should turn its test red, which is the signal to update bugs.md.

// BUG-03 (fixed): a byte order mark before the frontmatter no longer hides
// it: the YAML is parsed and does not land in the body of the chunk.
func TestBehaviourBOMDoesNotHideFrontmatter(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bom.md")
	body := "\ufeff---\ntitle: Con BOM\n---\n\ncuerpo\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Markdown{}.Parse(context.Background(), p, "bom.md")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Con BOM" {
		t.Fatalf("title = %q, the frontmatter was not detected", doc.Title)
	}
	if strings.Contains(doc.Sections[0].Body(), "title: Con BOM") {
		t.Fatalf("the YAML leaked into the body: %q", doc.Sections[0].Body())
	}
}

// BUG-04 (fixed): the <title> of an HTML page is the title of the document
// and it is not indexed as body text.
func TestBehaviourHTMLTitleIsTheDocumentTitle(t *testing.T) {
	body := `<html><head><title>EL TITULO</title></head><body><p>texto</p></body></html>`
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "g.html", body), "g.html")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "EL TITULO" {
		t.Fatalf("title = %q, the <title> was not used", doc.Title)
	}
	if strings.Contains(allBody(doc), "EL TITULO") {
		t.Fatalf("the <title> is still in the body: %q", allBody(doc))
	}
	if !strings.Contains(allBody(doc), "texto") {
		t.Fatalf("the body was lost: %q", allBody(doc))
	}
}

// BUG-05 (fixed): nav, header and footer are stripped with script and
// style: the boilerplate of a site is noise inside the embedding.
func TestBehaviourHTMLNavIsStripped(t *testing.T) {
	body := `<html><body><nav>Menu</nav><h1>T</h1><footer>Pie</footer></body></html>`
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "g.html", body), "g.html")
	if err != nil {
		t.Fatal(err)
	}
	text := allBody(doc)
	for _, unwanted := range []string{"Menu", "Pie"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("%q reached the body: %q", unwanted, text)
		}
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "T" {
		t.Fatalf("sections = %+v", doc.Sections)
	}
}

// BUG-06 (fixed): the paragraphs inside a Word table are parsed: the table
// is often the main information of a report.
func TestBehaviourDOCXTableContentIsKept(t *testing.T) {
	path := writeDOCXFiles(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="x"><w:body>` +
			`<w:p><w:r><w:t>FUERA</w:t></w:r></w:p>` +
			`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>DENTRO DE TABLA</w:t></w:r></w:p></w:tc></w:tr></w:tbl>` +
			`</w:body></w:document>`,
	})

	doc, err := DOCX{}.Parse(context.Background(), path, "t.docx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(allBody(doc), "DENTRO DE TABLA") {
		t.Fatalf("the table content was lost: %q", allBody(doc))
	}
	if !strings.Contains(allBody(doc), "FUERA") {
		t.Fatalf("the paragraph outside the table was lost: %q", allBody(doc))
	}
}

// BUG-07 (fixed): the chapters follow the spine of the OPF. Without a spine
// the order falls back to the file names.
func TestBehaviourEPUBOrderFallsBackToAlphabetical(t *testing.T) {
	path := writeEPUBFiles(t, map[string]string{
		"chapter2.xhtml":  "<html><body><h1>chapter2.xhtml</h1></body></html>",
		"chapter10.xhtml": "<html><body><h1>chapter10.xhtml</h1></body></html>",
	})

	doc, err := EPUB{}.Parse(context.Background(), path, "b.epub")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 2 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "chapter10.xhtml" {
		t.Fatalf("order = %q: without a spine the names decide", doc.Sections[0].Heading)
	}
}

// BUG-07 (fixed): with a spine the chapters follow the order of the book:
// chapter2.xhtml goes before chapter10.xhtml, the other way around.
func TestBehaviourEPUBOrderFollowsTheSpine(t *testing.T) {
	path := writeEPUBFiles(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?>` +
			`<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">` +
			`<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>` +
			`</container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?>` +
			`<package xmlns="http://www.idpf.org/2007/opf" version="3.0">` +
			`<manifest>` +
			`<item id="c2" href="chapter2.xhtml" media-type="application/xhtml+xml"/>` +
			`<item id="c10" href="chapter10.xhtml" media-type="application/xhtml+xml"/>` +
			`</manifest>` +
			`<spine><itemref idref="c2"/><itemref idref="c10"/></spine>` +
			`</package>`,
		"OEBPS/chapter2.xhtml":  "<html><body><h1>chapter2.xhtml</h1></body></html>",
		"OEBPS/chapter10.xhtml": "<html><body><h1>chapter10.xhtml</h1></body></html>",
	})

	doc, err := EPUB{}.Parse(context.Background(), path, "b.epub")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 2 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "chapter2.xhtml" || doc.Sections[1].Heading != "chapter10.xhtml" {
		t.Fatalf("order = %+v", doc.Sections)
	}
}

// BUG-12 (fixed): invalid UTF-8 does not reach the chunk body. A tokenizer
// that cannot decode the input returns a vector that does not represent the
// content, and the file is indexed as if it were fine.
func TestBehaviourInvalidUTF8IsReplaced(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.md")
	if err := os.WriteFile(p, []byte("# T\n\n\xff\xfe invalido\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Markdown{}.Parse(context.Background(), p, "bad.md")
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(doc.Sections[0].Body()) {
		t.Fatalf("the body is not valid UTF-8: %q", doc.Sections[0].Body())
	}
	if !strings.Contains(doc.Sections[0].Body(), "invalido") {
		t.Fatalf("the text was lost: %q", doc.Sections[0].Body())
	}
}

// BUG-13 (fixed): one line longer than 8 MiB does not abort the whole file.
// Losing the file is worse than losing the line.
func TestBehaviourHugeLineIsKept(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.md")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 9*1024*1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Markdown{}.Parse(context.Background(), p, "big.md")
	if err != nil {
		t.Fatalf("the file was not parsed: %v", err)
	}
	if len(doc.Sections) != 1 {
		t.Fatalf("sections = %d", len(doc.Sections))
	}
	if got := len(doc.Sections[0].Body()); got != 9*1024*1024 {
		t.Fatalf("the long line was lost: %d bytes", got)
	}
}
