# BUGS — `internal/sparse`

**Veredicto: no hay bugs que rompan el uso normal.** El módulo son 69 líneas puras: una función
pública sin estado, sin I/O, sin dependencias. Se auditó contra los criterios del encargo
(determinismo del vocabulario, desborde por repetición, vector vacío) y contra el contrato de
Qdrant.

Lo que queda son **limitaciones**, no defectos. Son reales, tienen consequences medibles y no
tienen arreglo sin cambiar el diseño, así que van documentadas en vez de infladas a "bugs".

Severidad: **CRITICAL** (rompe el uso normal) · **HIGH** (puede fallar en producción) ·
**MEDIUM** (degradación o trampa futura) · **LOW** (higiene).

---

## Limitaciones conocidas

### L-1 — MEDIUM — No hay normalización de acentos: `árbol` ≠ `arbol`

**Archivo:** `sparse.go:44-48` (`tokens`)

El tokenizador baja a minúsculas y corta por no-alfanuméricos, pero **no descompone diacríticos**.
Dos palabras que en español son la misma se hashean distinto:

| Texto | Índice |
|---|---|
| `árbol` | 87514346 |
| `arbol` | 1216472619 |
| `más` | 3135182153 |
| `mas` | 3701664504 |

**Por qué importa:** el vault está en español y la tilde es estándar, no exótica. Una búsqueda por
"informacion" no encuentra "información" por la rama lexical, y el dense tampoco la arregla
siempre (los embeddings multilingües la borran parcialmente). Es la limitación que más se nota en
uso diario.

**Qué falta:** normalización NFD + descarte de la categoría `Mn` antes del hashing. Es una función
de 5 líneas, pero cambia el hash de todo término acentuado → **requiere reindex completo**
(ver L-4).

### L-2 — MEDIUM — No hay stemming: `indexar` ≠ `indexando` ≠ `indexación`

**Archivo:** todo el módulo

Cada forma verbal es un término distinto. Verificado:

| Texto | Índice |
|---|---|
| `indexar` | 2816291940 |
| `indexando` | 4033760553 |
| `indexación` | 1606366162 |

**Por qué importa:** en español la flexión es rica y la query nunca coincide con la forma del
documento. El dense cubre parte (los embeddings suelen ser tolerantes a la flexión), pero el brazo
lexical pierde justo los términos técnicos, que es lo suyo.

**Qué falta:** un stemmer español (Snowball) o, más barato, un normalizador de sufijos. Mismo
costo de reindex que L-1 (ver L-4).

### L-3 — MEDIUM — El IDF vive en el estado de la colección: los scores cambian al indexar

**Archivo:** `sparse.go:1-5` (decisión documentada) + `internal/store/qdrant/store.go:96`

No es un defecto del módulo: es la consecuencia de delegar el IDF a Qdrant (`Modifier: Idf`), que
es la decisión correcta — emitIR IDF acá lo aplicaría dos veces. Pero tiene un efecto que hay que
saber: con el modificador IDF, Qdrant **reescribe el vector sparse de la query** con las
estadísticas de la colección en el momento de buscar, y las recalcula a medida que la colección
cambia. Así que **el mismo texto, indexado hoy y en tres meses con la colección distinta, no se
puntúa igual**. Y el IDF solo representa lo que está en la colección: un término recién indexado
todavía no tiene historia.

**Por qué importa:** un `--min-score` en modo híbrido no es estable entre corridas (ya lo advierte
`cmd/argosctl/main.go:1970-1972`), y comparar scores entre colecciones distintas no tiene sentido.

**Qué falta:** nada en este módulo. Documentado para que nadie lo busque acá.

### L-4 — MEDIUM — Cambiar la taxonomía rompe el índice en silencio

**Archivo:** `sparse.go:50-61` (hash) + `sparse.go:63-69` (stopwords)

No hay **versionado de la taxonomía**. La identidad de un término es su hash; si cambia la
constante de FNV, la lista de stopwords o el criterio de tokenización, los vectores ya guardados
en Qdrant quedan con la taxonomía vieja y los nuevos con la nueva. **No hay error**: los dos
simplemente no se cruzan, y la rama lexical empieza a devolver basura (matching cero, o peor,
matches falsos).

**Por qué importa:** es la trampa futura más cara del módulo. Arreglar L-1 o L-2 es tentador, y
hacerlo sin reindexar deja el índice hecho puré sin que nada lo diga.

**Qué falta:** un campo de versión de taxonomía en el payload del point (o en el manifest), y un
check al arrancar: si la versión del índice != la del binario, forzar reindex. Hoy el manifest
tracks hash de archivo, no versión de taxonomía.

### L-5 — LOW — Hash de 32 bits: dos palabras distintas pueden compartir índice

**Archivo:** `sparse.go:50-61`

FNV-1a de 32 bits sobre 2³² posiciones. Si dos tokens distintos colisionan, **sus conteos se
suman** (`counts[hash(tok)]++` sobre la misma clave) y el término deja de ser distinguible: un
match falso y un peso inflado.

Probabilidad: con N tipos distintos en el vault, el número esperado de pares que colisionan es
`C(N,2)/2³²`. Para N = 50.000 tipos: **0,29** → algo más de una chance en tres de tener una
colisión en algún lado del vault. Por chunk el riesgo es minúsculo (una colisión tiene que caer
dentro de la misma ventana de 512 tokens).

**Por qué importa:** es la razón por la que el índice no es "un vocabulario". El efecto real es
un término que se confunde con otro, no una caída del módulo. Qdrant indexa el `uint32` tal cual.

**Qué falta:** un hash de 64 bits (costo: el protocolo de Qdrant usa `uint32` para los índices, así
que el hash de 64 se tendría que truncar de todas formas → **no hay arreglo barato**). La salida
correcta es aceptar la colisión como ruido de fondo y, si alguna vez molesta, cambiar a
vocabulario explícito (id → índice denso), que es un rediseño.

### L-6 — LOW — Sin normalización por largo de documento

**Archivo:** `sparse.go:39`

El valor es `1 + ln(tf)`: TF sublineal y saturado, pero **sin el factor de longitud de BM25**
(`k1`, `b`, `|D|`, `avgdl`). El IDF lo aporta Qdrant, pero la parte de TF no es la de BM25
estándar: FastEmbed (que sí genera vectores BM25 para Qdrant) aplica la normalización por
longitud en el lado del documento, y Qdrant solo multiplica el IDF.

Consecuencia: un chunk largo que repite un término pesa lo mismo (en TF) que un chunk corto que
lo repite igual. Con chunks de tamaño parecido (512 tokens) la varianza es baja, pero no es
BM25.

**Qué falta:** el factor `k1*(1-b+b*|D|/avgdl)` necesita estadísticas de la colección (largo
medio), que el módulo no tiene y que en un pipeline streaming no se conocen de antemano. Es la
razón técnica por la que Qdrant ofrece BM25 nativo server-side; si algún día se necesita BM25
completo, el camino es ese, no este módulo.

### L-7 — LOW — Stopwords: 34 entradas (20 es + 14 en), sin tildes

**Archivo:** `sparse.go:63-69`

La lista tiene 34 entradas: 20 en español y 14 en inglés. Dos huecos verificables:

- **Sin tildes.** `"como"` está en la lista, `"cómo"` no → la versión acentuada **entra** como
  término (índice 1332433208). Mismo problema con `más`/`mas`, `dónde`/`donde`.
- **Decenas de palabras frecuentes en español ausentes** de las 34 actuales, entre ellas: `pero`,
  `ya`, `muy`, `sin`, `sobre`, `entre`, `cuando`, `porque`, `cada`, `todo`, `esta`, `este`, `eso`,
  `su`, `sus`, `le`, `les`, `me`, `te`, `nos`, `ha`, `han`, `fue`, `fueron`, `bien`, `donde`. El ruido
  que dejan no es catastrófico (el IDF los hunde si son frecuentes) pero compite con los términos
  que sí importan.

**Por qué importa:** stopwords frecuentes tienen IDF bajo y pesan poco, así que el impacto real
es chico. El hueco de las tildes sí molesta: términos "vacíos" de significado como `cómo` o `más`
entran con el mismo peso que `kubernetes`.

**Qué falta:** una lista de español real, con tildes y con normalización de acentos primero (L-1),
o sacarle el `stopwords` fijo y dejarlo en la configuración.

### L-8 — LOW — Los números son términos

**Archivo:** `sparse.go:44-48`

`unicode.IsDigit` entra en el tokenizador, así que `2024` es un término con su propio índice
(1109999801). Un chunk con muchas fechas genera muchos términos casi sin valor discriminante —
y en un vault técnico, fechas y números de versión son justamente ruido.

**Qué falta:** un filtro de tokens puramente numéricos, o una regla de mínimo de caracteres
alfanuméricos.

### L-9 — LOW — Un chunk sin términos útiles queda sin vector sparse

**Archivo:** `internal/store/qdrant/store.go:174` (consumo)

`Encode` devuelve `Indices` y `Values` vacíos para un texto sin términos (todo stopwords, o
tokens de 1 carácter). Es un vector sparse **válido**, no corrupto, y el store lo maneja bien:
`Upsert` solo manda el vector sparse si `len(p.SparseIndices) > 0`, así que el punto se indexa
solo en dense.

**Por qué importa:** no es un error, es una degradación silenciosa: ese chunk **no es
encontrable por la rama lexical** de la búsqueda híbrida. Si es un chunk de tabla, de código o de
un diagrama, es exactamente el tipo de contenido que el dense tampoco entiende bien.

**Qué falta:** nada obligatorio. Un log en la ingesta que cuente cuántos chunks salen sin vector
sparse haría visible la magnitud.

---

## Lo que se revisó y está bien

Estas verificaciones no encontraron defecto. Se documentan para que la próxima auditoría no las
repita desde cero.

| Verificación | Resultado |
|---|---|
| **Determinismo del vocabulario** | `Encode` no usa `map` para iterar en orden de salida: el índice se ordena explícitamente (`sparse.go:35`) y los valores se derivan de ese orden (`sparse.go:36-40`). El orden de iteración de un map de Go es aleatorio, pero acá no importa. `TestEncodeIsDeterministic` lo fija. |
| **Desborde por repetición** | 10.000 repeticiones de la misma palabra dan `10.2103405`, que es `1 + ln(10000)`. El `ln` satura: no hay desborde ni para `math.MaxInt` repeticiones (`1 + ln(2³¹) ≈ 22.5`). El valor entra como `float32` sin pérdida relevante. |
| **Vector vacío** | `Encode("")` devuelve `Indices: []`, `Values: []` — slices no-nil de largo 0. No es un vector corrupto ni un `nil` que rompa el marshaling de Qdrant. |
| **Valores no-nulos / positivos** | `1 + ln(count)` con `count ≥ 1` ⇒ valor `≥ 1.0`. Nunca 0, nunca negativo. El formato sparse de Qdrant es de producto punto sobre valores no negativos, así que un valor negativo o cero sería un vector mal formado. |
| **`len(Values) == len(Indices)`** | Los dos slices se construyen en el mismo bucle sobre `indices` (`sparse.go:36-40`). Invariante estructural, no verificable por un path de error. |
| **Índices únicos** | `counts` es un `map[uint32]int`: una clave por índice. No puede haber índices duplicados. |
| **Índices ascendentes** | `sort.Slice` explícito (`sparse.go:35`). El formato sparse empareja `indices` con `values` por posición, así que el orden tiene que ser estable entre el lado del documento y el de la query — y lo es, porque sale del mismo `Encode`. |
| **Emparejamiento query↔documento** | Ingesta y búsqueda usan **la misma** `sparse.Encode` (`internal/ingest/ingest.go:236` y `internal/service/engine.go:277`), así que un término shared cae en el mismo índice por construcción. No hay dos tokenizadores que puedan desincronizarse. |
| **Sin estado compartido** | `Encode` no muta nada global. `stopwords` es un map solo-leído. Se puede llamar concurrentemente sin lock (y el engine lo llama desde el path de búsqueda). |
| **Sin dependencias** | Solo `math`, `sort`, `strings`, `unicode`. No hay versión de librería que pueda cambiar el comportamiento. |
| **Depredación de API** | `Encode` es la única función pública y su firma es estable. |

## Resumen

| Severidad | Cantidad | ¿Bloquea? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 0 | — |
| MEDIUM | 4 | No, pero L-4 (taxonomía sin versionar) **silencia** la causa raíz de L-1 y L-2 |
| LOW | 5 | No |

**No hay nada que arreglar antes de seguir.** Lo único que *conviene* hacer antes de tocar el
tokenizador es resolver L-4 (versionado de taxonomía), porque sin eso, arreglar L-1 o L-2 deja el
índice hecho puré en silencio.
