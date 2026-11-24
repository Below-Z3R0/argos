# `internal/ingest` — el indexador

> El único paquete que conoce **el orden** del pipeline. Los demás (`parse`, `chunk`, `embed`,
> `store/qdrant`, `manifest`, `vault`) son piezas independientes con contratos angostos, y eso es
> lo que permite probar la lógica de diff **sin modelo y sin base vectorial**.

- **Archivos:** `ingest.go` (510 líneas), `ingest_test.go` (273), `ingest_pipeline_test.go` (1002),
  `ingest_prune_test.go` (420), `ingest_regresion_test.go` (301), `ingest_partial_test.go` (124).
- **Cobertura:** ver `tests.md`.
- **Errores conocidos:** ver `bugs.md`. Los abiertos: BUG-9 y BUG-13, los dos **PROPUESTOS**
  (el arreglo cae en `cmd/argosctl`/`internal/config` y en `internal/store/qdrant`, fuera de
  este paquete). BUG-8, BUG-10, BUG-11, BUG-12, BUG-14, BUG-15 y BUG-16 están arreglados.

---

## 1. Qué hace

`Run` recibe **la lista de archivos ya filtrada** (la produce `vault.Walk`) y deja cada archivo
del vault representado como *puntos* dentro de una colección de Qdrant. El orden importa y es
fijo:

```
vault.Walk ──▶ Run
                │
                ├─ EnsureCollection (+ EnsurePayloadIndexes si la colección es nueva)
                │
                └─ por cada archivo (secuencial):
                     1. manifest.Get(rel)          → estado previo
                     2. vault.Hash(path)           → hash del contenido
                     3. ¿skip?                     → hash + modelo
                     4. parse.Registry.Parse       → parse.Document
                     6. layout (docling) opcional  → reemplaza el documento
                     7. chunk.Splitter.Split        → []chunk.Chunk
                     8. diff de chunks             → toEmbed / reused / stale
                     9. embedder.EmbedPassages     → vectores
                    10. upsertBatches              → upsert a Qdrant
                    11. DeleteByIDs(stale)         → borra los chunks que ya no existen
                    12. manifest.Put               → guarda el estado nuevo
                │
                └─ prune: borra del store los archivos del manifiesto que no vinieron
                    en la lista — sólo si la lista es el corpus entero
                    (Options.Partial lo saltea)
```

Dos invariantes de orden, ambas en comentarios del código y **fijadas por tests**:

- **El upsert va antes que el delete.** Si el embed falla, el archivo conserva sus puntos viejos
  en vez de perderlos. `ingest.go:298` (upsert) → `ingest.go:307` (delete).
- **El prune corre al final**, después de todos los archivos, no en paralelo ni por archivo.

### Contratos con el resto

El paquete define las interfaces mínimas que necesita (`ingest.go:26-39`). Nada de Qdrant ni de
ORTONNX aparece en las firmas: por eso los tests usan un store en memoria y un embedder falso.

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
}
```

- `parse.Registry` → `parse.Document` (`Meta`, `Tags`, `Lang`, secciones). El registro decide por
  extensión; `reg.Lookup` devuelve `false` para una extensión no soportada y el archivo se cuenta
  como *skipped*, sin error.
- `chunk.Splitter` → `[]chunk.Chunk` con `ID` determinista (UUID v5 sobre `rel` + heading +
  posición), `Hash`, `Heading`, `Index`, `Tokens`, `Text`.
- `manifest.Manifest` (bbolt) → estado por `rel`: `Hash`, `MTime`, `Size`, `Model`, `Chunks[]`,
  `Indexed`. Es la memoria del indexador entre corridas.
- `runtime.Point` → el punto que se escribe: vector denso, vector sparse y payload.

---

## 2. La regla de skip: el hash del contenido es la única decisión

Es la parte más sutil del módulo: decide si un archivo se vuelve a leer, y está en un solo
chequeo dentro de `indexFile`.

**El chequeo (`ingest.go:171-179`).** Se hashea el contenido y se compara con el manifiesto:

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

### Por qué no hay puerta rápida por `mtime+size`

Hubo una: si el `MTime` y el `Size` del manifiesto coincidían con los del archivo, se saltaba
**sin hashear**. Era una optimización con una premisa falsa: `mtime`+tamaño **no** determinan
el contenido. `rsync -a`, `cp -p` y `tar -x` restauran el `mtime`, y el `mtime` del vault tiene
resolución de un segundo, así que un archivo editado dentro del mismo segundo y con el mismo
tamaño final pasaba el filtro. El índice conservaba el texto viejo **para siempre** y no había
forma de recuperarlo salvo con `--full` (BUG-16).

El costo de hashear siempre es un `sha256` por archivo por corrida. Medido sobre el vault real
(65 MB de Markdown + 1 GB de PDF): **~1,8 s** de lectura y hashing en total. Es un precio
aceptable a cambio de no mentir sobre el contenido del vault.

`mtime` y `size` siguen en el manifiesto y en el payload: no deciden nada, pero son datos que
el resto del sistema usa para diagnóstico.
Ojo: `Full` no borra el manifiesto previo — se lo conserva a propósito, porque sus `ChunkRef.ID`
son la única forma de saber qué puntos hay que borrar después del upsert
(`ingest.go:234-245`).

**El modelo entra en la comparación, el hash no.** El `file_hash` del payload es el hash del
*contenido* (`vault.Hash(file.Path)`), no del par contenido+modelo. Si el modelo cambia, el
archivo se reprocesa pero su `file_hash` sigue siendo el mismo. Ojo: eso ya no rompe el prune
(que borra por id de chunk), pero **el payload de un chunk reusado no se re-escribe** → el
`file_hash` del payload puede quedar viejo (BUG-13, PROPUESTO: el arreglo necesita una
operación de payload en `internal/store/qdrant`).

### El detalle: cambiar de modelo re-embebe (BUG-6, arreglado)

El chequeo por archivo detecta el cambio de modelo, pero el **reuso por chunk** tiene que
tenerlo en cuenta también: el id de un chunk es `rel#hash#occurrence`
(`internal/chunk/chunk.go:109`) y **no lleva el modelo**, así que con el mismo contenido y un
modelo distinto todos los ids "previos" coinciden y el chunk se reusaría con el vector del
modelo viejo. Por eso el reuso exige que el modelo coincida:

```go
// ingest.go:253-261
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
desaparecieron (`ingest.go:234-245`). Ojo: el ID del chunk se deriva de su **hash de texto**, así
que un chunk cuyo texto cambió tiene un ID nuevo y el viejo queda en `stale` → se borra. Lo que
no cambia es el texto del chunk: si el contenido es idéntico, el ID es idéntico y el vector
antiguo se conserva.

---

## 3. El prune

Al final de la corrida, `prune` (`ingest.go:362-398`) recorre el manifiesto y borra del store los
archivos que **no vinieron en la lista** de `present`:

```go
// ingest.go:369-387
for _, st := range all {
    if present[st.Rel] {
        continue
    }
    // borra por id de chunk; si la entrada no tiene ids (es de una versión
    // vieja), cae a DeleteByPayload por path
```

El borrado es **por id de chunk**, no por `file_hash`: el manifiesto guarda el `ChunkRef.ID` de
cada archivo (`manifest.FileState.Chunks`) y el store sabe borrar por id. Eso arregló **BUG-5
(HIGH)**: antes el prune borraba por `file_hash`, que es el hash del contenido, así que dos
archivos con contenido idéntico compartían valor y el prune de uno borraba los puntos del otro.
El detalle está en `bugs.md`.

El prune borra en dos pasos, y el orden importa: primero el store, después `manifest.Delete` (el
estado local). Si el primero falla, el archivo sigue en el manifiesto y se reintenta en la
próxima corrida.

La entrada vieja (sin ids de chunk) se borra por **`path`**, no por `file_hash`: el hash es el
del *contenido*, así que dos archivos con el mismo contenido comparten valor y podar uno se
llevaba los puntos del otro (BUG-8). `path` es único por archivo.

### Lo que la corrida deja a medias

Una corrida **no** es transaccional: cada archivo se aplica por separado y un error no detiene
los demás. Para que un archivo fallido no deje basura en el índice, el pipeline hace dos cosas:

- **El upsert que falla a mitad se revierte.** El upsert va por lotes: si el segundo falla, el
  primero ya escribió puntos cuyos ids no están en ninguna entrada del manifiesto. Esos puntos no
  los puede borrar el prune nunca, así que el contenido del archivo sobreviviría al archivo.
  `rollbackUntracked` los borra y deja el store como estaba.
- **El prune no toca lo que falló.** El prune compara el manifiesto contra la lista de archivos
  que recibió, así que un archivo que falló sigue en esa lista: el prune no lo borra.

**Ojo:** `present` es la lista que recibió `Run`, no el disco. Por eso el prune sólo es válido
cuando esa lista es el corpus entero. `Options.Partial` lo dice: cuando está en `true`, el prune
**no corre** (lo que hace `argosctl index --path` / `--limit` / con filtros). El default es
`false`: el prune completo no cambia — **BUG-12 (HIGH)**, arreglado, ver `bugs.md`.

**Lo mismo pasa con un recorrido incompleto.** Si `vault.Walk` no pudo leer una parte del árbol, la
lista está incompleta: lo que falta **sigue en disco** y el prune lo borraría del índice. Por eso
existe `RunWalk`, que recibe el `vault.WalkResult` completo:

```go
stats, err := ingest.RunWalk(ctx, res, reg, splitter, emb, store, man, opts)
// res.Partial() → el recorrido fue incompleto → el prune NO corre
```

`Run` sigue existiendo con su firma de siempre (es el wrapper que arma un `WalkResult` sin
saltados) y `Options.Partial` sigue mandando: `RunWalk` corre el prune solo si **ninguna** de las
dos señales dice "esto no es el corpus entero". Cubierto por
`TestPruneIsSkippedWhenTheWalkWasPartial` y `TestPruneStillRunsWhenTheWalkWasComplete`.

Con `--dry-run` el prune **cuenta** pero no borra: `removed++` sin tocar el store ni el manifiesto.

---

## 4. El payload: `dirs` y por qué existe `--path-prefix`

Cada punto lleva este payload (`ingest.go:283-295`):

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

`dirs` lo calcula `parentDirs` (`ingest.go:349-360`): para `learning/projects/argos/README.md`
devuelve `["learning", "learning/projects", "learning/projects/argos"]`. Un archivo en la raíz no
tiene ancestros → `dirs` es `nil` (no una lista vacía).

Esto es lo que hace posible el filtro por carpeta: `argosctl search --path-prefix learning/projects`
mete `filters["dirs"] = "learning/projects"` en el filtro de Qdrant, y como el payload trae
**todos** los ancestros, un match exacto alcanza a todo lo que está debajo de esa carpeta. El
índice keyword sobre `dirs` lo crea `store/qdrant.EnsurePayloadIndexes`
(`internal/store/qdrant/store.go:153`) — y solo si la colección es nueva (`ingest.go:124-132`):
en una colección existente Qdrant ya lo tiene, y recrearlo en cada indexada serían cinco llamadas
que vuelven con "already exists".

El campo `path` (keyword) permite el filtro exacto por archivo; `file_hash` (keyword) es el que
usa el prune.

---

## 5. `--dry-run`

`Options.DryRun` recorre y cuenta **sin escribir nada**:

- no llama a `EnsureCollection` ni a `EnsurePayloadIndexes` (`ingest.go:120`);
- no embebe: devuelve `len(toEmbed)` como número de vectores *que se embeberían* (`ingest.go:263-265`);
- no hace upsert, ni delete de chunks stale, ni `manifest.Put`;
- el prune cuenta lo que se borraría pero no borra (`ingest.go:373`).

Sobre el vault real, `--dry-run` ve **6737 archivos**. Es el número de archivos que *entran* con
los filtros de la config (`filters.include`, `filters.exclude_dirs`), no el total de archivos en
disco: el filtro vive en `vault.Walk`, no en el indexador.

En `argosctl index`, `--dry-run` es aún más barato: sin `--chunks` solo lista los archivos que
entrarían; con `--chunks` parsea y chunkea para contar, y ahí sí necesita el tokenizer del modelo.

---

## 6. Lotes, RAM y concurrencia

**Lotes.** `upsertBatches` (`ingest.go:331-343`) parte los puntos de un archivo en lotes de
`Options.BatchSize` y espera **una sola vez, al final**:

```go
wait := end == len(points) // wait once, at the end
```

El `wait=true` de Qdrant bloquea hasta que el índice aplica el cambio; hacerlo por lote es 3–5x
más lento que esperar una vez.

**Sobre `resources.batch`.** El comando de indexación **no** usa `cfg.Resources.Batch`: pasa
`BatchSize: 64` hardcodeado (`cmd/argosctl/main.go`). El default de `resources.batch` en la config
es `1`, que es el tamaño de lote *del embedder*, no del upsert. El default interno de
`Options.BatchSize` cuando es `<= 0` es `128` (`ingest.go:93-95`). Los tres números son
distintos y sólo uno está en la config: ver `bugs.md` (BUG-9, PROPUESTO — el cableado cae en
`cmd/argosctl` + `internal/config`, fuera de este paquete).

**RAM.** El pico de memoria es el lote: los vectores de todos los chunks del archivo se materializan
juntos en `vecs` antes de convertirse en puntos (`ingest.go:253-281`), y `toEmbed` son **todos** los
chunks del archivo cuando hay que reindexarlo. Un lote grande pide del orden de **~1600 MB**: con
1024 dims en float32 son 4 KB por vector, y el pico real es vec + puntos + texto + sparse. Con el
lote de 64 y archivos de ~50 chunks el pico es mucho menor, pero un archivo con 800 chunks pega.

**Concurrencia.** El recorrido es **secuencial**: `for i, file := range files` (`ingest.go:136`).
No hay goroutines en el paquete. Las consecuencias:

- el **orden importa** y es el de `vault.Walk` (ordenado por path, `vault.go:205`): el progreso y los
  errores salen en ese orden;
- un error en un archivo **no detiene** la corrida: se acumula en `stats.Errors` y se sigue con el
  siguiente (`ingest.go:142-145`);
- el `ctx.Err()` se comprueba **por archivo** (`ingest.go:138`): cancelar el contexto aborta entre
  archivos, no en medio de uno;
- la concurrencia real está en el embedder y en el store, no acá.

---

## 7. Opciones y salidas

```go
type Options struct {
    Collection   string   // colección de Qdrant (argos_<base>)
    Model        string   // id del modelo de embeddings; entra en la regla de skip
    Quantization string   // "int8" o vacío
    BatchSize    int      // puntos por upsert; <= 0 → 128
    DryRun       bool
    Full         bool
    LayoutURL    string   // docling-serve; vacío lo desactiva
    LayoutMode   string   // auto | always | never
    Progress     func(Event)
}
```

`Stats` (`ingest.go:66-76`) cuenta `Scanned`, `Skipped`, `Added`, `Updated`, `Removed`, `Chunks`,
`Embed`, `Reused` y una lista `Errors` con `rel: error`.

`Event` (`ingest.go:55-63`) se emite por archivo con `Rel`, `Action`
(`added`/`updated`/`skipped`), `Chunks`, `Embed`, `Reused`, `Current`, `Total`.

`actionFor` decide entre `added` y `updated` por si el archivo **ya estaba** en el manifiesto
(`ingest.go:414-419`): un archivo reindexado porque cambió el modelo cuenta como `updated`, no
como `added`.

**Docling / layout.** `activeLayout` (`ingest.go:403-412`): `never` → nunca; `always` → siempre;
`auto` (default) → sólo si `doc.Meta["needs_ocr"] == "true"`, o sea un PDF sin capa de texto.
Indexar un chunk vacío es peor que pagar los segundos extra. Si la conversión falla, se sigue con
el documento original: el error de Docling **no** es fatal.

---

## 8. Errores: qué aborta la corrida y qué no

| error | efecto |
|---|---|
| `EnsureCollection` falla | **aborta** `Run` (no se indexa nada) |
| `EnsurePayloadIndexes` falla (colección nueva) | **aborta** `Run` |
| `manifest.Get` falla | error **por archivo**, se registra y se sigue |
| `vault.Hash` falla (archivo borrado entre el walk y el hash) | error por archivo, se sigue |
| `parse` falla | error por archivo, se sigue |
| `embedder` falla | error por archivo, se sigue |
| el embedder devuelve otra cantidad de vectores | error por archivo, se sigue |
| `UpsertWithWait` falla | error por archivo, se sigue |
| `DeleteByIDs` (stale) falla | error por archivo, se sigue |
| `manifest.Put` falla | error por archivo, se sigue — **salvo en la ruta de archivo vacío**, donde el error se descarta (BUG-14) |
| `ctx` cancelado | **aborta** `Run` en el próximo archivo |
| `manifest.All` falla (prune) | **aborta** `Run` |
| `DeleteByIDs` / `DeleteByPayload` falla (prune) | **aborta** `Run` |

El patrón es consistente: los errores de archivo van a `Stats.Errors` con el prefijo `rel:`, y
`Run` devuelve `error` sólo por lo que impide seguir (colección, contexto, prune).

---

## 9. Cómo se prueba

Todo con dobles: **sin Qdrant, sin modelo, sin red**. Ver `tests.md` para el detalle por test.

- **store falso en memoria**: `fakeStore` guarda `map[string]runtime.Point` e implementa
  `DeleteByPayload` recorriendo el mapa, que es la semántica real de Qdrant para un filtro de
  payload.
- **embedder falso**: `fakeEmbedder` con dims fijas, vectores deterministas
  (`v[0] = len(text) % 100`, `v[1] = i`) y un flag `fail` para simular la caída.
- **archivos reales** en `t.TempDir()`, escritos a disco y recorridos con `vault.Walk` — la regla
  de skip hashea el archivo, así que un `vault.File` inventado (sin archivo detrás) no
  serviría.
- **manifiesto real**: `manifest.Open` sobre un bbolt en `t.TempDir()`. No hace falta fingirlo.
