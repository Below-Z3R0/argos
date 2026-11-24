package parse

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// ---------- HTML ----------

func TestHTMLDropsScriptAndStyle(t *testing.T) {
	body := `<html><head><style>p { color: red }</style></head><body>
<script>var secreto = 1;</script>
<h1>Guía</h1>
<p>Intro.</p>
<style>.x {}</style>
</body></html>`
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "g.html", body), "g.html")
	if err != nil {
		t.Fatal(err)
	}
	text := allBody(doc)
	for _, leak := range []string{"secreto", "color: red", ".x {}"} {
		if strings.Contains(text, leak) {
			t.Fatalf("%q leaked into the body: %q", leak, text)
		}
	}
	if !strings.Contains(text, "Intro.") {
		t.Fatalf("body lost: %q", text)
	}
}

func TestHTMLDropsNavAndFooter(t *testing.T) {
	// The boilerplate of a site (menu, header, footer) is the same text on
	// every page of the same site: it is noise that competes with the real
	// content in the search by similarity.
	body := `<html><body><nav>Menu</nav><header>Cabecera</header><h1>T</h1><footer>Pie</footer></body></html>`
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "g.html", body), "g.html")
	if err != nil {
		t.Fatal(err)
	}
	text := allBody(doc)
	for _, unwanted := range []string{"Menu", "Cabecera", "Pie"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("%q reached the body: %q", unwanted, text)
		}
	}
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "T" {
		t.Fatalf("sections = %+v", doc.Sections)
	}
}

func TestHTMLHeadingsUpToH6(t *testing.T) {
	body := `<h1>Uno</h1><h2>Dos</h2><h3>Tres</h3><h4>Cuatro</h4><h5>Cinco</h5><h6>Seis</h6>`
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "g.html", body), "g.html")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 6 {
		t.Fatalf("sections = %d: %+v", len(doc.Sections), doc.Sections)
	}
	last := doc.Sections[5]
	if last.Level != 6 || last.Heading != "Seis" {
		t.Fatalf("last = %+v", last)
	}
	if last.Path != "Uno > Dos > Tres > Cuatro > Cinco > Seis" {
		t.Fatalf("path = %q", last.Path)
	}
}

func TestHTMLTitleFallsBackToFileName(t *testing.T) {
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "pagina.html", "<p>sin titulo</p>"), "carpeta/pagina.html")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "pagina" {
		t.Fatalf("title = %q", doc.Title)
	}
}

func TestHTMLEntitiesAreDecoded(t *testing.T) {
	body := `<h1>Caf&eacute; &amp; m&aacute;s</h1><p>na&iacute;ve</p>`
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "g.html", body), "g.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Sections[0].Heading, "Café &") {
		t.Fatalf("heading = %q", doc.Sections[0].Heading)
	}
	if !strings.Contains(allBody(doc), "naíve") {
		t.Fatalf("body = %q", allBody(doc))
	}
}

func TestHTMLEmptyDocument(t *testing.T) {
	doc, err := HTML{}.Parse(context.Background(), writeFile(t, "vacio.html", "<html><body></body></html>"), "vacio.html")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 0 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Title != "vacio" {
		t.Fatalf("title = %q", doc.Title)
	}
}

func TestHTMLMissingFile(t *testing.T) {
	if _, err := (HTML{}).Parse(context.Background(), filepath.Join(t.TempDir(), "nope.html"), "nope.html"); err == nil {
		t.Fatal("expected an error")
	}
}

// ---------- Text ----------

func TestTextNormalizesCRLF(t *testing.T) {
	doc, err := Text{}.Parse(context.Background(), writeFile(t, "a.txt", "uno\r\ndos\r\n"), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(doc.Sections[0].Body(), "\r") {
		t.Fatalf("CR left: %q", doc.Sections[0].Body())
	}
	if !strings.Contains(doc.Sections[0].Body(), "uno") {
		t.Fatalf("body = %q", doc.Sections[0].Body())
	}
}

func TestTextEmptyFile(t *testing.T) {
	doc, err := Text{}.Parse(context.Background(), writeFile(t, "a.txt", ""), "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 1 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Sections[0].Body() != "" {
		t.Fatalf("body = %q", doc.Sections[0].Body())
	}
}

func TestTextInvalidUTF8IsReplaced(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(p, []byte("caf\xe9 roto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Text{}.Parse(context.Background(), p, "bad.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(doc.Sections[0].Body()) {
		t.Fatalf("the body is not valid UTF-8: %q", doc.Sections[0].Body())
	}
	if !strings.Contains(doc.Sections[0].Body(), "roto") {
		t.Fatalf("the text was lost: %q", doc.Sections[0].Body())
	}
}

func TestTextMissingFile(t *testing.T) {
	if _, err := (Text{}).Parse(context.Background(), filepath.Join(t.TempDir(), "nope.txt"), "nope.txt"); err == nil {
		t.Fatal("expected an error")
	}
}

// ---------- DOCX ----------

func writeDOCXFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "doc.docx")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return path
}

const docxEnvelope = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>%s</w:body></w:document>`

func TestDOCXHyperlinkTextIsKept(t *testing.T) {
	body := `<w:p><w:hyperlink><w:r><w:t>enlace</w:t></w:r></w:hyperlink></w:p>`
	path := writeDOCXFiles(t, map[string]string{"word/document.xml": strings.Replace(docxEnvelope, "%s", body, 1)})
	doc, err := DOCX{}.Parse(context.Background(), path, "doc.docx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Sections[0].Body(), "enlace") {
		t.Fatalf("the hyperlink text was lost: %+v", doc.Sections)
	}
}

func TestDOCXMissingDocumentXML(t *testing.T) {
	path := writeDOCXFiles(t, map[string]string{"word/otro.xml": "<x/>"})
	_, err := DOCX{}.Parse(context.Background(), path, "doc.docx")
	if err == nil || !strings.Contains(err.Error(), "word/document.xml") {
		t.Fatalf("err = %v", err)
	}
}

func TestDOCXBrokenXML(t *testing.T) {
	path := writeDOCXFiles(t, map[string]string{"word/document.xml": "<w:document><unclosed>"})
	if _, err := (DOCX{}).Parse(context.Background(), path, "doc.docx"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDOCXNotAZip(t *testing.T) {
	if _, err := (DOCX{}).Parse(context.Background(), writeFile(t, "doc.docx", "no soy un zip"), "doc.docx"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDOCXTitleStyleIsLevelOne(t *testing.T) {
	body := `<w:p><w:pPr><w:pStyle w:val="Title"/></w:pPr><w:r><w:t>Portada</w:t></w:r></w:p>`
	path := writeDOCXFiles(t, map[string]string{"word/document.xml": strings.Replace(docxEnvelope, "%s", body, 1)})
	doc, err := DOCX{}.Parse(context.Background(), path, "doc.docx")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Title != "Portada" {
		t.Fatalf("title = %q", doc.Title)
	}
}

func TestDOCXTableRowsAreKept(t *testing.T) {
	body := `<w:tbl>` +
		`<w:tr><w:tc><w:p><w:r><w:t>Columna A</w:t></w:r></w:p></w:tc>` +
		`<w:tc><w:p><w:r><w:t>Columna B</w:t></w:r></w:p></w:tc></w:tr>` +
		`<w:tr><w:tc><w:p><w:r><w:t>Fila 2</w:t></w:r></w:p></w:tc>` +
		`<w:tc><w:p><w:r><w:t>Valor 2</w:t></w:r></w:p></w:tc></w:tr>` +
		`</w:tbl>`
	path := writeDOCXFiles(t, map[string]string{"word/document.xml": strings.Replace(docxEnvelope, "%s", body, 1)})
	doc, err := DOCX{}.Parse(context.Background(), path, "doc.docx")
	if err != nil {
		t.Fatal(err)
	}
	text := allBody(doc)
	for _, want := range []string{"Columna A", "Columna B", "Fila 2", "Valor 2"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%q was lost: %q", want, text)
		}
	}
}

func TestDOCXEmptyParagraphIsDropped(t *testing.T) {
	body := `<w:p></w:p><w:p><w:r><w:t>texto</w:t></w:r></w:p>`
	path := writeDOCXFiles(t, map[string]string{"word/document.xml": strings.Replace(docxEnvelope, "%s", body, 1)})
	doc, err := DOCX{}.Parse(context.Background(), path, "doc.docx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Sections[0].Body(), "texto") {
		t.Fatalf("body = %q", doc.Sections[0].Body())
	}
}

// ---------- EPUB ----------

func writeEPUBFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "libro.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return path
}

func TestEPUBChaptersAreSortedByName(t *testing.T) {
	path := writeEPUBFiles(t, map[string]string{
		"OEBPS/cap2.xhtml": `<html><body><h1>Dos</h1><p>b</p></body></html>`,
		"OEBPS/cap1.xhtml": `<html><body><h1>Uno</h1><p>a</p></body></html>`,
		"OEBPS/styles.css": "body{}",
	})
	doc, err := EPUB{}.Parse(context.Background(), path, "libro.epub")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Sections) != 2 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "Uno" || doc.Sections[1].Heading != "Dos" {
		t.Fatalf("order = %+v", doc.Sections)
	}
	if doc.Title != "Uno" {
		t.Fatalf("title = %q", doc.Title)
	}
}

func TestEPUBWithoutChapters(t *testing.T) {
	path := writeEPUBFiles(t, map[string]string{"mimetype": "application/epub+zip"})
	_, err := EPUB{}.Parse(context.Background(), path, "libro.epub")
	if err == nil || !strings.Contains(err.Error(), "no XHTML chapters") {
		t.Fatalf("err = %v", err)
	}
}

func TestEPUBNotAZip(t *testing.T) {
	if _, err := (EPUB{}).Parse(context.Background(), writeFile(t, "libro.epub", "nope"), "libro.epub"); err == nil {
		t.Fatal("expected an error")
	}
}

// ---------- PDF ----------

// TestPDFNeedsOCRFlag requires poppler; without it the parser fails earlier
// with a different error and there is nothing to assert about the OCR flag.
func TestPDFNeedsOCRFlag(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	// A minimal PDF with one page and no text operators: pdftotext returns
	// nothing, so the parser must flag the document as needing OCR.
	pdf := minimalPDFNoText()
	doc, err := PDF{}.Parse(context.Background(), writeFile(t, "x.pdf", pdf), "x.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta["needs_ocr"] != "true" {
		t.Fatalf("meta = %v", doc.Meta)
	}
	if len(doc.Sections) != 0 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Title != "x" {
		t.Fatalf("title = %q", doc.Title)
	}
}

func TestPDFExtractsTextLayer(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext not installed")
	}
	pdf := minimalPDF("Hola Argos")
	doc, err := PDF{}.Parse(context.Background(), writeFile(t, "x.pdf", pdf), "x.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Meta["needs_ocr"] == "true" {
		t.Fatalf("unexpected needs_ocr: %+v", doc)
	}
	if len(doc.Sections) != 1 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if !strings.Contains(doc.Sections[0].Body(), "Hola Argos") {
		t.Fatalf("body = %q", doc.Sections[0].Body())
	}
}

func TestPDFCorruptFileFails(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err == nil {
		_, err := PDF{}.Parse(context.Background(), writeFile(t, "x.pdf", "%PDF-1.4 roto"), "x.pdf")
		if err == nil {
			t.Fatal("expected an error")
		}
		if !strings.Contains(err.Error(), "pdf x.pdf") {
			t.Fatalf("err = %v", err)
		}
		return
	}
	// BUG-08: without poppler there is no error: the document is flagged
	// for OCR instead of being left out of the index.
	doc, err := PDF{}.Parse(context.Background(), writeFile(t, "x.pdf", "%PDF-1.4"), "x.pdf")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if doc.Meta["needs_ocr"] != "true" {
		t.Fatalf("meta = %v", doc.Meta)
	}
}

// BUG-08: without poppler the parser cannot read the text layer, but the
// document must not fail: the indexer sends it to docling. Before the fix
// the error aborted the file and the PDF never reached the OCR route.
func TestPDFWithoutPopplerIsFlaggedForOCR(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	doc, err := PDF{}.Parse(context.Background(), writeFile(t, "x.pdf", "%PDF-1.4"), "x.pdf")
	if err != nil {
		t.Fatalf("the parse failed instead of flagging the document: %v", err)
	}
	if doc.Meta["needs_ocr"] != "true" {
		t.Fatalf("meta = %v", doc.Meta)
	}
	if len(doc.Sections) != 0 {
		t.Fatalf("sections = %+v", doc.Sections)
	}
	if doc.Title != "x" {
		t.Fatalf("title = %q", doc.Title)
	}
}

// BUG-09: pdftotext has its own timeout. A PDF that hangs poppler used to
// block the whole index until the timeout of the index (30 minutes).
func TestPDFTimesOutOnAHangingPdftotext(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "pdftotext")
	// exec: the shell is replaced by sleep, so the process killed by the
	// timeout is the one holding the pipes open.
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake comes first in the PATH; the rest is kept so the shell finds
	// sleep.
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := pdftotextTimeout
	pdftotextTimeout = 100 * time.Millisecond
	defer func() { pdftotextTimeout = old }()

	start := time.Now()
	_, err := PDF{}.Parse(context.Background(), writeFile(t, "x.pdf", "%PDF-1.4"), "x.pdf")
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the parse took %s", elapsed)
	}
}

// minimalPDF builds a one-page PDF with a single line of text.
func minimalPDF(text string) string {
	return minimalPDFWithContent("BT /F1 24 Tf 20 100 Td (" + text + ") Tj ET")
}

// minimalPDFNoText builds a one-page PDF with an empty content stream: it has
// no text layer, like a scanned page.
func minimalPDFNoText() string {
	return minimalPDFWithContent("")
}

func minimalPDFWithContent(content string) string {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		"",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	objs[3] = "<< /Length " + strconv.Itoa(len(content)) + " >>\nstream\n" + content + "\nendstream"

	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs)+1)
	for i, o := range objs {
		offsets[i+1] = b.Len()
		b.WriteString(strconv.Itoa(i+1) + " 0 obj\n" + o + "\nendobj\n")
	}
	xref := b.Len()
	b.WriteString("xref\n0 " + strconv.Itoa(len(objs)+1) + "\n")
	b.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		b.WriteString(fmt.Sprintf("%010d 00000 n \n", offsets[i]))
	}
	b.WriteString("trailer\n<< /Size " + strconv.Itoa(len(objs)+1) + " /Root 1 0 R >>\nstartxref\n" + strconv.Itoa(xref) + "\n%%EOF\n")
	return b.String()
}

// ---------- helpers ----------

func allBody(doc Document) string {
	var b strings.Builder
	for _, s := range doc.Sections {
		b.WriteString(s.Body())
		b.WriteString("\n")
	}
	return b.String()
}
