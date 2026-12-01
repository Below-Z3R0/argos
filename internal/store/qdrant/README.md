# internal/store/qdrant

## Qué es y por qué existe

Capa de almacenamiento vectorial. Es la **única** que habla con Qdrant.

Existe porque el índice del vault tiene que vivir en algún lado y Qdrant es el
que está: un servidor aparte, con su API, sus colecciones y su ciclo de vida.
Este paquete traduce entre el modelo de Argos (un `Point` con vector denso,
vector sparse y payload) y el de Qdrant (una colección con vectores con nombre,
índices de payload y filtros).

Instalación: no hay nada que instalar — el store habla con un Qdrant que corre en
otro proceso; el compose de `argos` publica el puerto gRPC (6334) y el REST
(6333), y monta `/qdrant/snapshots` como volumen para que los snapshots
sobrevivan al reinicio del contenedor.

## Qué NO hace

- No indexa documentos ni decide qué se indexa: eso es de `internal/ingest` y
  del catálogo.
- No genera vectores: `internal/embed` genera el denso y `internal/sparse`
  genera el sparse.
- No reordena ni corta: `internal/service` fusiona los rankings y `internal/rerank`
  los reordena. Acá llega el ranking y sale el ranking.
- No decide el esquema de la colección: el store **verifica** que la colección
  que encuentra sea la que el índice describe (vector `dense` con coseno,
  vector `sparse` con el modificador IDF) y falla si no lo es. Cambiar el
  esquema es una decisión del índice, no del store.
- No migra ni reindexa: el store no dropea ni recrea una colección. La
  escritura del snapshot es de `internal/store/qdrant` sí, pero la decisión de
  tomarlo es de quien la pide.
- No esconde Qdrant detrás de una interfaz de vendor propia. No es un
  descuido: cada método usa vocabulario de Qdrant (`EnsureCollection`,
  `UpsertWithWait`, `DeleteByPayload`, `SearchHybrid`) y una interfaz
  `VectorStore` con esos nombres no aportaría nada, porque el llamador igual
  necesita saber qué emite Qdrant.

## Features

### Superficie pública

- **Entrada:** el host y el puerto de Qdrant (y, en `NewWithREST`, la URL REST y el path de
  snapshots); a partir de ahí, cada método recibe el `context.Context`, el nombre de la colección
  y los datos de la operación (puntos a escribir, vector a buscar, filtro).
- **Salida:** `New` y `NewWithREST` devuelven el `*Store` conectado; las lecturas devuelven los
  hits (`Hit`) o el conteo; las escrituras no devuelven nada más que el error.
- **Errores:** `qdrant: connect: <error>` si no se puede abrir la conexión gRPC; cada operación
  envuelve el error de Qdrant con el prefijo que la nombra (`qdrant: search <coleccion>:`,
  `qdrant: upsert into <coleccion>:`, `qdrant: delete from <coleccion>:`,
  `qdrant: count <coleccion>:`, `qdrant: index <campo> on <coleccion>:`). `Health` devuelve
  `qdrant: health: <error>` si el servidor no responde.

| Método | Qué hace | Nota |
|---|---|---|
| `New(host, port)` | Conecta por gRPC | REST en `host:6333`, snapshots en `/qdrant/snapshots` |
| `NewWithREST(host, port, restURL, snapshotsPath)` | Conecta con endpoints custom | Para Qdrant remoto o re-mapeado |
| `Close()` | Cierra la conexión | |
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
| `SetPayload(ctx, collection, id, payload)` | Sobrescribe el payload de un punto | No toca el vector |
| `Count(ctx, collection, filter)` | Cuenta con filtro exacto | |
| `DeleteCollection(ctx, name)` | Borra la colección | Idempotente |
| `CreateSnapshot(ctx, collection)` | Snapshot consistente | Vía REST |
| `ListSnapshots(ctx, collection)` | Lista los snapshots | Vía REST |
| `DeleteSnapshot(ctx, collection, name)` | Borra un archivo de snapshot | Vía REST |
| `RestoreSnapshot(ctx, collection, name)` | Restaura una colección | Vía REST, con dos ubicaciones |

`Point` y `Hit` son alias de `internal/runtime` — no hay structs duplicados.

### Esquema de colección

- **Entrada:** el nombre de la colección, la dimensión que usa el índice y la cuantización
  pedida (`int8` o vacío).
- **Salida:** un booleano: `true` si la colección **se creó**, `false` si ya existía y es
  compatible. La colección se crea con el vector nombrado `dense` (Cosine) y el vector sparse
  `sparse` (modificador IDF).
- **Errores:** con un mensaje explícito cuando la colección existe pero no es la de este índice:
  no tiene vector `dense` (o usa el esquema viejo sin nombre), reporta dimensión 0, tiene otra
  dimensión, usa otra métrica que no sea Cosine, no tiene vector sparse, o su sparse no usa el
  modificador IDF. En todos esos casos el mensaje dice que hay que borrar la colección o usar
  otra (`index.collection`).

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

### Quantización

- **Entrada:** el valor de cuantización que se pasa a `EnsureCollection`: `"int8"` o cualquier
  otro (incluido vacío).
- **Salida:** nada propio: decide si la colección que se crea lleva cuantización scalar. Con
  `"int8"` se agrega cuantización scalar con cuantil 0.99 y `AlwaysRam` en true.
- **Errores:** ninguno: es una decisión, no una operación que pueda fallar. El error posible es
  el de la creación de la colección, que viene del `EnsureCollection`.

`quantization == "int8"` agrega quantization scalar con cuantil 0.99 y `AlwaysRam` en true. Cualquier
otro valor (incluido vacío) deja la colección sin cuantizar.

`AlwaysRam` es una decisión consciente: en una máquina de 7 GB con el corpus completo, tener el
índice en disco y paginándolo suma latencia a cada consulta.

### Índices de payload

- **Entrada:** el nombre de la colección.
- **Salida:** nada: quedan creados los seis índices de payload, y el método es idempotente (un
  índice que ya existe no es error).
- **Errores:** `qdrant: index <campo> on <coleccion>: <error>` si Qdrant rechaza la creación de
  un índice. La idempotencia se decide por el **código gRPC** (`AlreadyExists`), no por el texto
  del mensaje: el texto en inglés no es un contrato y un error de servidor que contenga esas
  palabras no debe tragarse.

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
idempotente, y la idempotencia se decide por el **código gRPC** (`codes.AlreadyExists`), no por el
texto en inglés del error: un error de servidor que casualmente contenga esas palabras no debe
tragarse.

### Filtros

- **Entrada:** un mapa de campo a valor, tal como lo manda el cliente en `filter`. Un mapa vacío
  significa **sin filtro**.
- **Salida:** una conjunción de matches exactos de Qdrant: un `Must` con una condición por
  campo. Sin rango y sin negación: los filtros de Argos son de igualdad.
- **Errores:** `filter on <campo>: "<valor>" is not an integer` cuando el store indexa ese campo
  como entero y el valor no se puede parsear. Un mapa vacío **no** produce filtro: Qdrant lee
  una conjunción vacía como "no matchea nada", así que no se envía nada.

`filterFor` (`store.go:450-463`) arma una conjunción de matches exactos. No hay rango, no hay
negación. Es a propósito: los filtros de Argos son Equality (`lang: es`, `dirs: learning/projects`).

El tipo del campo decide el tipo del match, y esto **no** es decorativo: un match de keyword
contra un payload entero no matchea nada y Qdrant no dice nada (`count` → 0, `err=nil`). El store
conoce el esquema que él mismo indexa, así que:

| Campo | Match |
|---|---|
| `mtime` (índice entero) | Entero. Un valor que no es entero es un **error**, no un filtro vacío |
| `path`, `dirs`, `file_hash`, `tags`, `lang` | Keyword |
| Cualquier otro (`tokens`, el índice de chunk, …) | Keyword **o** entero: el store no sabe el tipo, así que pregunta por las dos |

Un filtro vacío **no** produce una conjunción vacía, que Qdrant leería como "no coincide con nada".
El caller decide: si el mapa está vacío, no manda filtro.

### Búsqueda hybrid

- **Entrada:** el vector dense, los índices y valores del vector sparse, el límite y el filtro.
- **Salida:** los `Hit` fusionados por RRF del lado de Qdrant, con el payload completo. Si el
  vector sparse viene vacío, el método **cae a búsqueda dense**: la misma llamada, sin prefetch.
- **Errores:** `qdrant: hybrid search <coleccion>: <error>` si Qdrant rechaza la consulta, y el
  error del filtro si el mapa no se puede traducir.

`SearchHybrid` hace dos prefetches (dense y sparse) y los fusiona con RRF del lado de Qdrant
(`store.go:298-302`):

```
Prefetch[0] → dense,  Using: "dense"
Prefetch[1] → sparse, Using: "sparse"
Query       → Fusion_RRF
```

Si no hay vector sparse, `SearchHybrid` delega a `Search` (dense puro). Esa degradación es
deliberada: el sparse es una mejora, no un requisito.

El filtro va en los tres lugares a propósito: Qdrant aplica el filtro de la query de fusión
**antes** de la fusión, así que sola no filtra el resultado fusionado. Los prefetches lo llevan
para que cada brazo recupere sólo lo que coincide.

### Ingesta masiva

- **Entrada:** la colección, los puntos a escribir (`Point`: id, vector dense, vector sparse
  opcional y payload) y el flag `wait`.
- **Salida:** nada: los puntos quedan escritos. Con `wait=false` la llamada no bloquea hasta que
  el índice aplica el cambio.
- **Errores:** `qdrant: upsert into <coleccion>: payload of point <n>: <error>` si un payload
  tiene un tipo que Qdrant no puede codificar, y `qdrant: upsert into <coleccion>: <error>` si
  la escritura falla. El payload se arma con `qdrant.TryValueMap`, no con `NewValueMap`: el
  segundo entra en panic si el payload tiene un tipo que Qdrant no puede codificar, y un panic en
  el indexador o en el daemon se lleva el proceso entero abajo.

`UpsertWithWait` con `wait=false` no bloquea por batch. La indexación manda lotes grandes y espera
una sola vez al final. El comentario en `store.go:220-222` lo cuantifica: `wait=true` es 3-5x más
lento por lote.

El payload se arma con `qdrant.TryValueMap`, no con `NewValueMap`: el segundo entra en panic si el
payload tiene un tipo que Qdrant no puede codificar, y un panic en el indexador o en el daemon se
lleva el proceso entero abajo.

### Límite de mensajes gRPC

- **Entrada:** la colección y la lista de ids a borrar.
- **Salida:** nada: los puntos quedan borrados. La lista vacía no hace ninguna llamada.
- **Errores:** `qdrant: delete ids from <coleccion>: <error>` si el borrado de un lote falla; el
  método corta en el primer lote fallido y no sigue con los demás.

`DeleteByIDs` parte en lotes de 256 ids (`store.go`). gRPC rechaza mensajes grandes; 256
ids están muy por debajo del límite. El error de "message too large" salta si ese número sube.

### Reescribir el payload de un punto

- **Entrada:** la colección, el id del punto y el payload completo.
- **Salida:** nada: el punto queda con el payload nuevo y **el mismo vector**.
- **Errores:** `qdrant: set payload in <coleccion>: <error>` si el servidor rechaza la escritura;
  `qdrant: set payload in <coleccion>: <error>` si el payload tiene un tipo que Qdrant no puede
  codificar (y en ese caso no se manda nada).

La escritura es un **overwrite**, no una mezcla: `OverwritePayload` reemplaza el payload entero
del punto. Es lo que hace que un tag que se sacó del frontmatter desaparezca del índice — con una
mezcla seguiría ahí. Por eso el payload que hay que mandar es el **completo**: si se mandara
sólo una parte, el resto se perdería.

El vector no se toca: es la operación que usa el indexador para actualizar la metadata de un
chunk reusado, cuyo vector sigue siendo válido (mismo texto, mismo modelo).

### Snapshots

- **Entrada:** el nombre de la colección y, para borrar o restaurar, el nombre del snapshot.
- **Salida:** `CreateSnapshot` y `ListSnapshots` devuelven `Snapshot` (o la lista), con el nombre,
  la fecha de creación, el tamaño y el checksum; `DeleteSnapshot` y `RestoreSnapshot` no
  devuelven nada más que el error.
- **Errores:** los de la API REST: `qdrant rest: <status>: <cuerpo>` si Qdrant contesta un
  status >= 300, `qdrant rest: <error>` si la llamada HTTP falla, y el error de decodificar el
  JSON de la respuesta. `RestoreSnapshot` prueba dos ubicaciones (el archivo del nodo y la URL
  por colección) y devuelve el error de la última si ninguna funciona.

`internal/store/qdrant/snapshots.go` maneja create/list/restore/delete vía la API REST, no gRPC.
El path de snapshots se guarda **como lo ve Qdrant dentro del contenedor** (`/qdrant/snapshots`),
no como el mount point del host. Por eso `NewWithREST` existe: un Qdrant remoto necesita ambos
ajustes.

`RestoreSnapshot` prueba dos ubicaciones: primero el archivo del nodo (`file://<snapshotsPath>/…`)
y después la URL de la colección. El orden está invertido a propósito: la URL por colección deja de
funcionar cuando la colección destino ya no existe (404 al descargar el snapshot), mientras que el
archivo del nodo sigue ahí y deja que Qdrant la recree.

## Cómo lo consume otro módulo

```go
// New abre la conexión por gRPC.
func New(host string, port int) (*Store, error)

// NewWithREST abre la conexión y deja fijados el endpoint REST y el
// directorio de snapshots como los ve Qdrant.
func NewWithREST(host string, port int, restURL, snapshotsPath string) (*Store, error)

// Point y Hit son los tipos compartidos con el resto del proyecto.
type Point = runtime.Point
type Hit = runtime.Hit
```

- **Errores con nombre:** `ErrCollectionNotFound` marca una colección que no existe (el store
  está bien, la colección no está). `ErrCollectionSchema` marca una colección que **existe** pero
  no tiene el esquema que Argos indexa (vector sin nombre `dense` o esquema unnamed viejo). No es
  el mismo error a propósito: quien llama tiene que poder distinguir "todavía no indexado" de
  "indexado con otro esquema".
- **Estado propio:** la conexión gRPC al servidor. El store no guarda nada en disco: ni
  configuración, ni caché, ni estado del índice. Los snapshots en disco son del servidor Qdrant, y
  el store sólo guarda la ruta donde Qdrant los ve.
- **Thread safety:** el store es seguro para uso concurrente; el cliente de Qdrant manages las
  conexiones. No hay estado mutable propio más allá de la conexión.

Los que lo usan hoy: `cmd/argosd` y `cmd/argosctl`, más `internal/ingest` a través del servicio.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `store.go` | 579 | La capa gRPC: colección, índices de payload, escritura, búsqueda dense e híbrida, borrado, reescritura de payload y conteo. | `Store`, `Point`, `Hit`, `New`, `NewWithREST`, `EnsureCollection`, `Health`, `CollectionExists`, `CollectionDim`, `EnsurePayloadIndexes`, `Upsert`, `UpsertWithWait`, `SetPayload`, `Search`, `SearchHybrid`, `DeleteByPayload`, `DeleteByIDs`, `Count`, `DeleteCollection`, `ErrCollectionNotFound`, `ErrCollectionSchema` | `internal/runtime` |
| `snapshots.go` | 117 | Los snapshots por la API REST: crear, listar, borrar y restaurar, con la ruta del nodo como primer intento de restauración. | `Snapshot`, `CreateSnapshot`, `ListSnapshots`, `DeleteSnapshot`, `RestoreSnapshot` | — (sólo stdlib) |

### Bloques de `store.go`

| Bloque | Qué resuelve |
|---|---|
| `New` / `NewWithREST` | La conexión gRPC y los dos ajustes que no tienen default en un despliegue remoto: el endpoint REST y el directorio de snapshots. |
| `EnsureCollection` | Crea la colección si falta y **verifica** el esquema si existe: dimensión, métrica, vector sparse y modificador IDF. |
| `Health` | Comprueba que el servidor responda pidiendo la lista de colecciones, que existe aunque no haya ninguna colección. |
| `CollectionExists(ctx, name)` | El preflight: dice si la colección está, sin traer el esquema ni la dimensión. Un fallo del store es un error; que no esté es `false, nil`. |
| `CollectionExists` | El preflight barato: una llamada que dice si la colección está. `internal/service` la usa antes de cargar el modelo, para que un "no está" no se esconda detrás de un error de RAM. |
| `CollectionDim` | Lee la dimensión de una colección existente y distingue los tres fallos: no está, tiene otro esquema o reporta dimensión 0. |
| `EnsurePayloadIndexes` | Los seis índices de payload, idempotente y decidiendo por el código gRPC. |
| `Upsert` / `UpsertWithWait` | La escritura, con el control de `wait` y el payload armado sin possibility de panic. |
| `SetPayload` | La reescritura del payload de un punto sin tocar su vector: es un *overwrite*, así que un tag que salió del frontmatter desaparece del índice. |
| `Search` | La búsqueda dense con filtro y payload de vuelta. |
| `SearchHybrid` | Los dos prefetches y la fusión RRF, con el filtro en los tres lugares y el fallback a dense. |
| `DeleteByPayload` | El borrado por coincidencia exacta de un campo, que es lo que usa el prune. |
| `DeleteByIDs` | El borrado por ids, troceado a 256 para no pasarse del límite de gRPC. |
| `Count` | El conteo con filtro exacto. |
| `DeleteCollection` | El único camino destructivo, idempotente si la colección ya no está. |
| `filterFor` / `conditionFor` / `fieldTypeOf` | La traducción de filtros de string a condiciones de Qdrant, con el tipo del campo decidiendo el tipo del match. |
| `payloadOf` / `valueToAny` | La vuelta del payload conservando los tipos: un entero sigue siendo entero y cada elemento de una lista conserva el suyo. |
| `vectorNames` | Nombra los vectores con nombre que la colección usa de verdad, para que el diagnóstico sea preciso. |

## Decisiones

### No hay interfaz de vendor

- **Por qué:** cada método es un concepto de Qdrant. Una interfaz `VectorStore` con esos mismos
  nombres no agregaría nada: el llamador igual necesita saber qué emite Qdrant, y entonces la
  interfaz es una copia peor de esta API.
- **Alternativa descartada:** un puerto propio con tipos genéricos (vector, filtro, punto) y un
  adaptador de Qdrant detrás. Se descartó porque el grafo de dependencias paga el costo y el
  llamador no gana nada.
- **Costo:** el proyecto queda atado a la API de Qdrant. Cambiar de motor de vectores es un
  rediseño, no un refactor.

### `EnsureCollection` verifica en vez de asumir

- **Por qué:** mezclar dimensiones en una colección no es recuperable en Qdrant, y una métrica
  equivocada devuelve scores que parecen válidos y no lo son.
- **Alternativa descartada:** crear la colección si falta y dejar que el índice decida qué hacer
  con una que existe. Se descartó porque el error aparecería en la primera búsqueda, con el
  corpus entero ya escrito.
- **Costo:** una colección con el esquema viejo hay que dropearla a mano. El error lo dice.

### El payload conserva los tipos

- **Por qué:** `payloadOf` mantiene el entero como entero y cada elemento de una lista conserva el
  suyo. Perder eso obliga al caller a reparsear todo, y rompe los filtros: un match de keyword
  contra un payload entero devuelve cero resultados sin error.
- **Alternativa descartada:** aplanar el payload a strings. Se descartó porque rompe el filtrado
  por `mtime` y por `tags`.
- **Costo:** `valueToAny` no puede representar los tipos que Qdrant tiene y Go no (null, datetime,
  bytes), y los descarta en silencio.

### Los snapshots van por REST

- **Por qué:** la API de snapshots de Qdrant no está en gRPC. Por eso el store tiene una segunda
  vía, y por eso `NewWithREST` existe: un despliegue remoto necesita el endpoint REST y el path
  de snapshots configurados aparte.
- **Alternativa descartada:** ejecutar `curl` contra la API REST desde el `cmd`. Se descartó
  porque deja la lógica de snapshot fuera del paquete que la usa.
- **Costo:** dos transportes en el mismo store, con dos estilos de error.

### El filtro se manda en los tres lugares de la query híbrida

- **Por qué:** Qdrant aplica el filtro de la query de fusión antes de la fusión, así que el
  filtro de la query sola no alcanza. Los prefetches llevan el suyo para que cada brazo recupere
  sólo lo que coincide.
- **Alternativa descartada:** filtrar el resultado fusionado en el cliente. Se descartó porque
  descartaría candidatos que sí deberían estar.
- **Costo:** el filtro se manda tres veces por consulta híbrida.

### El contrato se prueba contra un falso gRPC en proceso

- **Por qué:** las aserciones pasan por serialización proto contra un servidor gRPC real
  en proceso, no contra un doble de interfaz escrito a mano. El falso implementa sólo los
  RPC que el Store usa (`Get`, `Create`, `List`, `Delete`, `CollectionExists`, `Upsert`,
  `Count`, `Query`, `CreateFieldIndex`) y deja el resto `Unimplemented`: si el código de
  producción empieza a llamar un RPC nuevo, el test falla en voz alta en vez de pasar en
  silencio contra un stub.
- **Alternativa descartada:** un doble de la interfaz del store. Se descartó porque
  podría aceptar algo que el servidor real rechaza.
- **Costo:** el falso tiene que hablar el protocolo a mano y hay que mantenerlo al día.

### `DeleteCollection` es el único camino destructivo

- **Por qué:** el store no dropea ni recrea nada por su cuenta. El único borrado de colección es
  explícito e idempotente, y lo llama `db rm`.
- **Alternativa descartada:** una operación de "recrear la colección" que dropea y la vuelve a
  hacer. Se descartó porque el reindex tiene que ser seguro de correr dos veces.
- **Costo:** el reindex que cambia de dimensión necesita que alguien dropee la colección a mano.

### Invariantes

1. `EnsureCollection` nunca dropea. Crear es explícito; cambiar dims es error.
2. `DeleteCollection` es el único camino destructivo, y solo lo llama `db rm`.
3. Los ids de punto son UUID: `qdrant.NewID(p.ID)`. El Qdrant real rechaza otro formato con
   `InvalidArgument`, y el falso en proceso ahora tambien.
4. El payload conserva tipos: `payloadOf` (`store.go:491-499`) mantiene el entero como entero, no
   como string, y cada elemento de una lista conserva el suyo. Perder eso obliga al caller a
   reparsear todo.
5. La coleccion que Argos indexa es coseno con sparse IDF. Una coleccion con otra metrica o sin
   el modifier se rechaza, no se adopta en silencio.
