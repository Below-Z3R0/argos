# `internal/parse` — qué prueba cada test

Estado: **6 archivos de test**, ~110 casos.
Cobertura: `internal/parse` **81.5 % → 94.0 %** · `internal/parse/layout` **63.0 % → 82.6 %**.

Todos los tests son deterministas: corpus sintético en `t.TempDir()`, sin red (el único
servicio HTTP es un `httptest` local), sin acceso al vault, sin fixtures externos. Los
tests de PDF **generan el PDF dentro del test** (`minimalPDF`, en
`formats_extra_test.go`), así que no dependen de ningún archivo del sistema.

---

## Mapa de archivos

| Archivo | Qué cubre |
|---|---|
| `parse_test.go` | el dispatcher y el pipeline de Markdown (preexistente) |
| `formats_test.go` | un test por formato: text, html, docx, epub, pdf (preexistente; los helpers `writeDOCX`/`writeEPUB` ahora delegan en los de `formats_extra_test.go`) |
| `registry_extra_test.go` | `Registry`, `NormalizeExt`, dispatch genérico |
| `markdown_extra_test.go` | frontmatter, headings, fences, wikilinks, tablas |
| `formats_extra_test.go` | HTML, text, DOCX, EPUB, PDF (casos de error y borde) |
| `behaviour_test.go` | **pina cada bug de `bugs.md`** |
| `layout/client_test.go` | cliente de docling: JSON, markdown, error, sin URL (preexistente) |
| `layout/client_extra_test.go` | contrato multipart, timeouts, formas de respuesta |

---

## `parse_test.go` (preexistente, sin cambios)

| Test | Qué afirma |
|---|---|
| `TestMarkdownFrontmatterAndSections` | frontmatter → `Title`/`Lang`/`Tags`; 4 secciones; el preámbulo (nivel 0) se conserva; las migas son `"A > B"` y `"A > B > C"`; la línea del heading **no** entra en el cuerpo |
| `TestMarkdownTitleFallsBackToHeading` | sin `title` en el frontmatter, el título sale del primer `#` |
| `TestMarkdownTitleFallsBackToFilename` | sin heading, el título sale del nombre del archivo sin extensión |
| `TestUnclosedFrontmatterIsBody` | un `---` sin cierre **no** se interpreta como frontmatter |
| `TestHeadingNeedsSpace` | `#NoEsHeading` no es un heading |
| `TestRegistryDispatch` | `.md` y `.pdf` están registrados; extensión desconocida ⇒ `ErrNoParser` |
| `TestHeadingInsideCodeFence` | un `#` de shell dentro de un fence no es un heading; el heading real sobrevive |

---

## `formats_test.go` (preexistente)

| Test | Qué afirma |
|---|---|
| `TestTextParser` | título desde el nombre; una sección con el contenido |
| `TestHTMLHeadings` | `h1`–`h3` → secciones con migas; el `<script>` no se filtra al cuerpo |
| `TestDOCXHeadings` | `Heading1` y `Ttulo2` (estilo español) → secciones con migas |
| `TestEPUBChapter` | el capítulo XHTML se parsea; el título sale del `h1` |
| `TestPDFRequiresBinario` | **skipea** si `pdftotext` está instalado; si no, el error menciona poppler |
| `TestRegistryKnowsEveryFormat` | los 6 formatos del registry por defecto |

> Nota: `TestPDFRequiresBinario` **siempre skipea** en esta máquina (poppler instalado).
> La cobertura real de `pdf.go` la dan los tests de `formats_extra_test.go`.

---

## `registry_extra_test.go` (nuevo)

| Test | Qué afirma |
|---|---|
| `TestNormalizeExt` | `"md"`, `".md"`, `".MD"`, `"  .PdF  "` → forma normalizada; `""` y `"   "` → `""` |
| `TestRegistryExtensionsAreSorted` | las 9 extensiones del registry, ordenadas y sin duplicados |
| `TestRegistryLookupIsCaseInsensitive` | `.md`/`.MD`/`.Md` resuelven; sin extensión, `Makefile`, `a.` y `.hidden` no |
| `TestRegistryParseDispatchesToRegisteredParser` | `Parse` llama al parser registrado (vía un parser fake, sin disco) |
| `TestRegistryParsePropagatesParserError` | el error del parser sube sin envolver |
| `TestRegistryParseUnknownExtension` | `ErrNoParser` + la extensión en el mensaje |
| `TestRegistryParseMissingFilePropagatesError` | un archivo inexistente devuelve `os.ErrNotExist` (no un error genérico) |
| `TestSectionBody` | `Section.Body()` une las líneas con `\n` |

---

## `markdown_extra_test.go` (nuevo)

### El frontmatter

| Test | Qué afirma |
|---|---|
| **`TestFrontmatterIsStrippedFromBody`** | **el test más importante del módulo**: ni `title:`, ni `tags:`, ni el `---`(initial) llegan al cuerpo de ninguna sección. Es el que garantiza que el frontmatter **no** contamine el embedding de los 6737 `.md` |
| `TestWikilinksArePreservedVerbatim` | `[[Nota]]` y `[[Nota\|alias]]` llegan literales al texto |
| `TestMarkdownTablesAndListsArePreserved` | tablas y listas se conservan tal cual |
| `TestFrontmatterAfterBlankLineIsNotFrontmatter` | con una línea en blanco delante, el YAML **no** se detecta y queda en el cuerpo (BUG-03) |
| `TestInvalidYAMLFrontmatterIsDroppedSilently` | YAML inválido ⇒ metadatos vacíos, bloque igual fuera del cuerpo, sin error (BUG-01) |
| `TestHorizontalRuleAtTheTopSwallowsTheBody` | un `---` inicial seguido de otro `---` se come el párrafo intermedio (BUG-02) |
| `TestFrontmatterWithNestedFields` | los campos escalares pasan a `Meta`; un mapa anidado se stringifica entero (`map[autor:yo]`) |
| `TestFrontmatterTagsAsScalarString` | `tags: uno` (string, no lista) ⇒ `Tags = ["uno"]` |
| `TestFrontmatterTagsAsInvalidType` | `tags:` como mapa ⇒ `Tags = nil`, sin panic |
| `TestFrontmatterLangIsRead` | `lang` ⇒ `Document.Lang` |

### Headings, fences y estructura

| Test | Qué afirma |
|---|---|
| `TestMarkdownStringParsesInMemory` | `MarkdownString` (la ruta de docling) parsea frontmatter y headings igual que el parser de archivo |
| `TestMarkdownStringNormalizesCRLF` | `\r\n` → `\n` |
| `TestHeadingLevelsAboveSixAreNotHeadings` | `#######` no es un heading |
| `TestIndentedHeadingIsCodeBlock` | 4 espacios de indentación ⇒ bloque de código, no heading |
| `TestEmptyHeadingKeepsTheSection` | un `#` solo abre sección igual |
| `TestFenceInsideFenceDoesNotClose` | un ` ``` ` dentro de un `~~~` no cierra el fence |
| `TestPreambleIsDroppedWhenEmpty` | el preámbulo vacío no genera sección |
| `TestHeadingLineNeverEntersTheBody` | el heading no se cuela en su propia sección |

---

## `formats_extra_test.go` (nuevo)

### HTML

| Test | Qué afirma |
|---|---|
| `TestHTMLDropsScriptAndStyle` | `<script>` y `<style>` no llegan al cuerpo; el texto visible sí |
| `TestHTMLKeepsNavAndFooter` | `<nav>` y `<footer>` **sí** llegan (comportamiento actual, BUG-05) |
| `TestHTMLHeadingsUpToH6` | los 6 niveles son secciones, con la miga completa |
| `TestHTMLTitleFallsBackToFileName` | sin `h1`, el título sale del nombre del archivo |
| `TestHTMLEntitiesAreDecoded` | `&eacute;` → `é`; las entidades no quedan en el texto |
| `TestHTMLEmptyDocument` | un HTML vacío da 0 secciones y el título del archivo |
| `TestHTMLMissingFile` | archivo inexistente ⇒ error |

### Text

| Test | Qué afirma |
|---|---|
| `TestTextNormalizesCRLF` | `\r\n` → `\n` |
| `TestTextEmptyFile` | un `.txt` vacío da una sección con cuerpo vacío |
| `TestTextMissingFile` | archivo inexistente ⇒ error |

### DOCX

| Test | Qué afirma |
|---|---|
| `TestDOCXHyperlinkTextIsKept` | el texto dentro de `w:hyperlink` se conserva (si no, los enlaces de Word desaparecerían) |
| `TestDOCXMissingDocumentXML` | sin `word/document.xml` ⇒ error explícito que lo nombra |
| `TestDOCXBrokenXML` | XML malformado ⇒ error |
| `TestDOCXNotAZip` | un `.docx` que no es ZIP ⇒ error |
| `TestDOCXTitleStyleIsLevelOne` | el estilo `Title` es un heading de nivel 1 y da el título |
| `TestDOCXEmptyParagraphIsDropped` | un párrafo vacío no ensucia el cuerpo |

### EPUB

| Test | Qué afirma |
|---|---|
| `TestEPUBChaptersAreSortedByName` | los capítulos se ordenan por nombre; el CSS se ignora; el título sale del primer heading |
| `TestEPUBWithoutChapters` | un EPUB sin XHTML ⇒ error "no XHTML chapters" |
| `TestEPUBNotAZip` | un `.epub` que no es ZIP ⇒ error |

### PDF

| Test | Qué afirma |
|---|---|
| **`TestPDFNeedsOCRFlag`** | un PDF **sin capa de texto** ⇒ `Meta["needs_ocr"] == "true"` y 0 secciones, **sin error**. El PDF mínimo se genera en el test (`minimalPDFNoText`) |
| `TestPDFExtractsTextLayer` | un PDF con texto ⇒ una sección con el texto, y **sin** `needs_ocr` |
| `TestPDFCorruptFileFails` | un PDF roto ⇒ error que menciona el archivo |

> Los tres **skipean** si `pdftotext` no está instalado. En una máquina con poppler cubren
> el 88.9 % de `pdf.go`.

---

## `behaviour_test.go` (nuevo)

Cada test **pina un bug documentado en `bugs.md`**: afirma el comportamiento **actual**, no
el deseado. Si uno falla, el bug fue arreglado y hay que actualizar `bugs.md`.

| Test | Bug que pina |
|---|---|
| `TestBehaviourBOMHidesFrontmatter` | BUG-03: el BOM impide detectar el frontmatter y el YAML queda en el cuerpo |
| `TestBehaviourHTMLTitleGoesToTheBody` | BUG-04: el `<title>` va al cuerpo y el título cae al nombre del archivo |
| `TestBehaviourHTMLNavIsNotStripped` | BUG-05: nav y footer no se limpian |
| `TestBehaviourDOCXTableContentIsLost` | BUG-06: el contenido de las tablas de Word se pierde |
| `TestBehaviourEPUBOrderIsAlphabetical` | BUG-07: `chapter10` va antes que `chapter2` |
| `TestBehaviourInvalidUTF8ReachesTheBody` | BUG-12: los bytes UTF-8 inválidos llegan al cuerpo |
| `TestBehaviourHugeLineAbortsTheFile` | BUG-13: una línea de 9 MiB aborta el archivo entero |

---

## `layout/client_test.go` (preexistente, sin cambios)

| Test | Qué afirma |
|---|---|
| `TestConvertJSON` | la respuesta `{"document":{"md_content":...}}` se parsea; el multipart trae el archivo y `do_ocr=true` |
| `TestConvertMarkdownBody` | `Content-Type: text/markdown` ⇒ el cuerpo crudo es el Markdown |
| `TestConvertErrorStatus` | un 500 ⇒ error |
| `TestConvertWithoutURL` | sin URL ⇒ error |

---

## `layout/client_extra_test.go` (nuevo)

| Test | Qué afirma |
|---|---|
| **`TestConvertSendsAllFormFields`** | el contrato con docling: `to_formats=md`, `do_ocr=true`, `table_mode=fast`, `image_export_mode=placeholder`, y el archivo subido con su nombre. Si docling deja de recibir esos campos, el OCR y el análisis de tablas se apagan en silencio |
| `TestConvertTopLevelMDContent` | se acepta el `md_content` de primer nivel |
| `TestConvertTextPlainBody` | `Content-Type: text/plain` ⇒ el cuerpo crudo es el Markdown |
| `TestConvertJSONWithoutMarkdown` | JSON sin `md_content` ⇒ error "no markdown content" |
| `TestConvertInvalidJSON` | JSON inválido ⇒ error "unexpected response" |
| `TestConvertErrorStatusIncludesBody` | el error incluye el status y el cuerpo del servidor |
| `TestConvertMissingFile` | archivo inexistente ⇒ `os.ErrNotExist` |
| `TestConvertUnreachableServer` | el servidor caído ⇒ error `layout:` |
| **`TestConvertRespectsContextCancellation`** | el request está atado al contexto del llamador: un contexto cancelado aborta la subida en < 1,5 s en vez de colgar |
| `TestConvertHasAClientTimeout` | el cliente tiene timeout distinto de cero (hoy 10 min — BUG-10) |
| `TestNewTrimsTrailingSlash` | `New` normaliza la URL base |
| `TestTruncate` | el truncado a 200 bytes agrega `…` solo cuando hace falta |

---

## Qué falta (y por qué no está)

| Hueco | Motivo |
|---|---|
| PDF real del vault | requiere el vault; se cubre con un PDF mínimo generado en el test |
| `pdftotext` ausente | los tests de PDF skipean; el camino del error ("pdftotext no instalado") **no** se puede ejercitar en una máquina que lo tiene instalado sin manipulated el `PATH` |
| Benchmarks | fuera del alcance del encargo |
| Fuzzing del frontmatter | `splitFrontmatter` es heurístico y ya tiene dos bugs (BUG-01, BUG-02): un `FuzzSplitFrontmatter` que verifique "lo que se descarta es YAML válido" sería el guardián natural |
| Integración con `chunk` | el contrato `Document` → `Chunk` está verificado en `internal/chunk`, no acá |

---

## Cómo correr

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/parse
go test ./internal/parse/... -cover -count=1
go test ./internal/parse/... -coverprofile=cov.out -count=1 && go tool cover -func=cov.out
go vet ./internal/parse/... && gofmt -l internal/parse/
```
