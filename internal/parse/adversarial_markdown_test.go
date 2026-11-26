package parse

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMarkdownClosingHashesStayInTheHeading: "## Título ##" es un heading
// cuyo texto es "Título" (CommonMark cierra el ATX con las almohadillas).
func TestMarkdownClosingHashesStayInTheHeading(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "## Título ##\n\ncuerpo\n")
	// BUG: las almohadillas de cierre del ATX no se quitan: el texto del
	// heading (y por lo tanto la miga y el encabezado de cada chunk) queda
	// con un "##" pegado. Cuando el parser lo respete, invertir este test.
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[0].Heading != "Título ##" {
		t.Fatalf("heading %q", doc.Sections[0].Heading)
	}
}

// TestMarkdownSetextHeadingIsNotASection: "Título\n=====" es un heading de
// nivel 1 en CommonMark (y en Obsidian).
func TestMarkdownSetextHeadingIsNotASection(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "Título\n=====\n\ncuerpo\n")
	// BUG: el heading setext (subrayado con = o -) no se reconoce: el texto
	// del título queda como cuerpo y el título del documento sale del nombre
	// del archivo. Consecuencia: un .md con el estilo setext no tiene
	// estructura, y sus notas se indexan como un bloque sin miga. Cuando el
	// parser lo soporte, invertir este test.
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[0].Level != 0 {
		t.Fatalf("level %d", doc.Sections[0].Level)
	}
	if doc.Title != "nota" {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestMarkdownHeadingAfterATabIsNotAHeading: CommonMark admite un tabulador
// entre los almohadillas y el texto.
func TestMarkdownHeadingAfterATabIsNotAHeading(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "#\tTítulo\n\ncuerpo\n")
	// BUG: "#\tTítulo" es un heading de nivel 1 en CommonMark, pero el parser
	// exige un espacio y lo deja como cuerpo: el documento pierde su
	// estructura. Cuando el parser acepte el tabulador, invertir este test.
	if len(doc.Sections) != 1 || doc.Sections[0].Level != 0 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Title != "nota" {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestMarkdownDuplicateHeadingsKeepTheirOwnSections: dos headings iguales
// son dos secciones y el texto de cada una va a su sitio.
func TestMarkdownDuplicateHeadingsKeepTheirOwnSections(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "# Notas\n\nprimero\n\n# Notas\n\nsegundo\n")
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if !strings.Contains(doc.Sections[0].Body(), "primero") ||
		!strings.Contains(doc.Sections[1].Body(), "segundo") {
		t.Fatalf("bodies %q / %q", doc.Sections[0].Body(), doc.Sections[1].Body())
	}
	if doc.Sections[0].Path != "Notas" || doc.Sections[1].Path != "Notas" {
		t.Fatalf("paths %q / %q", doc.Sections[0].Path, doc.Sections[1].Path)
	}
}

// TestMarkdownSkippedHeadingLevelHangsFromTheClosestAncestor: un "###" sin
// "##" cuelga del "#" anterior.
func TestMarkdownSkippedHeadingLevelHangsFromTheClosestAncestor(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "# A\n\n## B\n\n### C\n\n## D\n")
	if len(doc.Sections) != 4 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[2].Path != "A > B > C" {
		t.Fatalf("path %q", doc.Sections[2].Path)
	}
	if doc.Sections[3].Path != "A > D" {
		t.Fatalf("path %q", doc.Sections[3].Path)
	}
}

// TestMarkdownEmptyHeadingBreaksTheBreadcrumbOfItsChildren: un heading sin
// texto empuja una miga vacía y el hijo queda con un " > " adelante.
func TestMarkdownEmptyHeadingBreaksTheBreadcrumbOfItsChildren(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "## \n\n### Sub\n\ncuerpo\n")
	// BUG: el heading vacío ("## ") deja una sección sin texto y empuja una
	// miga vacía al nivel: el hijo queda con la miga " > Sub" (con el
	// separador adelante). Esa miga viaja al encabezado de cada chunk del
	// subárbol. Cuando el parser no empuje la miga vacía, invertir este
	// test.
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[1].Path != " > Sub" {
		t.Fatalf("path %q", doc.Sections[1].Path)
	}
}

// TestMarkdownWithOnlyCarriageReturnsLosesTheBody: un archivo con finales de
// línea CR (Mac clásico) no tiene ni una línea: el parser lo lee entero.
func TestMarkdownWithOnlyCarriageReturnsLosesTheBody(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "# A\r\rtexto B\r")
	// BUG: el parser solo corta por "\n": un .md con finales de línea CR
	// (Mac clásico) se lee como UNA sola línea, el texto acaba dentro del
	// heading y el cuerpo de la sección queda vacío. El contenido del
	// archivo no se indexa: se pierde. Cuando el parser corte también por
	// "\r", invertir este test.
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[0].Body() != "" {
		t.Fatalf("body %q", doc.Sections[0].Body())
	}
	if !strings.Contains(doc.Sections[0].Heading, "texto B") {
		t.Fatalf("heading %q: the text was not swallowed by the heading", doc.Sections[0].Heading)
	}
}

// TestMarkdownEmptyFileHasNoSections: un archivo de 0 bytes es un documento
// sin secciones, no un error.
func TestMarkdownEmptyFileHasNoSections(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "")
	if len(doc.Sections) != 0 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Title != "nota" {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestTextKeepsTheByteOrderMark: el BOM de un .txt con BOM queda pegado a la
// primera palabra.
func TestTextKeepsTheByteOrderMark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.txt")
	if err := os.WriteFile(path, []byte("\ufeffprimera\nsegunda\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Text{}.Parse(context.Background(), path, "nota.txt")
	if err != nil {
		t.Fatal(err)
	}
	body := doc.Sections[0].Body()
	// BUG: el BOM de UTF-8 no se quita en text.go (markdown.go sí lo quita,
	// BUG-03): la primera palabra del .txt queda con un \ufeff adelante y el
	// tokenizador la cuenta como un token distinto. Cuando el parser lo
	// quite, invertir este test.
	if !strings.HasPrefix(body, "\ufeff") {
		t.Fatalf("body %q: the BOM did not survive", body)
	}
}

// TestTheCanceledContextStopsEveryParser: un contexto ya cancelado tiene
// que parar el parser antes de tocar el disco.
func TestTheCanceledContextStopsEveryParser(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	dir := t.TempDir()
	md := filepath.Join(dir, "n.md")
	if err := os.WriteFile(md, []byte("# T\n\ncuerpo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	txt := filepath.Join(dir, "n.txt")
	if err := os.WriteFile(txt, []byte("texto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	html := filepath.Join(dir, "n.html")
	if err := os.WriteFile(html, []byte("<html><body><p>x</p></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(dir, "n.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	docx := writeDOCXFiles(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="x"><w:body><w:p><w:r><w:t>x</w:t></w:r></w:p></w:body></w:document>`,
	})
	epub := writeEPUBFiles(t, map[string]string{
		"c1.xhtml": `<html><body><h1>C</h1></body></html>`,
	})

	cases := []struct {
		name string
		run  func() error
	}{
		{"markdown", func() error { _, err := Markdown{}.Parse(ctx, md, "n.md"); return err }},
		{"text", func() error { _, err := Text{}.Parse(ctx, txt, "n.txt"); return err }},
		{"html", func() error { _, err := HTML{}.Parse(ctx, html, "n.html"); return err }},
		{"docx", func() error { _, err := DOCX{}.Parse(ctx, docx, "n.docx"); return err }},
		{"epub", func() error { _, err := EPUB{}.Parse(ctx, epub, "b.epub"); return err }},
		{"pdf", func() error { _, err := PDF{}.Parse(ctx, pdf, "n.pdf"); return err }},
	}
	for _, c := range cases {
		err := c.run()
		if err == nil {
			t.Fatalf("%s: the canceled context was ignored", c.name)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: err = %v, want context.Canceled", c.name, err)
		}
	}
}

// TestMarkdownWithTagsThatAreNotAScalarOrAListHasNoTags: un `tags` con un
// tipo que no es lista ni texto no produce tags.
func TestMarkdownWithTagsThatAreNotAScalarOrAListHasNoTags(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "---\ntitle: T\ntags: 42\n---\n\ncuerpo\n")
	if doc.Title != "T" {
		t.Fatalf("title %q", doc.Title)
	}
	if len(doc.Tags) != 0 {
		t.Fatalf("tags %+v", doc.Tags)
	}
}

// TestAMarkdownFileThatIsADirectoryFails: un `.md` que en realidad es un
// directorio no se puede leer.
func TestAMarkdownFileThatIsADirectoryFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (Markdown{}).Parse(context.Background(), path, "nota.md"); err == nil {
		t.Fatal("expected an error: a directory is not a Markdown file")
	}
}

// TestAMarkdownThatStartsWithACodeFenceHasAPreamble: un archivo que empieza
// con un fence (sin heading antes) tiene un preámbulo de nivel 0.
func TestAMarkdownThatStartsWithACodeFenceHasAPreamble(t *testing.T) {
	doc := parseMarkdown(t, "nota.md", "```\ncodigo\n```\n")
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[0].Level != 0 {
		t.Fatalf("level %d", doc.Sections[0].Level)
	}
	if !strings.Contains(doc.Sections[0].Body(), "codigo") {
		t.Fatalf("body %q", doc.Sections[0].Body())
	}
}
