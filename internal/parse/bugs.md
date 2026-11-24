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
