package parse

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestDOCXTextBeforeABreakIsLost: en un .docx de Word el texto de un párrafo
// suele venir repartido en varias corridas (<w:r>) y en varias piezas de texto
// (<w:t>). Cuando las dos piezas están en la MISMA corrida, el parser se
// queda solo con la última.
func TestDOCXTextBeforeABreakIsLost(t *testing.T) {
	doc := parseDOCXBody(t, `<w:p><w:r><w:t>linea</w:t><w:br/><w:t>lineb</w:t></w:r></w:p>`)
	body := doc.Sections[0].Body()
	// BUG: las dos <w:t> de la misma corrida no se concatenan: la segunda
	// pisa a la primera y "linea" se pierde del índice. Es contenido que el
	// autor escribió y que nadie puede buscar. Cuando el parser las una,
	// invertir este test.
	if body != "lineb" {
		t.Fatalf("body %q", body)
	}
}

// TestDOCXTabBetweenRunsGluesTheWords: el tabulador de Word (<w:tab/>) no
// es un espacio para el parser: las palabras de los dos lados quedan pegadas
// y el tokenizador cuenta una donde el autor escribió dos.
func TestDOCXTabBetweenRunsGluesTheWords(t *testing.T) {
	doc := parseDOCXBody(t, `<w:p><w:r><w:t>uno</w:t></w:r><w:r><w:tab/><w:t>dos</w:t></w:r></w:p>`)
	body := doc.Sections[0].Body()
	// BUG: el tabulador (<w:tab/>) se pierde y las palabras quedan pegadas
	// ("unodos" es una sola palabra para el tokenizador). Cuando el parser
	// lo respete, invertir este test.
	if body != "unodos" {
		t.Fatalf("body %q", body)
	}
}

// TestDOCXHyperlinkTextIsMovedToTheEnd: el texto de un enlace va en su lugar
// dentro del párrafo.
func TestDOCXHyperlinkTextIsMovedToTheEnd(t *testing.T) {
	doc := parseDOCXBody(t,
		`<w:p><w:r><w:t>antes </w:t></w:r><w:hyperlink><w:r><w:t>LINK</w:t></w:r></w:hyperlink><w:r><w:t>despues</w:t></w:r></w:p>`)
	body := doc.Sections[0].Body()
	// BUG: el texto del enlace se escribe DESPUÉS de las corridas normales
	// ("antes despuesLINK"), así que el párrafo del índice tiene las
	// palabras en otro orden del que escribió el autor. Cuando el parser
	// respete el orden, invertir este test.
	if body != "antes despuesLINK" {
		t.Fatalf("body %q", body)
	}
}

// TestDOCXHeadingStyleWithSpaceIsLevelOne: "Heading 1" (con espacio) es el
// nombre real del estilo en Word en inglés.
func TestDOCXHeadingStyleWithSpaceIsLevelOne(t *testing.T) {
	doc := parseDOCXBody(t,
		`<w:p><w:pPr><w:pStyle w:val="Heading 1"/></w:pPr><w:r><w:t>Manual</w:t></w:r></w:p>`+
			`<w:p><w:r><w:t>Texto.</w:t></w:r></w:p>`)
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[0].Level != 1 || doc.Sections[0].Heading != "Manual" {
		t.Fatalf("section %+v", doc.Sections[0])
	}
	if doc.Sections[0].Body() != "Texto." {
		t.Fatalf("body %q", doc.Sections[0].Body())
	}
	if doc.Title != "Manual" {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestEPUBWithASpineThatPointsToAMissingChapterKeepsTheOthers: un spine que
// nombra un capítulo inexistente no debe perder el resto del libro.
func TestEPUBWithASpineThatPointsToAMissingChapterKeepsTheOthers(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="a" href="a.xhtml"/><item id="b" href="b.xhtml"/>`, `<itemref idref="missing"/><itemref idref="b"/><itemref idref="a"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1><p>texto a</p></body></html>`,
		"OEBPS/b.xhtml":          `<html><body><h1>B</h1><p>texto b</p></body></html>`,
	})
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	if doc.Sections[0].Heading != "B" || doc.Sections[1].Heading != "A" {
		t.Fatalf("order %+v", doc.Sections)
	}
}

// TestPDFInvalidUTF8ReachesTheBody: pdftotext puede devolver bytes que no
// son UTF-8 válido y el parser los copia tal cual al cuerpo del chunk.
func TestPDFInvalidUTF8ReachesTheBody(t *testing.T) {
	fakePdftotext(t, []byte("caf\xff\xe1 texto\n"))
	doc := parsePDF(t, "x.pdf")
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %d: %+v", len(doc.Sections), doc.Sections)
	}
	body := doc.Sections[0].Body()
	// BUG: el PDF no sanea el UTF-8 inválido (BUG-12 lo arregló en
	// markdown.go y text.go, pero no en pdf.go ni en html.go): los bytes
	// inválidos llegan al cuerpo del chunk y el tokenizador del modelo los
	// decodifica como basura. Cuando el parser los reemplace, invertir este
	// test.
	if utf8.ValidString(body) {
		t.Fatalf("body %q: the invalid UTF-8 was sanitized", body)
	}
	if !strings.Contains(body, "\xff") {
		t.Fatalf("body %q: the invalid byte did not survive", body)
	}
}

// TestPDFWithOnlyWhitespaceIsFlaggedForOCR: una capa de texto con solo
// espacios no es texto.
func TestPDFWithOnlyWhitespaceIsFlaggedForOCR(t *testing.T) {
	fakePdftotext(t, []byte("   \n\n\t\n"))
	doc := parsePDF(t, "x.pdf")
	if doc.Meta["needs_ocr"] != "true" {
		t.Fatalf("meta %+v", doc.Meta)
	}
	if len(doc.Sections) != 0 {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestPDFWithoutATextLayerKeepsTheTitle: un PDF sin capa de texto conserva el
// nombre del archivo como título y se marca para OCR.
func TestPDFWithoutATextLayerKeepsTheTitle(t *testing.T) {
	fakePdftotext(t, []byte(""))
	doc := parsePDF(t, "informe anual.pdf")
	if doc.Title != "informe anual" {
		t.Fatalf("title %q", doc.Title)
	}
	if doc.Meta["needs_ocr"] != "true" {
		t.Fatalf("meta %+v", doc.Meta)
	}
}

// TestHTMLInvalidUTF8ReachesTheBody: un HTML con bytes inválidos los lleva
// hasta el chunk.
func TestHTMLInvalidUTF8ReachesTheBody(t *testing.T) {
	doc := parseHTML(t, "g.html", "<html><body><p>bad \xff byte</p></body></html>")
	body := allBody(doc)
	// BUG: html.go no sanea el UTF-8 inválido (BUG-12 lo arregló en
	// markdown.go y text.go, pero no en html.go): los bytes inválidos
	// llegan al cuerpo del chunk. Cuando el parser los reemplace, invertir
	// este test.
	if utf8.ValidString(body) {
		t.Fatalf("body %q: the invalid UTF-8 was sanitized", body)
	}
	if !strings.Contains(body, "\xff") {
		t.Fatalf("body %q: the invalid byte did not survive", body)
	}
}

// TestHTMLUnclosedTitleSwallowsTheBody: el <title> de un HTML que nunca se
// cierra se come el resto del documento.
func TestHTMLUnclosedTitleSwallowsTheBody(t *testing.T) {
	doc := parseHTML(t, "g.html", "<html><head><title>Sin cerrar<body><p>texto</p></body></html>")
	// BUG: el <title> sin cerrar convierte el resto del documento en título
	// y deja el cuerpo vacío: el archivo se indexa sin una sola sección, así
	// que su contenido no se puede buscar. Cuando el parser lo cierre,
	// invertir este test.
	if len(doc.Sections) != 0 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if !strings.HasPrefix(doc.Title, "Sin cerrar") {
		t.Fatalf("title %q", doc.Title)
	}
	if !strings.Contains(doc.Title, "texto") {
		t.Fatalf("title %q: the body was not swallowed", doc.Title)
	}
}

// TestHTMLUnclosedNavDropsTheRestOfTheDocument: el <nav> sin cerrar deja el
// contador de "saltar" arriba y todo lo que viene después se descarta.
func TestHTMLUnclosedNavDropsTheRestOfTheDocument(t *testing.T) {
	doc := parseHTML(t, "g.html", "<html><body><nav><a>Menu</a><h1>Titulo</h1><p>texto</p></body></html>")
	// BUG: un <nav> (o <script>, <style>, <header>, <footer>) sin cerrar deja
	// el contador de salto arriba y TODO el resto del documento se descarta
	// en silencio: el archivo se indexa sin secciones. Cuando el parser
	// lo arregle, invertir este test.
	if len(doc.Sections) != 0 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if strings.Contains(doc.Title, "Titulo") {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestHTMLWithoutAnExtensionKeepsTheWholeNameAsTitle: el nombre del
// documento sin extensión es el título.
func TestHTMLWithoutAnExtensionKeepsTheWholeNameAsTitle(t *testing.T) {
	doc := parseHTML(t, "index", "<html><body><p>x</p></body></html>")
	if doc.Title != "index" {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestHTMLKeepsTheBlankLinesInsideASection: las líneas en blanco del cuerpo
// se conservan: separan los párrafos del mismo heading.
func TestHTMLKeepsTheBlankLinesInsideASection(t *testing.T) {
	doc := parseHTML(t, "n.html", "<html><body><h1>T</h1><p>uno</p><p></p><p>dos</p></body></html>")
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if !strings.Contains(doc.Sections[0].Body(), "uno") || !strings.Contains(doc.Sections[0].Body(), "dos") {
		t.Fatalf("body %q", doc.Sections[0].Body())
	}
}

// TestEPUBWithAContainerWhoseMediaTypeIsNotTheOPFKeepsTheAlphabeticalOrder:
// un container.xml que no declara el media-type del OPF no puede usar el
// spine: el orden pasa a ser el de los nombres.
func TestEPUBWithAContainerWhoseMediaTypeIsNotTheOPFKeepsTheAlphabeticalOrder(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="b" href="b.xhtml"/><item id="a" href="a.xhtml"/>`, `<itemref idref="b"/><itemref idref="a"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1></body></html>`,
		"OEBPS/b.xhtml":          `<html><body><h1>B</h1></body></html>`,
	})
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "A" || doc.Sections[1].Heading != "B" {
		t.Fatalf("order %+v: without a usable OPF the names decide", doc.Sections)
	}
}

// TestEPUBWithASpineThatNamesAChapterThatIsNotInTheZipKeepsTheOthers: el
// spine puede nombrar un item que no está en el contenedor.
func TestEPUBWithASpineThatNamesAChapterThatIsNotInTheZipKeepsTheOthers(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="gone" href="gone.xhtml"/><item id="a" href="a.xhtml"/>`, `<itemref idref="gone"/><itemref idref="a"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestEPUBWithTheSameChapterTwiceInTheSpineKeepsOneCopy: un spine que
// nombra el mismo capítulo dos veces no lo duplica.
func TestEPUBWithTheSameChapterTwiceInTheSpineKeepsOneCopy(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="a" href="a.xhtml"/>`, `<itemref idref="a"/><itemref idref="a"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v: the chapter was duplicated", doc.Sections)
	}
}

// TestEPUBWithAnEncodedHrefResolvesTheChapter: el href del manifest puede
// venir con escapes de URL.
func TestEPUBWithAnEncodedHrefResolvesTheChapter(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml":   epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":        epubOPF(`<item id="a" href="cap%C3%ADtulo%20uno.xhtml"/>`, `<itemref idref="a"/>`),
		"OEBPS/capítulo uno.xhtml": `<html><body><h1>Uno</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "Uno" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestDOCXHeadingWithNoTextUsesTheParagraphText: un párrafo con estilo de
// heading pero sin texto propio usa el texto del párrafo.
func TestDOCXHeadingWithNoTextUsesTheParagraphText(t *testing.T) {
	doc := parseDOCXBody(t, `<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Sin texto propio</w:t></w:r></w:p>`)
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "Sin texto propio" {
		t.Fatalf("heading %q", doc.Sections[0].Heading)
	}
}

// TestDOCXWithAnEmptyParagraphAfterAHeadingKeepsTheBlankLine: un párrafo
// vacío entre dos textos deja una línea en blanco.
func TestDOCXWithAnEmptyParagraphAfterAHeadingKeepsTheBlankLine(t *testing.T) {
	doc := parseDOCXBody(t,
		`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>T</w:t></w:r></w:p>`+
			`<w:p></w:p>`+
			`<w:p><w:r><w:t>despues</w:t></w:r></w:p>`)
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if !strings.Contains(doc.Sections[0].Body(), "despues") {
		t.Fatalf("body %q", doc.Sections[0].Body())
	}
}

// TestDOCXWithAHeadingOfLevelOneAfterALevelTwoPopsTheStack: un heading de
// nivel 1 después de uno de nivel 2 cierra el nivel 2.
func TestDOCXWithAHeadingOfLevelOneAfterALevelTwoPopsTheStack(t *testing.T) {
	doc := parseDOCXBody(t,
		`<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>B</w:t></w:r></w:p>`+
			`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>A</w:t></w:r></w:p>`)
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[1].Path != "A" {
		t.Fatalf("path %q: the level 2 breadcrumb did not close", doc.Sections[1].Path)
	}
}

// TestDOCXWithAnEmptyHeadingParagraphHasNoText: un párrafo con estilo de
// heading y sin texto no inventa un título.
func TestDOCXWithAnEmptyHeadingParagraphHasNoText(t *testing.T) {
	doc := parseDOCXBody(t,
		`<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr></w:p>`+
			`<w:p><w:r><w:t>cuerpo</w:t></w:r></w:p>`)
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "" {
		t.Fatalf("heading %q", doc.Sections[0].Heading)
	}
}

// TestDOCXWithARowWithoutCellsIsSkipped: una fila de tabla sin celdas no
// inventa una línea.
func TestDOCXWithARowWithoutCellsIsSkipped(t *testing.T) {
	doc := parseDOCXBody(t,
		`<w:tbl><w:tr></w:tr><w:tr><w:tc><w:p><w:r><w:t>celda</w:t></w:r></w:p></w:tc></w:tr></w:tbl>`)
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if !strings.Contains(doc.Sections[0].Body(), "celda") {
		t.Fatalf("body %q", doc.Sections[0].Body())
	}
}

// TestDOCXWithMismatchedTagsInsideAParagraphFails: el XML roto se reporta.
func TestDOCXWithMismatchedTagsInsideAParagraphFails(t *testing.T) {
	path := writeDOCXFiles(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="x"><w:body><w:p><w:b></w:p></w:body></w:document>`,
	})
	_, err := DOCX{}.Parse(context.Background(), path, "d.docx")
	if err == nil {
		t.Fatal("expected an error for the mismatched XML")
	}
	if !strings.Contains(err.Error(), "d.docx") {
		t.Fatalf("err = %v", err)
	}
}

// TestDOCXWithMismatchedTagsInsideATableFails: el XML roto de una tabla se
// reporta.
func TestDOCXWithMismatchedTagsInsideATableFails(t *testing.T) {
	path := writeDOCXFiles(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="x"><w:body><w:tbl><w:tr><w:tc><w:b></w:tbl></w:body></w:document>`,
	})
	_, err := DOCX{}.Parse(context.Background(), path, "d.docx")
	if err == nil {
		t.Fatal("expected an error for the mismatched XML")
	}
	if !strings.Contains(err.Error(), "d.docx") {
		t.Fatalf("err = %v", err)
	}
}

// TestAnEPUBWhoseContainerPointsToAMissingOPFFallsBackToTheNames: el
// container.xml puede apuntar a un OPF que no está en el zip.
func TestAnEPUBWhoseContainerPointsToAMissingOPFFallsBackToTheNames(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/no-existe.opf", "application/oebps-package+xml"),
		"b.xhtml":                `<html><body><h1>B</h1></body></html>`,
		"a.xhtml":                `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "A" {
		t.Fatalf("order %+v: without a readable OPF the names decide", doc.Sections)
	}
}

// TestAnEPUBWithABrokenOPFFallsBackToTheNames: un OPF que no es XML válido.
func TestAnEPUBWithABrokenOPFFallsBackToTheNames(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      `<?xml version="1.0"?><package><manifest><item`,
		"a.xhtml":                `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestAnEPUBWithABrokenContainerFallsBackToTheNames: un container.xml que no
// es XML válido.
func TestAnEPUBWithABrokenContainerFallsBackToTheNames(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?><container><rootfiles>`,
		"a.xhtml":                `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestAnEPUBWithAContainerWithoutFullPathFallsBackToTheNames: un rootfile
// sin `full-path` no sirve.
func TestAnEPUBWithAContainerWithoutFullPathFallsBackToTheNames(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"a.xhtml":                `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestAnEPUBWithAnOPFAtTheRootResolvesTheHrefAsIs: el OPF puede estar en la
// raíz del zip y entonces el href no lleva directorio.
func TestAnEPUBWithAnOPFAtTheRootResolvesTheHrefAsIs(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("content.opf", "application/oebps-package+xml"),
		"content.opf":            `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf"><manifest><item id="a" href="a.xhtml"/></manifest><spine><itemref idref="a"/></spine></package>`,
		"a.xhtml":                `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestAnEPUBWithAnHrefWithAFragmentResolvesTheChapter: el href puede venir
// con un ancla.
func TestAnEPUBWithAnHrefWithAFragmentResolvesTheChapter(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="a" href="a.xhtml#capitulo"/>`, `<itemref idref="a"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestAnEPUBWithAnEmptyHrefSkipsTheChapter: un item sin href no es un
// capítulo.
func TestAnEPUBWithAnEmptyHrefSkipsTheChapter(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="vacio" href=""/><item id="a" href="a.xhtml"/>`, `<itemref idref="vacio"/><itemref idref="a"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1></body></html>`,
	})
	if len(doc.Sections) != 1 || doc.Sections[0].Heading != "A" {
		t.Fatalf("sections %+v", doc.Sections)
	}
}

// TestAnEPUBWhoseSpineDoesNotMentionEveryChapterKeepsTheRestAtTheEnd: los
// capítulos que el spine no nombra quedan al final, en orden alfabético.
func TestAnEPUBWhoseSpineDoesNotMentionEveryChapterKeepsTheRestAtTheEnd(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"META-INF/container.xml": epubContainer("OEBPS/content.opf", "application/oebps-package+xml"),
		"OEBPS/content.opf":      epubOPF(`<item id="z" href="z.xhtml"/><item id="a" href="a.xhtml"/>`, `<itemref idref="z"/>`),
		"OEBPS/a.xhtml":          `<html><body><h1>A</h1></body></html>`,
		"OEBPS/z.xhtml":          `<html><body><h1>Z</h1></body></html>`,
	})
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[0].Heading != "Z" || doc.Sections[1].Heading != "A" {
		t.Fatalf("order %+v: the chapter out of the spine goes last", doc.Sections)
	}
}

// TestAnEPUBWithNoHeadingUsesTheChapterTitle: sin headings, el título sale
// del <title> del capítulo.
func TestAnEPUBWithNoHeadingUsesTheChapterTitle(t *testing.T) {
	doc := parseEPUB(t, map[string]string{
		"c1.xhtml": `<html><head><title>El titulo</title></head><body><p>solo texto</p></body></html>`,
	})
	if doc.Title != "El titulo" {
		t.Fatalf("title %q", doc.Title)
	}
}

// TestAnHTMLWithAnH2AfterAnH1ClosesTheH1: un heading de nivel 1 después de
// uno de nivel 2 cierra el nivel 2.
func TestAnHTMLWithAnH2AfterAnH1ClosesTheH1(t *testing.T) {
	doc := parseHTML(t, "n.html", "<html><body><h2>B</h2><h1>A</h1><p>x</p></body></html>")
	if len(doc.Sections) != 2 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if doc.Sections[1].Path != "A" {
		t.Fatalf("path %q", doc.Sections[1].Path)
	}
}

// TestAnHTMLWithATrailingEmptyParagraphDropsTheBlankLine: la línea en
// blanco del final no queda en el cuerpo.
func TestAnHTMLWithATrailingEmptyParagraphDropsTheBlankLine(t *testing.T) {
	doc := parseHTML(t, "n.html", "<html><body><h1>T</h1><p>uno</p><p></p></body></html>")
	if len(doc.Sections) != 1 {
		t.Fatalf("sections %+v", doc.Sections)
	}
	if strings.HasSuffix(doc.Sections[0].Body(), "\n") {
		t.Fatalf("body %q: the trailing blank line stayed", doc.Sections[0].Body())
	}
}

// ------------------------------------------------------------- helpers ----

// parseDOCXBody builds a .docx with a single body and returns the document.
func parseDOCXBody(t *testing.T, body string) Document {
	t.Helper()
	path := writeDOCXFiles(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`,
	})
	doc, err := DOCX{}.Parse(context.Background(), path, "doc.docx")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// parseMarkdown writes a Markdown file and parses it.
func parseMarkdown(t *testing.T, name, body string) Document {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := Markdown{}.Parse(context.Background(), path, name)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// fakePdftotext puts a pdftotext in the PATH that prints the given bytes and
// ignores its arguments. The PDF parser resolves the binary with LookPath,
// so the fake is the only way to test the text layer without poppler.
func fakePdftotext(t *testing.T, out []byte) {
	t.Helper()
	dir := t.TempDir()
	fixture := filepath.Join(dir, "salida.bin")
	if err := os.WriteFile(fixture, out, 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "pdftotext")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat '"+fixture+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

// parsePDF writes a file that only has to exist and parses it as a PDF.
func parsePDF(t *testing.T, name string) Document {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := PDF{}.Parse(context.Background(), path, name)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// epubContainer is the META-INF/container.xml of a book whose OPF lives at
// opfPath with the given media type.
func epubContainer(opfPath, mediaType string) string {
	return `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="` + opfPath + `" media-type="` + mediaType + `"/></rootfiles></container>`
}

// epubOPF is the package document of a book with the given manifest items
// and spine.
func epubOPF(items, spine string) string {
	return `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf"><manifest>` + items + `</manifest><spine>` + spine + `</spine></package>`
}

// parseEPUB writes an EPUB with the given files and parses it.
func parseEPUB(t *testing.T, files map[string]string) Document {
	t.Helper()
	doc, err := EPUB{}.Parse(context.Background(), writeEPUBFiles(t, files), "b.epub")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// parseHTML writes an HTML file with the given body and parses it.
func parseHTML(t *testing.T, name, body string) Document {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := HTML{}.Parse(context.Background(), path, name)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}
