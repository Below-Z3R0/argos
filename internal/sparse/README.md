# internal/sparse

## Qué es y por qué existe

Vector **sparse** (lexical) del vault. Es la mitad no semántica de la búsqueda híbrida: el
embedder denso entiende "cuál es esta nota sobre el collector de Qdrant", el sparse encuentra
literalmente las palabras que aparecen en el texto.

69 líneas, una función pública y ninguna dependencia externa:

```go
type Vector struct {
    Indices []uint32
    Values  []float32
}

func Encode(text string) Vector
```

Sin error, sin opciones, sin estado. **El mismo texto produce siempre el mismo vector.**

## Qué NO hace

- No decide qué modelo ni qué dimensión se indexa: eso es del catálogo y de
  `internal/registry`.
- No indexa ni busca: `internal/ingest` y `internal/service` son los que lo
  consumen.
- No aplica el IDF: eso lo hace Qdrant del lado del servidor, con la
  configuración de la colección en `internal/store/qdrant`. Emitirlo acá lo
  aplicaría dos veces.
- No hace stemming ni folding de acentos: no hay ningún módulo que lo haga, y
  es una limitación conocida, no un bug (ver "Idioma: lo que no hay" abajo).
- No construye un vocabulario ni una tabla invertida: el índice es el hash del
  término, y por eso dos documentos que comparten una palabra sí se cruzan.
- No normaliza por largo de documento: eso es parte de BM25 clásico y queda
  del lado de Qdrant.

## Features

### Qué produce `Encode`

`Encode` devuelve el vector sparse de un texto: para cada término presente, un índice (`uint32`)
y un valor (`float32`). El pipeline, en orden:

| # | Paso | Dónde |
|---|---|---|
| 1 | `strings.ToLower` | `sparse.go:45` |
| 2 | Corte por runs de no-alfanuméricos (`unicode.IsLetter` / `IsDigit`) | `sparse.go:45-47` |
| 3 | Descarte de tokens de **1 run** (o 0) | `sparse.go:26` |
| 4 | Descarte de **stopwords** (lista fija es+en) | `sparse.go:26`, `sparse.go:63-69` |
| 5 | Conteo por término | `sparse.go:24-30` |
| 6 | Índice = **hash FNV-1a de 32 bits** del término | `sparse.go:29`, `sparse.go:50-61` |
| 7 | `Values[i] = 1 + ln(count)` — **TF sublineal** (saturado) | `sparse.go:39` |

Tres decisiones que hay que tener presentes:

**No se emite IDF.** El valor es frecuencia de término pura. El IDF lo aplica Qdrant: con
`Modifier: Idf` en la colección (`internal/store/qdrant/store.go:114`), Qdrant **reescribe el vector
sparse de la query** con las estadísticas IDF de la colección en el momento de buscar. Los
documentos guardan TF puro y el IDF nunca se precomputa, porque depende de qué hay guardado ahora
mismo — no se puede calcular en el cliente en un pipeline streaming. Emitirlo acá lo aplicaría dos
veces. Está escrito en el doc comment del paquete (`sparse.go:1-5`).

La fórmula que Qdrant aplica es la estándar de BM25, calculada **por shard**:

```
IDF(qᵢ) = ln( (N - n(qᵢ) + 0.5) / (n(qᵢ) + 0.5) + 1 )
```

con `N` = documentos del shard y `n(qᵢ)` = documentos que tienen ese término con valor no-cero.
Qdrant la recalcula a medida que la colección cambia, así que **no hace falta reindexar para que el
IDF se actualice**.

**No hay normalización por largo de documento.** BM25 clásico divide por la longitud relativa del
documento; acá solo hay TF sublineal. Un chunk largo con el término repetido le gana a uno corto.
Los chunks de Argos son de tamaño parecido (512 tokens), así que la varianza es baja, pero la
ausencia de la normalización es real.

**El stemming no existe.** No hay lematización en ningún sentido: indexar, indexando e
indexación son tres términos distintos.

### El vocabulario: implícito y global, no por documento

Acá está el punto que más se confunde. **El vocabulario no se construye por documento**, y por
eso dos documentos que comparten una palabra **sí** producen índices compatibles:

- No hay archivo de vocabulario, ni tabla, ni tabla invertida.
- El "término" es su hash FNV-1a de 32 bits (`sparse.go:50-61`): el mismo string produce el mismo
  `uint32` **siempre**, en cualquier documento, cualquier chunk, cualquier colección y cualquier
  corrida.
- `Encode("docker")` y `Encode("docker docker")` dan el mismo `Indices[0]`; los documentos que
  mencionan `docker` comparten ese índice y por eso el sparse los conecta.

El precio de esa propiedad es que el espacio de índices no es compacto: son `uint32` crudos sobre
2³² posiciones, no posiciones densas 0..N. Qdrant los acepta tal cual (el formato sparse es
`indices` + `values` con índices arbitrarios), pero no se puede intersectar el espacio de dos
documentos salvo por hash.

Dos consecuencias:

1. **Colisiones.** Dos términos distintos pueden compartir índice. Con 2³² de espacio, el número
   esperado de pares que colisionan es `C(N,2)/2³²` para `N` tipos distintos: `N = 50.000` →
   **0,29 colisiones esperadas** en todo el vault (algo más de una chance en tres). Cuando
   colisionan, sus frecuencias **se suman** y el término deja de ser distinguible. El efecto real
   es un par de palabras que se confunde, no una caída del módulo.
2. **Cambiar el hash rompe el índice en silencio.** Si alguna vez cambia la constante de FNV, el
   filtro de stopwords o el criterio de tokenización, los vectores ya guardados en Qdrant quedan
   con la taxonomía vieja y los nuevos con la nueva. No hay error: los dos simplemente no se
   cruzan, y la mitad sparse de la búsqueda híbrida empieza a devolver basura. Ver `bugs.md`,
   L-4.

### Contrato con Qdrant

`Vector` mapea 1:1 con el sparse vector del protocolo. El store lo arma así
(`internal/store/qdrant/store.go:232-236`):

```go
vectors["sparse"] = &qdrant.Vector{Vector: &qdrant.Vector_Sparse{Sparse: &qdrant.SparseVector{
    Indices: p.SparseIndices,   // []uint32
    Values:  p.SparseValues,    // []float32
}}}
```

Reglas del contrato:

| Regla | Detalle |
|---|---|
| `len(Values) == len(Indices)` | Invariante del módulo: los dos slices se construyen juntos (`sparse.go:36-40`) |
| `Indices` únicos y **ascendentes** | `Encode` los ordena (`sparse.go:35`); el formato sparse transporta `indices` + `values` emparejados por posición, y el índice es el mismo en el lado del documento y en el de la query |
| `Values > 0` | Mínimo 1.0 (`1 + ln(1)`); nunca 0 ni negativo |
| `Values` son **TF, no pesos BM25** | El IDF lo pone Qdrant; ver arriba |
| La colección **debe** declarar el vector sparse | El store rechaza la colección que no lo tiene (`internal/store/qdrant/store.go:107-110`) |

Ese último punto es una guarda deliberada: si la colección no declara `"sparse"`, la búsqueda
híbrida degradaría en silencio a dense-only. El store prefiere fallar en el arranque.

**Vector vacío.** `Encode("")` (o un texto que solo tiene stopwords y tokens de 1 letra) devuelve
`Indices` y `Values` vacíos, **no nil**. Es un vector sparse válido y Qdrant lo acepta. Los dos
extremos lo manejan:

- Ingesta: el store no manda vector sparse si el punto no trae índices (`store.go:232`); el
  punto queda indexado solo en dense.
- Consulta: la búsqueda híbrida cae a dense si la query no produce término utilizable
  (`store.go:289`).

O sea: un chunk sin términos útiles **no es buscable por la rama lexical**. No es un crash, es una
degradación silenciosa para ese punto.

### Qué aporta a la búsqueda híbrida

La fusión tiene **dos niveles**, y conviene no confundirlos:

**Nivel 1 — dentro de la colección, server-side.** La búsqueda híbrida manda dos prefetches a
Qdrant (`internal/store/qdrant/store.go:298-302`):

```
Prefetch[0] → dense,   Using: "dense"
Prefetch[1] → sparse,  Using: "sparse"
Query       → Fusion_RRF      (RRF con parámetros por defecto de Qdrant)
```

Acá es donde el sparse aporta: el brazo lexical aporta los candidatos que el embedding no
encontró. Con la `Modifier: Idf` de la colección, los términos raros pesan más que los
frecuentes, así que el brazo sparse se especializa en **identificadores y términos técnicos**:
nombres de comando (`argosctl`), nombres de colección, tipos de error, versiones, rutas de
archivo, palabras que en un embedding quedan diluidas dentro de una oración. Es exactamente el
complemento del brazo denso, no una copia más débil.

**Nivel 2 — entre colecciones, client-side.** La función fuseHits en
`internal/service/engine.go:393` fusiona los rankings de varias bases con RRF propio:
`1/(60+rank+1)` por hit, sumado si el mismo `(db, path, chunk_index)` aparece en dos bases. Ese
`60` es el `k` del RRF clásico, y **no** tiene nada que ver con el nivel 1.

Consecuencias del RRF que se notan en la API:

- El score de una búsqueda híbrida **no es coseno**: es un RRF, del orden de `1/61 ≈ 0.016`. Ojo con
  un detalle: el score que Qdrant devuelve para la fusión server-side **se descarta** — fuseHits
  recalcula el score del hit desde su rank (`1/(60+rank+1)`) y ese es el que sale en la respuesta.
  El CLI lo advierte (`cmd/argosctl/main.go:2037`): `--min-score` en modo híbrido no está
  calibrado y hay que elegirlo a ojo.
- El RRF **premia el acuerdo**: un chunk que sale bien en ambos brazos sube más que uno que sale
  bien en uno solo. El sparse es el que convierte un acierto del dense en un acierto de ambos.

### Idioma: lo que no hay

Ninguno de estos es un bug, pero todos se notan en español:

- **Sin stemming.** indexar / indexando / indexación no se unen.
- **Sin folding de acentos.** árbol ≠ arbol, más ≠ mas. Y como la lista de stopwords
  está escrita sin tildes, como se filtra pero cómo no: la palabra acentuada sobrevive como
  término.
- **Stopwords: 34 entradas** (20 en español, 14 en inglés), sin tildes ni sinónimos. No es una lista
  de español completo.
- **Los dígitos son términos.** `2024` entra al índice como cualquier otra palabra.

Ver `bugs.md` para el detalle y el alcance de cada uno.

## Cómo lo consume otro módulo

```go
// Vector es la forma sparse que Qdrant transporta.
type Vector struct {
    Indices []uint32
    Values  []float32
}

// Encode convierte un texto en frecuencias de término.
func Encode(text string) Vector
```

- **Entrada:** un texto cualquiera. Puede ser vacío.
- **Salida:** un `Vector` con los índices ordenados de menor a mayor y un valor por índice.
- **Errores:** ninguno. La función no devuelve `error` y no puede fallar: el único requisito es
  que el texto sea convertible a `string`.
- **Estado propio:** ninguno. No lee ni escribe disco, no abre conexiones y no tiene caché. Es una
  función pura: el mismo texto produce el mismo vector en cualquier proceso y en cualquier corrida.

Los dos llamadores:

| Quién | Qué codifica |
|---|---|
| `internal/ingest/ingest.go:275` | El texto de cada chunk → los índices y valores sparse del point |
| `internal/service/engine.go:292` | La query del usuario → el vector sparse de la consulta |

Los dos usan **la misma función**, así que las taxonomías son compatibles por construcción. Un
término que está en un chunk y en la query cae en el mismo índice y el punto es candidato.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `sparse.go` | 69 | Construye el vector sparse de un texto: tokeniza, filtra stopwords y tokens cortos, cuenta, hashea con FNV-1a y ordena los índices. | `Vector`, `Encode` | — (sólo stdlib) |

## Decisiones

### El hash del término es el índice

- **Por qué:** el formato sparse de Qdrant acepta índices arbitrarios, así que no hace falta un
  vocabulario con estado. Con el hash, dos textos que comparten una palabra producen el mismo
  índice sin que nadie tenga que mantener una tabla.
- **Alternativa descartada:** un diccionario término→id guardado en disco. Se descartó porque
  implica un archivo más que mantener, una reindexación cuando cambia y un punto de falla que no
  existe hoy.
- **Costo:** el espacio de índices es disperso (2³² posiciones) y dos términos distintos pueden
  colisionar. Con 50.000 tipos distintos la probabilidad de al menos una colisión en todo el vault
  es de más de un tercio.

### No se emite el IDF

- **Por qué:** Qdrant lo aplica del lado del servidor con la configuración `Modifier: Idf` de la
  colección, y lo recalcula a medida que la colección cambia. Si el cliente lo emitiera, se aplicaría
  dos veces.
- **Alternativa descartada:** calcular el IDF en el cliente a partir de un conteo local. Se
  descartó porque en un pipeline streaming no hay forma de saber qué hay guardado ahora mismo.
- **Costo:** el valor del documento es TF puro, que no es comparable con el de la query después de
  que Qdrant reescribe el de la query. El store y el módulo de búsqueda lo saben.

### TF sublineal en vez de TF puro

- **Por qué:** `1 + ln(count)` evita que un término repetido diez veces domine el vector, sin
  perder la señal de la repetición.
- **Alternativa descartada:** el conteo crudo. Se descartó porque un chunk con una palabra repetida
  aplastaba al resto de sus términos.
- **Costo:** el valor no es un peso de BM25 y no se puede comparar con un score de BM25 de otro
  sistema.

### Sin normalización por largo de documento

- **Por qué:** no hay forma de conocer el largo del documento en el momento de codificar el
  chunk, y el pipeline es de una pasada.
- **Alternativa descartada:** normalizar por la cantidad de tokens del chunk, que sí se conoce.
  Se descartó porque el chunking es de `internal/chunk` y esta función no depende de él.
- **Costo:** un chunk largo con el término repetido le gana a uno corto. Como los chunks de Argos
  tienen tamaño parecido, la varianza es baja.

### La lista de stopwords es fija y corta

- **Por qué:** 34 entradas (20 en español, 14 en inglés) cubren la mayoría del ruido sin
  caterpillar un vocabulario por idioma ni por dominio.
- **Alternativa descartada:** una lista por idioma configurable. Se descartó porque el idioma se
  conoce recién cuando el documento ya está parseado, y porque una lista configurable es un archivo
  más que puede desincronizarse del índice.
- **Costo:** las stopwords de otros idiomas no se filtran, y las palabras acentuadas del español
  no están en la lista (la lista está escrita sin tildes).

## Instalación y actualización

No hay nada que instalar: es código puro del repo, sin dependencias externas ni estado.

**Cambiar el hash, la lista de stopwords o el criterio de tokenización rompe el índice en
silencio**: los vectores ya guardados quedan con la taxonomía vieja. Ese tipo de cambio exige
reindexar todo.

## Tests

`sparse_test.go` tiene 4 tests y cubren el 100 % de las líneas. Cubren el determinismo, el
filtro de stopwords y tokens cortos, la saturación del TF y el orden de los índices.

```bash
go test ./internal/sparse/ -cover -count=1
```

`tests.md` tiene el detalle test por test y la lista de huecos reales (la más importante: ningún
test fija los **valores** de los hashes, así que cambiar el hash no rompe la suite).
