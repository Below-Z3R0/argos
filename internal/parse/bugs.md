# `internal/parse` — bugs y refactors

Todo lo que está abajo está **verificado con el código y, cuando el bug depende del
comportamiento en runtime, reproducido con un test**. La severidad es la que corresponde al
efecto real sobre el índice, no la que tendría en un servicio público.

Severidades: **alta** = pierde contenido del índice o cuelga el indexado · **media** =
degrada la calidad de la búsqueda o un formato queda sin soporte real · **baja** = ruido,
caso límite o deuda técnica.

---

## Tanda MED/BAJA — estado final (2026-11-23)

Trece de las catorce entradas quedaron **ARREGLADAS**, cada una con un commit propio y un
test que fallaba antes del arreglo y pasa después. La última (**BUG-14**) es un **PROPUESTA**:
el arreglo es del indexador, no de este módulo.

| ID | `archivo:línea` | Sev. | Estado | Commit | Qué cambió |
|---|---|---|---|---|---|
| BUG-01 | `markdown.go:82-99` | media | **ARREGLADO** | `cc06699` | el error de YAML viaja en `Meta["frontmatter_error"]` |
| BUG-02 | `markdown.go:84`, `:94` | media | **ARREGLADO** | `c9703ad` | un bloque inicial que no es YAML **se queda** en el cuerpo |
| BUG-03 | `markdown.go:82` | baja | **ARREGLADO** | `9008688` | BOM y línea en blanco ya no rompen la detección |
| BUG-04 | `html.go:117-133` | media | **ARREGLADO** | `26cd62a` | el `<title>` es el título del documento y no va al cuerpo |
| BUG-05 | `html.go:93` | media | **ARREGLADO** | `2fb0106` | `<nav>`, `<header>` y `<footer>` no llegan al embedding |
| BUG-06 | `docx.go:20-24` | media | **ARREGLADO** | `79a3980` | las tablas de Word se indexan (celda \| celda, una línea por fila) |
| BUG-07 | `epub.go:39` | baja | **ARREGLADO** | `61d6ecd` | los capítulos siguen el *spine* del OPF |
| BUG-08 | `pdf.go:27` | media | **ARREGLADO** | `9cc9750` | sin poppler el PDF se marca `needs_ocr` en vez de fallar |
| BUG-09 | `pdf.go:30` | baja | **ARREGLADO** | `8d4f91d` | `pdftotext` tiene timeout propio (30 s) |
| BUG-10 | `layout/client.go:28` | media | **ARREGLADO** | `a9e83af` | presupuesto de 5 min por archivo, configurable |
| BUG-11 | `layout/client.go:74` | baja | **ARREGLADO** | `e1e3d3f` | `ErrUnavailable` y `ErrTimeout` distinguen caído de lento |
| BUG-12 | `markdown.go:35-39`, `text.go:20` | media | **ARREGLADO** | `8d8cd66` | el UTF-8 inválido se reemplaza antes de indexar |
| BUG-13 | `markdown.go:36` | baja | **ARREGLADO** | `5fd0166` | una línea de 9 MiB ya no aborta el archivo |
| BUG-14 | `parse.go:73` | baja | **PROPUESTA** | — | el conteo de archivos saltados es del indexador |

Los tests que **pinnaban** el comportamiento defectuoso (`behaviour_test.go` y los de
`markdown_extra_test.go` / `formats_extra_test.go`) están **invertidos**: ahora afirman el
comportamiento correcto. No se borró ninguno.

---

## BUG-01 · `markdown.go:82-99` · YAML inválido en el frontmatter se pierde **en silencio** · **media** · **ARREGLADO** (`cc06699`)

```go
_ = yaml.Unmarshal([]byte(block), &meta)   // el error se descarta a propósito
```

`yaml.Unmarshal` devuelve el error, y el código lo tiraba con `_`. Si el YAML del frontmatter
está mal formado:

1. El bloque se eliminaba del cuerpo (`lines[end+1:]`), así que el texto no llegaba al embedding.
2. Pero `meta` quedaba **vacío**: se perdían `title`, `lang`, `tags` y todos los campos
   personalizados. El `Document` salía con `Title` del primer heading o del nombre del archivo.

**Por qué importa**: en un vault de 6737 archivos, un frontmatter con un tabulador en lugar de
espacios, una comilla sin cerrar o un `:` de más produce un documento sin título, sin `lang` y
sin `tags` en el payload de Qdrant. El archivo **se indexa igual**, así que el síntoma es
invisible.

**Qué cambió**: el error de YAML viaja en `doc.Meta["frontmatter_error"]`, que es un campo que
ya existe y que el indexador manda a Qdrant. Además el `Unmarshal` ahora parsea en un mapa
nuevo: un YAML roto ya no deja la mitad de los campos a medias.

**Test**: `TestInvalidYAMLFrontmatterIsReported` (`markdown_extra_test.go`) — antes afirmaba que
el error se perdía; ahora afirma que `Meta["frontmatter_error"]` no está vacío.

**Efecto lateral aceptado**: con el YAML roto, `title`, `lang` y `tags` siguen sin leerse (no
hay YAML válido que leer). Lo que cambia es que **ahora se ve**.

---

## BUG-02 · `markdown.go:84` + `markdown.go:94` · un `---` al principio del archivo se come el cuerpo · **media** · **ARREGLADO** (`c9703ad`)

El detector de frontmatter era puramente **heurístico**: si la primera línea es `---`, buscaba
el siguiente `---` y **todo lo que hubiera entre ambos se descartaba**, se interpretara como YAML
o no. El caso real: un archivo que **empieza con una regla horizontal** (`---`) y tiene otra más
abajo; el párrafo intermedio desaparecía del índice.

**Por qué importa**: pérdida silenciosa de contenido. Es la clase de bug más cara de un RAG: el
archivo aparece en los resultados, se puede citar, y el texto que se cita nunca estuvo.

**Qué cambió**: el bloque **solo se descarta si es YAML válido**. Si `yaml.Unmarshal` falla, el
`---` inicial se trata como texto y **el bloque se queda en el cuerpo**. Esto cierra BUG-01 y
BUG-02 con la misma regla: *lo que se descarta es YAML que se pudo parsear*.

**Efecto lateral aceptado**: un frontmatter con YAML roto ahora **queda en el cuerpo** (el YAML
crudo se indexa). Es el precio de no perder texto: el operador ve el error en
`Meta["frontmatter_error"]` y el contenido no desaparece.

**Test**: `TestHorizontalRuleAtTheTopKeepsTheBody` (`markdown_extra_test.go`) — antes afirmaba
que el párrafo *debía* ser tragado.

---

## BUG-03 · `markdown.go:82` · el frontmatter solo se detecta si es la **primera** línea · **baja** · **ARREGLADO** (`9008688`)

```go
if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
    return lines, meta
}
```

Un byte de orden de marca (BOM) al principio del archivo, o una línea en blanco antes del
`---`, hacían que el frontmatter **no se detectara**: el YAML quedaba **en el cuerpo** y se
indexaba como texto. Es lo contrario de lo que pasa en el caso normal, y la diferencia es
invisible para quien lee el código.

**Qué cambió**: el `---` de apertura se busca en la **primera línea no vacía** y se tolera el
BOM (que además se quita del cuerpo, en el caso normal y en el de YAML roto).

**Tests**: `TestBehaviourBOMDoesNotHideFrontmatter` (`behaviour_test.go`, invertido) y
`TestFrontmatterAfterBlankLineIsFrontmatter` (`markdown_extra_test.go`, invertido).

---

## BUG-04 · `html.go:117-133` · el `<title>` del HTML se indexa como si fuera cuerpo · **media** · **ARREGLADO** (`26cd62a`)

`sectionsFromHTML` no distinguía `<title>` del texto visible: el contenido de `<head><title>`
caía en el primer `current.Lines` y terminaba en el chunk, y el `Title` del documento caía al
nombre del archivo.

**Por qué importa**: el título de una página web es, por definición, el mejor resumen del
documento. Iba al payload de Qdrant como texto plano duplicado y **no** como `Title`.

**Qué cambió**: `sectionsFromHTML` devuelve además el contenido de `<title>` (con los espacios
colapsados) y **no lo deja en el cuerpo**. En `HTML.Parse` el título es, en orden de prioridad:
el `<title>`, el primer `h1`, el nombre del archivo. En `EPUB.Parse` el `<title>` del primer
capítulo es el último recurso, antes del nombre del archivo.

**Test**: `TestBehaviourHTMLTitleIsTheDocumentTitle` (`behaviour_test.go`, invertido).

---

## BUG-05 · `html.go:93` · `<nav>`, `<header>` y `<footer>` **no** se limpian · **media** · **ARREGLADO** (`2fb0106`)

Solo `<script>` y `<style>` se saltaban (`inSkip`). El resto del boilerplate —menú de
navegación, migas de pan, pie de página— **llegaba al embedding**.

**Por qué importa**: en HTML guardado (notas de lectura, artículos guardados), el menú es texto
repetido en cada página del mismo sitio. Como el chunker no deduplica entre documentos, cada
nota del sitio carga su copia del menú. Es ruido puro y compite con el contenido real en la
búsqueda por similitud.

**Qué cambió**: `<nav>`, `<header>` y `<footer>` se saltan con `<script>` y `<style>`.

**Efecto lateral aceptado**: si un sitio pone el `h1` del artículo **dentro** de `<header>`, ese
heading también se pierde (el título del documento sigue teniendo el `<title>`). Es el precio de
limpiar el boilerplate.

**Tests**: `TestBehaviourHTMLNavIsStripped` (`behaviour_test.go`, invertido) y
`TestHTMLDropsNavAndFooter` (`formats_extra_test.go`, invertido).

---

## BUG-06 · `docx.go:20-24` · el contenido de las **tablas** de Word se pierde entero · **media** · **ARREGLADO** (`79a3980`)

El struct `docxDocument` declaraba `Paragraphs []docxParagraph \`xml:"p"\``. `encoding/xml` con
`xml:"p"` solo matchea los `<w:p>` **hijos directos** de `<w:body>`. Los `<w:p>` que viven
dentro de `<w:tbl><w:tr><w:tc>` están un nivel más abajo y **no** se parseaban.

**Por qué importa**: en informes y documentación técnica la tabla es con frecuencia la
información principal. Se indexaba el texto alrededor y se perdía el dato, sin error ni aviso.

**Qué cambió**: el cuerpo del documento se recorre **elemento por elemento** con
`xml.Decoder` en vez de decodificarlo en un struct: así el orden del documento se respeta y las
tablas se ven. Cada fila de la tabla se convierte en una línea con las celdas separadas por
` | `; las celdas vacías se descartan y una fila sin texto no genera línea. Los párrafos de una
celda se unen con un espacio.

**Tests**: `TestBehaviourDOCXTableContentIsKept` (`behaviour_test.go`, invertido) y
`TestDOCXTableRowsAreKept` (`formats_extra_test.go`, nuevo).

---

## BUG-07 · `epub.go:39` · el orden de capítulos es **alfabético**, no el del libro · **baja** · **ARREGLADO** (`61d6ecd`)

```go
sort.Strings(names)
```

El orden real de un EPUB está en el **spine** del `content.opf`. Ordenando por nombre de
archivo, `chapter10.xhtml` va antes que `chapter2.xhtml`.

**Qué cambió**: se lee `META-INF/container.xml` → el `rootfile` → el OPF → `manifest` + `spine`,
y los capítulos se ordenan como los dice el spine. Los `href` se resuelven relativos al
directorio del OPF y se des-escapan (`%20`). **Si no hay container, OPF o spine legible, el
comportamiento anterior (alfabético) se mantiene**: un EPUB raro no falla por esto.

**Efecto lateral aceptado**: los capítulos que el spine no menciona quedan al final, en orden
alfabético.

**Tests**: `TestBehaviourEPUBOrderFollowsTheSpine` (nuevo) y
`TestBehaviourEPUBOrderFallsBackToAlphabetical` (invertido: ahora pina el *fallback*, no el bug).

---

## BUG-08 · `pdf.go:27` · la dependencia de `pdftotext` es **dura**: sin poppler no hay PDF · **media** · **ARREGLADO** (`9cc9750`)

```go
if _, err := exec.LookPath("pdftotext"); err != nil {
    return Document{}, errors.New("pdf: pdftotext (poppler) is not installed")
}
```

El parser no degradaba a "documento sin texto": devolvía error, y en `ingest.indexFile`
(`ingest.go:177`) ese error **abortaba el archivo**. La comprobación ocurre **antes** de mirar
el documento, así que ni siquiera se intenta la ruta de OCR.

**Qué cambió**: sin poppler el parser devuelve el documento con `Meta["needs_ocr"] = "true"` y
**sin error**. Es el mismo contrato que ya usa el PDF sin capa de texto, y el indexador ya
entiende el flag (`ingest.go:355`): el archivo llega a docling en vez de quedar afuera del
índice.

**Relacionado (fuera de este módulo)**: `internal/ingest/ingest.go:181` solo manda a docling los
documentos que ya parseó. **Sigue siendo cierto** que un PDF que falló en `pdftotext` nunca
llega a docling; con este arreglo deja de "fallar en `pdftotext`" y pasa por la ruta normal.

**Tests**: `TestPDFWithoutPopplerIsFlaggedForOCR` (nuevo, mueve el `PATH` para simular la ausencia
de poppler) y `TestPDFCorruptFileFails` (la rama sin poppler ahora espera el flag, no un error).

---

## BUG-09 · `pdf.go:30` · no hay timeout propio para `pdftotext` · **baja** · **ARREGLADO** (`8d4f91d`)

`exec.CommandContext(ctx, ...)` heredaba el contexto del indexado, cuyo timeout es de **30
minutos** (`cmd/argosctl/main.go:530`): un PDF corrupto que cuelga a poppler **bloqueaba el
indexado hasta 30 minutos**.

**Qué cambió**: `pdftotext` corre con un contexto derivado con timeout propio
(`pdftotextTimeout`, 30 s). Si se agota, el error lo dice: `pdf <archivo>: pdftotext timed out
after 30s`.

**Test**: `TestPDFTimesOutOnAHangingPdftotext` — un `pdftotext` falso que se cuelga, con el
timeout puesto a 100 ms.

---

## BUG-10 · `layout/client.go:28` · el timeout del sidecar es de **10 minutos** · **media** · **ARREGLADO** (`a9e83af`)

```go
return &Client{BaseURL: ..., HTTP: &http.Client{Timeout: 10 * time.Minute}}
```

Cada PDF que necesita OCR **podía bloquear el indexado 10 minutos**. Con 50 PDFs escaneados,
el peor caso es de más de 8 horas de indexado. Un docling colgado (no responde, pero no cierra
la conexión) agota el timeout completo.

**Por qué no era alta**: la ruta está detrás de `opts.LayoutURL != ""`, o sea que solo se activa
si el operador lo configuró.

**Qué cambió**: el presupuesto por defecto es `layout.DefaultTimeout` (**5 minutos**) y es
**configurable por el llamador** con el campo nuevo `Client.Timeout` (0 = `DefaultTimeout`). El
`http.Client` usa el mismo valor. Es un campo **nuevo**: no se cambió ninguna firma.

**Tests**: `TestConvertUsesTheConfiguredTimeout` y `TestDefaultTimeoutIsNotTenMinutes`.

---

## BUG-11 · `layout/client.go:74` · un docling caído **no** se distingue de uno lento · **baja** · **ARREGLADO** (`e1e3d3f`)

`Convert` devolvía el error de red tal cual (`layout: %w`) y el indexador lo **ignoraba**
(`ingest.go:182`): un PDF que necesitaba OCR y falló en docling se indexaba **vacío** (0 chunks),
se marcaba en el manifiesto como procesado (`ingest.go:192`) y **no se volvía a intentar** en el
próximo indexado, porque el manifiesto lo daba por actualizado. Un docling caído produce un
corpus silenciosamente incompleto, y reindexar requiere `--full`.

**Qué cambió**: los errores de red se clasifican. `layout.ErrUnavailable` (el proceso está
caído, el puerto está cerrado, el host no resuelve) y `layout.ErrTimeout` (no respondió a
tiempo) son centinelas exportados; el llamador puede distinguirlos con `errors.Is`. Todo lo
demás sigue siendo `layout: %w`.

**Lo que queda fuera de este módulo** (no se arregla acá, es del indexador):
`ingest.go:182` sigue descartando el error de docling y `ingest.go:192` sigue marcando el
archivo como procesado. Con este arreglo el indexador **ya puede** diferenciar "caído" de
"lento" y decidir no marcar el archivo; falta que lo haga.

**Tests**: `TestConvertReportsAnUnreachableSidecar` y `TestConvertReportsATimeout`.

---

## BUG-12 · `markdown.go:35-39` y `text.go:20` · no se valida el UTF-8 · **media** · **ARREGLADO** (`8d8cd66`)

Ni el scanner de Markdown ni `os.ReadFile` de texto validaban la codificación. Los bytes
inválidos **se copiaban tal cual** al cuerpo del chunk.

**Por qué importa**: `internal/embed` **tampoco valida** (no hay `utf8.ValidString` ni
`ToValidUTF8` en `internal/embed`, `internal/chunk` ni `internal/ingest`). Un tokenizador que no
puede decodificar la entrada puede fallar, devolver un vector vacío o truncar el texto en
silencio. El archivo se indexa "bien" según el log pero su embedding no representa el contenido.

**Qué cambió**: `strings.ToValidUTF8(line, "\uFFFD")` en cada línea de Markdown (antes de
detectar el frontmatter, así el BOM y el YAML se ven igual) y sobre el contenido de los `.txt`.
El texto **no se pierde**: los bytes rotos se reemplazan por `�`.

**Tests**: `TestBehaviourInvalidUTF8IsReplaced` (`behaviour_test.go`, invertido) y
`TestTextInvalidUTF8IsReplaced` (`formats_extra_test.go`, nuevo).

---

## BUG-13 · `markdown.go:36` · una línea de más de 8 MiB **aborta** el archivo · **baja** · **ARREGLADO** (`5fd0166`)

```go
sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
```

Si una sola línea superaba 8 MiB, `sc.Err()` devolvía `bufio.ErrTooLong` y el parser devolvía
error: **el archivo completo no se indexaba**, no solo la línea larga.

**Por qué importa**: un archivo con un blob pegado (un JSON, un log, una imagen en base64)
quedaba fuera del índice. El modo de falla (archivo entero perdido) es peor que el de la línea.

**Qué cambió**: el scanner se reemplazó por un `bufio.Reader`, que no tiene límite de línea: la
línea larga se conserva entera y el archivo se indexa. El CRLF se sigue normalizando igual que
antes.

**Test**: `TestBehaviourHugeLineIsKept` (`behaviour_test.go`, invertido) — el archivo de 9 MiB se
parsea y la línea llega completa al cuerpo.

---

## BUG-14 · `parse.go:73` · la extensión desconocida **no** se reporta al operador · **baja** · **PROPUESTA**

`Registry.Parse` devuelve `ErrNoParser` con la extensión en el mensaje. Como el indexador
consulta `Lookup` antes de parsear (`ingest.go:174`), ese error **nunca se produce en el
indexado**: el archivo se marca `skipped` y no queda rastro.

**Por qué importa**: es el comportamiento correcto (un `.zip` en el vault no debe abortar el
indexado), pero no hay ninguna señal de cuántos archivos se saltaron por extensión. Si el vault
guardara `.markdown` con otra variante de extensión, el operador no se enteraría de que esos
documentos no están en el índice.

**Estado: PROPUESTA — no es un arreglo de este módulo.** El contador vive en el indexador, que
es otro módulo y que ya tiene el punto exacto donde tomar la decisión:

**Opción A (recomendada)** — en `internal/ingest`, el `skipped` por extensión desconocida
levanta un contador (`skipped_unsupported`) y un log al final del indexado, con el detalle de
las extensiones vistas: `skipped_unsupported: 3 (.zip, .mp4, .iso)`. No cambia el resultado del
índice ni el contrato de `parse`.

**Opción B** — `parse.Registry` expone `Lookup` con el motivo del skip, para que el indexador
pueda clasificar; es más invasivo y no aporta nada que la opción A no dé.

**Lo que se pierde mientras tanto**: un vault con una extensión mal escrita (`.mardown`,
`.txt.md` como sufijo) sigue indexándose "ok" y sin señales. Es la misma clase de problema que
el de BUG-01: un error invisible.

---

## Refactors (no son bugs)

### R-01 · `parse.go:57` `Register` no detecta extensiones duplicadas

Registrar dos parsers para la misma extensión **pisa** el anterior en silencio
(`r.byExt[...] = p`). Un `Registry` mal construido pierde un parser sin avisar.

### R-02 · `html.go:67`, `docx.go:84`, `markdown.go:116` · la misma lógica de pila de headings, tres veces

`start`/`flush`/`stack` están duplicados en `splitSections`, `sectionsFromHTML` y
`DOCX.Parse` con el mismo comportamiento y las mismas diferencias. Una refactorización
común (un `headingStack` compartido) eliminaría ~40 líneas y tres lugares donde
corregir el mismo bug.

### R-03 · `docx.go:132` `headingFromStyle` devuelve siempre el heading vacío

La función devuelve `(level, "", true)`; el texto real del heading lo aporta
`firstNonEmpty(heading, value)` en el llamador (`docx.go:109`). El parámetro `heading`
siempre está vacío: es ruido en la firma.

### R-04 · `html.go:13` el comentario dice `h1-h3` pero el código maneja `h1-h6`

`html.go:13`: "HTML extracts headings (h1-h3)". El código (`html.go:95`) maneja los seis
niveles. El comentario quedó viejo; el README de este módulo ya dice h1–h6.


---

## Tanda adversarial `mod/test-documento` (2026-11-26)

Once casos atacados con entradas raras (DOCX con `<w:br/>`, PDF con bytes que
no son UTF-8, HTML con `<title>` sin cerrar, Markdown con finales de línea CR).
Cada entrada tiene su test en `adversarial_test.go`, que **afirma el
comportamiento actual**: cuando se arregle, hay que invertir el test.

| ID | `archivo:línea` | Sev. | Qué se rompe |
|---|---|---|---|
| BUG-15 | `docx.go:40-42` | **media** | de dos `<w:t>` en la misma corrida `<w:r>` solo se indexa el último |
| BUG-16 | `docx.go:40-42` | **baja** | el `<w:tab/>` de Word se pierde y las palabras quedan pegadas |
| BUG-17 | `docx.go:178-188` | **media** | el texto de un enlace se escribe al final del párrafo, no en su lugar |
| BUG-18 | `pdf.go:61` | **media** | el PDF no sanea el UTF-8 inválido: los bytes llegan al cuerpo del chunk |
| BUG-19 | `html.go:104-124` | **media** | el HTML no sanea el UTF-8 inválido (BUG-12 lo arregló en `markdown.go` y `text.go`, no acá) |
| BUG-20 | `html.go:105` | **media** | un `<title>` sin cerrar se come el documento entero y lo deja sin secciones |
| BUG-21 | `html.go:103` | **media** | un `<nav>`/`<script>` sin cerrar descarta todo el resto del documento en silencio |
| BUG-22 | `markdown.go:207` | **baja** | las almohadillas de cierre del ATX (`## Título ##`) no se quitan |
| BUG-23 | `markdown.go:207` | **baja** | el heading setext (`Título\n=====`) no se reconoce: el documento pierde su estructura |
| BUG-24 | `markdown.go:207` | **baja** | `#\tTítulo` (tabulador) no es un heading: CommonMark lo acepta |
| BUG-25 | `markdown.go:42` | **media** | los finales de línea CR solos no se cortan: el `.md` se lee entero y el cuerpo de la sección queda vacío |
| BUG-26 | `markdown.go:161-171` | **baja** | un heading vacío empuja una miga vacía y el hijo queda con la miga `" > Sub"` |
| BUG-27 | `text.go:26` | **baja** | el BOM de UTF-8 no se quita en `text.go` (BUG-03 lo arregló en `markdown.go`) |

### BUG-15 · `docx.go:40-42` · de dos `<w:t>` en la misma corrida solo se indexa el último · **media**

**Dónde:** `internal/parse/docx.go:40-42`, el tipo `docxParagraph`.

```go
Runs []struct {
    Text string `xml:"t"`
} `xml:"r"`
```

**Qué se rompe:** el campo `Text` es uno solo por corrida. Cuando una
corrida de Word trae dos `<w:t>` (lo habitual cuando el texto tiene un
`<w:tab/>`, un `<w:br/>` o un cambio de formato en el medio), la segunda
pieza **pisa** a la primera y la primera se pierde del índice.

**Cómo se reproduce:** `TestDOCXTextBeforeABreakIsLost` — un párrafo con
`<w:r><w:t>linea</w:t><w:br/><w:t>lineb</w:t></w:r>` produce el cuerpo
`"lineb"`: la palabra "linea" no está en ningún lado.

**Impacto:** contenido escrito que no se puede buscar. El `.docx` se indexa
igual y el síntoma es invisible: el archivo aparece en el índice y le faltan
partes. El impacto real depende de cuántos `.docx` del vault traigan texto
partido en varias `<w:t>` de la misma corrida, que es la forma normal de
Word.

### BUG-16 · `docx.go:40-42` · el `<w:tab/>` de Word se pierde · **baja**

**Cómo se reproduce:** `TestDOCXTabBetweenRunsGluesTheWords` — el cuerpo es
`"unodos"` en vez de `"uno dos"`.

**Impacto:** el tokenizador cuenta una palabra donde el autor escribió dos.
El contenido está, pero la búsqueda por una de las dos palabras no lo
encuentra. Es el mismo efecto que BUG-16 de `chunk` (la frase partida), pero
del lado del parser.

### BUG-17 · `docx.go:178-188` · el texto del enlace se escribe al final · **media**

**Dónde:** `internal/parse/docx.go:178-188`, `paragraphText`.

```go
for _, r := range p.Runs { text.WriteString(r.Text) }
for _, link := range p.Links { for _, r := range link.Runs { text.WriteString(r.Text) } }
```

**Qué se rompe:** el texto de las corridas normales se escribe primero y el
de los enlaces después, sin importar en qué orden venían en el XML. Un
párrafo con un enlace en el medio queda con las palabras desordenadas.

**Cómo se reproduce:** `TestDOCXHyperlinkTextIsMovedToTheEnd` — el cuerpo es
`"antes despuesLINK"` cuando el autor escribió `"antes LINK despues"`.

**Impacto:** el embedding de un párrafo con enlaces representa el texto en
otro orden. En una búsqueda por frase, el párrafo no matchea.

### BUG-18 · `pdf.go:61` · el PDF no sanea el UTF-8 inválido · **media**

**Dónde:** `internal/parse/pdf.go:61`, el texto que sale de `pdftotext`.

**Qué se rompe:** BUG-12 (arreglado) sanea el UTF-8 inválido en
`markdown.go` y en `text.go`, pero `pdf.go` copia la salida de `pdftotext`
tal cual. Un PDF con una capa de texto mal codificada mete bytes inválidos
en el cuerpo del chunk.

**Cómo se reproduce:** `TestPDFInvalidUTF8ReachesTheBody` — un `pdftotext`
falso que devuelve `caf\xff\xe1 texto`.

**Impacto:** el tokenizador del modelo decodifica los bytes inválidos como
basura y el vector no representa el contenido. Es el mismo bug que BUG-12,
en un pathway que quedó sin el arreglo.

### BUG-19 · `html.go:104-124` · el HTML no sanea el UTF-8 inválido · **media**

El mismo razonamiento que BUG-18, del lado del HTML. `TestHTMLInvalidUTF8ReachesTheBody`.

### BUG-20 · `html.go:105` · un `<title>` sin cerrar se come el documento · **media**

**Dónde:** `internal/parse/html.go:105`, el flag `inTitle`.

**Qué se rompe:** `inTitle` se baja en el `</title>`. Si el `</title>` nunca
llega, el flag queda arriba y **todo** el texto que sigue va al título: el
documento queda con cero secciones y su contenido no se indexa.

**Cómo se reproduce:** `TestHTMLUnclosedTitleSwallowsTheBody` — el título
sale `"Sin cerrar<body><p>texto</p></body></html>"` y no hay ninguna sección.

**Impacto:** el archivo se indexa sin una sola sección. No es un error: es
un archivo vacío en el índice, que es peor porque no dice nada.

### BUG-21 · `html.go:103` · un `<nav>` sin cerrar descarta el documento · **media**

**Dónde:** `internal/parse/html.go:103`, el contador `inSkip`.

**Qué se rompe:** `inSkip` sube con `<nav>`, `<script>`, `<style>`,
`<header>` y `<footer>`, y baja con el tag de cierre. Sin el cierre, el
contador queda arriba y todo el resto del documento se descarta.

**Cómo se reproduce:** `TestHTMLUnclosedNavDropsTheRestOfTheDocument` — el
documento queda con cero secciones.

**Impacto:** el mismo que BUG-20: contenido perdido en silencio.

### BUG-22 a BUG-24 · `markdown.go:207` · los bordes de CommonMark · **baja**

Tres casos del mismo lugar, el recognizer de headings:

- **BUG-22:** `## Título ##` deja el heading en `"Título ##"`. La miga y el
  encabezado de cada chunk de esa sección llevan un `##` pegado.
  `TestMarkdownClosingHashesStayInTheHeading`.
- **BUG-23:** el heading setext (`Título` abajo de `=====`) no se reconoce:
  el texto del título queda como cuerpo y el documento pierde su estructura.
  `TestMarkdownSetextHeadingIsNotASection`.
- **BUG-24:** `#\tTítulo` (tabulador en vez de espacio) no es un heading.
  `TestMarkdownHeadingAfterATabIsNotAHeading`.

**Impacto:** degradan la búsqueda (la miga y el título) pero no pierden
contenido: el texto del documento llega igual al índice.

### BUG-25 · `markdown.go:42` · los finales de línea CR solos no se cortan · **media**

**Dónde:** `internal/parse/markdown.go:42`, el `ReadString('\n')` del lector
por líneas.

**Qué se rompe:** el parser corta por `\n` y quita el `\r` final, pero un
archivo con finales de línea CR (Mac clásico, sin `\n`) se lee como **una
sola línea**: el texto del archivo termina dentro del heading y el cuerpo
de la sección queda vacío.

**Cómo se reproduce:** `TestMarkdownWithOnlyCarriageReturnsLosesTheBody` — un
`.md` con `"# A\r\rtexto B\r"` produce una sección con cuerpo `""` y el
heading `"A\r\rtexto B"`.

**Impacto:** **contenido perdido**. El archivo se indexa sin cuerpo y su
texto no se puede buscar. Es el bug más caro de esta tanda en `parse`
porque el archivo no da ninguna señal: se indexa, aparece en el índice, y
está vacío.

### BUG-26 · `markdown.go:161-171` · un heading vacío rompe la miga de sus hijos · **baja**

**Dónde:** `internal/parse/markdown.go:161-171`, `start()`.

**Qué se rompe:** un heading vacío (`## ` con nada después) empuja una
sección de nivel 2 con la miga `""`. El heading de nivel 3 que viene
después cuelga de ella y su miga queda `" > Sub"`: con el separador
adelante.

**Cómo se reproduce:** `TestMarkdownEmptyHeadingBreaksTheBreadcrumbOfItsChildren`.

**Impacto:** la miga viaja al encabezado de cada chunk del subárbol y al
campo `heading` del payload: el filtro por heading no encuentra nada.

### BUG-27 · `text.go:26` · el BOM de UTF-8 no se quita · **baja**

**Dónde:** `internal/parse/text.go:26`.

BUG-03 (arreglado) quita el BOM en `markdown.go`. `text.go` no lo hace: la
primera palabra de un `.txt` con BOM queda con un `\ufeff` adelante y el
tokenizador la cuenta como un token distinto. `TestTextKeepsTheByteOrderMark`.
