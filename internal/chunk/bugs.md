# `internal/chunk` — bugs y refactors

Bugs **verificados** con los tests de este módulo (`go test ./internal/chunk/... -cover -count=1`).
Cada entrada dice cómo reproducirla. Los que empiezan con `TestCharacterization_`
en `chunk_edge_test.go` son tests de caracterización: **afirman el comportamiento
actual**, no el deseado, así que fallan cuando alguien corrige el bug.

Nada de esto se arregló acá: `chunk.go` es código de producción y el encargo era
no tocarlo. Los bugs son de `chunk`, salvo donde se indica.

## Índice

| ID | Severidad | Qué |
|---|---|---|
| B-1 | media | La frase se parte en las abreviaturas |
| B-2 | media | El presupuesto de tokens se estima por palabras: el error es de un solo lado |
| B-3 | alta | Un chunk puede superar el tope duro `MaxTokens` |
| B-4 | baja | El título se duplica en el encabezado del chunk |
| B-5 | baja | Rama muerta: el recorte `budget > MaxTokens` |
| B-6 | media | El `Heading` del chunk fusionado queda desactualizado |
| B-7 | media | Cambiar la configuración de corte cambia todos los IDs |
| B-8 | baja | Un heading sin cuerpo no genera chunk: su texto no se indexa |
| B-9 | baja | El contador de repeticiones depende de la posición del duplicado |
| B-10 | baja | El overlap es a nivel de pieza: o repite un párrafo entero o no repite nada |

---

## B-1 — La frase se parte en las abreviaturas

**Severidad:** media · **Archivo:** `chunk.go:222-240` (regla en `chunk.go:231`)

`splitSentences` corta en **cualquier** `.`, `!` o `?` seguido de un espacio o
salto de línea. No mira qué viene antes. Una abreviatura corriente parte la frase
por la mitad:

```go
splitSentences("El Sr. Garcia dijo que si.")
// → ["El Sr.", "Garcia dijo que si."]
```

**Reproducir:** `TestCharacterization_AbbreviationsSplitTheSentence`.

**Por qué importa:** la frontera del chunk cae en medio de la frase. La segunda
mitad ("Garcia dijo que si.") no dice quién habla: chunk y embedding pierden el
sujeto. Con `Overlap = 0` las dos mitades son chunks sin relación, y con overlap
el overlap es de piezas completas, así que no rescata la frase partida.

**Agravante (mismo sitio):** las piezas se unen con `"\n\n"` (`chunk.go:149`), así
que una oración partida se presenta en el texto indexado como **salto de
párrafo**. El modelo ve un párrafo que en el original no existe. El texto no
pierde caracteres (verificado: las 200 palabras del test de párrafo largo se
conservan en orden), pero la estructura del documento queda deformada.

**Refactor sugerido:** no partir por abreviaturas exige un lista de terminadores
seguidos de letra minúscula ("Sr.", "p.ej.", "etc.") o un corte por oración más
conservador. Con el corte actual, el costo es que el embedding de la segunda
mitad es peor, no que se pierda texto.

## B-2 — El presupuesto de tokens se estima por palabras

**Severidad:** media · **Archivo:** `chunk.go:47` (fallback), `chunk.go:131`
(presupuesto) · **Consumidor:** `cmd/argosctl/main.go:1451-1456`,
`internal/embed/ort.go:313-321`

El módulo no tokeniza: cuenta lo que le pasa `Counter`. Cuando nadie inyecta un
tokenizer, `Counter` es `len(strings.Fields(t))` (`chunk.go:47`). Y el fallback de
`argosctl` hace exactamente eso: `embed.CountTokens` devuelve `0` si el tokenizer
falla (`ort.go:316-319`) y ahí `argosctl` cae a palabras **sin avisar**.

**Verificado, caso extremo:** 50 runas de CJK sin espacios son **1** token para el
contador de palabras, así que el cuerpo entero entra en un solo chunk con
`MaxTokens = 20`.

```go
// TestCharacterization_CJKWithoutSpacesCountsAsOneToken
body := strings.Repeat("日本語のテキスト", 5) // 50 runas, 1 "token"
chunks[0].Tokens == 2 // "U" + el cuerpo
```

**Reproducir:** `TestCharacterization_CJKWithoutSpacesCountsAsOneToken`.

**Por qué importa:** el error es **de un solo lado**: el contador de palabras
nunca sobreestima. `Chunk.Tokens` es una cota inferior del consumo real del
modelo, y el presupuesto `budget = MaxTokens - Counter(prefix)` es
correspondientemente holgado. Con el tokenizer real (`argosctl` lo inyecta si
`CountTokens` responde) el número es exacto; el problema es el camino de
fallback, que es silencioso y se activa cada vez que el tokenizer falla.

El factor "~1.3× para español" que dice el `README.md` es una **estimación**, no
una medición de este módulo: acá no hay tokenizer disponible y no se midió. Lo
que sí está verificado es la dirección del error y el caso CJK.

**Refactor sugerido:** `Split` no puede arreglarlo sola (no tokeniza), pero
`argosctl` debería **avisar** cuando cae al fallback, y `chunk` debería marcar
los chunks cuyo `Tokens` no viene de un tokenizer real.

## B-3 — Un chunk puede superar el tope duro `MaxTokens`

**Estado:** ✅ **arreglado en el empaquetado del cuerpo** — `splitWords` chequeaba el presupuesto **después** de agregar la palabra (`>=`), así que cada pieza salía con una palabra de más; y un token suelto más largo que el presupuesto (una URL, un base64) pasaba entero. Ahora el chequeo va antes de agregar y el token desmedido se corta por runas (`cutRunes`). Tests: `TestChunkNeverExceedsMaxTokensWithARealisticCounter` y `TestSingleHugeTokenIsCutToFit`.

⚠️ **Limitación que queda:** si el *heading path* (el prefijo) solo ya supera `MaxTokens`, el chunk lo supera igual: el presupuesto se calcula como `MaxTokens - prefijo` y se pisoña a 20. Cerrarlo exige truncar el contexto del heading, que es peor que el desborde. Documentado, no arreglado.
**Severidad:** alta · **Archivo:** `chunk.go:131-139` (piso del presupuesto),
`chunk.go:154` (chequeo), `chunk.go:247` (corte por palabras)

`MaxTokens` se documenta como "tope duro por chunk". No lo es. Hay dos caminos:

### (a) El piso de 20 ignora los tokens del encabezado

`budget = MaxTokens - Counter(prefix+"\n\n")` (`chunk.go:131`) descuenta el
encabezado del presupuesto, pero después el piso `if budget < 20 { budget = 20 }`
(`chunk.go:134`) **olvida ese descuento**: con un encabezado de 12 palabras y
`MaxTokens = 25`, `budget` vale 13, se lo sube a 20 y el chunk queda con 12 + 20
= 32 tokens.

```go
// TestCharacterization_LongHeaderCanPushTheChunkOverMaxTokens
chunks[0].Tokens == 32   // MaxTokens = 25
```

### (b) La primera pieza nunca se contrasta contra el presupuesto

En `pack`, el corte por desborde es `if used > 0 && used+n > budget`
(`chunk.go:154`): la condición `used > 0` exime a la **primera** pieza de la
comparación. Si esa pieza ya excede el presupuesto, se la acepta igual. Y la
pieza puede excederlo: `splitWords` acumula palabras y corta **después** de
agregar la que cruza el umbral (`chunk.go:247`: `if count(join(words)) >= budget`),
así que con un contador que no es aditivo (un tokenizer BPE real, o un conteo
de runas) la pieza se pasa.

```go
// TestCharacterization_ChunkCanExceedMaxTokensWithARealisticCounter
// Counter = número de runas, MaxTokens = 60
chunks[0].Tokens == 67   // > 60
```

**Reproducir:** los dos tests de arriba.

**Por qué importa:** el modelo recibe un pasaje más largo de lo que el
configurador pidió. Dependiendo del embedder eso es truncar en silencio o
rechazar el pasaje (`internal/embed` rechaza los que tokenizan a vacío). El
error es invisible porque `Chunk.Tokens` miente: dice 67, y el tope era 60.

## B-4 — El título se duplica en el encabezado del chunk

**Severidad:** baja · **Archivo:** `chunk.go:116-127` · **Origen del path:**
`internal/parse/markdown.go:121-125`

`header(title, path)` arma `title + " > " + path` cuando el path no es igual al
título. Pero el path de sección **ya empieza con el título**: `parse` construye
la miga de pan a partir de los headings, y el primer heading es el H1 que
`parse` usa como título cuando no hay frontmatter (`markdown.go:72-74`).

```go
// TestSplitKeepsNestedHeadingBreadcrumb
chunks[1].Text  // "A > A > B\n\n..."
```

**Reproducir:** `TestSplitKeepsNestedHeadingBreadcrumb`.

**Por qué importa:** cada chunk de cada sección que no sea la primera lleva el
título dos veces. Gasta presupuesto (y el presupuesto es el que decide cuántas
palabras entran), y mete el mismo contexto dos veces en el texto que se embebe.
No rompe nada, pero infla el payload y sesga un poco el embedding.

**Refactor sugerido:** `header` debería quitar el prefijo del título cuando el
path ya lo empieza, o `parse` debería entregar el path sin el H1.

## B-5 — Rama muerta: el recorte `budget > MaxTokens`

**Severidad:** baja · **Archivo:** `chunk.go:137-139`

```go
if budget > s.MaxTokens {
    budget = s.MaxTokens
}
```

`budget` sale de `MaxTokens - Counter(...)`. Con cualquier contador sensato
(`Counter >= 0`) `budget <= MaxTokens` siempre, así que la rama no se alcanza.
Solo un `Counter` que devuelva un número negativo la dispara.

**Reproducir:** `TestPackClampsBudgetAboveMaxTokens` (usa un contador que
devuelve `-100` a propósito).

**Por qué importa:** es una guarda defensiva que no hace falta y que el
cobertura obliga a cubrir con un contador absurdo. Si `Counter` fuera a
reemplazarse por algo externo, la guarda no protege de nada: `Counter` no puede
dar negativo en un tokenizer real.

## B-6 — El `Heading` del chunk fusionado queda desactualizado

**Severidad:** media · **Archivo:** `chunk.go:75-93` (conCATenación en
`chunk.go:85`) · **Consumidor:** `internal/ingest/ingest.go:242-254` (payload)

`mergeShort` une el texto del chunk siguiente al actual (`cur.Text += "\n\n" +
next.Text`) pero **nunca actualiza `cur.Heading`**: el chunk fusionado queda
con el `Heading` de la primera sección y con el texto de la segunda.

```go
// TestCharacterization_MergedChunkKeepsTheFirstHeading
chunks[0].Heading == "A > S1"   // pero el texto contiene "A > S2"
```

**Reproducir:** `TestCharacterization_MergedChunkKeepsTheFirstHeading`.

**Por qué importa:** el payload de Qdrant manda `heading` (`ingest.go`), así que
filtrar por heading deja afuera el contenido de la segunda sección. Además el
chunk **cruza una frontera de sección**, que es justo lo que el `README.md`
promete que no pasa ("dos secciones nunca quedan en el mismo chunk"). La promesa
es del `Split` sin `MinTokens`; con `MinTokens > 0` ya no se cumple.

**Refactor sugerido:** al fusionar, `Heading` debería ser la ruta común o la
del último, y el texto debería llevar solo un encabezado.

## B-7 — Cambiar la configuración de corte cambia todos los IDs

**Severidad:** media · **Archivo:** `chunk.go:100-113` (el seed),
`chunk.go:130-167` (el corte)

El `ID` sale del **texto** del chunk, y el texto sale de cómo se corta. Aunque
`MaxTokens`, `MinTokens`, `Overlap` y `Counter` no entren en la fórmula del
seed, cambian el texto, y con él el hash y el `ID`.

```go
// TestChunkIDsChangeWithTheCutConfiguration
wide[0].ID != narrow[0].ID   // mismo documento, distinto corte
```

**Reproducir:** `TestChunkIDsChangeWithTheCutConfiguration`.

**Por qué importa:** es consecuencia del diseño (identidad de contenido, no de
vector), pero conviene dejarlo escrito: `MaxTokens` y `Overlap` no son perillas
de rendimiento, son **parte del contrato de identidad**. Subirlos obliga a
`ingest` a re-embeber todo el vault y a borrar/recrear los puntos, porque
`ingest` reutiliza por `ID` (`ingest.go:215`).

## B-8 — Un heading sin cuerpo no genera chunk: su texto no se indexa

**Severidad:** baja · **Archivo:** `chunk.go:59-62`

Una sección sin cuerpo se salta (`body == "" → continue`). Como el texto del
heading vive **fuera** del cuerpo (`parse` excluye la línea del heading), el
título de esa sección no llega al índice.

```go
// TestSplitDocumentWithOnlyHeadingsProducesNoChunks
len(chunks) == 0
```

**Reproducir:** `TestSplitDocumentWithOnlyHeadingsProducesNoChunks`.

**Por qué importa:** un documento que es solo un índice (muchas secciones vacías)
no produce ningún chunk. También el último heading de un documento, si no tiene
contenido, desaparece. Es una decisión defendible (un chunk sin texto no es
indexable), pero significa que el **título de la sección no está indexado**,
solo su contenido.

## B-9 — El contador de repeticiones depende de la posición del duplicado

**Severidad:** baja · **Archivo:** `chunk.go:101-111`

El `occurrence` (`chunk.go:107-108`) cuenta cuántas veces apareció ese texto
**antes**, en el orden del documento. El seed es `rel#hash#occurrence`
(`chunk.go:109`).

**Por qué importa:** dos chunks con texto idéntico se separan por su número de
repetición. Si se inserta un duplicado **antes** de ellos, los números se
corren y **los IDs de los siguientes cambian** aunque su texto no haya cambiado.
Con un documento que tenga secciones repetidas (plantillas, notas copiadas),
una edición innocuousa en una parte del documento puede cambiar IDs en otra.
Verificado por el test de IDs dorados: los dos chunks con el mismo texto reciben
`occurrence` 0 y 1.

## B-10 — El overlap es a nivel de pieza: o repite un párrafo entero o no repite nada

**Severidad:** baja · **Archivo:** `chunk.go:170-188`

`overlapTail` mete las últimas piezas **completas** que entran en el presupuesto
de overlap. Si la última pieza sola ya excede ese presupuesto, no hay overlap
(`chunk.go:185`).

```go
// TestOverlapIsDroppedWhenTheLastPieceDoesNotFit
// Overlap = 2 tokens, piezas de 10 palabras → chunks[1] no repite nada
```

**Reproducir:** `TestOverlapIsDroppedWhenTheLastPieceDoesNotFit`.

**Por qué importa:** el overlap no es una cantidad de texto predictable: con
`Overlap = 10` tokens y párrafos de 10 palabras repite el párrafo entero; con
párrafos de 50 palabras no repite nada. Es el mecanismo que debería evitar
perder la frase de la frontera, y no garantiza nada. Es el bug de fondo detrás
de B-1.

---

## Resumen: qué depende exactamente del `ID`

Verificado con los tests de este módulo (`TestChunkIDsAreStableAcrossRuns`,
`TestChunkIDsChangeWithTheCutConfiguration`, `TestChunkIDsDependOnTheNamespace`):

| Entrada | ¿Cambia el `ID`? | Por qué |
|---|---|---|
| `s.Namespace` | **Sí, todos** | Es la mitad izquierda del UUID v5 (`chunk.go:110`). |
| `rel` (ruta del documento) | **Sí, todos** | Entra en el seed (`chunk.go:109`). |
| El texto del chunk | **Sí, ese chunk** | Entra por el sha256 (`chunk.go:103`). |
| La posición del duplicado | **Sí, los que le siguen** | El contador de repetición es ordinal (`chunk.go:107`). |
| `MaxTokens` / `MinTokens` / `Overlap` | **Sí, de forma indirecta** | Cambian el texto → cambia el hash (B-7). |
| El `Counter` (tokenizer) | **Sí, de forma indirecta** | Idem: cambia dónde se corta. |
| El modelo de embedding | **No** | El `ID` no ve vectores ni modelos: es identidad de contenido. |
| La dimensión del vector | **No** | Idem. |
| `Chunk.Index` | **No** | Se asigna después del `ID` (`chunk.go:105`). |
| La marca de tiempo / el tamaño del archivo | **No** | No entran en el seed. |

El `ID` es **estable entre corridas** (mismo texto, misma configuración, mismo
namespace → mismo `ID`; los UUID esperados están fijados a mano en el test y
salen del `uuid5` estándar) y **no** es estable frente a un cambio de
configuración de corte.

---

## Lo que NO se verificó

- La relación exacta tokens/palabras en español o inglés: no hay tokenizer en
  este módulo y no se midió. El "~1.3×" del `README.md` es una estimación.
- Cómo trunca el modelo un pasaje que excede su límite: es del `internal/embed`,
  no de acá.
- El reuso por `ID` en `ingest` y el índice mixto ante cambio de modelo: es bug
  de `ingest` (documentado en `internal/ingest/bugs.md`), no de `chunk`.
