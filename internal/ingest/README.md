# `internal/ingest` — el indexador

## Qué es y por qué existe

Convierte archivos en puntos: parsea, trocea, embebe, escribe en el store y deja anotado
qué se indexó. Es el **único paquete que conoce el orden del pipeline**. Los demás (`parse`,
`chunk`, `embed`, `store/qdrant`, `manifest`, `vault`) son piezas independientes con contratos
angostos, y eso es lo que permite probar la lógica de diff **sin modelo y sin base vectorial**.

`Run` recibe **la lista de archivos ya filtrada** (la produce `vault.Walk`) y deja cada archivo
del vault representado como puntos dentro de una colección de Qdrant. El orden importa y es fijo:

```
vault.Walk ──▶ Run
                │
                ├─ EnsureCollection (+ EnsurePayloadIndexes si la colección es nueva)
                │
                └─ por cada archivo (secuencial):
                    1. manifest.Get(rel)          → estado previo
                    2. vault.Hash(path)           → hash del contenido
                    3. ¿skip?                     → hash + modelo
                    4. reg.Parse                  → parse.Document
                    5. layout (docling) opcional  → reemplaza el documento
                    6. splitter.Split             → []chunk.Chunk
                    7. diff de chunks             → toEmbed / reused / stale
                    8. emb.EmbedPassages          → vectores
                    9. upsertBatches              → upsert a Qdrant
                   10. SetPayload(reused)         → reescribe el payload de los reusados
                   11. DeleteByIDs(stale)         → borra los chunks que ya no existen
                   12. manifest.Put               → guarda el estado nuevo
                │
                └─ prune: borra del store los archivos del manifiesto que no vinieron
                    en la lista — sólo si la lista es el corpus entero
                    (Options.Partial lo saltea)
```

Dos invariantes de orden, ambas en comentarios del código y **fijadas por tests**:

- **El upsert va antes que el delete.** Si el embed falla, el archivo conserva sus puntos viejos
  en vez de perderlos. `ingest.go` (upsert) → `ingest.go` (delete).
- **El prune corre al final**, después de todos los archivos, no en paralelo ni por archivo.

El módulo tiene **dos puertos** (`ingest.go:26-40`) y ninguna implementación: `Embedder` es el
subconjunto del modelo que el pipeline necesita y `Store` el subconjunto de Qdrant que el
pipeline necesita. Los adapters que los implementan en producción viven **afuera** de este
paquete: el embedder real es `internal/embed` y el store real es `internal/store/qdrant`.

- Cobertura: 100.0 % de las sentencias del paquete (91 tests). Ver `tests.md`.
- Errores conocidos: ver `bugs.md`. BUG-9 y BUG-13 están **arreglados**: el lote del upsert sale
  de `index.upsert_batch` (`cmd/argosctl` + `internal/config`) y el payload del chunk reusado se
  reescribe entero (`internal/store/qdrant`). BUG-8, BUG-10, BUG-11, BUG-12, BUG-14, BUG-15 y
  BUG-16 están arreglados.

## Qué NO hace

- **No descubre archivos.** Eso es `internal/vault`: acá llega la lista, ya filtrada.
- **No parsea.** Eso es `internal/parse`: este módulo sólo le pide un documento por archivo.
- **No trocea.** Eso es `internal/chunk`: acá llegan los pasajes ya cortados.
- **No embebe.** Eso es `internal/embed`, y el modelo lo elige el catálogo de `internal/registry`.
- **No decide qué se borra del store.** El prune borra por los ids de chunk que dejó anotados
  `internal/manifest`; el store sólo obedece.
- **No guarda el estado de la indexación.** Eso es `internal/manifest`: acá sólo se le pregunta
  y se le escribe.
- **No implementa los adapters de sus puertos.** `Embedder` y `Store` son interfaces declaradas
  acá (`ingest.go:26-40`); las implementaciones reales están en `internal/embed` y en
  `internal/store/qdrant`. Por eso los tests del paquete corren sin modelo y sin Qdrant.
- **No decide el umbral de la memoria.** `resources.pause_at_pct` es de `internal/config`; el
  paquete sólo lo recibe en `Options.PauseAtPct` y lo aplica. El flag `--pause-at-pct` de
  `argosctl index` también es del CLI.

## Features

### La regla de skip: el hash del contenido es la única decisión

Es la parte más sutil del módulo: decide si un archivo se vuelve a leer, y está en un solo
chequeo dentro de `indexFile` (`ingest.go:175-181`).

```go
hash, err := vault.Hash(file.Path)
...
if !opts.Full && known && prev.Hash == hash && prev.Model == opts.Model {
	return "skipped", 0, 0, 0, nil
}
```

De ahí se sigue la regla que hay que tener clara:

| cambió el contenido | cambió el modelo | resultado |
|---|---|---|
| no | no | **skipped** (se hashea el archivo y se descarta) |
| no | **sí** | el archivo se reprocesa y **se re-embebe** con el modelo nuevo (BUG-6, arreglado) |
| **sí** | no | reindexa solo los chunks que cambian (los demás se reusan) |
| **sí** | **sí** | reindexa solo los chunks que cambian |

`Options.Full` (`--full`) desactiva el chequeo: ignora el manifiesto y re-embebe todo.

**Por qué no hay puerta rápida por `mtime`+`size`.** Hubo una: si el `MTime` y el `Size` del
manifiesto coincidían con los del archivo, se saltaba **sin hashear**. Era una optimización con
una premisa falsa: `mtime`+tamaño **no** determinan el contenido. `rsync -a`, `cp -p` y `tar -x`
restauran el `mtime`, y el `mtime` del vault tiene resolución de un segundo, así que un archivo
editado dentro del mismo segundo y con el mismo tamaño final pasaba el filtro. El índice
conservaba el texto viejo **para siempre** y no había forma de recuperarlo salvo con `--full`
(BUG-16). El costo de hashear siempre es un sha-256 por archivo por corrida: medido sobre el
vault real (65 MB de Markdown + 1 GB de PDF), **~1,8 s** de lectura y hashing en total.

`mtime` y `size` siguen en el manifiesto y en el payload: no deciden nada, pero son datos que el
resto del sistema usa para diagnóstico. `Full` no borra el manifiesto previo — se lo conserva a
propósito, porque sus ids de chunk son la única forma de saber qué puntos hay que borrar después
del upsert (`ingest.go:234-241`).

### El reuso de chunks y el cambio de modelo

El chequeo por archivo detecta el cambio de modelo, pero el **reuso por chunk** tiene que
tenerlo en cuenta también: el id de un chunk es `rel#hash#occurrence`
(`internal/chunk/chunk.go:142-144`) y **no lleva el modelo**, así que con el mismo contenido y un
modelo distinto todos los ids "previos" coinciden y el chunk se reusaría con el vector del
modelo viejo. Por eso el reuso exige que el modelo coincida (`ingest.go:249-257`):

```go
sameModel := prev.Model == opts.Model
...
if previous[c.ID] && !opts.Full && sameModel {
```

Con eso, un cambio de modelo re-embebe los chunks cuyo id coincide (que es el caso normal: el
contenido no cambió) y el manifiesto deja de mentir. Los ids no cambian (dependen del
contenido), así que el upsert sobrescribe los vectores viejos y no quedan puntos huérfanos.
Ver `bugs.md` (BUG-6).

**Reuso de chunks.** Los IDs de chunk son deterministas (UUID v5), así que un chunk que no cambió
conserva su ID. En una edición, `toEmbed` contiene solo los chunks nuevos y `stale` los que
desaparecieron (`ingest.go:230-241`). Ojo: el ID del chunk se deriva de su **hash de texto**, así
que un chunk cuyo texto cambió tiene un ID nuevo y el viejo queda en `stale` → se borra. Lo que
no cambia es el texto del chunk: si el contenido es idéntico, el ID es idéntico y el vector
antiguo se conserva.

### El prune

Al final de la corrida, `prune` (`ingest.go:412-450`) recorre el manifiesto y borra del store los
archivos que **no vinieron en la lista** de `present`:

```go
for _, st := range all {
    if present[st.Rel] {
        continue
    }
    // borra por id de chunk; si la entrada no tiene ids (es de una versión
    // vieja), cae a DeleteByPayload por path
```

El borrado es **por id de chunk**, no por hash de archivo: el manifiesto guarda el id de chunk de
cada archivo (`manifest.FileState.Chunks`) y el store sabe borrar por id. Eso arregló **BUG-5
(HIGH)**: antes el prune borraba por hash de contenido, así que dos archivos con contenido
idéntico compartían valor y el prune de uno borraba los puntos del otro. El detalle está en
`bugs.md`.

El prune borra en dos pasos, y el orden importa: primero el store, después `manifest.Delete` (el
estado local). Si el primero falla, el archivo sigue en el manifiesto y se reintenta en la
próxima corrida.

La entrada vieja (sin ids de chunk) se borra por **`path`**, no por hash de contenido: el hash es
el del *contenido*, así que dos archivos con el mismo contenido comparten valor y podar uno se
llevaba los puntos del otro (BUG-8). `path` es único por archivo.

**Lo que la corrida deja a medias.** Una corrida **no** es transaccional: cada archivo se aplica
por separado y un error no detiene los demás. Para que un archivo fallido no deje basura en el
índice, el pipeline hace dos cosas:

- **El upsert que falla a mitad se revierte.** El upsert va por lotes: si el segundo falla, el
  primero ya escribió puntos cuyos ids no están en ninguna entrada del manifiesto. Esos puntos no
  los puede borrar el prune nunca, así que el contenido del archivo sobreviviría al archivo.
  `rollbackUntracked` (`ingest.go:360-378`) los borra y deja el store como estaba.
- **El prune no toca lo que falló.** El prune compara el manifiesto contra la lista de archivos
  que recibió, así que un archivo que falló sigue en esa lista: el prune no lo borra.

**Ojo:** `present` es la lista que recibió `Run`, no el disco. Por eso el prune sólo es válido
cuando esa lista es el corpus entero. `Options.Partial` lo dice: cuando está en `true`, el prune
**no corre** (lo que hace `argosctl index --path` / `--limit` / con filtros). El default es
`false`: el prune completo no cambia — **BUG-12 (HIGH)**, arreglado, ver `bugs.md`.

**Lo mismo pasa con un recorrido incompleto.** Si `vault.Walk` no pudo leer una parte del árbol, la
lista está incompleta: lo que falta **sigue en disco** y el prune lo borraría del índice. Por eso
existe `RunWalk`, que recibe el `vault.WalkResult` completo (`walk.go:21-35`):

```go
stats, err := ingest.RunWalk(ctx, res, reg, splitter, emb, store, man, opts)
// res.Partial() → el recorrido fue incompleto → el prune NO corre
```

`Run` sigue existiendo con su firma de siempre (es el wrapper que arma un `WalkResult` sin
saltados) y `Options.Partial` sigue mandando: `RunWalk` corre el prune solo si **ninguna** de las
dos señales dice "esto no es el corpus entero". Cubierto por
`TestPruneIsSkippedWhenTheWalkWasPartial` y `TestPruneStillRunsWhenTheWalkWasComplete`.

Con `--dry-run` el prune **cuenta** pero no borra: `removed++` sin tocar el store ni el manifiesto.

### El payload: `dirs` y por qué existe `--path-prefix`

Cada punto lleva este payload (`ingest.go`, `payloadFor`):

| clave | tipo | para qué |
|---|---|---|
| `path` | string | ruta relativa del archivo |
| `dirs` | []string | **todos los ancestros** de la carpeta del archivo |
| `heading` | string | título de la sección del chunk |
| `chunk_index` | int | posición del chunk dentro del archivo |
| `content_hash` | string | hash del texto del chunk |
| `file_hash` | string | hash del archivo completo (el que usa el prune) |
| `mtime` | int64 | mtime del archivo |
| `tokens` | int | tokens del chunk |
| `text` | string | el texto del chunk |
| `tags` | []string | tags del frontmatter |
| `lang` | string | idioma detectado |
| `created` | string | fecha de creación del frontmatter (sólo si está) |
| `updated` | string | fecha de actualización del frontmatter (sólo si está) |

`created` y `updated` salen de `doc.Meta` (`internal/parse` guarda ahí todas las claves del
frontmatter). Antes se tiraban: el frontmatter de una nota dice cuándo se escribió y cuándo se
tocó, y ese dato no llegaba al índice.

`dirs` lo calcula `parentDirs` (`ingest.go`): para `learning/projects/argos/README.md`
devuelve `["learning", "learning/projects", "learning/projects/argos"]`. Un archivo en la raíz no
tiene ancestros → `dirs` es `nil` (no una lista vacía).

Esto es lo que hace posible el filtro por carpeta: `argosctl search --path-prefix learning/projects`
mete `dirs` en el filtro de Qdrant, y como el payload trae **todos** los ancestros, un match
exacto alcanza a todo lo que está debajo de esa carpeta. El índice keyword sobre `dirs` lo crea
`store/qdrant.EnsurePayloadIndexes` (`internal/store/qdrant/store.go`) — y solo si la
colección es nueva (`ingest.go`): en una colección existente Qdrant ya lo tiene, y
recrearlo en cada indexada serían cinco llamadas que vuelven con "already exists".

El campo `path` (keyword) permite el filtro exacto por archivo; `file_hash` (keyword) es el que
usa el prune.

### El payload del chunk reusado

Un chunk reusado conserva su **vector**: el texto no cambió y el modelo tampoco, así que
re-embeberlo sería tirar cómputo. Pero su **payload** sí puede estar viejo: los tags, el lang,
el mtime, el `file_hash` y el `chunk_index` son datos del archivo, y el archivo puede cambiar sin
que cambie el texto del chunk.

El caso limpio es el frontmatter: `parse` lo saca del cuerpo, así que los tags no están en el
texto del chunk. Cambiar `tags: [viejo]` por `tags: [nuevo]` deja los textos idénticos → los ids
idénticos → los chunks se reusan → **el payload seguía diciendo `viejo`**. Un filtro por
`--filter tags=nuevo` no encontraba el archivo, y `--filter tags=viejo` sí lo encontraba.

Por eso el reuso **reescribe el payload entero** del punto (`store.SetPayload`, que en
`internal/store/qdrant` es un *overwrite*): la metadata queda al día y un tag que se sacó del
frontmatter desaparece del índice. Es un `SetPayload` por chunk reusado, después del upsert de
los nuevos: el upsert va primero (es el que garantiza que el vector del chunk nuevo exista) y
la reescritura del payload va después.

Lo que **no** cambia con la reescritura: el vector. El chunk reusado conserva el suyo, que es
el del modelo con el que se embebió.

El costo: una llamada al store por chunk reusado. Es el precio de que el índice no mienta, y
sólo afecta a los archivos que cambiaron.

### `--dry-run`

`Options.DryRun` recorre y cuenta **sin escribir nada**:

- no llama a `EnsureCollection` ni a `EnsurePayloadIndexes` (`ingest.go:101`);
- no embebe: devuelve `len(toEmbed)` como número de vectores *que se embeberían*
  (`ingest.go:259-261`);
- no hace upsert, ni delete de chunks stale, ni `manifest.Put`;
- el prune cuenta lo que se borraría pero no borra (`ingest.go:422`).

Sobre el vault real, `--dry-run` ve **6737 archivos**. Es el número de archivos que *entran* con
los filtros de la config (`filters.include`, `filters.exclude_dirs`), no el total de archivos en
disco: el filtro vive en `vault.Walk`, no en el indexador.

En `argosctl index`, `--dry-run` es aún más barato: sin `--chunks` solo lista los archivos que
entrarían; con `--chunks` parsea y chunkea para contar, y ahí sí necesita el tokenizer del modelo.

### Lotes, RAM y concurrencia

**Lotes.** `upsertBatches` (`ingest.go:380-392`) parte los puntos de un archivo en lotes de
`Options.BatchSize` y espera **una sola vez, al final**:

```go
wait := end == len(points) // wait once, at the end
```

El `wait=true` de Qdrant bloquea hasta que el índice aplica el cambio; hacerlo por lote es 3–5x
más lento que esperar una vez.

**Sobre `resources.batch`.** El comando de indexación **no** usa esa clave de la config: el lote
del upsert sale de `index.upsert_batch` (default **64**), y el del embedder de
`resources.batch` (default `1`). Son dos números distintos: `resources.batch` decide cuántas
pasagens van al modelo por llamada, `index.upsert_batch` cuántos puntos van a Qdrant por
escritura. El default interno de `Options.BatchSize` cuando es `<= 0` es `128`
(`ingest.go:95-97`), que sólo aparece si un llamador no pasa nada: `argosctl index` siempre
manda el valor de la config.

**RAM.** El pico de memoria es el lote: los vectores de todos los chunks del archivo se
materializan juntos en `vecs` antes de convertirse en puntos (`ingest.go:264-295`), y `toEmbed`
son **todos** los chunks del archivo cuando hay que reindexarlo. Un lote grande pide del orden
de **~1600 MB**: con 1024 dims en float32 son 4 KB por vector, y el pico real es vec + puntos +
texto + sparse. Con el lote de 64 y archivos de ~50 chunks el pico es mucho menor, pero un archivo
con 800 chunks pega.

**Concurrencia.** El recorrido es **secuencial**: `for i, file := range files` (`ingest.go:117`).
No hay goroutines en el paquete. Las consecuencias:

- el **orden importa** y es el de `vault.Walk` (ordenado por path, `internal/vault/vault.go:276`):
  el progreso y los errores salen en ese orden;
- un error en un archivo **no detiene** la corrida: se acumula en `stats.Errors` y se sigue con el
  siguiente (`ingest.go:124`);
- el `ctx.Err()` se comprueba **por archivo** (`ingest.go:119`): cancelar el contexto aborta entre
  archivos, no en medio de uno;
- la concurrencia real está en el embedder y en el store, no acá.

### El guardián de RSS: la admisión se frena antes de la OOM

El pico de memoria de un indexado grande no es el lote: es **el modelo** (~1,6 GB) más el lote de
chunks más el texto, y contra una máquina de 7,4 GB el proceso puede quedarse sin aire a mitad de
la corrida. `resources.pause_at_pct` (default **90**) es el umbral: al pasarlo, la corrida **deja
de admitir archivos** hasta que la memoria baje.

El guardián (`guardian.go`) mide **antes de cada archivo**, nunca en medio de uno:

```go
if err := guard.admit(len(files) - i); err != nil {
    return stats, err
}
```

Un archivo que ya se está embebiendo no se interrumpe: interrumperlo dejaría puntos a medias. Lo
que se frena es **el siguiente**.

El ciclo, con `PauseAtPct = 90`:

| paso | qué pasa |
|---|---|
| medir | `rssMB()` lee `VmRSS` de `/proc/self/status`; `totalRAMMB()` lee `MemTotal:` de `/proc/meminfo` |
| calcular | `memoryPct(rss, total)` = el RSS como porcentaje del total |
|comparar | si el porcentaje **no** pasa el umbral, el archivo entra |
| avisar | si pasa, escribe `index: RSS 6,9/7,4 GB (93%) > 90%, esperando…` en `Options.Log` (default `stderr`) |
| esperar | duerme **2 s** (`Options.Sleep`) y vuelve a medir |
| abortar | a los **150 intentos** (5 minutos) corta la corrida con un error que dice el porcentaje, el RSS, el total y **cuántos archivos quedaron sin procesar** |

**La medición que falla no bloquea.** Si `/proc` no se puede leer, el guardián avisa **una sola vez**
(`index: no pude medir la memoria; guardián desactivado`) y la corrida sigue: una máquina que no
se puede medir no es una máquina que tiene que dejar de indexar.

**Los medidores son inyectables.** `Options.RSSMB`, `Options.TotalRAMMB` y `Options.Sleep` existen
para que los tests corran sin `time.Sleep` real y sin depender de la máquina donde corren. Un `nil`
significa la implementación real.

**El parser de `/proc` está duplicado.** `internal/service` tiene el suyo para `doctor --mem` y
este paquete **no** lo importa: `internal/ingest` no depende de `internal/service`. Son ~20 líneas
de parser (`mem.go`).

### Opciones y salidas

```go
type Options struct {
    Collection   string
    Model        string
    Quantization string
    BatchSize    int
    DryRun       bool
    Full         bool
    LayoutURL    string
    LayoutMode   string
    Progress     func(Event)
    Dims         int
    Partial      bool
    PauseAtPct   int
    RSSMB        func() (int, error)
    TotalRAMMB   func() (int, error)
    Sleep        func(time.Duration)
    Log          io.Writer
}
```

- **Entrada:** la lista de archivos (de `vault.Walk`) más las opciones de la corrida.
- **Salida:** un `Stats` con `Scanned`, `Skipped`, `Added`, `Updated`, `Removed`, `Chunks`,
  `Embed`, `Reused` y una lista `Errors` con `rel: error`.
- **Errores:** los que cortan la corrida se devuelven; los de archivo van a `Stats.Errors`.

`Options.Dims` es **la medida de la colección** en la que se escribe: la que dice la metadata
de la base. El pipeline la contrasta con la del embedder **antes de tocar el store** y corta la
corrida si no coinciden (`ingest.go:99-104`). El detalle está en «Las dims se validan contra
la base», más abajo.

`Event` (`ingest.go:60-69`) se emite por archivo con `Rel`, `Action`
(`added`/`updated`/`skipped`), `Chunks`, `Embed`, `Reused`, `Current`, `Total`.

`actionFor` decide entre `added` y `updated` por si el archivo **ya estaba** en el manifiesto
(`ingest.go:466-471`): un archivo reindexado porque cambió el modelo cuenta como `updated`, no
como `added`.

**Docling / layout.** `activeLayout` (`ingest.go:455-464`): `never` → nunca; `always` → siempre;
`auto` (default) → sólo si `doc.Meta["needs_ocr"] == "true"`, o sea un PDF sin capa de texto.
Indexar un chunk vacío es peor que pagar los segundos extra. Si la conversión falla, se sigue con
el documento original: el error de Docling **no** es fatal.

### Errores: qué aborta la corrida y qué no

| error | efecto |
|---|---|
| `EnsureCollection` falla | **aborta** `Run` (no se indexa nada) |
| `EnsurePayloadIndexes` falla (colección nueva) | **aborta** `Run` |
| `manifest.Get` falla | error **por archivo**, se registra y se sigue |
| `vault.Hash` falla (archivo borrado entre el walk y el hash) | error por archivo, se sigue |
| `reg.Parse` falla | error por archivo, se sigue |
| `emb.EmbedPassages` falla | error por archivo, se sigue |
| el embedder devuelve otra cantidad de vectores | error por archivo, se sigue |
| `UpsertWithWait` falla | error por archivo, se sigue |
| `SetPayload` (chunk reusado) falla | error por archivo, se sigue — los puntos nuevos se revierten |
| `DeleteByIDs` (stale) falla | error por archivo, se sigue |
| `manifest.Put` falla | error por archivo, se sigue — **salvo en la ruta de archivo vacío**, donde el error se descarta (BUG-14) |
| `ctx` cancelado | **aborta** `Run` en el próximo archivo |
| `manifest.All` falla (prune) | **aborta** `Run` |
| `DeleteByIDs` / `DeleteByPayload` falla (prune) | **aborta** `Run` |

El patrón es consistente: los errores de archivo van a `Stats.Errors` con el prefijo `rel:`, y
`Run` devuelve `error` sólo por lo que impide seguir (colección, contexto, prune).

### El refusal del embedder: `OverLimitIndex`

El embedder puede rechazar un pasaje porque no entra en el límite de tokens del modelo. Cuando
lo hace, el paquete no propaga un número y nada más: `nameChunk` (`ingest.go:499-510`) busca un
error que sepa **cuál** de los pasajes fue y le pone el archivo y el chunk encima:

```go
type overLimitError interface {
	error
	OverLimitIndex() int
}
```

El mensaje que sale es `chunk %d (%s): %w`: el índice del chunk y su título. Sin esto el operador
recibía un número y ningún lugar donde mirar. El contrato es deliberadamente una **interfaz** y
no un tipo concreto: el pipeline sólo necesita saber que un embedder rechazó un pasaje y cuál
fue, sin atarse a la forma concreta del error.

## Cómo lo consume otro módulo

```go
// Indexa los archivos, actualizando sólo lo que cambió.
func Run(
	ctx context.Context,
	files []vault.File,
	reg *parse.Registry,
	splitter chunk.Splitter,
	emb Embedder,
	store Store,
	man *manifest.Manifest,
	opts Options,
) (Stats, error)

// Indexa el resultado de un recorrido del vault.
func RunWalk(
	ctx context.Context,
	res vault.WalkResult,
	reg *parse.Registry,
	splitter chunk.Splitter,
	emb Embedder,
	store Store,
	man *manifest.Manifest,
	opts Options,
) (Stats, error)
```

- **Qué recibe y qué devuelve.** `Run` recibe la lista **ya filtrada** y devuelve un `Stats` con
  los conteos y la lista de errores por archivo. `RunWalk` recibe el `vault.WalkResult` completo
  y fuerza `Options.Partial` si el recorrido fue incompleto, de modo que el prune no corra sobre
  una lista parcial.
- **Qué errores puede devolver y cuándo.** Devuelve error sólo por lo que impide seguir la
  corrida: la colección, el contexto cancelado y el prune. Los errores de archivo individual van
  en `Stats.Errors` con el prefijo `rel:`.
- **Estado propio:** ninguno en disco. El estado de la indexación vive en el `manifest.Manifest`
  que le pasan (`internal/manifest`); el modelo y la colección no se abren ni se cierran acá.

Los puertos que el llamador tiene que satisfacer (`ingest.go:26-40`):

```go
type Embedder interface {
    Name() string
    Dim() int
    EmbedPassages(ctx context.Context, texts []string) ([][]float32, error)
}

type Store interface {
    EnsureCollection(ctx context.Context, name string, dim int, quantization string) (created bool, err error)
    EnsurePayloadIndexes(ctx context.Context, name string) error
    UpsertWithWait(ctx context.Context, collection string, points []runtime.Point, wait bool) error
    DeleteByIDs(ctx context.Context, collection string, ids []string) error
    DeleteByPayload(ctx context.Context, collection, field, value string) error
    SetPayload(ctx context.Context, collection string, id string, payload map[string]any) error
}
```

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `cmd/argosctl` | `RunWalk` en el comando `index`: arma el `vault.WalkResult`, el `parse.Registry`, el `chunk.Splitter`, el embedder de `internal/embed`, el store de `internal/store/qdrant` y el `manifest.Manifest`, y pasa `Options` con `Partial`, `LayoutURL`, `LayoutMode`, `BatchSize` y `PauseAtPct` |

El contrato con el eslabón anterior es la lista de `vault.File`; con el siguiente son los puntos
de `runtime.Point` y el estado de `manifest.FileState`.

El cuarto y quinto argumentos son el registry de `internal/parse` y el splitter de
`internal/chunk`. El registry despacha por extensión: `Lookup` devuelve el parser de la
extensión del archivo y `Parse` lo convierte en documento. El parser que devuelve es el que
declara con `Extensions` qué formatos maneja, así que el número de extensiones registradas es
el número de formatos que el indexador puede leer.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `ingest.go` | 584 | El pipeline completo: recorre la lista, decide el skip, parsea, trocea, embebe, escribe, reescribe el payload de los chunks reusados, compara las dims del modelo con las de la base, borra los chunks stale, deja el estado en el manifiesto y hace el prune | `Embedder`, `Store`, `Options`, `Event`, `Stats`, `Run` | `internal/chunk`, `internal/manifest`, `internal/parse`, `internal/parse/layout`, `internal/runtime`, `internal/sparse`, `internal/vault` |
| `walk.go` | 35 | El wrapper que indexa el resultado de un recorrido del vault y fuerza `Options.Partial` si el recorrido fue incompleto | `RunWalk` | `internal/chunk`, `internal/manifest`, `internal/parse`, `internal/vault` |
| `guardian.go` | 126 | El guardián de RSS: mide la memoria antes de cada archivo, espera cuando pasa el umbral, avisa al operador y aborta la corrida si la memoria no baja | `newGuardian` (privado) | — |
| `mem.go` | 86 | Los medidores de memoria: el RSS del proceso y el total de RAM de la máquina, leídos de `/proc` | `rssMB`, `totalRAMMB`, `memoryPct` (privados) | — |

### Bloques de `ingest.go`

| Bloque | Qué resuelve |
|---|---|
| `Embedder`, `Store` | Los dos puertos del paquete: el subconjunto del modelo y el subconjunto de Qdrant que el pipeline necesita |
| `Options`, `Event`, `Stats` | La configuración de una corrida, el aviso de progreso por archivo y el resumen de lo que pasó |
| `Run` | La orquestación: colección, recorrido secuencial, conteos, errores por archivo y prune al final |
| `indexFile` | El pipeline de un archivo: skip, parse, layout, corte, diff de chunks, embed, upsert, reescritura del payload de los reusados, borrado de stale y `manifest.Put` |
| `rollbackUntracked` | Borra los puntos de un archivo fallido que ninguna entrada del manifiesto nombra |
| `upsertBatches` | El upsert por lotes, con una sola espera al final |
| `payloadFor` | El payload de un punto: los datos del chunk más los del archivo, con `created` y `updated` del frontmatter |
| `parentDirs` | Los ancestros de la carpeta del archivo, que son los que hacen posible el filtro por subárbol |
| `prune` | Borra del store y del manifiesto los archivos que no vinieron en la lista, por id de chunk |
| `activeLayout`, `actionFor`, `textsOf` | Las tres decisiones chicas: si el documento pasa por Docling, si el archivo es `added` o `updated`, y el texto que se manda a embebir |
| `overLimitError`, `nameChunk` | El contrato con un embedder que rechaza un pasaje, y el mensaje que le pone el chunk encima |

## Decisiones

### Las dims se validan contra la base

- **Por qué:** la colección de Qdrant tiene la medida con la que se creó y no se cambia. Una
  base con `dims: 512` no puede recibir vectores de 1024: hoy el desajuste se descubre con un
  error de Qdrant que habla de la colección y no del modelo, o —peor— con búsquedas que no
  devuelven nada. El corte tiene que estar en el pipeline, con las dos cifras a la vista.
- **Alternativa descartada:** que lo descubriera el store. Se descartó porque el error llega
  tarde, después de embeber, y nombra al síntoma (la colección) en vez de la causa (el modelo
  no produce la medida que la base espera).
- **Costo:** el llamador tiene que saber la medida de la base y pasarla en `Options.Dims`. Con
  `Dims` en 0 el chequeo se saltea: el que no sabe, no rompe.

### El skip lo decide el hash del contenido, no el mtime

- **Por qué:** `mtime`+tamaño no determinan el contenido. `rsync -a`, `cp -p` y `tar -x` los
  restauran, y el mtime del vault tiene resolución de un segundo: un archivo editado dentro del
  mismo segundo y con el mismo tamaño final pasaba el filtro y quedaba indexado con el texto
  viejo **para siempre** (BUG-16).
- **Alternativa descartada:** una puerta rápida por `mtime`+`size` que ni siquiera hasheaba. Se
  descartó porque optimizaba con una premisa falsa.
- **Costo:** un sha-256 por archivo por corrida: ~1,8 s sobre el vault real.

### El upsert va antes que el delete

- **Por qué:** si el embed falla, el archivo conserva sus puntos viejos en vez de perderlos. El
  orden inverso deja el archivo sin contenido en el índice.
- **Alternativa descartada:** borrar primero y escribir después. Se descartó por el motivo
  anterior.
- **Costo:** durante la ventana entre el upsert y el delete hay dos versiones del archivo en el
  índice. El delete va después del upsert por id de chunk, así que el estado final es correcto.

### El prune borra por id de chunk, no por hash de contenido

- **Por qué:** el hash de contenido es compartido por los archivos gemelos: podar uno se llevaba
  los puntos del otro (BUG-5, HIGH).
- **Alternativa descartada:** borrar por `file_hash`. Se descartó por lo anterior.
- **Costo:** el manifiesto tiene que guardar la lista de ids de chunk de cada archivo. Sin ella
  no hay forma de borrar: los puntos quedan huérfanos y sobreviven al archivo.

### El prune sólo corre con la lista completa

- **Por qué:** el prune compara el manifiesto contra la lista que recibió. Con `--path`, `--limit`
  o un filtro, la lista es un subconjunto y el prune borraba del índice todo lo demás (BUG-12,
  HIGH).
- **Alternativa descartada:** que el llamador se acordara de no prunear. Se descartó porque el
  error era silencioso y afecta a todos los llamadores.
- **Costo:** dos señales que hay que respetar (`Options.Partial` y `vault.WalkResult.Partial`).
  Un recorrido parcial y una corrida parcial tienen que decir las dos.

### Los puertos son interfaces del paquete y los adapters viven afuera

- **Por qué:** el pipeline se prueba sin modelo y sin base vectorial: un embedder y un store
  falsos en memoria alcanzan, y el módulo no importa ni ONNX ni gRPC.
- **Alternativa descartada:** llamar al embedder y al store concretos desde el indexador. Se
  descartó porque ataba la indexación a una máquina con GPU y a un Qdrant vivo.
- **Costo:** las interfaces `Embedder` y `Store` son un subconjunto: cada cambio en el store real
  que afecte el pipeline obliga a tocar la interfaz.

### El recorrido es secuencial

- **Por qué:** el orden de los archivos es el de `vault.Walk`, y el progreso y los errores tienen
  que salir en ese orden. La concurrencia que importa (embedder y store) está en otro lado.
- **Alternativa descartada:** un pool de goroutines por archivo. Se descartó porque el upsert
  comparte la colección y el prune necesita el orden.
- **Costo:** una corrida con 6737 archivos serializa el trabajo de lectura y troceo. La
  concurrencia real se pierde en la lectura del disco, que es la parte barata.

### El layout es opcional y su error no es fatal

- **Por qué:** indexar un chunk vacío de un PDF sin capa de texto es peor que pagar los segundos
  extra de la conversión. Y si la conversión falla, el documento original todavía sirve.
- **Alternativa descartada:** hacer la conversión obligatoria. Se descartó porque agrega un
  servicio externo al camino crítico de la indexación.
- **Costo:** un PDF sin capa de texto se indexa como documento vacío si Docling no está
  disponible.

### El payload del chunk reusado se reescribe entero

- **Por qué:** el reuso existe para no re-embeber, y el vector de un chunk reusado sigue siendo
  válido (mismo texto, mismo modelo). Los **metadatos** sí son del archivo, y el archivo cambia
  sin que cambie el texto del chunk: los tags del frontmatter, el mtime, el `file_hash` y la
  posición del chunk dentro del documento. Sin reescribirlos, el índice miente y las mentiras son
  consultables: `--filter tags=viejo` encontraba un archivo que ya no tenía ese tag (BUG-13).
- **Alternativa descartada:** hacer depender el id del chunk de los metadatos (tags, lang). Se
  descartó porque re-embebería el archivo entero cuando cambian los tags — exactamente lo que el
  reuso evita — y dejaría ids viejos en el manifiesto.
- **Alternativa descartada:** sacar del payload del chunk los datos del archivo y ponerlos en un
  punto por archivo. Se descartó porque es un cambio de contrato: los filtros por `tags` dejarían
  de funcionar contra los chunks, y toca `internal/service`.
- **Costo:** una llamada al store por chunk reusado, y una Metadata que hay que mandar entera
  (el store la **sobrescribe**, no la mezcla: si no, un tag borrado del frontmatter seguiría en el
  índice). El vector no se toca: el chunk reusado conserva el suyo.

### Los errores de archivo no cortan la corrida

- **Por qué:** un archivo ilegible no puede dejar el índice a medias: el resto del vault se
  indexa igual y el archivo fallido queda en la lista de errores para la próxima corrida.
- **Alternativa descartada:** abortar la corrida al primer error. Se descartó porque un archivo
  con permisos raro vaciaba la indexación entera.
- **Costo:** un error por archivo se acumula en `Stats.Errors` sin límite, y el llamador tiene que
  revisarlo: la corrida puede "terminar bien" con archivos sin indexar.

### El guardián frena la admisión, no interrumpe el archivo

- **Por qué:** un archivo que se está embebiendo ya tiene puntos a medias en el store y en el
  manifiesto: cortarlo en mitad dejaría basura. El guardián mide **antes** de cada archivo y frena
  **el siguiente**, que es donde la memoria todavía está libre de comprometer.
- **Alternativa descartada:** abortar la corrida en el momento en que la memoria pasa el umbral.
  Se descartó porque el pico de un lote es transitorio: al terminar el archivo la memoria baja y
  la corrida podría seguir. Cortar en seco tiraría el trabajo hecho.
- **Alternativa descartada:** medir la memoria cada 500 ms en un goroutine (como decía
  `docs/plan.md`). Se descartó porque medir es barato (leer `/proc/self/status`) y un goroutine
  que interrumpe la admisión tendría que sincronizarse con el bucle: la medición **en el punto
  de la admisión** es el mismo dato sin la carrera.
- **Costo:** una lectura de `/proc` por archivo (dos, contando el total de RAM) y 5 minutos de
  espera en el peor caso antes del aborto. La corrida que aborta **no** prunea: el prune compara
  el manifiesto contra la lista completa, y una corrida abortada no indexó esa lista entera.

### La medición que falla desactiva el guardián, no la corrida

- **Por qué:** `/proc` puede no existir (contenedor sin `/proc` montado, macOS, Windows). Frenar
  la indexación por no poder medir sería peor que no medir: el guardián existiría para evitar una
  OOM, y ante la duda tiene que dejar trabajar.
- **Alternativa descartada:** abortar la corrida si la medición falla. Se descartó porque
  convierte un problema de diagnóstico en un problema de producción.
- **Costo:** en una máquina sin `/proc` la protección no existe. El aviso
  (`index: no pude medir la memoria; guardián desactivado`) sale **una sola vez** para que el
  operador sepa que corre sin protección.

### El parser de `/proc` está duplicado a propósito

- **Por qué:** `internal/service` ya tiene un parser de `VmRSS` para `doctor --mem`. Importarlo
  desde acá metería a `internal/ingest` en el grafo de `internal/service` (que arrastra HTTP,
  gRPC y el reranker) por veinte líneas de lectura de un archivo.
- **Alternativa descartada:** mover el parser a un paquete compartido (`internal/runtime`).
  Se descartó porque `internal/runtime` no importa nada de `internal/` y meterle un parser de
  `/proc` rompe esa aciclicidad por una comodidad.
- **Costo:** dos copias de un parser de veinte líneas. Cuando `/proc` cambie hay que cambiar las
  dos; a cambio, `internal/ingest` no depende de nada del servicio.
