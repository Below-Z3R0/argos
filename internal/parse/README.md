# `internal/parse` — de archivo a documento estructurado

Convierte un archivo del vault en un `Document` normalizado: título, metadatos y una
lista de secciones con jerarquía de headings. No chunkifica, no embebe, no escribe: la
salida es texto con estructura, y el chunker la parte.

```
vault/archivo.md ──▶ Registry.Parse ──▶ Parser.Parse ──▶ Document{Title,Meta,Sections}
                                                              │
                                                              ▼
                                                   chunk.Splitter.Split ──▶ []Chunk
```

Todo el módulo son dos paquetes:

| Paquete | Qué hace | Líneas |
|---|---|---|
| `internal/parse` | dispatcher + un parser por formato (md, txt, html, docx, epub, pdf) | 812 |
| `internal/parse/layout` | cliente del sidecar docling-serve (opcional) | 113 |

Los 7 archivos de producción del paquete `parse`: `parse.go` (110), `markdown.go` (218),
`html.go` (173), `docx.go` (154), `epub.go` (63), `pdf.go` (57), `text.go` (37).

---

## 1. El dispatcher

`Registry` mapea **extensión → parser**. `DefaultRegistry()` registra los seis parsers que
salen hoy (`parse.go:89`). El indexador nunca ve un formato concreto: pide
`reg.Lookup(path)` y, si hay parser, `reg.Parse(ctx, path, rel)`.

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
  indexado**: `ingest.indexFile` (`internal/ingest/ingest.go:174`) consulta `Lookup` antes y
  marca el archivo como `skipped`. Extensión desconocida = archivo ignorado en silencio.
- **`Extensions()`** (`parse.go:79`) devuelve la lista ordenada y deduplicada por
  `byExt`. Es el contrato visible: el número de extensiones *es* el número de formatos
  soportados.

### Tabla de formatos

| Extensión | Parser | Frontmatter YAML | Wikilinks `[[X]]` | Estructura recuperada |
|---|---|---|---|---|
| `.md`, `.markdown` | `Markdown` | **se descarta del cuerpo**, se sube a `Meta`/`Title`/`Lang`/`Tags` | **se conservan tal cual** en el texto | árbol de headings `#`…`######` |
| `.txt`, `.text` | `Text` | no aplica (no se parsea frontmatter) | se conservan literales | ninguna: 1 sección |
| `.html`, `.htm` | `HTML` | no aplica | se conservan literales | headings `h1`–`h6` (el texto dice h1–h3: ver `bugs.md`) |
| `.docx` | `DOCX` | no aplica | se conservan literales | estilos `Heading1..6` / `Ttulo1..6` |
| `.epub` | `EPUB` | no aplica | se conservan literales | headings de cada capítulo XHTML |
| `.pdf` | `PDF` | no aplica | se conservan literales | ninguna: 1 sección |

**No hay wikilink resolver.** Ningún parser reescribe `[[Notas]]` ni `[[Nota|alias]]`:
la cadena literal llega al embedding. Resolver wikilinks es trabajo de otro módulo (o no
existe todavía); el nombre del vault vive en `Document.Rel`, y el título en
`Document.Title`.

---

## 2. `Document`: el contrato con el chunker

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

Qué usa el chunker (`internal/chunk/chunk.go:45`) y qué se ignora:

| Campo | ¿Llega al embedding? |
|---|---|
| `Sections[].Lines` | **sí** — es el cuerpo del chunk |
| `Sections[].Path` | **sí** — como prefijo: `Título > Sección` (`chunk.header`, `chunk.go:116`) |
| `Title` | **sí** — como prefijo del chunk |
| `Rel` | no al texto; sí al **ID** del chunk (`rel#hash#n`, `chunk.go:109`) |
| `Tags`, `Lang` | no al texto; sí al **payload** de Qdrant (`ingest.go:252`) |
| `Meta` (resto) | **no** — se pierde en el indexado |

El texto final de un chunk es:

```
<Title > Path>\n\n<líneas de la sección, partidas por párrafos>
```

Por eso importa qué queda en `Lines`: cualquier cosa que sobreviva en `Lines` contamina el
embedding de ese chunk.

---

## 3. Markdown — el formato que domina el corpus (6737 archivos)

`Markdown.Parse` (`markdown.go:24`) lee el archivo con un `bufio.Scanner` de buffer
máximo **8 MiB por línea** (líneas más largas → error `bufio.ErrTooLong`). Después llama a
`parseMarkdownLines`, que hace tres cosas.

### 3.1 Frontmatter: **se descarta del cuerpo**

`splitFrontmatter` (`markdown.go:82`) solo actúa si la **primera línea** es exactamente
`---` (ignorando espacios). Busca el `---` de cierre; si no lo encuentra, **no toca nada**
y el bloque queda en el cuerpo. Si lo encuentra:

```go
block := strings.Join(lines[1:end], "\n")
_ = yaml.Unmarshal([]byte(block), &meta)     // el error se descarta a propósito
return lines[end+1:], meta                   // ← el frontmatter NO vuelve al cuerpo
```

Consecuencias, en orden de importancia:

1. **El YAML no llega al embedding.** El bloque `---…---` desaparece de `Lines`; lo que se
   embebe es el cuerpo del documento, no sus metadatos. La contaminación de embeddings por
   frontmatter **no ocurre**.
2. Los campos sí se recuperan: `title` → `Title`, `lang` → `Lang`, `tags` → `Tags`, y
   **todos** los campos → `Meta` (como `fmt.Sprint`, así que una lista YAML queda como
   `"[docker redes]"`).
3. **`yaml.Unmarshal` falla en silencio** (`_ =`). YAML inválido ⇒ `Meta` vacío y
   contenido perdido. Ver `bugs.md`.
4. Si no hay `title` en el frontmatter, el título sale del **primer heading de nivel 1**
   (`firstHeading`, `markdown.go:193`) y, si tampoco hay, del **nombre del archivo sin
   extensión** (`markdown.go:76`).

### 3.2 Jerarquía de headings

`splitSections` (`markdown.go:104`) recorre las líneas y corta secciones:

- Un heading ATX abre una sección y **la línea del heading no entra en el cuerpo**.
- El `Path` se arma con una pila: `# A` / `## B` / `### C` ⇒ `"A > B > C"`. Al volver a un
  nivel superior se cierra la pila (`markdown.go:118`).
- El contenido anterior al primer heading queda en una sección de **nivel 0** (preámbulo),
  para que no se pierda nada. Si el preámbulo queda vacío, se descarta (`markdown.go:167`).
- **Los bloques de código están protegidos**: una línea que empieza con ```` ``` ```` o
  `~~~` alterna el estado `inFence`, y dentro del fence un `# comentario` es código, no un
  heading (`markdown.go:135`). El marcador del fence se recuerda, así que un ```` ``` ````
  dentro de un `~~~` no cierra el bloque.

`headingOf` (`markdown.go:178`) es deliberadamente estricto:

- requiere un **espacio** después de los `#` (`#NoEsHeading` no es heading);
- máximo **6** niveles (`#######` no es heading);
- **4 espacios o más de indentación** = bloque de código indentado, no heading
  (`markdown.go:180`).

### 3.3 Lo que Markdown **no** toca

Tablas markdown, listas, citas,Task lists, enlaces, imágenes y wikilinks **se conservan
literalmente** en el texto del chunk. El parser no normaliza ni expande nada de eso: la
estructura que se recupera es exclusivamente la de los headings.

`MarkdownString(text, rel)` (`markdown.go:49`) es el mismo pipeline sobre texto en memoria:
la usa `ingest` cuando docling devuelve Markdown en vez de un archivo
(`ingest.go:183`). Devuelve el mismo `Document` que el parser de archivo.

---

## 4. HTML

`HTML.Parse` (`html.go:20`) tokeniza con `golang.org/x/net/html` y convierte
`h1`–`h6` en secciones (`sectionsFromHTML`, `html.go:49`).

**Limpia:** el contenido de `<script>` y `<style>` (contador `inSkip`, `html.go:93`) — es
código, no prosa. También colapsa el whitespace: cada línea se recorta y las líneas en
blanco se normalizan a una sola (`trimLines`, `html.go:138`).

**Conserva:** todo lo demás. En particular **no** descarta `<nav>`, `<header>`,
`<footer>`, `<aside>`, `<menu>` ni `<form>`: la navegación y el boilerplate **entran al
embedding**. El `<title>` tampoco se usa como título (el título sale del primer `h1` o del
nombre del archivo) y su texto sí queda en el cuerpo.

Las entidades HTML se decodifican (el tokenizador devuelve texto, no markup).

---

## 5. PDF

`PDF.Parse` (`pdf.go:26`) delega en **`pdftotext` de poppler**, sin `-layout`. El spike que
justifica esa elección está en el comentario del propio archivo: el modo plano dio 3–15 %
de whitespace contra 19–35 %, y ~10 % menos tokens para el mismo texto.

- **PDF sin capa de texto** (escaneado): `pdftotext` devuelve vacío ⇒ el parser **no
  falla**: devuelve un `Document` sin secciones y con `Meta["needs_ocr"] = "true"`
  (`pdf.go:44`). El indexador lo distingue: `activeLayout` (`ingest.go:348`) manda ese
  documento a docling. Si docling no está configurado, el archivo queda sin chunks y se
  registra en el manifiesto (`ingest.go:189`).
- **PDF con capa de texto**: una sola sección, nivel 0, con el texto completo partido por
  líneas. Sin headings, sin estructura.
- **Si `pdftotext` no está instalado**: error explícito `pdf: pdftotext (poppler) is not
  installed` (`pdf.go:28`). Es un error duro: el indexado del archivo falla.
- **Si `pdftotext` falla** (PDF corrupto): el error incluye el stderr de poppler.

---

## 6. DOCX y EPUB

**DOCX** (`docx.go:45`): abre el ZIP, busca `word/document.xml` y decodifica el `w:body`.
Cada `w:p` es un párrafo; el texto sale de `w:r/w:t` **y de los runs dentro de
`w:hyperlink`** (si no, cada enlace de Word desaparecería del índice, `docx.go:34`). Un
párrafo con `w:pStyle` que matchea `^(heading|t[ií]?tulo|title)\s*([1-6])?$` abre sección;
el texto del heading es el del propio párrafo. `Ttulo2` (el id que Word genera en
español) también matchea. Si falta `word/document.xml` → error explícito.

**EPUB** (`epub.go:22`): abre el ZIP y procesa **todos** los `.xhtml`/`.html`/`.htm`, en
orden de nombre (`sort.Strings`). No es un lector OPF completo: no lee el spine, no lee la
metainformación del contenedor. Con un EPUB sin capítulos XHTML → error. El título del
documento es el primer heading que aparezca.

---

## 7. `internal/parse/layout` — el sidecar opcional

Cliente HTTP de **docling-serve** (`http://host:5001`). No es necesario para indexar: sin
`LayoutURL` configurado, el pipeline funciona con `pdftotext` y marca lo que necesita OCR.

- `New(baseURL)` (`client.go:27`): normaliza la URL (quita `/` final) y usa un
  `http.Client` con **timeout de 10 minutos**.
- `Convert(ctx, path)` (`client.go:32`): sube el archivo como multipart `files` con los
  campos `to_formats=md`, `do_ocr=true`, `table_mode=fast`,
  `image_export_mode=placeholder`, a `POST /v1/convert/file`.
- **Respuestas aceptadas** (el shape JSON cambió entre versiones de docling):
  1. `Content-Type: text/markdown` o `text/plain` → el cuerpo crudo es el Markdown.
  2. JSON con `document.md_content`.
  3. JSON con `md_content` de primer nivel.
  4. Cualquier otra cosa → error `layout: response has no markdown content`.
- **Errores**: sin URL configurada → `layout: no docling URL configured`. Estado != 200 →
  `layout: docling returned <status>: <cuerpo truncado a 200 bytes>`. Fallo de red → error
  envuelto.

El resultado se mete por `parse.MarkdownString`, o sea que **el Markdown que devuelve
docling pasa por el mismo parser** que los `.md` del vault: mismo frontmatter, mismos
headings, mismas reglas de sección.

---

## 8. Qué NO hace este módulo

- No resuelve wikilinks ni referencias Obsidian.
- No normaliza tablas, listas ni citas.
- No limpia boilerplate de HTML (`nav`, `footer`, `header`).
- No valida ni repara UTF-8: los bytes inválidos se copian tal cual al texto.
- No extrae imágenes ni figuras de PDF (eso es `layout`/docling).
- No chunkifica ni embebe: eso es `internal/chunk` e `internal/embed`.
