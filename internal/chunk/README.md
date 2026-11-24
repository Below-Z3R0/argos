# `internal/chunk`

Parte un documento en pasajes indexables. Recibe el `parse.Document` que arma
`internal/parse` y devuelve una lista de `Chunk` con texto, identidad y metadatos.

El módulo no tokeniza, no embebe y no escribe en ningún lado. Solo corta. El
embedding lo hace `internal/embed` y la escritura en Qdrant, `internal/ingest`.

```go
type Counter func(string) int // tokens de un texto

type Splitter struct {
	Counter   Counter   // nil ⇒ cuenta palabras
	MaxTokens int       // tope duro por chunk; <= 0 ⇒ 480
	MinTokens int       // une un chunk más chico que esto con el siguiente
	Overlap   int       // tokens repetidos entre chunks vecinos
	Namespace uuid.UUID // espacio de nombres del UUID v5
}

type Chunk struct {
	ID      string // identidad determinista (ver abajo)
	Text    string // el pasaje completo, con el encabezado de contexto
	Heading string // migas de pan de la sección
	Index   int    // posición dentro del documento
	Tokens  int    // tokens del texto, según Counter
	Hash    string // sha256 del texto
}

func (s Splitter) Split(doc parse.Document) []Chunk
```

`Split` es la única entrada. No muta el documento, no lee disco y no depende de
la red: con un `Counter` inyectado es puro y determinista.

## Estrategia de corte

El corte es **estructural primero, tamaño después**, en cuatro niveles. Cada
nivel se usa solo cuando el anterior no entra en el presupuesto:

1. **Sección** (`parse.Document.Sections`). Cada sección es una unidad
   independiente. El corte nunca cruza una frontera de sección: dos secciones
   nunca quedan en el mismo chunk.
2. **Párrafo** (`splitParagraphs`, `chunk.go:209`). Los párrafos se separan por
   línea en blanco. `\r\n` se normaliza a `\n` antes de cortar, así que un
   archivo de Windows produce los mismos chunks que uno de Unix.
3. **Oración** (`splitSentences`, `chunk.go:305`). Solo corta en `.`, `!` o `?`
   **seguido de un espacio o salto de línea**, y **no** corta después de una
   abreviatura (`Sr.`, `Dr.`, `etc.`, `p.ej.`): partir ahí deja la segunda
   mitad de la frase sin sujeto (bugs.md B-1). Un signo de pregunta al final
   del párrafo no corta: la oración final se emite entera.
4. **Palabra** (`splitWords`, `chunk.go:363`). Último recurso. Una palabra suelta
   más larga que el presupuesto se **corta por clusters de grafemas**
   (`cutRunes`, `chunk.go:406`) y sale en varias piezas: es la única forma de no
   pasar el tope duro. El corte respeta el cluster: un emoji con ZWJ o una
   bandera no quedan partidos (bugs.md B-14).

El texto de cada chunk es `encabezado + "\n\n" + cuerpo`, donde el encabezado lo
arma `header()` (`chunk.go:172`):

| Título del documento | Ruta de la sección | Encabezado |
|---|---|---|
| `"A"` | `"A"` | `"A"` |
| `"A"` | `"A > B"` | `"A > A > B"` |
| `"A"` | `""` | `"A"` |
| `""` | `"B"` | `"B"` |
| `""` | `""` | `""` |

El encabezado va **dentro** del texto indexado, no en el payload. Es lo que le
da al embedding el contexto de dónde viene el pasaje: sin él, un chunk que dice
"se publican puertos con `-p`" no dice de quéDocker.

Un chunk **fusionado** (por `MinTokens`) lleva **un solo** encabezado: el del
camino común de las secciones que fusiona, que es el mismo que su `Heading`.
El texto que se indexa no lleva dos encabezados (bugs.md B-12).

### El presupuesto

`pack` (`chunk.go:186`) calcula el presupuesto real:

```go
budget := s.MaxTokens - s.Counter(prefix+"\n\n")
if budget > s.MaxTokens {
    budget = s.MaxTokens
}
if budget < 1 {
    budget = 1
}
```

El encabezado **gasta** del presupuesto antes de que empiece el cuerpo, y
**siempre**: el recorte va antes del piso, así que el descuento no se pierde
para ningún `MaxTokens` (bugs.md B-15). El piso es de **1** token: si el
encabezado ya se comió todo, el cuerpo entra de a un token y el chunk excede
`MaxTokens` — la limitación que queda de B-3, porque truncar el contexto del
heading sería peor que el desborde.

El presupuesto es el del **texto unido**, no la suma de las piezas: cada
separador `\n\n` entre piezas cuenta (`sep = Counter("\n\n")`), y el overlap
que se reinyecta entra en el presupuesto del chunk que lo recibe (bugs.md
B-13 y B-11).

**El presupuesto no es una promesa.** `Counter` es quien cuenta, y el que
manda es el tokenizer del modelo (`embed.CountTokens`). Cuando el tokenizer
falla, `cmd/argosctl/main.go:1451` cae a `len(strings.Fields(text))`, y esa
cuenta palabras, no tokens. Para español la subestimación es de ~1.3× y para
CJK el error es mucho mayor: un texto sin espacios se cuenta como **una**
palabra, así que el "presupuesto" de 480 puede ser en realidad 480 tokens
reales de chino. Del mismo modo, un texto en inglés técnico con muchos
identificadores y URLs tokeniza bastante más que su conteo de palabras.

El consequence es que `Chunk.Tokens` **no** es el número de tokens que verá el
modelo: es el número que cuenta `Counter`. Cuando `Counter` es el fallback de
palabras, `Tokens` es una cota inferior.

### Solapamiento

Sí hay overlap, y es a nivel de **trozo**, no de tokens sueltos. `overlapTail`
(`chunk.go:249`) toma las últimas piezas del chunk anterior que entran en el
presupuesto de overlap y las antepone al siguiente:

```go
pieces:  [p1, p2, p3]   overlap=10   →  chunk N+1 arranca con [p3]
```

Tres consecuencias:

- El overlap **repite texto**, no solo contexto. Un chunk puede arrancar con
  medio párrafo que ya estaba en el chunk anterior.
- El overlap es de **piezas completas** (párrafos, oraciones o palabras), nunca
  de caracteres sueltos. Si una pieza sola excede el presupuesto de overlap,
  no hay overlap: `overlapTail` devuelve `nil` (`chunk.go:249`).
- El overlap **cruza la frontera de sección**. `pack` corre por sección, pero
  el `current` acumulado vive en la llamada a `pack`; al cambiar de sección el
  buffer se reinicia, así que **no** hay overlap entre la última pieza de una
  sección y la primera de la siguiente.
- El overlap **se descuenta del presupuesto del chunk que lo recibe**: si no
  entra junto a la pieza nueva, se recorta o se descarta. El chunk nunca mide
  más de `MaxTokens` por culpa del overlap (bugs.md B-11, cerrado).

## El `ID`: qué mira y qué NO mira

**Esto es lo más importante del módulo.** `ingest` reusa chunks por `ID` para no
re-embeber lo que no cambió, y usa el `ID` para borrar los chunks que
desaparecieron. Si el `ID` mintiera sobre algo, el índice queda corrupto en
silencio.

El `ID` se arma en `finalize` (`chunk.go:133-155`):

```go
sum := sha256.Sum256([]byte(chunks[i].Text))
chunks[i].Hash = hex.EncodeToString(sum[:])
occurrence := seen[chunks[i].Hash]   // cuántas veces apareció este texto antes
seen[chunks[i].Hash] = occurrence + 1
seed := fmt.Sprintf("%s#%s#%d", rel, chunks[i].Hash, occurrence)
chunks[i].ID = uuid.NewSHA1(s.Namespace, []byte(seed)).String()
```

Es decir: **UUID v5 sobre `namespace + ruta + hash del texto + contador de
repetición`**.

### De qué depende el `ID`

| Entrada | Efecto |
|---|---|
| `s.Namespace` | Cambia **todos** los IDs. `cmd/argosctl/main.go` usa `uuid.NameSpaceURL`. |
| `rel` — ruta del documento relativa al vault | Cambia los IDs de todos sus chunks. |
| **El texto del chunk** (`Text` completo, encabezado incluido) | Cambia el ID de ese chunk. |
| El contador de repetición dentro del documento | Separa dos chunks con texto idéntico. |

### De qué NO depende el `ID`

| Entrada | Por qué importa |
|---|---|
| **El modelo de embedding** | El `ID` es identidad de **contenido**, no de vector. Ver abajo. |
| La dimensión del vector | Idem. |
| `MaxTokens`, `MinTokens`, `Overlap` | No entran en el seed. Solo cambian el texto, y entonces el hash cambia solo. |
| El `Counter` (tokenizer) | Idem: cambia el texto, no la fórmula. |
| `Chunk.Index` (posición en el documento) | El `Index` se asigna **después** del ID. El ID no depende de la posición. |
| La marca de tiempo, el tamaño del archivo | No entran. |
| El texto de otros chunks del documento | El hash es del chunk, no del documento. Editar el chunk 3 no cambia el ID del chunk 7. |

### El `ID` no cambia cuando cambia el modelo: por qué

El `ID` se deriva del **texto**, y el texto no depende del modelo. Es una
decisión de diseño y es correcta: el `ID` identifica *qué texto* es, no *qué
vector* se le calculó.

El problema aparece en `ingest`, que reusa por `ID`. La protección **no** está
en el `ID` sino en el manifiesto: `manifest.FileState.Model` guarda con qué
modelo se indexó cada archivo, y `ingest.go:170` compara `prev.Model` con
`opts.Model`. Si el modelo cambió, el archivo se reindexa entero.

Ese es **BUG-6 de `ingest`**, y el arreglo estaba a medio hacer: el chequeo por
archivo compara el modelo, pero el **reuso por chunk** (`ingest.go:216`) todavía
mira solo `previous[c.ID]`. Con el modelo nuevo, los IDs son los mismos, así
que el chunk se saltea y conserva el vector del modelo viejo: **índice mixto**.
El arreglo está en `mod/ingest-fixes` y es de `ingest`, no de este módulo. Acá
lo que corresponde es dejar constancia exacta de qué mira el `ID`, que es lo que
hace este README.

El `Counter` sí tiene un efecto indirecto sobre el `ID`: si el tokenizer
corta distinto, el texto del chunk es distinto, el hash cambia y el ID cambia.
Por eso el `ID` es estable **para el mismo contenido con la misma
configuración de corte**, no para el mismo contenido con cualquier
configuración.

### Qué NO es el `ID`

El `ID` **no** es el `Hash`. El hash es el sha256 del texto y se usa para
comparar contenido; el `ID` es el UUID que Qdrant usa como clave de punto. El
manifiesto guarda los dos (`manifest.ChunkRef{ID, Hash}`).

## Metadatos: qué viaja con el chunk

`Chunk` expone cinco metadatos. `ingest` los copia al payload de Qdrant
(`ingest.go:242-254`):

| Campo de `Chunk` | Clave en el payload | Para qué |
|---|---|---|
| `Text` | `text` | El pasaje indexado, con su encabezado. |
| `Heading` | `heading` | Migas de pan. Permite filtrar por sección sin releer el texto. |
| `Index` | `chunk_index` | Posición dentro del documento. Permite reconstruir el orden y paginar. |
| `Tokens` | `tokens` | Tokens según `Counter`. Sirve para budgetar y para detectar chunks que el modelo truncó. |
| `Hash` | `content_hash` | Sha256 del texto. Detecta cambios sin re-embeber. |
| — (de `Chunk.ID`) | `path` + `file_hash` | Dónde vino. `file_hash` es del archivo entero, no del chunk. |

Del documento, `ingest` agrega `dirs` (ancestros de la ruta), `tags`, `lang`,
`mtime` y `file_hash`. **La ruta y el hash del archivo no los produce `chunk`**:
son de `ingest`.

El `heading` y el `chunk_index` son los metadatos que hacen útil un chunk por
separado: sin `heading`, un pasaje suelto no se puede atribuir a nada; sin
`chunk_index`, dos pasajes del mismo documento son indistinguibles.

## Qué NO hace este módulo

- **No tokeniza.** Recibe el conteo por `Counter`. Si nadie inyecta un
  tokenizer real, cuenta palabras y miente.
- **No embebe.** Devuelve texto, no vectores.
- **No escribe.** `ingest` decide qué se reusa y qué se borra.
- **No sabe qué modelo se va a usar.** Por diseño: el `ID` es identidad de
  contenido.
- **No deduplica entre documentos.** El `occurrence` cuenta repeticiones
  **dentro** de un mismo documento. El mismo texto en dos archivos da dos IDs
  distintos, porque el `rel` es distinto.
- **No reordena.** Los chunks salen en orden de sección y, dentro de la
  sección, en orden de aparición.

## Errores

Ninguno. `Split` no devuelve error: una sección vacía se salta (`chunk.go:72`),
un documento sin secciones devuelve una lista vacía, y un texto que no entra
en el presupuesto se emite igual, excediendo el límite. Los problemas se
detectan leyendo `Chunk.Tokens`, no leyendo un error.

## Tests

`tests.md` tiene el detalle. La línea de comando:

```bash
go test ./internal/chunk/... -cover -count=1
```

Los tests son deterministas, sin red y sin modelo: el `Counter` de los tests es
un conteo de palabras.
