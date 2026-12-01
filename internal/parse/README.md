# `internal/parse` — de archivo a documento estructurado

## Qué es y por qué existe

Convierte un archivo del vault en un `Document` normalizado: título, metadatos y una lista de
secciones con jerarquía de headings. Es el segundo eslabón de la cadena del documento:

```
internal/vault        internal/parse          internal/parse/layout      internal/chunk
 (qué archivos)  →  (estructura)      →   (columnas/OCR de PDF)    →   (pasajes)
```

Un parser por formato, registrado por extensión. El indexador solo conoce la interfaz, así que
agregar un formato es un archivo nuevo más un registro, no un cambio en el pipeline.

El paquete son dos: el dispatcher con los parsers, y el cliente del sidecar opcional.

| Paquete | Qué hace | Líneas de producción |
|---|---|---|
| `internal/parse` | dispatcher + un parser por formato (md, txt, html, docx, epub, pdf) | 1097 |
| `internal/parse/layout` | cliente del sidecar docling-serve (opcional) | 171 |

`internal/parse/layout` tiene su propio README: `internal/parse/layout/README.md`.

## Qué NO hace

- **No chunkifica.** Eso es `internal/chunk`: acá el documento sale entero, con sus secciones.
- **No embebe ni escribe en el índice.** Eso es `internal/embed` e `internal/ingest`.
- **No descubre archivos.** Eso es `internal/vault`: el parser recibe un path y un `rel`, no
  recorre nada.
- **No resuelve wikilinks.** Ningún parser reescribe `[[Notas]]` ni `[[Nota|alias]]`: la cadena
  literal llega al embedding. No hay módulo que lo haga hoy.
- **No normaliza tablas, listas ni citas.** Se conservan literales.
- **No extrae las columnas de un PDF.** Eso es `internal/parse/layout`, que delega en
  docling-serve; sin el sidecar, un PDF complejo sale como una sola sección.
- **No limpia todo el boilerplate de HTML**: `<aside>`, `<menu>` y `<form>` llegan al embedding.

## Features

### El dispatcher

- **Entrada:** el path del archivo en disco y su ruta relativa al vault (`rel`), más el
  `context.Context` de la corrida. La extensión sale del path: no hay que declararla.
- **Salida:** `Registry.Parse` devuelve un `Document` normalizado; `Lookup` devuelve el `Parser`
  que corresponde a la extensión (o `false`); `Extensions` devuelve la lista ordenada de
  extensiones registradas.
- **Errores:** `ErrNoParser` envuelto con la extensión, cuando no hay parser para el formato; y
  el error del parser que se despachó. Extensión desconocida no tumba la indexación: el indexador
  consulta `Lookup` antes y marca el archivo como `skipped`.

`Registry` mapea **extensión → parser**. `DefaultRegistry()` registra los seis parsers que
salen hoy (`parse.go:89`). El indexador nunca ve un formato concreto: pide `reg.Lookup(path)` y,
si hay parser, `reg.Parse(ctx, path, rel)`.

```go
type Parser interface {
    Extensions() []string
    Parse(ctx context.Context, path, rel string) (Document, error)
}
```

- **`Lookup(path)`** (`parse.go:64`) normaliza la extensión: `filepath.Ext(path)` → minúsculas
  → prefijo `.` si falta. `a.MD`, `a.md` y `a.Md` son el mismo parser; `notas.md` y
  `notas.txt` son distintos. Sin extensión (`Makefile`) no hay parser.
- **`Parse(ctx, path, rel)`** (`parse.go:70`) devuelve `ErrNoParser` (envuelto con la
  extensión, `errors.Is` lo encuentra) si la extensión no está registrada. **No falla el
  indexado**: `internal/ingest` consulta `Lookup` antes y marca el archivo como `skipped`
  (`internal/ingest/ingest.go:183-185`). Extensión desconocida = archivo ignorado en silencio.
- **`Extensions()`** (`parse.go:79`) devuelve la lista ordenada y deduplicada por `byExt`. Es el
  contrato visible: el número de extensiones *es* el número de formatos soportados.
- **`Register(p)`** (`parse.go:57`) registra un parser para cada una de sus extensiones, con la
  extensión ya normalizada. Registrar dos parsers para la misma extensión: el último gana.

### Tabla de formatos

- **Entrada:** un archivo de cada formato de la tabla: el path en disco y el `rel`.
- **Salida:** un `Document` por formato, con la estructura que dice la tabla: frontmatter
  descartado del cuerpo en Markdown, headings recuperados en HTML/DOCX/EPUB, y una sola sección
  en TXT y PDF.
- **Errores:** los de cada parser, que están en la tabla de errores de más abajo. Ningún parser
  resuelve wikilinks: la cadena literal `[[X]]` llega al embedding tal cual.

| Extensión | Parser | Frontmatter YAML | Wikilinks `[[X]]` | Estructura recuperada |
|---|---|---|---|---|
| `.md`, `.markdown` | `Markdown` | **se descarta del cuerpo**, se sube a `Meta`/`Title`/`Lang`/`Tags` | **se conservan tal cual** en el texto | árbol de headings `#`…`######` |
| `.txt`, `.text` | `Text` | no aplica (no se parsea frontmatter) | se conservan literales | ninguna: 1 sección |
| `.html`, `.htm` | `HTML` | no aplica | se conservan literales | headings `h1`–`h6` |
| `.docx` | `DOCX` | no aplica | se conservan literales | estilos `Heading1..6` / `Ttulo1..6` |
| `.epub` | `EPUB` | no aplica | se conservan literales | headings de cada capítulo XHTML |
| `.pdf` | `PDF` | no aplica | se conservan literales | ninguna: 1 sección |

**No hay wikilink resolver.** Ningún parser reescribe `[[Notas]]` ni `[[Nota|alias]]`:
la cadena literal llega al embedding. Resolver wikilinks es trabajo de otro módulo (o no
existe todavía); el nombre del vault vive en `Document.Rel`, y el título en
`Document.Title`.

### `Document`: el contrato con el chunker

- **Entrada:** nada: esta sección describe el tipo que el dispatcher devuelve y que el chunker
  recibe.
- **Salida:** un `Document` con `Path`, `Rel`, `Title`, `Lang`, `Tags`, `Meta` y `Sections`; cada
  `Section` con `Level`, `Heading`, `Path` y `Lines`, y `Section.Body()` devuelve las líneas
  unidas por `\n`.
- **Errores:** ninguno: `Document` es una struct, no `(v, error)`. Lo que puede fallar es el
  parseo que la produce, y eso se reporta en el error que devuelve `Registry.Parse`.

```go
type Document struct {
    Path     string            // ruta absoluta en disco
    Rel      string            // ruta relativa al vault, con "/"
    Title    string
    Lang     string
    Tags     []string
    Meta     map[string]string
    Sections []Section
}

type Section struct {
    Level   int      // 1..6; 0 = preámbulo antes del primer heading
    Heading string   // texto del heading
    Path    string   // migas: "Título > Sección > Subsección"
    Lines   []string // líneas del cuerpo, SIN la línea del heading
}
```

`Section.Body()` = `strings.Join(Lines, "\n")`.

Qué usa el chunker (`internal/chunk/chunk.go:48`) y qué se ignora:

| Campo | ¿Llega al embedding? |
|---|---|
| `Sections[].Lines` | **sí** — es el cuerpo del chunk |
| `Sections[].Path` | **sí** — como prefijo: `Título > Sección` (`internal/chunk/chunk.go:172`) |
| `Title` | **sí** — como prefijo del chunk |
| `Rel` | no al texto; sí al **ID** del chunk (`internal/chunk/chunk.go:142`) |
| `Tags`, `Lang` | no al texto; sí al **payload** de Qdrant (`internal/ingest/ingest.go:291-292`) |
| `Meta` (resto) | **no** — se pierde en el indexado, salvo las claves que el indexer lee |

El texto final de un chunk es:

```
<Title > Path>\n\n<líneas de la sección, partidas por párrafos>
```

Por eso importa qué queda en `Lines`: cualquier cosa que sobreviva en `Lines` contamina el
embedding de ese chunk.

### Markdown — el formato que domina el corpus

- **Entrada:** el path del archivo `.md`/`.markdown` y su `rel`; el contenido se lee del disco con
  un `bufio.Reader` (sin límite de largo de línea).
- **Salida:** un `Document` con el frontmatter **fuera del cuerpo** (si el YAML es válido) y las
  secciones que salen del árbol de headings `#`…`######`, con `Path` de migas.
- **Errores:** `parse <rel>: <error>` si el archivo no se puede leer; el error del contexto si se
  cancela antes de abrir. El frontmatter con YAML inválido **no** es error: el bloque queda en el
  cuerpo y el motivo viaja en `Meta["frontmatter_error"]`; un frontmatter sin cierre tampoco es
  error y no se descarta nada.

`Markdown.Parse` (`markdown.go:26`) lee el archivo con un `bufio.Reader`: **no hay límite de
largo de línea**, así que una línea de 9 MiB no aborta el archivo. Después llama a
`parseMarkdownLines`, que hace tres cosas.

#### Frontmatter: **se descarta del cuerpo**

`splitFrontmatter` (`markdown.go:105`) busca el `---` de apertura en la **primera línea no
vacía** (un BOM al principio no rompe la detección). Busca el `---` de cierre; si no lo
encuentra, **no toca nada** y el bloque queda en el cuerpo. Si lo encuentra, sólo descarta el
bloque **si es YAML válido**:

```go
block := strings.Join(lines[start+1:end], "\n")
if err := yaml.Unmarshal([]byte(block), &parsed); err != nil {
    meta["frontmatter_error"] = err.Error()   // ← el error se ve
    return lines, meta                        // ← y el bloque NO se descarta
}
return lines[:start] + lines[end+1:], meta    // ← el frontmatter NO vuelve al cuerpo
```

Consecuencias, en orden de importancia:

1. **El YAML no llega al embedding.** El bloque `---…---` desaparece de `Lines`; lo que se
   embebe es el cuerpo del documento, no sus metadatos. La contaminación de embeddings por
   frontmatter **no ocurre**.
2. Los campos sí se recuperan: `title` → `Title`, `lang` → `Lang`, `tags` → `Tags`, y
   **todos** los campos → `Meta` (como `fmt.Sprint`, así que una lista YAML queda como
   `"[docker redes]"`).
3. **YAML inválido no se pierde en silencio**: el motivo viaja en
   `Meta["frontmatter_error"]` y el bloque **se queda en el cuerpo** (un `---` que no abre
   YAML es texto: un separador horizontal no puede comerse el párrafo de abajo).
4. Si no hay `title` en el frontmatter, el título sale del **primer heading de nivel 1**
   (`firstHeading`, `markdown.go:245`) y, si tampoco hay, del **nombre del archivo sin
   extensión** (`markdown.go:94`).

#### Jerarquía de headings

`splitSections` (`markdown.go:156`) recorre las líneas y corta secciones:

- Un heading ATX abre una sección y **la línea del heading no entra en el cuerpo**.
- El `Path` se arma con una pila: `# A` / `## B` / `### C` ⇒ `"A > B > C"`. Al volver a un
  nivel superior se cierra la pila (`markdown.go:170`).
- El contenido anterior al primer heading queda en una sección de **nivel 0** (preámbulo),
  para que no se pierda nada. Si el preámbulo queda vacío, se descarta (`markdown.go:221`).
- **Los bloques de código están protegidos**: una línea que empieza con ```` ``` ```` o
  `~~~` alterna el estado `inFence`, y dentro del fence un `# comentario` es código, no un
  heading (`markdown.go:187`). El marcador del fence se recuerda, así que un ```` ``` ```` dentro
  de un `~~~` no cierra el bloque.

`headingOf` (`markdown.go:230`) es deliberadamente estricto:

- requiere un **espacio** después de los `#` (`#NoEsHeading` no es heading);
- máximo **6** niveles (`#######` no es heading);
- **4 espacios o más de indentación** = bloque de código indentado, no heading
  (`markdown.go:233`).

#### Lo que Markdown **no** toca

Tablas markdown, listas, citas, task lists, enlaces, imágenes y wikilinks **se conservan
literalmente** en el texto del chunk. El parser no normaliza ni expande nada de eso: la
estructura que se recupera es exclusivamente la de los headings.

`MarkdownString(text, rel)` (`markdown.go:61`) es el mismo pipeline sobre texto en memoria:
la usa `internal/ingest` cuando docling devuelve Markdown en vez de un archivo
(`internal/ingest/ingest.go:192`). Devuelve el mismo `Document` que el parser de archivo.

### HTML

- **Entrada:** el path del archivo `.html`/`.htm` y su `rel`.
- **Salida:** un `Document` con las secciones que salen de los headings `h1`–`h6`, el texto de
  `<script>`, `<style>`, `<nav>`, `<header>` y `<footer>` eliminado, y el whitespace colapsado.
  El título sale de `<title>`, o del primer `h1`, o del nombre del archivo.
- **Errores:** `parse <rel>: <error>` si el archivo no se puede leer; el error del contexto si se
  cancela antes de abrir. Un HTML malformado no es un error: el tokenizador de `golang.org/x/net/html`
  lo tolera y produce lo que puede.

`HTML.Parse` (`html.go:20`) tokeniza con `golang.org/x/net/html` y convierte `h1`–`h6` en
secciones (`sectionsFromHTML`, `html.go:56`).

**Limpia:** el contenido de `<script>`, `<style>`, `<nav>`, `<header>` y `<footer>`
(contador `inSkip`, `html.go:102`) — es código o boilerplate, no prosa. El boilerplate de un
sitio es el mismo texto en cada página y compite con el contenido real en la búsqueda por
similitud. También colapsa el whitespace: cada línea se recorta y las líneas en blanco se
normalizan a una sola (`trimLines`, `html.go:161`).

El `<title>` **es el título del documento** y su texto **no** va al cuerpo (`html.go:104`).
Prioridad del título: `<title>` → primer `h1` → nombre del archivo.

**Conserva:** todo lo demás. En particular **no** descarta `<aside>`, `<menu>` ni `<form>`.

Las entidades HTML se decodifican (el tokenizador devuelve texto, no markup).

### PDF

- **Entrada:** el path del archivo `.pdf` y su `rel`.
- **Salida:** un `Document` con **una sola sección** (nivel 0) con el texto completo partido por
  líneas, cuando el PDF tiene capa de texto; o un `Document` **sin secciones** con
  `Meta["needs_ocr"] = "true"` cuando no la tiene.
- **Errores:** `pdf <rel>: pdftotext failed: <stderr>` si poppler no puede leer el PDF;
  `pdf <rel>: pdftotext timed out after 30s` si `pdftotext` se cuelga (timeout propio);
  `pdf <rel>: <error>` para otros fallos de poppler. **Sin poppler no es error**: el documento sale
  con `Meta["needs_ocr"] = "true"`, igual que un PDF escaneado.

`PDF.Parse` (`pdf.go:32`) delega en **`pdftotext` de poppler**, sin `-layout`. El spike que
justifica esa elección está en el comentario del propio archivo: el modo plano dio 3–15 %
de whitespace contra 19–35 %, y ~10 % menos tokens para el mismo texto.

- **PDF sin capa de texto** (escaneado): `pdftotext` devuelve vacío ⇒ el parser **no
  falla**: devuelve un `Document` sin secciones y con `Meta["needs_ocr"] = "true"`
  (`pdf.go:67`). El indexador lo distingue: manda ese documento a docling. Si docling no está
  configurado, el archivo queda sin chunks y se registra en el manifiesto.
- **PDF con capa de texto**: una sola sección, nivel 0, con el texto completo partido por
  líneas. Sin headings, sin estructura.
- **Si `pdftotext` no está instalado**: **no** es un error duro. El parser devuelve el
  documento con `Meta["needs_ocr"] = "true"` y sin secciones (`pdf.go:39`), que es exactamente
  lo que hace con un PDF sin capa de texto: el indexador lo manda a docling. Sin poppler, un
  PDF ya no queda afuera del índice.
- **Si `pdftotext` falla** (PDF corrupto): el error incluye el stderr de poppler.
- **Si `pdftotext` se cuelga**: tiene timeout propio (`pdftotextTimeout`, 30 s), corto e
  independiente del timeout del indexado. El error dice `pdftotext timed out after 30s`.

### DOCX y EPUB

- **Entrada:** el path del archivo `.docx`/`.epub` y su `rel`. Los dos son ZIP: se abren y se
  recorre su contenido.
- **Salida:** un `Document` con las secciones que salen de los headings (en DOCX, de los estilos
  `Heading1..6`; en EPUB, de los capítulos XHTML en el orden del spine) y con las tablas como
  líneas del cuerpo con las celdas separadas por ` | `.
- **Errores:** `docx <rel>: missing word/document.xml` si al DOCX le falta el cuerpo; el error de
  `archive/zip` si el archivo no es un ZIP; `epub <rel>: no XHTML chapters` si el EPUB no tiene
  capítulos; `epub <rel>: <name>: <error>` si un capítulo concreto no se puede leer. Un EPUB sin
  container, OPF o spine legible **no** es error: cae al orden por nombre.

**DOCX** (`docx.go:55`): abre el ZIP, busca `word/document.xml` y recorre el `w:body`
**elemento por elemento** (`xml.Decoder`), para respetar el orden del documento. Cada `w:p`
es un párrafo; el texto sale de `w:r/w:t` **y de los runs dentro de `w:hyperlink`** (si no,
cada enlace de Word desaparecería del índice, `docx.go:45`). Un párrafo con `w:pStyle` que
matchea `^(heading|t[ií]?tulo|title)\s*([1-6])?$` abre sección; el texto del heading es el
del propio párrafo. `Ttulo2` (el id que Word genera en español) también matchea. Si falta
`word/document.xml` → error explícito.

Las **tablas** (`w:tbl`) también se parsean: cada fila es una línea del cuerpo con las
celdas separadas por ` | `. Sin esto, en informes y documentación técnica se perdía el dato
principal.

**EPUB** (`epub.go:27`): abre el ZIP y procesa **todos** los `.xhtml`/`.html`/`.htm`, en el
**orden del spine del OPF** (`META-INF/container.xml` → el OPF → `manifest` + `spine`),
que es el orden del libro: `chapter2.xhtml` va antes que `chapter10.xhtml` si el spine lo
dice. Sin container, OPF o spine legible se cae al **orden por nombre** (`sort.Strings`), que
es lo de siempre. No es un lector OPF completo: no lee la metainformación del contenedor. Con
un EPUB sin capítulos XHTML → error. El título del documento es el primer heading que
aparezca, y si no hay, el `<title>` del primer capítulo.

### Errores

- **Entrada:** ninguna: esta sección es la tabla de fallas del módulo, no una operación.
- **Salida:** ninguna.
- **Errores:** los de la tabla. La regla general: lo que impide **leer** el archivo es error; lo
  que solo degrada el resultado (frontmatter inválido, PDF sin capa de texto, sin poppler) sale en
  `Meta` y no corta la indexación.

| Situación | Resultado |
|---|---|
| Extensión sin parser registrado | `ErrNoParser` envuelto con la extensión (`parse.go:73`); el indexador marca el archivo como `skipped` |
| Frontmatter YAML inválido | No es error: el bloque queda en el cuerpo y el motivo viaja en `Meta["frontmatter_error"]` |
| Frontmatter sin cierre `---` | No es error: no se descarta nada |
| Markdown ilegible | `parse <rel>: <error>` (`markdown.go:52`) |
| HTML malformado | `parse <rel>: <error>` (`html.go:32`) |
| DOCX sin `word/document.xml` | `docx <rel>: missing word/document.xml` (`docx.go:76`) |
| DOCX que no es un ZIP | El error de `archive/zip` |
| EPUB sin capítulos XHTML | `epub <rel>: no XHTML chapters` (`epub.go:46`) |
| PDF sin poppler | No es error: el documento sale con `Meta["needs_ocr"] = "true"` |
| PDF que poppler no puede leer | `pdf <rel>: pdftotext failed: <stderr>` (`pdf.go:55`) |
| PDF que cuelga a poppler | `pdf <rel>: pdftotext timed out after 30s` (`pdf.go:51`) |
| Contexto cancelado antes de leer | El error del contexto, tal cual |

### Errores de contexto

- **Entrada:** el `context.Context` de la corrida, que el indexador cancela si el usuario aborta.
- **Salida:** nada: un contexto cancelado no produce un documento a medias.
- **Errores:** el error del contexto, tal cual, sin envolver: todos los parsers lo comprueban con
  `ctx.Err()` antes de abrir el archivo.

Todos los parsers respetan `ctx.Err()` antes de abrir el archivo: un contexto cancelado no
produce un documento a medias.

## Cómo lo consume otro módulo

```go
// firma exacta
func NewRegistry() *Registry
func (r *Registry) Register(p Parser)
func (r *Registry) Lookup(path string) (Parser, bool)
func (r *Registry) Parse(ctx context.Context, path, rel string) (Document, error)
func (r *Registry) Extensions() []string
func DefaultRegistry() *Registry
func NormalizeExt(ext string) string
func MarkdownString(text, rel string) (Document, error)
```

- **Qué recibe y qué devuelve.** `Lookup` devuelve el parser y un booleano; `Parse` devuelve el
  `Document` normalizado del archivo o un error. `path` es la ruta absoluta en disco y `rel` la
  ruta relativa al vault: el `rel` es la clave del manifiesto y la identidad del chunk.
- **Qué errores puede devolver y cuándo.** `Parse` devuelve `ErrNoParser` si la extensión no
  está registrada, y el error del parser si el archivo no se puede leer o está malformado. Un
  frontmatter inválido **no** es error: viaja en `Meta`.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Ninguno: el `Registry` es una
  tabla en memoria de extensión → parser. El archivo se lee y se suelta; no hay caché entre
  llamadas.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `internal/ingest` | `DefaultRegistry`, `Registry.Lookup` y `Registry.Parse` para convertir cada `vault.File` en `Document` |
| `internal/chunk` | Solo el **tipo** `parse.Document` y `parse.Section`: no llama a ningún parser |
| `cmd/argosctl` | `DefaultRegistry` para el comando de estadísticas de chunking |

El contrato con el eslabón anterior es el par `(path, rel)` que `internal/vault` produce; el
contrato con el siguiente es el `Document` que `internal/chunk` parte.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `parse.go` | 110 | El dispatcher: la interfaz `Parser`, el `Registry` que mapea extensión a parser y el `Document` normalizado que consume el chunker | `Document`, `Section`, `Parser`, `ErrNoParser`, `Registry`, `NewRegistry`, `Register`, `Lookup`, `Parse`, `Extensions`, `DefaultRegistry`, `NormalizeExt` | — (solo biblioteca estándar) |
| `markdown.go` | 270 | El parser de Markdown: frontmatter YAML, jerarquía de headings y protección de bloques de código | `Markdown`, `MarkdownString` | — (solo biblioteca estándar + `yaml.v3`) |
| `html.go` | 196 | El parser de HTML: tokeniza, saca el boilerplate y convierte los headings en secciones | `HTML` | — (solo biblioteca estándar + `x/net/html`) |
| `docx.go` | 213 | El parser de DOCX: recorre el OOXML, recupera la jerarquía por estilos de párrafo y parsea las tablas | `DOCX` | — (solo biblioteca estándar) |
| `epub.go` | 192 | El parser de EPUB: lee los capítulos XHTML del contenedor en el orden del spine del OPF | `EPUB` | — (solo biblioteca estándar) |
| `pdf.go` | 77 | El parser de PDF: extrae el texto con `pdftotext` de poppler y marca lo que necesita OCR | `PDF` | — (solo biblioteca estándar) |
| `text.go` | 39 | El parser de texto plano: una sola sección, sin estructura que recuperar | `Text` | — (solo biblioteca estándar) |

## Decisiones

### Un parser por formato, registrado por extensión

- **Por qué:** el indexador no conoce ningún formato concreto: pide el parser por extensión. Agregar
  un formato es un archivo nuevo más un registro en `DefaultRegistry`, sin tocar el pipeline.
- **Alternativa descartada:** un `switch` sobre la extensión dentro de una función de parseo.
  Se descartó porque cada formato nuevo tocaba el mismo archivo y el switch crecía sin límite.
- **Costo:** un `Registry` en memoria que hay que construir y mantener; `DefaultRegistry` es el
  único punto donde se toca al agregar un formato.

### `Document` con secciones y breadcrumbs, no texto plano

- **Por qué:** el chunker necesita saber de dónde viene cada pasaje para que el embedding tenga
  contexto, y el body no repite el path. `Section.Path` lleva el "Título > Sección" ya resuelto.
- **Alternativa descartada:** devolver el texto con los headings incluidos y que el chunker los
  saque. Se descartó porque el chunker no debe conocer la sintaxis de Markdown.
- **Costo:** `Document` tiene una estructura que un formato sin jerarquía (PDF, texto) no puede
  llenar: esos devuelven una sola sección.

### El frontmatter se descarta del cuerpo solo si es YAML válido

- **Por qué:** el YAML no debe contaminar el embedding, pero un `---` que no abre un bloque YAML
  es texto (un separador horizontal) y no puede comerse el párrafo de abajo.
- **Alternativa descartada:** descartar el bloque siempre que haya `---` de apertura y cierre.
  Se descartó porque un thematic break al principio del archivo se comía el cuerpo entero.
- **Costo:** hay dos caminos: el bloque válido se borra y el inválido se queda. El operador ve la
  diferencia en `Meta["frontmatter_error"]`.

### El HTML se limpia con una lista corta de etiquetas

- **Por qué:** el boilerplate de un sitio (navegación, header, footer) es el mismo texto en cada
  página y compite con el contenido real en la búsqueda por similitud. `<script>` y `<style>` no
  son prosa.
- **Alternativa descartada:** un extractor de contenido principal estilo Readability. Se descartó
  por peso: es un algoritmo con muchosheurísticos y casos borde, para un corpus que es
  mayoritariamente Markdown.
- **Costo:** `<aside>`, `<menu>` y `<form>` llegan al embedding.

### El PDF se extrae con `pdftotext` sin `-layout`, y sin poppler no es un error

- **Por qué:** el spike comparó los dos modos sobre diez PDF del vault: el modo plano dio 3–15 %
  de whitespace contra 19–35 %, y ~10 % menos tokens para el mismo texto. PDFium se descartó: no
  hay módulo de backend en Go publicado y no ordena el texto.
- **Alternativa descartada:** PDFium, y también fallar duro cuando poppler no está. Se descartó
  porque un PDF sin capa de texto ya necesita OCR: el archivo va a docling igual, así que el
  parser lo marca y sigue.
- **Costo:** un PDF con layout complejo sale como una sola sección sin estructura; el documento
  con `needs_ocr` depende de que el sidecar esté configurado.

### Los parsers leen el archivo entero, pero sin límite de línea

- **Por qué:** un `bufio.Scanner` aborta el archivo entero cuando una línea pasa de 64 KiB. El
  corpus real tiene líneas largas (JSON, tablas, logs pegados).
- **Alternativa descartada:** subir el límite del scanner a 8 MiB. Se descartó porque el scanner
  reserva el buffer de una vez y un archivo con una línea enorme lo infla; el `Reader` no tiene
  ese techo.
- **Costo:** el archivo entero queda en memoria como lista de líneas. Un archivo enorme se paga
  entero; el corpus del vault no tiene ese caso.

### El EPUB se ordena por el spine del OPF, con fallback alfabético

- **Por qué:** el spine es el orden del libro. `chapter10.xhtml` va antes que `chapter2.xhtml`
  cuando el spine lo dice.
- **Alternativa descartada:** un lector OPF completo, con metainformación del contenedor. Se
  descartó porque solo se necesita el orden: el título sale del primer heading que aparezca.
- **Costo:** un EPUB sin container o sin spine legible se lee en orden alfabético, que no es el
  orden del libro.

### El DOCX se recorre elemento por elemento, no decodificando el body a una struct

- **Por qué:** `xml:"p"` solo matchea los párrafos que son hijos directos de `w:body`, así que
  el contenido de las tablas se perdía. El decoder token por token ve las tablas y respeta el
  orden.
- **Alternativa descartada:** una struct que represente el body entero. Se descartó porque el
  orden de los elementos se pierde al decodificar a un slice de structs.
- **Costo:** el recorrido es manual y más verboso que un `Unmarshal`.

### `internal/parse/layout` es un subpaquete aparte, y es opcional

- **Por qué:** el cliente de docling-serve necesita su propia API, sus errores y sus tests, y el
  pipeline tiene que funcionar sin él. Un subpaquete con su propio README lo deja explícito.
- **Alternativa descartada:** dejar el cliente en el mismo paquete. Se descartó porque entonces
  el dispatcher "habla" de docling y el README del parser tiene que documentar dos cosas
  distintas.
- **Costo:** `parse` tiene que exponer `MarkdownString` para que el Markdown que devuelve
  docling pase por el mismo pipeline que los `.md` del vault.
