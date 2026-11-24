# internal/store/qdrant

Capa de almacenamiento vectorial. Es la **única** que habla con Qdrant.

## Por qué no hay interfaz de vendor

El paquete no esconde Qdrant detrás de un `Store` abstracto propio, y no es un descuido. La
decisión está escrita en el doc comment de `store.go:1-4`:

> It is not hidden behind a vendor interface on purpose: every method here is a Qdrant concept,
> and an abstraction would only be a worse copy of this API.

Cada método usa vocabulario de Qdrant (`EnsureCollection`, `UpsertWithWait`, `DeleteByPayload`,
`SearchHybrid`). Una interfaz `VectorStore` con esos nombres no aporta nada: el llamador igual
necesita saber qué emite Qdrant.

## Superficie pública

| Método | Qué hace | Nota |
|---|---|---|
| `New(host, port)` | Conecta por gRPC | REST en `host:6333`, snapshots en `/qdrant/snapshots` |
| `NewWithREST(host, port, restURL, snapshotsPath)` | Conecta con endpoints custom | Para Qdrant remoto o re-mapeado |
| `EnsureCollection(ctx, name, dim, quantization)` | Crea si falta, **verifica** si existe | Devuelve `created bool` |
| `Health(ctx)` | El servidor responde | Le pide la lista de colecciones |
| `CollectionDim(ctx, name)` | Dimensión del vector | Error si no está (`ErrCollectionNotFound`) |
| `EnsurePayloadIndexes(ctx, collection)` | Crea los índices de payload | Idempotente |
| `Upsert(ctx, collection, points)` | Escribe y espera | `wait=true` |
| `UpsertWithWait(ctx, collection, points, wait)` | Escribe, controlando el wait | Ingesta masiva usa `false` |
| `Search(ctx, collection, vector, limit, filter)` | Búsqueda dense | |
| `SearchHybrid(ctx, collection, dense, sparseIdx, sparseVal, limit, filter)` | Dense + sparse con RRF | Cae a dense si no hay sparse |
| `DeleteByPayload(ctx, collection, field, value)` | Borra por coincidencia exacta | Lo usa el prune |
| `DeleteByIDs(ctx, collection, ids)` | Borra ids concretos | Lotes de 256 |
| `Count(ctx, collection, filter)` | Cuenta con filtro exacto | |
| `DeleteCollection(ctx, name)` | Borra la colección | Idempotente |

`Point` y `Hit` son alias de `internal/runtime` — no hay structs duplicados.

## Esquema de colección

Argos usa vectores **con nombre**, no el vector único de Qdrant:

```
dense:   512 dims, Cosine
sparse:  IDF modifier
```

`EnsureCollection` falla con un mensaje explícito si encuentra una colección con el esquema viejo
(unnamed), sin vector sparse, con otra métrica de distancia o con el sparse sin el modifier IDF
(`store.go:72-145`). No migra: el error dice qué hacer y **qué encontró**.

La métrica importa: todo el pipeline asume coseno (los scores se comparan contra
`--min-score`, el RRF fusiona scores de coseno, los embeddings están entrenados para coseno). Una
colección Euclid pasaba el chequeo en silencio y devolvía scores que no significan nada. Ver
`bugs.md` (MEDIUM).

La razón es que mezclar dimensiones en una colección no es recuperable en Qdrant. Por eso el
`EnsureCollection` **verifica** en vez de asumir:

| Situación | Resultado |
|---|---|
| No existe | Crea y devuelve `true` |
| Existe con la misma dim, sparse, coseno e IDF | Devuelve `false`, no toca nada |
| Existe con otra dim | Error: menciona ambas dims |
| Existe con esquema unnamed | Error: pide dropear o usar otra colección |
| Existe sin sparse | Error: pide otra colección |
| Existe con otra métrica | Error: nombra la métrica que encontró |
| Existe con sparse sin IDF | Error: nombra el modifier que encontró |
| Existe con dense de dimensión 0 | Error: nombra el problema |

**Esto es lo que hace seguro el reindex**: correrlo dos veces no dropea nada.

## Quantización

`quantization == "int8"` agrega quantization scalar con cuantil 0.99 y `always_ram: true`. Cualquier
otro valor (incluido vacío) deja la colección sin cuantizar.

`always_ram` es una decisión consciente: en una máquina de 7 GB con el corpus completo, tener el
índice en disco y paginándolo suma latencia a cada consulta.

## Índices de payload

`EnsurePayloadIndexes` crea seis campos (`store.go:197-213`):

| Campo | Tipo | Para qué |
|---|---|---|
| `path` | keyword | Ruta del archivo |
| `dirs` | keyword | Carpetas padre — lo usa `--path-prefix` |
| `file_hash` | keyword | Deduplicación y prune |
| `mtime` | integer | Skip por fecha de modificación |
| `tags` | keyword | Etiquetas |
| `lang` | keyword | Filtro por idioma |

El índice se crea **antes** de subir puntos, no después: Qdrant recomienda indexar antes de cargar.

Si el índice ya existe, Qdrant responde "already exists" y eso se trata como éxito. La función es
idempotente.

## Filtros

`filterFor` (`store.go:450-463`) arma una conjunción de matches exactos. No hay rango, no hay
negación. Es a propósito: los filtros de Argos son Equality (`lang: es`, `dirs: learning/projects`).

El tipo del campo decide el tipo del match, y esto **no** es decorativo: un match de keyword
contra un payload entero no matchea nada y Qdrant no dice nada (`count` → 0, `err=nil`). El store
conoce el esquema que él mismo indexa, así que:

| Campo | Match |
|---|---|
| `mtime` (índice entero) | Entero. Un valor que no es entero es un **error**, no un filtro vacío |
| `path`, `dirs`, `file_hash`, `tags`, `lang` | Keyword |
| Cualquier otro (`tokens`, `chunk_index`, …) | Keyword **o** entero: el store no sabe el tipo, así que pregunta por las dos |

Un filtro vacío **no** produce una conjunción vacía, que Qdrant leería como "no coincide con nada".
El caller decide: si el mapa está vacío, no manda filtro.

## Búsqueda hybrid

`SearchHybrid` hace dos prefetches (dense y sparse) y los fusiona con RRF del lado de Qdrant:

```
Prefetch[0] → dense,  Using: "dense"
Prefetch[1] → sparse, Using: "sparse"
Query       → Fusion_RRF
```

Si no hay vector sparse, `SearchHybrid` delega a `Search` (dense puro). Esa degradación es
deliberada: el sparse es una mejora, no un requisito.

## Ingesta masiva

`UpsertWithWait` con `wait=false` no bloquea por batch. La indexación manda lotes grandes y espera
una sola vez al final. El comentario en `store.go:220-222` lo cuantifica: `wait=true` es 3-5x más
lento por lote.

## Límite de mensajes gRPC

`DeleteByIDs` parte en lotes de 256 ids (`store.go:341-356`). gRPC rechaza mensajes grandes; 256
ids están muy por debajo del límite. El error de "message too large" salta si ese número sube.

## Snapshots

`internal/store/qdrant/snapshots.go` maneja create/list/restore/delete vía la API REST, no gRPC.
El path de snapshots se guarda **como lo ve Qdrant dentro del contenedor** (`/qdrant/snapshots`),
no como el mount point del host. Por eso `NewWithREST` existe: un Qdrant remoto necesita ambos
ajustes.

## Tests

Dos capas, y la distinction importa:

**`store_contract_test.go`** — 29 tests contra un Qdrant falso **en proceso** (`fake_test.go`).
El falso implementa el protocolo gRPC real, así que las aserciones pasan por serialización proto
y no por un doble escrito a mano. Corre siempre, sin red, sin contenedor.

Lo que cubre: creación vs idempotencia, los tres rechazos de esquema, cuantización, los seis
índices de payload, upsert con sparse, filtros, hybrid y su fallback, delete por payload, delete por
ids con el troceado a 256, count, delete collection y propagación de errores.

**`store_test.go`** — 6 tests de integración contra un Qdrant real. **Skipean** si no hay
`QDRANT_HOST`:

```
go test ./internal/store/qdrant/ -v   # 48 pasan, 6 skipean
QDRANT_HOST=127.0.0.1 go test ./internal/store/qdrant/ -v   # los 6 también
```

El falso es deliberado estricto: implementa solo los RPC que el Store usa, y el resto queda
`Unimplemented`. Si el código de producción empieza a llamar un RPC nuevo, el test falla en voz
alta en vez de pasar en silencio contra un stub. Y valida los ids de punto como el servidor: un
id que no es UUID se rechaza con `InvalidArgument`, igual que Qdrant real. Antes los tests de
contrato usaban ids como `id-1`, que el servidor nunca habria aceptado.

## Invariantes

1. `EnsureCollection` nunca dropea. Crear es explícito; cambiar dims es error.
2. `DeleteCollection` es el único camino destructivo, y solo lo llama `db rm`.
3. Los ids de punto son UUID: `qdrant.NewID(p.ID)`. El Qdrant real rechaza otro formato con
   `InvalidArgument`, y el falso en proceso ahora tambien.
4. El payload conserva tipos: `payloadOf` (`store.go:491-499`) mantiene el entero como entero, no
   como string, y cada elemento de una lista conserva el suyo. Perder eso obliga al caller a
   reparsear todo.
5. La coleccion que Argos indexa es coseno con sparse IDF. Una coleccion con otra metrica o sin
   el modifier se rechaza, no se adopta en silencio.
