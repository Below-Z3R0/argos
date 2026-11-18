# `internal/parse` — bugs y refactors

Todo lo que está abajo está **verificado con el código y, cuando el bug depende del
comportamiento en runtime, reproducido con un test**. La severidad es la que corresponde al
efecto real sobre el índice, no la que tendría en un servicio público.

Severidades: **alta** = pierde contenido del índice o cuelga el indexado · **media** =
degrada la calidad de la búsqueda o un formato queda sin soporte real · **baja** = ruido,
caso límite o deuda técnica.

---

## BUG-01 · `markdown.go:82-99` · YAML inválido en el frontmatter se pierde **en silencio** · **media**

```go
_ = yaml.Unmarshal([]byte(block), &meta)   // el error se descarta a propósito
return lines[end+1:], meta
```

`yaml.Unmarshal` devuelve el error, y el código lo tira con `_`. Si el YAML del frontmatter
está mal formado, pasa lo siguiente:

1. El bloque **igual se elimina del cuerpo** (`lines[end+1:]`), así que el texto del
   frontmatter no llega al embedding — bien.
2. Pero `meta` queda **vacío**: se pierden `title`, `lang`, `tags` y todos los campos
   personalizados. El `Document` sale con `Title` del primer heading o del nombre del
   archivo.

**Reproducido**: `TestInvalidYAMLFrontmatterIsDroppedSilently` — frontmatter con `: : :` y un
tabulador: `Title` cae al nombre del archivo, el bloque desaparece del cuerpo y **no hay
ningún error ni warning**.

**Por qué importa**: en un vault de 6737 archivos, un frontmatter con un tabulador en
lugar de espacios, una comilla sin cerrar o un `:` de más produce un documento sin título,
sin `lang` y sin `tags` en el payload de Qdrant. El archivo **se indexa igual**, así que
el síntoma es invisible: el documento aparece en la búsqueda con el título equivocado (el
del nombre de archivo) y sin `lang`. Un error de parseo explícito o un `Meta["frontmatter_error"]`
harían visible el problema en el log del indexado.

**Arreglo posible** (no aplicado, requiere tocar producción): guardar el error de YAML en
`doc.Meta["frontmatter_error"]` y/o devolverlo como warning del `Document`.

---

## BUG-02 · `markdown.go:84` + `markdown.go:94` · un `---` al principio del archivo se come el cuerpo · **media**

El detector de frontmatter es puramente **heurístico**: si la primera línea es `---`,
busca el siguiente `---` y **todo lo que haya entre ambos se descarta**, se interprete
como YAML o no.

El caso real: un archivo que **empieza con una regla horizontal** (`---`) y tiene otra
más abajo. El párrafo intermedio desaparece del índice.

**Reproducido**: `TestHorizontalRuleAtTheTopSwallowsTheBody` —

```
---
PARRAFO PERDIDO
---
despues
```

el cuerpo indexado es `despues`. `PARRAFO PERDIDO` **no existe** para el buscador.

**Por qué importa**: pérdida silenciosa de contenido. Es la clase de bug más cara de un
RAG: el archivo aparece en los resultados, se puede citar, y el texto que se cita nunca
estuvo. El riesgo real depende de si el vault usa `---` como separador visual; conviene
auditarl o con una búsqueda de archivos que empiecen con `---` y **no** tengan frontmatter
válido.

**Mitigación actual**: ninguno. El bloque se descarta aunque el YAML no parsee.

**Arreglo posible**: exigir que el bloque candidate sea **YAML válido** antes de
descartarlo; si `yaml.Unmarshal` falla, tratar el `---` inicial como texto. Eso resuelve
BUG-01 y BUG-02 a la vez.

---

## BUG-03 · `markdown.go:82` · el frontmatter solo se detecta si es la **primera** línea · **baja**

```go
if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
    return lines, meta
}
```

Un byte de orden de marca (BOM) al principio del archivo, o una línea en blanco antes del
`---`, hacen que el frontmatter **no se detecte**: el YAML queda **en el cuerpo** y se
indexa como texto.

**Reproducido**: `TestFrontmatterAfterBlankLineIsNotFrontmatter` — con una línea en blanco
delante, `title: x` queda en el cuerpo del chunk.

**Por qué importa**: en ese caso el YAML **sí contamina el embedding** (el caso que el
encargo marcaba como decisivo). Es lo contrario de lo que pasa en el caso normal, y la
diferencia es invisible para quien lee el código.

**Por qué es baja**: los `.md` del vault se guardan sin BOM y sin línea en blanco
previa. Pero es una fragilidad: cualquier editor que agregue un BOM rompe la detección.

**Arreglo posible**: tolerar BOM (`strings.TrimPrefix(lines[0], "\ufeff")`) y buscar el
`---` de apertura en las primeras líneas no vacías.

---

## BUG-04 · `html.go:117-133` · el `<title>` del HTML se indexa como si fuera cuerpo · **media**

`sectionsFromHTML` no distingue `<title>` del texto visible: el contenido de
`<head><title>` cae en el primer `current.Lines` y termina en el chunk.

**Reproducido**: `TestProbeHTMLTitleTag` (probe) — para
`<head><title>EL TITULO</title></head><body><p>texto</p>` el cuerpo del chunk es
`"EL TITULO\n\ntexto"` y el `Title` del documento es `"g"` (el nombre del archivo), no
`EL TITULO`.

**Por qué importa**: el título de una página web es, por definición, el mejor resumen
del documento. Va al payload de Qdrant como texto plano duplicado y **no** como `Title`.
El documento se indexa con el nombre del archivo.

**Arreglo posible**: en `sectionsFromHTML`, capturar `<title>` aparte y devolverlo como
título del documento, saltando su texto del cuerpo.

---

## BUG-05 · `html.go:93` · `<nav>`, `<header>` y `<footer>` **no** se limpian · **media**

Solo `<script>` y `<style>` se saltan (`inSkip`). El resto del boilerplate —menú de
navegación, migas de pan, pie de página, barra lateral— **llega al embedding**.

**Reproducido**: `TestHTMLKeepsNavAndFooter` — "Menu" y "Pie" quedan en el cuerpo.

**Por qué importa**: en HTML guardado (notas de lectura, artículos guardados), el
menú es texto repetido en cada página del mismo sitio. Como el chunker no deduplica
entre documentos, cada nota del sitio carga su copia del menú. Es ruido puro en el
embedding y compite con el contenido real en la búsqueda por similitud.

**Nota**: `README.md` de este módulo ya no promete que se limpie nav/footer; el bug es
que el código no lo hace y no está anotado en ninguna parte.

---

## BUG-06 · `docx.go:20-24` · el contenido de las **tablas** de Word se pierde entero · **media**

El struct `docxDocument` declara:

```go
Body struct {
    Paragraphs []docxParagraph `xml:"p"`
} `xml:"body"`
```

`encoding/xml` con `xml:"p"` solo matchea los `<w:p>` **hijos directos** de `<w:body>`.
Los `<w:p>` que viven dentro de `<w:tbl><w:tr><w:tc>` están un nivel más abajo y **no**
se parsean.

**Reproducido**: `TestProbeDOCXTable` (probe) — un DOCX con un párrafo suelto y una tabla
de una celda da como cuerpo `"FUERA"`. La celda `DENTRO DE TABLA` **no aparece**.

**Por qué importa**: en informes y documentación técnica, la tabla es con frecuencia la
información principal. Se indexa el texto alrededor y se pierde el dato. No hay error ni
aviso: el documento simplemente tiene menos contenido del que debería.

**Arreglo posible**: recorrer el árbol de `<w:tbl>` y añadir sus celdas como líneas
(o al menos como texto plano) de la sección.

---

## BUG-07 · `epub.go:39` · el orden de capítulos es **alfabético**, no el del libro · **baja**

```go
sort.Strings(names)
```

El orden real de un EPUB está en el **spine** del `content.opf`. Ordenando por nombre de
archivo, `chapter10.xhtml` va antes que `chapter2.xhtml`.

**Reproducido**: `TestProbeEPUBOrder` (probe) — el orden es `chapter10.xhtml`,
`chapter2.xhtml`.

**Por qué importa**: los capítulos se indexan en el orden equivocado. Como el chunker
arma el breadcrumb desde la jerarquía de headings y no del orden, el síntoma es que el
texto de cada capítulo queda en el chunk correcto pero el **documento** se lee al revés.
El impacto en la búsqueda por similitud es bajo (el embedding es por chunk, no por
documento), por eso es baja.

El propio código lo admite (`epub.go:14`): "no es un lector OPF completo".

**Arreglo posible**: leer `META-INF/container.xml` → el OPF → el spine. Más trabajo del
que el caso de uso justifica hoy.

---

## BUG-08 · `pdf.go:27` · la dependencia de `pdftotext` es **dura**: sin poppler no hay PDF · **media**

```go
if _, err := exec.LookPath("pdftotext"); err != nil {
    return Document{}, errors.New("pdf: pdftotext (poppler) is not installed")
}
```

El parser **no** degrada a "documento sin texto": devuelve error. En `ingest.indexFile`
(`ingest.go:177`) ese error **aborta el archivo**, y si el error sube, aborta el indexado.

**Por qué importa**: el pipeline tiene dos rutas para PDF (`pdftotext` y `layout`/
docling), pero solo la segunda es opcional. En una máquina sin poppler, **todo** PDF
falla, aunque docling esté disponible y funcionando. La comprobación de `LookPath` ocurre
**antes** de mirar el documento, así que ni siquiera se intenta la ruta de OCR.

**Relacionado** (fuera de este módulo): `internal/ingest/ingest.go:181` solo manda a
docling los documentos que ya parseó. Un PDF que falló en `pdftotext` nunca llega a
docling.

**Arreglo posible**: si `pdftotext` no está, marcar el documento con
`Meta["needs_ocr"]="true"` y devolverlo sin error, para que el indexador lo envíe a
docling. El flag ya existe y el indexador ya lo entiende (`ingest.go:355`).

---

## BUG-09 · `pdf.go:30` · no hay timeout propio para `pdftotext` · **baja**

`exec.CommandContext(ctx, ...)` hereda el contexto del indexado, así que un `pdftotext`
colgado se corta cuando el contexto se cancela. Pero el contexto del indexado tiene
**timeout de 30 minutos** (`cmd/argosctl/main.go:530`): un PDF corrupto que cuelga a
poppler **bloquea el indexado hasta 30 minutos**.

**Por qué importa**: un solo PDF patológico retrasa el indexado completo del vault.
`pdftotext` con `-q` y sin timeout puede colgarse en PDFs con tablas de contenido
rotas.

**Por qué es baja**: `pdftotext` termina rápido en el caso normal, y el timeout del
contexto es una red de seguridad (lenta, pero existente).

**Arreglo posible**: `exec.CommandContext` con un contexto derivado con timeout corto
(30 s), independiente del contexto del indexado.

---

## BUG-10 · `layout/client.go:28` · el timeout del sidecar es de **10 minutos** · **media**

```go
return &Client{BaseURL: ..., HTTP: &http.Client{Timeout: 10 * time.Minute}}
```

Cada PDF que necesita OCR **puede bloquear el indexado 10 minutos** esperando a
docling-serve. Con 50 PDFs escaneados, el peor caso es de más de 8 horas de indexado.

**Por qué importa**: docling con OCR real es lento (segundos por página), pero 10 minutos
por archivo es un valor pensado para un proceso individual, no para un lote dentro de un
indexador. Un docling colgado (no responde, pero no cierra la conexión) agota el timeout
completo.

**Por qué no es alta**: la ruta está detrás de `opts.LayoutURL != ""` y de
`activeLayout(...)` (`ingest.go:181`), o sea que solo se activa si el operador lo
configuró. Sin `LayoutURL`, no hay riesgo.

**Arreglo posible**: timeout por defecto de 2–5 minutos, configurable por
`internal/config`.

---

## BUG-11 · `layout/client.go:74` · un docling caído **no** se distingue de un docling lento · **baja**

`Convert` devuelve el error de red tal cual (`layout: %w`). El indexador lo **ignora**:

```go
if converted, cerr := layout.New(opts.LayoutURL).Convert(ctx, file.Path); cerr == nil {
```

`ingest.go:182` descarta el error de docling y sigue con el documento original. El
resultado: un PDF que necesitaba OCR y falló en docling se indexa **vacío** (0 chunks),
se marca en el manifiesto como procesado (`ingest.go:192`) y **no se vuelve a intentar**
en el próximo indexado, porque el manifiesto lo da por actualizado.

**Por qué importa**: un docling caído produce un corpus silenciosamente incompleto, y
reindexar requiere `--full`. No hay forma de saber desde el log qué PDFs fallaron.

**Relacionado**: `internal/ingest/ingest.go:182` (fuera de este módulo).

**Arreglo posible**: loguear el error de docling en el indexador, y no marcar el archivo
en el manifiesto cuando la conversión falla.

---

## BUG-12 · `markdown.go:35-39` y `text.go:20` · no se valida el UTF-8 · **media**

Ni el scanner de Markdown ni `os.ReadFile` de texto validan la codificación. Los bytes
inválidos **se copian tal cual** al cuerpo del chunk.

**Reproducido**: `TestProbeUTF8` / `TestProbeInvalidUTF8Text` (probes) — un `.md` con
`\xff\xfe` en el medio parsea sin error y el cuerpo contiene los bytes inválidos
(`utf8.ValidString(body) == false`). Un `.txt` con `caf\xe9` idem.

**Por qué importa**: `internal/embed` **tampoco valida** (no hay `utf8.ValidString` ni
`ToValidUTF8` en `internal/embed`, `internal/chunk` ni `internal/ingest`). Un tokenizador
que no puede decodificar la entrada puede fallar, devolver un vector vacío, o truncar el
texto en silencio. El archivo se indexa "bien" según el log pero su embedding no
representa el contenido.

**Por qué importa en el vault**: los `.md` del vault son texto UTF-8 válido, así que el
el riesgo real son los archivos **binarios o de codificación desconocida** que quedan con
extensión `.txt`/`.md`.

**Arreglo posible**: `strings.ToValidUTF8(data, "\uFFFD")` en `Text.Parse` y en el
scanner de Markdown. Barato y sin downside.

---

## BUG-13 · `markdown.go:36` · una línea de más de 8 MiB **aborta** el archivo · **baja**

```go
sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
```

Si una sola línea supera 8 MiB, `sc.Err()` devuelve `bufio.ErrTooLong` y el parser
devuelve error: **el archivo completo no se indexa**, no solo la línea larga.

**Reproducido**: `TestProbeBigLine` (probe) — un `.md` con una línea de 9 MiB da
`parse big.md: bufio.Scanner: token too long`.

**Por qué importa**: un archivo con un blob pegado (un JSON, un log, una imagen en base64)
queda fuera del índice. Es raro en un vault, pero el modo de falla (archivo entero
perdido) es peor que el de la línea.

**Arreglo posible**: subir el límite, o partir la línea larga en trozos en vez de
abortar.

---

## BUG-14 · `parse.go:73` · la extensión desconocida **no** se reporta al operador · **baja**

`Registry.Parse` devuelve `ErrNoParser` con la extensión en el mensaje. Como el
indexador consulta `Lookup` antes de parsear (`ingest.go:174`), ese error **nunca se
produce en el indexado**: el archivo se marca `skipped` y no queda rastro.

**Por qué importa**: es el comportamiento correcto (un `.zip` en el vault no debe
abortar el indexado), pero no hay ninguna señal de cuántos archivos se saltaron por
extensión. Si el vault guardara `.markdown` con otra variante de extensión, el operador
no se enteraría de que esos documentos no están en el índice.

**Nota**: el comportamiento sí está documentado en `README.md` de este módulo.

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
