# `internal/chunk` — de documento a pasajes

## Qué es y por qué existe

Parte un `parse.Document` en pasajes indexables. Recibe el documento que arma `internal/parse` y
devuelve una lista de `Chunk` con texto, identidad y metadatos.

Es el último eslabón de la cadena del documento:

```
internal/vault    internal/parse        internal/parse/layout    internal/chunk
 (qué archivos) → (estructura)     →   (columnas/OCR de PDF)  →  (pasajes)
```

El corte es **estructural primero, tamaño después**: primero por secciones, después por
párrafos, después por oraciones, y sólo al final por palabras. Passages más cortos que
`MinTokens` se fusionan con los siguientes: el estudio de chunking de NVIDIA encontró que los
chunks de 128 tokens rinden peor y que el rango 400–512 rinde mejor, y una nota con muchas
secciones cortas produciría una pila de fragmentos si no se fusionaran.

## Qué NO hace

- **No embebe.** Devuelve texto, no vectores. Eso es `internal/embed`.
- **No escribe ni decide qué se borra.** Eso es `internal/ingest`: el indexador decide qué chunks
  se reusan por ID y qué se eliminan.
- **No tokeniza.** Recibe el conteo por `Counter`. Si nadie inyecta un tokenizer real, cuenta
  palabras y el `Tokens` que devuelve es una cota inferior.
- **No parsea.** No sabe qué es un heading ni un frontmatter: recibe el `parse.Document` ya
  partido en secciones. Eso es `internal/parse`.
- **No descubre archivos.** No camina el vault ni sabe qué hay en disco. Eso es `internal/vault`.
- **No sabe qué modelo se va a usar.** Por diseño: el `ID` es identidad de contenido, no de
  vector.
- **No deduplica entre documentos.** El contador de repeticiones cuenta repeticiones **dentro**
  de un mismo documento. El mismo texto en dos archivos da dos IDs distintos, porque la ruta
  relativa es distinta.

## Features

### La superficie pública

- **Entrada:** un `parse.Document` (el que armó `internal/parse`) y la configuración del corte:
  `Counter`, `MaxTokens`, `MinTokens`, `Overlap` y `Namespace`. Si `Counter` viene nil, el
  módulo cuenta palabras; si `MaxTokens` es `<= 0`, el tope es 480.
- **Salida:** un `[]Chunk` en orden de documento: `ID`, `Text`, `Heading`, `Index`, `Tokens` y
  `Hash`. Un documento sin secciones devuelve una lista vacía.
- **Errores:** ninguno: la firma no tiene `error` ni hay panics. Un `Counter` que entre en pánico
  sí tumbaría la llamada, pero es del llamador.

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

`Split` es la única entrada. No muta el documento, no lee disco y no depende de la red: con un
`Counter` inyectado es puro y determinista.

### Estrategia de corte

- **Entrada:** cada sección de `parse.Document.Sections`, ya recortada por el llamador: el módulo
  recibe las secciones y decide dónde cortar dentro de cada una.
- **Salida:** las piezas de cada sección: párrafos, oraciones o palabras, según lo que entre en el
  presupuesto. El texto de cada chunk es el encabezado de contexto más el cuerpo.
- **Errores:** ninguno. Un texto que no entra en el presupuesto se emite igual, excediendo el
  límite: el desborde se detecta leyendo `Chunk.Tokens`, no leyendo un error.

El corte es **estructural primero, tamaño después**, en cuatro niveles. Cada nivel se usa sólo
cuando el anterior no entra en el presupuesto:

1. **Sección** (`parse.Document.Sections`). Cada sección es una unidad independiente. El corte
   nunca cruza una frontera de sección: dos secciones nunca quedan en el mismo chunk.
2. **Párrafo** (`splitParagraphs`, `chunk.go:291`). Los párrafos se separan por línea en blanco.
   `\r\n` se normaliza a `\n` antes de cortar, así que un archivo de Windows produce los mismos
   chunks que uno de Unix.
3. **Oración** (`splitSentences`, `chunk.go:305`). Sólo corta en `.`, `!` o `?` **seguido de un
   espacio o salto de línea**, y **no** corta después de una abreviatura (`Sr.`, `Dr.`, `etc.`,
   `p.ej.`): partir ahí deja la segunda mitad de la frase sin sujeto (bugs.md B-1). Un signo de
   pregunta al final del párrafo no corta: la oración final se emite entera.
4. **Palabra** (`splitWords`, `chunk.go:363`). Último recurso. Una palabra suelta más larga que el
   presupuesto se **corta por clusters de grafemas** (`cutRunes`, `chunk.go:406`) y sale en varias
   piezas: es la única forma de no pasar el tope duro. El corte respeta el cluster: un emoji con
   ZWJ o una bandera no quedan partidos (bugs.md B-14).

El texto de cada chunk es `encabezado + "\n\n" + cuerpo`, donde el encabezado lo arma `header()`
(`chunk.go:172`):

| Título del documento | Ruta de la sección | Encabezado |
|---|---|---|
| `"A"` | `"A"` | `"A"` |
| `"A"` | `"A > B"` | `"A > A > B"` |
| `"A"` | `""` | `"A"` |
| `""` | `"B"` | `"B"` |
| `""` | `""` | `""` |

El encabezado va **dentro** del texto indexado, no en el payload. Es lo que le da al embedding el
contexto de dónde viene el pasaje: sin él, un chunk que dice "se publican puertos con `-p`" no
dice de qué Docker.

Un chunk **fusionado** (por `MinTokens`) lleva **un solo** encabezado: el del camino común de las
secciones que fusiona, que es el mismo que su `Heading`. El texto que se indexa no lleva dos
encabezados (bugs.md B-12).

### El presupuesto

- **Entrada:** el encabezado de contexto de la sección y su cuerpo, más el `Counter` inyectado.
  El presupuesto se recalcula en cada sección: el texto indexado es el que cuenta.
- **Salida:** el número de tokens que le quedan al cuerpo después de descontar el encabezado
  (`MaxTokens - Counter(encabezado)`), con piso de 1. Ese número decide cuántas piezas entran.
- **Errores:** ninguno. El presupuesto es una cota del módulo, no una garantía: si el `Counter`
  cuenta palabras y el texto es CJK, el chunk real puede medir mucho más de `MaxTokens`.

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

El encabezado **gasta** del presupuesto antes de que empiece el cuerpo, y **siempre**: el
recorte va antes del piso, así que el descuento no se pierde para ningún `MaxTokens` (bugs.md
B-15). El piso es de **1** token: si el encabezado ya se comió todo, el cuerpo entra de a un token
y el chunk excede `MaxTokens` — la limitación que queda de B-3, porque truncar el contexto del
heading sería peor que el desborde.

El presupuesto es el del **texto unido**, no la suma de las piezas: cada separador `\n\n` entre
piezas cuenta (`sep = Counter("\n\n")`), y el overlap que se reinyecta entra en el presupuesto del
chunk que lo recibe (bugs.md B-13 y B-11).

**El presupuesto no es una promesa.** `Counter` es quien cuenta, y el que manda es el tokenizer
del modelo. En `cmd/argosctl` el contador llama al tokenizer del modelo embebido y, si el
tokenizer falla, cae a `len(strings.Fields(text))`, que cuenta palabras y no tokens. Para español
la subestimación es de ~1.3× y para CJK el error es mucho mayor: un texto sin espacios se cuenta
como **una** palabra, así que el "presupuesto" de 480 puede ser en realidad 480 tokens reales de
chino. Del mismo modo, un texto en inglés técnico con muchos identificadores y URLs tokeniza
bastante más que su conteo de palabras.

La consecuencia es que `Chunk.Tokens` **no** es el número de tokens que verá el modelo: es el
número que cuenta `Counter`. Cuando `Counter` es el fallback de palabras, `Tokens` es una cota
inferior.

### Solapamiento

- **Entrada:** las piezas ya cortadas de una sección y el valor `Overlap` del `Splitter`.
- **Salida:** las últimas piezas del chunk anterior que entran en el presupuesto de overlap, para
  anteponerlas al chunk siguiente. Si una pieza sola excede ese presupuesto, no hay overlap: la
  lista sale vacía.
- **Errores:** ninguno. El overlap nunca hace crecer un chunk más allá de `MaxTokens`: si la
  pieza reinyectada no entra, se recorta o se descarta.

Sí hay overlap, y es a nivel de **trozo**, no de tokens sueltos. `overlapTail`
(`chunk.go:249`) toma las últimas piezas del chunk anterior que entran en el presupuesto de
overlap y las antepone al siguiente:

```
pieces:  [p1, p2, p3]   overlap=10   →  chunk N+1 arranca con [p3]
```

Tres consecuencias:

- El overlap **repite texto**, no sólo contexto. Un chunk puede arrancar con medio párrafo que ya
  estaba en el chunk anterior.
- El overlap es de **piezas completas** (párrafos, oraciones o palabras), nunca de caracteres
  sueltos. Si una pieza sola excede el presupuesto de overlap, no hay overlap: `overlapTail`
  devuelve `nil` (`chunk.go:249`).
- El overlap **no** cruza la frontera de sección. `pack` corre por sección y el buffer de piezas
  se reinicia en cada llamada, así que no hay overlap entre la última pieza de una sección y la
  primera de la siguiente.
- El overlap **se descuenta del presupuesto del chunk que lo recibe**: si no entra junto a la pieza
  nueva, se recorta o se descarta. El chunk nunca mide más de `MaxTokens` por culpa del overlap
  (bugs.md B-11, cerrado).

### El `ID`: qué mira y qué NO mira

- **Entrada:** el `Namespace` del `Splitter`, la ruta relativa del documento (`doc.Rel`) y el texto
  final de cada chunk (encabezado incluido).
- **Salida:** el `ID` de cada chunk: un UUID v5 sobre `namespace + ruta + hash del texto + contador
  de repetición`, y además el `Hash` (sha256 del texto) que acompaña al chunk.
- **Errores:** ninguno. El ID es determinista: el mismo documento con la misma configuración produce
  los mismos IDs, y un texto repetido dentro del documento se separa por el contador, no por la
  posición.

**Esto es lo más importante del módulo.** `internal/ingest` reusa chunks por `ID` para no
re-embeber lo que no cambió, y usa el `ID` para borrar los chunks que desaparecieron. Si el `ID`
mintiera sobre algo, el índice queda corrupto en silencio.

El `ID` se arma en `finalize` (`chunk.go:133`):

```go
text := header(title, rc.path) + "\n\n" + rc.body
sum := sha256.Sum256([]byte(text))
hash := hex.EncodeToString(sum[:])
occurrence := seen[hash]   // cuántas veces apareció este texto antes
seen[hash] = occurrence + 1
seed := fmt.Sprintf("%s#%s#%d", rel, hash, occurrence)
id := uuid.NewSHA1(s.Namespace, []byte(seed)).String()
```

Es decir: **UUID v5 sobre `namespace + ruta + hash del texto + contador de repetición`**.

#### De qué depende el `ID`

| Entrada | Efecto |
|---|---|
| `s.Namespace` | Cambia **todos** los IDs. `cmd/argosctl` usa `uuid.NameSpaceURL`. |
| `rel` — ruta del documento relativa al vault | Cambia los IDs de todos sus chunks. |
| **El texto del chunk** (`Text` completo, encabezado incluido) | Cambia el ID de ese chunk. |
| El contador de repetición dentro del documento | Separa dos chunks con texto idéntico. |

#### De qué NO depende el `ID`

| Entrada | Por qué importa |
|---|---|
| **El modelo de embedding** | El `ID` es identidad de **contenido**, no de vector. Ver abajo. |
| La dimensión del vector | Idem. |
| `MaxTokens`, `MinTokens`, `Overlap` | No entran en el seed. Sólo cambian el texto, y entonces el hash cambia solo. |
| El `Counter` (tokenizer) | Idem: cambia el texto, no la fórmula. |
| `Chunk.Index` (posición en el documento) | El `Index` se asigna **después** del ID. El ID no depende de la posición. |
| La marca de tiempo, el tamaño del archivo | No entran. |
| El texto de otros chunks del documento | El hash es del chunk, no del documento. Editar el chunk 3 no cambia el ID del chunk 7. |

#### El `ID` no cambia cuando cambia el modelo: por qué

El `ID` se deriva del **texto**, y el texto no depende del modelo. Es una decisión de diseño y es
correcta: el `ID` identifica *qué texto* es, no *qué vector* se le calculó.

El problema aparece en `internal/ingest`, que reusa por `ID`. La protección **no** está en el `ID`
sino en el manifiesto: el estado de cada archivo guarda con qué modelo se indexó
(`internal/manifest/manifest.go:48`) y `internal/ingest` lo compara contra el modelo actual
(`internal/ingest/ingest.go:179`). Si el modelo cambió, el archivo se reindexa entero.

El `Counter` sí tiene un efecto indirecto sobre el `ID`: si el tokenizer corta distinto, el texto
del chunk es distinto, el hash cambia y el ID cambia. Por eso el `ID` es estable **para el mismo
contenido con la misma configuración de corte**, no para el mismo contenido con cualquier
configuración.

#### Qué NO es el `ID`

El `ID` **no** es el `Hash`. El hash es el sha256 del texto y se usa para comparar contenido; el
`ID` es el UUID que Qdrant usa como clave de punto. El manifiesto guarda los dos
(`internal/manifest/manifest.go:37`).

### Metadatos: qué viaja con el chunk

- **Entrada:** nada propio: los metadatos salen del texto ya armado y del recorrido del documento.
- **Salida:** cinco campos del `Chunk`: `Text`, `Heading`, `Index`, `Tokens` y `Hash`, más el `ID`.
  `internal/ingest` los copia al payload de Qdrant.
- **Errores:** ninguno. `Tokens` es el conteo del `Counter` inyectado: si el llamador no inyecta un
  tokenizer real, es una cota inferior, no el número de tokens que verá el modelo.

`Chunk` expone cinco metadatos. `internal/ingest` los copia al payload de Qdrant
(`internal/ingest/ingest.go:283-292`). Las claves del payload **son de `internal/ingest`**, no de
este módulo: son las que Qdrant indexa.

| Campo de `Chunk` | Clave en el payload | Para qué |
|---|---|---|
| `Text` | text | El pasaje indexado, con su encabezado. |
| `Heading` | heading | Migas de pan. Permite filtrar por sección sin releer el texto. |
| `Index` | chunk_index | Posición dentro del documento. Permite reconstruir el orden y paginar. |
| `Tokens` | tokens | Tokens según `Counter`. Sirve para budgetar y para detectar chunks que el modelo truncó. |
| `Hash` | content_hash | Sha256 del texto. Detecta cambios sin re-embeber. |
| — (de `Chunk.ID`) | path + file_hash | Dónde vino. file_hash es del archivo entero, no del chunk. |

Del documento, `internal/ingest` agrega dirs (ancestros de la ruta), tags, lang, mtime y
file_hash. **La ruta y el hash del archivo no los produce `chunk`**: son de `internal/ingest`.

El heading y el chunk_index son los metadatos que hacen útil un chunk por separado: sin el
heading, un pasaje suelto no se puede atribuir a nada; sin el chunk_index, dos pasajes del mismo
documento son indistinguibles.

### Errores

- **Entrada:** ninguna: esta sección describe el contrato de falla del módulo, no una operación.
- **Salida:** ninguna.
- **Errores:** ninguno; `Split` no devuelve error: una sección vacía se salta (`chunk.go:70`), un
  documento sin secciones devuelve una lista vacía, y un texto que no entra en el presupuesto se
  emite igual, excediendo el límite. Los problemas se detectan leyendo `Chunk.Tokens`, no leyendo
  un error.

Ninguno. `Split` no devuelve error: una sección vacía se salta (`chunk.go:70`), un documento sin
secciones devuelve una lista vacía, y un texto que no entra en el presupuesto se emite igual,
excediendo el límite. Los problemas se detectan leyendo `Chunk.Tokens`, no leyendo un error.

## Cómo lo consume otro módulo

```go
// firma exacta
func (s Splitter) Split(doc parse.Document) []Chunk
```

- **Qué recibe y qué devuelve.** Recibe el `parse.Document` completo y devuelve los chunks en
  orden. No muta el documento: el `Document` se lee, no se escribe.
- **Qué errores puede devolver y cuándo.** Ninguno. La firma no tiene `error` y no hay panics en
  el camino normal: un documento vacío, sin secciones o con un `Counter` nil devuelven una lista
  vacía o la lista con los defaults aplicados.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Ninguno. El `Splitter` es un valor
  con cuatro parámetros; el `Counter` es una función que el llamador inyecta.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `internal/ingest` | `Splitter.Split` sobre el `Document` que produjo `internal/parse`, y los `Chunk` para armar los puntos de Qdrant |
| `cmd/argosctl` | `Splitter.Split` en el comando de estadísticas de chunking, con el tokenizer del modelo como `Counter` |

El contrato con el eslabón anterior es el `parse.Document`; el contrato con el siguiente son los
campos del `Chunk`: texto, heading, índice, tokens y hash.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `chunk.go` | 500 | Parte el documento en secciones, párrafos, oraciones y palabras según el presupuesto; fusiona los chunks chicos; arma el encabezado de contexto y la identidad determinista | `Counter`, `Splitter`, `Chunk`, `Split` | `internal/parse` |

### Bloques de `chunk.go`

| Bloque | Qué resuelve |
|---|---|
| `Counter`, `Splitter`, `Chunk`, `rawChunk` | Los tipos: la configuración del corte, el chunk final y el chunk en construcción |
| `Split` | La entrada: recorre las secciones, empaca cada una y fusiona las chicas |
| `mergeShort`, `concat`, `countChunk` | La fusión de chunks chicos: el texto unido, con un solo encabezado y el camino común |
| `finalize` | La identidad determinista: hash del texto, contador de repetición y UUID v5 |
| `commonPath`, `header` | El encabezado de contexto: el camino común de dos secciones fusionadas y la línea de contexto del chunk |
| `pack`, `overlapTail` | El presupuesto: cuántas piezas entran, y qué overlap se reinyecta descontado del presupuesto del chunk que lo recibe |
| `splitPieces`, `splitParagraphs`, `splitSentences`, `splitWords` | La jerarquía del corte: párrafo, oración, palabra |
| `isAbbreviation`, `trailingWord`, `abbreviations` | Las abreviaturas que no cortan la frase |
| `cutRunes`, `graphemeClusters`, `isRegional`, `zwj`, `vs15`, `vs16`, `regionalMin`, `regionalMax`, `modifierMin`, `modifierMax` | El último recurso: partir un token indestructible por clusters de grafemas, sin romper emojis ni banderas |

## Decisiones

### El corte es estructural primero y tamaño después

- **Por qué:** un heading es una frontera semántica: partir un párrafo a mitad de una idea deja
  dos pasajes sin contexto. El texto se parte recién cuando la unidad estructurada no entra.
- **Alternativa descartada:** cortar por tokens y después reagrupar. Se descartó porque el
  resultado depende del tokenizer y no de la estructura del documento.
- **Costo:** un documento con una sección de 50.000 tokens sale como varios chunks del mismo
  nivel: la granularidad se pierde adentro de la sección.

### El presupuesto se descuenta por el texto unido, no por la suma de las piezas

- **Por qué:** los separadores `\n\n` entre piezas son texto del chunk y cuentan. Medir la suma de
  las piezas deja pasar chunks con un 10 % de más de tokens (bugs.md B-13).
- **Alternativa descartada:** medir cada pieza y sumar. Se descartó porque no cuenta los
  separadores ni el overlap reinyectado.
- **Costo:** el cálculo es menos directo: el presupuesto real sale de `Counter` sobre el texto
  final, no de una suma.

### El overlap es a nivel de pieza, no de tokens sueltos

- **Por qué:** un overlap de tokens sueltos parte palabras y deja basura en el índice. A nivel de
  pieza, el overlap repite texto completo: un párrafo, una oración o una palabra entera.
- **Alternativa descartada:** overlap por tokens, que es lo que hacen los cortadores de
  libraries. Se descartó porque produce fragmentos sin sentido.
- **Costo:** el overlap es discreto: si una pieza no entra en el presupuesto de overlap, no hay
  overlap (bugs.md B-10). Y el tamaño real del overlap depende de dónde caen los cortes de
  párrafo, así que el valor configurado es una cota, no una medida.

### El `ID` se deriva del texto, no del vector

- **Por qué:** el `ID` identifica *qué texto* es, no *qué vector* se le calculó. Si dependiera del
  modelo, cambiar de modelo dejaría todos los puntos viejos sin borrar.
- **Alternativa descartada:** derivarlo del modelo o de la dimensión del vector. Se descartó
  porque reindexar con un modelo nuevo dejaría los puntos anteriores en la colección.
- **Costo:** la protección contra el índice mixto (mismo texto, vectores de dos modelos) no está
  en el `ID`: está en el manifiesto, que guarda con qué modelo se indexó cada archivo. Un consumidor
  del `ID` que no mire el manifiesto reusa el vector viejo.

### El `ID` incluye un contador de repetición

- **Por qué:** dos secciones idénticas dentro de un mismo archivo tienen el mismo texto y el
  mismo hash. Sin el contador, colapsarían en un solo punto y el documento perdería un trozo.
- **Alternativa descartada:** meter la posición en el seed. Se descartó porque la posición
  depende del corte: cambiar `MaxTokens` movería todos los IDs.
- **Costo:** el ID de un chunk duplicado depende de cuántas veces apareció el texto antes en el
  documento. Insertar un duplicado antes desplaza el ID del siguiente (bugs.md B-9).

### La fusión de los chunks chicos usa el camino común

- **Por qué:** un chunk fusionado viene de dos secciones: si su `Heading` fuera el de una sola,
  el payload apuntaría a una sección que ya no es (bugs.md B-6).
- **Alternativa descartada:** quedarse con el `Heading` del primero. Se descartó porque miente
  sobre la procedencia.
- **Costo:** si las secciones fusionadas no comparten camino, el `Heading` queda vacío y el
  chunk pierde su atribución.

### El texto de un chunk lleva el encabezado dentro, no en el payload

- **Por qué:** el embedding necesita el contexto de dónde viene el pasaje. En el payload, el
  embedding no lo ve: el vector se calcula sobre el texto.
- **Alternativa descartada:** mandar el heading como metadato y dejar el texto pelado. Se
  descartó porque el vector de un pasaje sin contexto no representa al pasaje.
- **Costo:** el encabezado gasta presupuesto de tokens en cada chunk, y puede duplicar el título
  cuando la ruta de la sección ya lo empieza (bugs.md B-4).

### Un token más largo que el presupuesto se parte por clusters de grafemas

- **Por qué:** un solo token indestructible (una URL, un base64) no entra en el presupuesto con
  palabras. Partirlo por runas deja texto partido; partirlo por clusters deja un emoji con ZWJ o
  una bandera enteros (bugs.md B-14).
- **Alternativa descartada:** cortar por runas, y truncar el cluster. Se descartó porque deja en
  el índice texto que el lector nunca escribió.
- **Costo:** `graphemeClusters` es una aproximación de UAX #29 sin dependencias: cubre el ZWJ,
  las marcas combinantes, los selectores de presentación, los modificadores de tono y los
  indicadores regionales, pero no todos los casos de UAX #29.

### La fusión se mide contra el texto que se va a indexar

- **Por qué:** el contador tiene que ver el texto final (encabezado incluido), no la suma de dos
  conteos separados, o el chunk fusionado pasa el tope (bugs.md B-12).
- **Alternativa descartada:** sumar los conteos de los dos chunks. Se descartó porque el texto
  concatenado lleva un solo encabezado y los separadores.
- **Costo:** la fusión cuenta el texto dos veces (una para decidir, otra para medir el
  resultado), y el texto final se cuenta una tercera vez en `finalize`.

### Instalar y actualizar

El módulo no se instala: es parte del binario de Argos. Lo que se configura es el `Splitter`:
el contador (el tokenizer del modelo, inyectado por el llamador), `MaxTokens`, `MinTokens`,
`Overlap` y el `Namespace` del UUID. Un cambio en cualquiera de esos cambia el texto de los
chunks y por lo tanto sus IDs: el manifiesto los detecta y el archivo se reindexa.
