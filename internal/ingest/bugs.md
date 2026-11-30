# Bugs de `internal/ingest`

> Hallazgos verificados contra el código de `ingest.go` (372 líneas) y ejecutados con los tests de
> este paquete. Cada bug tiene su test: el test **documenta el comportamiento actual**, así que
> falla cuando el bug se corrige (y el mensaje dice qué invertir).
>
> Severidades: HIGH = pierde datos del índice o deja el índice mintiendo; MEDIUM = resultado
> incorrecto o engañoso; LOW = ruido o ergonomicidad.

---

## BUG-5 — El prune borra por `file_hash` y dos archivos iguales se pisan

**Severidad:** HIGH
**Estado:** ✅ **arreglado** — `f602c2a` `fix(ingest): podar por id de chunk en vez de por hash de contenido`.
El mismo arreglo cierra BUG-3 de `manifest` (renombrar un archivo lo borraba del índice).
**Origen:** `docs/phase1-bugs.md` (confirmado aquí)
**Dónde:** `internal/ingest/ingest.go:333` (`prune`) → `internal/store/qdrant/store.go` (`DeleteByPayload`)

### Qué se rompe

El prune identifica el archivo a borrar por el **hash de su contenido**, no por su path:

```go
// ingest.go:333
if err := store.DeleteByPayload(ctx, opts.Collection, "file_hash", st.Hash); err != nil {
```

`file_hash` es `vault.Hash(file.Path)`, el sha256 del contenido. **Dos archivos distintos con
contenido idéntico comparten `file_hash`**, así que el prune de uno borra los puntos del otro.

El caso real: un vault con `templates/`, copias de notas y archivos generados tiene el mismo
contenido en varias rutas. No es hipotético.

### Por qué importa

Un archivo **desaparece del índice sin haber sido tocado**. No es un problema de conteo: es
contenido perdido. Un archivo que el usuario nunca editó deja de ser encontrado en las búsquedas, y
como el manifiesto del archivo hermano sigue diciendo que está indexado, el pipeline no lo
re-indexa: el skip por `mtime+size` lo da por bueno. El archivo queda invisible hasta que se
toque el contenido o se corra `--full`.

Peor: el bug es **irreversible en la dirección equivocada**. El manifiesto del hermano se
sobrevive (el prune solo borra la entrada del archivo que disappeared), así que el sistema
queda en un estado donde el store y el manifiesto discrepan, y nada los reconcilia.

### Cómo se verifica

`TestPruneByFileHashAlsoRemovesTheIdenticalSibling` (`ingest_pipeline_test.go`):

1. Dos archivos (`a.md`, `b.md`) con contenido **idéntico** en `t.TempDir()`.
2. Indexar: los dos tienen chunks en el store.
3. Borrar `a.md` del disco.
4. Reindexar: el prune borra por `file_hash` → **los puntos de `b.md` desaparecen también**.
5. El test verifica que `b.md` ya no tiene ningún punto.

### Qué se espera

El prune tiene que identificar el archivo por **path**, no por hash. Dos opciones:

- **Borrar por `path`**: el payload ya lo tiene (`"path": file.Rel`) y `dirs` está indexado como
  keyword; falta el índice keyword sobre `path`... no, `path` **ya** está indexado
  (`store.go:135`). Con `DeleteByPayload(ctx, coll, "path", st.Rel)` el borrado es exacto y el
  bug desaparece. Es el arreglo más chico.
- **Alternativa**: un id de payload que distinga (path, hash), por ejemplo `file_key = path#hash`,
  indexado como keyword. Sobrevive a los renombres (el path cambia, el id no) a costa de otro
  campo en el payload.

**Nota:** `store/qdrant` ya soporta `DeleteByPayload` con cualquier campo keyword indexado, así
que el arreglo no requiere cambios en el store. Sólo `ingest.go:333`.

---

## BUG-6 — Cambiar de modelo no re-embebe: el manifiesto miente

**Severidad:** HIGH
**Estado:** ✅ **arreglado** — commit `fix(ingest): re-embeder cuando cambia el modelo`
(`mod/ingest-fixes`, es el HEAD de la rama; el hash exacto va en el mensaje del commit).
**Dónde:** `internal/ingest/ingest.go:213-220` (reuso de chunks) y `ingest.go:170` (chequeo por hash)

### Qué se rompe

El chequeo por archivo **sí** detecta el cambio de modelo: en `ingest.go:170` la condición es
`prev.Hash == hash && prev.Model == opts.Model`. Con un modelo distinto, `prev.Model != opts.Model`
→ no se saltea → el archivo se reprocesa.

Pero el **reuso por chunk** ignora el modelo:

```go
// ingest.go:215
if previous[c.ID] && !opts.Full {
    reused++
    continue
}
```

El id del chunk es `rel#hash#occurrence` (`internal/chunk/chunk.go:109`) — **no lleva el modelo**.
Con el mismo contenido y un modelo nuevo, todos los ids coinciden con los previos → todos los
chunks se reutilizan → **no se embebe ninguno**.

El resultado: el manifiesto graba `Model: "modelo-nuevo"` (`ingest.go:280`) mientras los vectores
en Qdrant son del modelo viejo. El pipeline reporta `Updated: N, Embed: 0, Reused: M` y el
usuario cree que reindexó.

### Por qué importa

El índice queda **mixto**: chunks viejos con el modelo anterior y chunks nuevos con el posterior,
en la misma colección, sin ninguna marca que los distinga. Las similitudes pasan a ser
significativamente peores y no hay forma de saber qué chunks son de qué modelo salvo por
inspección.

Es peor de lo que parece porque la dims sí la verifica `EnsureCollection`
(`store/qdrant/store.go:88`): si el modelo nuevo tiene otra dimensión, el error es explícito y
el usuario tiene que usar otra colección. Pero **dos modelos con la misma dimensión** (por
ejemplo `qwen3-embed-0.6b` y `e5-base`, ambas 1024) pasan el chequeo de dims y producen un
índice corrupto en silencio.

El único camino que funciona hoy es `--full` (que desactiva el reuso por `opts.Full`).

### Cómo se verifica

`TestModelChangeReEmbedsChunksWithTheNewModel` (`ingest_pipeline_test.go`):

1. Indexar con el modelo `model-a`.
2. Reindexar con el modelo `model-b`, mismo contenido.
3. El test verifica que el embedder **volvió a ser llamado**, que `Embed > 0` y `Reused == 0`, que
   cada vector guardado en el store es del modelo nuevo (el embedder marca cada vector con un
   tag) y que el manifiesto dice `Model: "model-b"`.

`TestFullRunReEmbedsWithTheNewModel` documenta que `--full` también re-embebe.

### Qué se espera

El reuso por chunk tiene que exigir que el modelo coincida:

```go
sameModel := prev.Model == opts.Model
...
if previous[c.ID] && !opts.Full && sameModel {
```

Con eso, un cambio de modelo re-embebe los chunks cuyo id coincide (que es el caso normal: el
contenido no cambió) y el manifiesto deja de mentir. Alternativa más fuerte: incluir el modelo
en el id del chunk (`rel#model#hash#occurrence`), que además obliga a re-embeer y evita que dos
modelos compartan puntos.

### El arreglo (aplicado)

`ingest.go:213-220` ahora calcula `sameModel := prev.Model == opts.Model` y lo exige para
reusar un chunk. Con `!known` (`prev` es el valor cero) `prev.Model == ""`, así que `sameModel`
da false y se re-embebe todo: que es lo correcto. Un cambio de modelo re-embebe todos los
chunks del archivo; los ids siguen siendo los mismos (dependen del contenido), así que el
upsert sobrescribe los vectores viejos y no quedan huérfanos.

---

## BUG-7 — Vaciar un archivo deja sus chunks huérfanos en el índice

**Severidad:** MEDIUM
**Estado:** ✅ **arreglado** — `0a5cbfb` `fix(ingest): borrar los chunks de un archivo que quedo vacio`.
**Dónde:** `internal/ingest/ingest.go:189-195` (camino de "documento sin chunks")

### Qué se rompe

Cuando el splitter no devuelve ningún chunk (el archivo quedó vacío, o es un frontmatter sin
cuerpo), el pipeline toma un atajo:

```go
// ingest.go:189
chunksList := splitter.Split(doc)
if len(chunksList) == 0 {
    if !opts.DryRun {
        _ = man.Put(manifest.FileState{Rel: file.Rel, Hash: hash, MTime: file.MTime, Size: file.Size, Model: opts.Model, Indexed: time.Now().UTC()})
    }
    return "skipped", 0, 0, 0, nil
}
```

Ese `man.Put` graba el estado **sin `Chunks`**: la lista de chunks previos se pierde. Y como el
retorno es temprano, **nunca se llega al cálculo de `stale`** (`ingest.go:202-208`) ni al
`DeleteByIDs` (`ingest.go:266`).

Resultado: los puntos del contenido anterior **siguen en Qdrant** y el manifiesto ya no los
conoce. Son huérfanos: el prune tampoco los puede borrar (sólo borra por `file_hash` de archivos
que desaparecieron del disco, y este archivo sigue ahí).

### Por qué importa

Contenido fantasma: el texto que el usuario borró sigue siendo buscable y encontrado. Y es
irrecuperable de forma automática, porque ni el store ni el manifiesto tienen ya el registro de
qué puntos eran.

Es un caso real: vaciar una nota, vaciar un archivo generado, o un `.md` que sólo tiene
frontmatter.

### Cómo se verifica

`TestEmptyingAFileLeavesOrphanPoints` (`ingest_pipeline_test.go`):

1. Indexar el fixture (5 chunks en el store).
2. Vaciar `a.md` en disco.
3. Reindexar: el manifiesto de `a.md` queda con `Chunks` vacío, pero **el store conserva los
   5 puntos** y `stats.Skipped` los cuenta como "sin cambios".

Nota: el test también documenta que un archivo vaciado se reporta como **`skipped`**, no como
`updated`. El usuario ve "sin cambios" cuando en realidad perdió su contenido del índice.

### Qué se espera

El camino de "documento sin chunks" tiene que **borrar los chunks previos** antes de grabar el
estado vacío: calcular `stale` a partir de `prev.Chunks` y llamar a `DeleteByIDs`. Con eso el
archivo queda sin puntos y el manifiesto sin chunks, que es coherente.

De paso, la acción devuelta debería ser `"updated"` (o una acción nueva tipo `"emptied"`), no
`"skipped"`: `skipped` miente sobre lo que pasó.

---

## BUG-8 — El prune borra antes de que el upsert termine para archivos con el mismo hash

**Severidad:** MEDIUM
**Estado:** ✅ **arreglado** — commit `1db5017` `fix(ingest): la corrida fallida no deja puntos sin rastrear (BUG-8)`
**Dónde:** `internal/ingest/ingest.go:322-343` (`prune`) y `ingest.go:265-269` (`DeleteByIDs`)

### Qué se rompe

El orden de operaciones dentro de un archivo es correcto y está protegido por un test
(`TestFullReindexKeepsPointsWhenEmbeddingFails`): **upsert primero, delete después**. Si el embed
falla, el archivo conserva sus puntos.

Pero el **prune** no participa de esa garantía. Corre al final de la corrida
(`ingest.go:137`), después de todos los archivos, y borra por `file_hash` (BUG-5). Si el prune
borra los puntos de un archivo y el upsert de ese mismo archivo **falló** (por ejemplo, Qdrant
caído a mitad de la corrida), el archivo queda sin nada: el prune ya lo limpió y el upsert no
llegó a escribirlo.

Consecuencia práctica: **una corrida fallida deja el índice en peor estado que antes**. El
manifiesto sigue diciendo que el archivo está indexado, así que la próxima corrida lo saltea por
`mtime+size` y el contenido no vuelve nunca.

### Por qué importa

Es la diferencia entre "una corrida falló, se reintenta" y "el contenido se perdió". Con el
manifiesto desactualizado, el skip por `mtime+size` (`ingest.go:162`) impide la recuperación
automática. Hay que tocar el archivo o correr `--full`.

### Cómo se verifica

`TestAFailedUpsertLeavesNoUntrackedPoints` (`ingest_prune_test.go`):

1. Se indexa el fixture: `a.md` tiene puntos y una entrada en el manifiesto.
2. El contenido de `a.md` cambia entero y la corrida usa `BatchSize: 1`, así que cada chunk es
   un lote.
3. El store falla el **segundo** lote (`stubStore.failUpsertAfter`): el primero ya escribió.
4. El test verifica que el store quedó **igual que antes**: ningún punto del texto nuevo, los
   mismos puntos de `a.md` que había, y el manifiesto con el hash viejo.

`TestPruneOfALegacyEntryDoesNotTakeThePointsOfASibling` (`ingest_prune_test.go`) cubre el otro
lado: una entrada del manifiesto **sin ids de chunk** (de una versión vieja) no puede borrarse por
id, así que el prune cae a `DeleteByPayload`. El test verifica que esa entrada se borra **por
`path`** y que el hermano con el **mismo contenido** conserva sus puntos.

### Qué se espera

El prune debería **no borrar** los archivos que fallaron en esta corrida. `Run` ya tiene la
información: `stats.Errors` lista los archivos que fallaron. La corrección natural es pasarle a
`prune` el conjunto de archivos con error y saltárselos, o borrar el `file_hash` del manifiesto
de los que fallaron para que la próxima corrida los reindexe.

Alternativa más simple y más robusta: que `man.Put` no se ejecute para un archivo cuyo upsert
falló (ya es el caso: el error sale antes del `Put`, `ingest.go:257-259`), y que el prune sólo
borre entradas del manifiesto que **no** están en `present` **y** cuyo `file_hash` no fue escrito
en esta corrida. Como el `Put` no se ejecutó, la entrada vieja sigue en el manifiesto con el
hash viejo — y el prune la borraría igual. Por eso hace falta la lista explícita de errores.

### El arreglo (aplicado)

Dos.defectos distintos, ambos con test:

**1. El prune de una entrada vieja borraba por hash de contenido.** El prune borra por id de
chunk; una entrada escrita antes de que el manifiesto guardara los ids no tiene ids, así que
caía a `DeleteByPayload` por **`file_hash`**. El hash es el del *contenido*: dos archivos con el
mismo contenido lo comparten, así que podar uno se llevaba los puntos del otro. Ahora cae a
`DeleteByPayload` por **`path`**, que es único por archivo. (El `path` ya está indexado como
keyword en `internal/store/qdrant`.)

**2. Un upsert que falla a mitad dejaba puntos que nadie podía borrar.** El upsert va por lotes:
si el segundo falla, el primero ya escribió puntos. Esos ids no están en ninguna entrada del
manifiesto (el `Put` no se ejecutó), así que el prune — que borra por los ids del manifiesto —
nunca los alcanza: el contenido de un archivo sobreviviría al archivo. `rollbackUntracked` los
borra al detectar el fallo del upsert y deja el store como estaba.

Lo que **no** cambia: `Run` sigue acumulando los errores por archivo y sigue con los demás. Una
corrida con 500 archivos buenos y 1 malo es un buen día. Lo que se arregla es que el archivo
malo no deja basura: ni puntos sin rastrear, ni un hermano sin puntos.

Efecto colateral: un upsert fallido cuesta un `DeleteByIDs` extra.

---

## BUG-9 — `resources.batch` no controla el tamaño del lote de upsert

**Severidad:** LOW
**Estado:** ✅ **arreglado** — commit `196cadc` `feat(config): el lote del upsert sale de la
config`. La clave nueva es `index.upsert_batch`.
**Dónde:** `internal/config/config.go` (`Index.UpsertBatch`), `cmd/argosctl/cmd_config.go`
(`getKey`/`setKey`) y `cmd/argosctl/cmd_index.go` (el `BatchSize` de `ingest.Options`)

### Qué se rompe

Había **tres** números distintos para "tamaño de lote" y ninguno era el que el usuario creía:

| número | valor | de dónde sale |
|---|---|---|
| `Options.BatchSize` por defecto | **128** | `ingest.go:95-97` (cuando es `<= 0`) |
| `Options.BatchSize` que mandaba `argosctl index` | **64** | `cmd/argosctl/cmd_index.go`, hardcodeado |
| `cfg.Resources.Batch` | **1** (default de la config) | `internal/config/config.go` |

`cfg.Resources.Batch` **no** se pasaba a `ingest.Options.BatchSize`: se pasaba al **embedder**
(`ORTOptions.BatchSize`). El `BatchSize: 64` de la llamada a `ingest.RunWalk` era un literal.

### Por qué importa

`argosctl config set resources.batch 32` no cambiaba nada en el indexado. El usuario ajustaba un
knob documentado y no pasaba nada — y si lo que quería era bajar el consumo de RAM, no lo logró.

La consecuencia práctica es la RAM: el pico de memoria del indexado es el lote de upsert
(los vectores de todos los chunks del archivo se materializan juntos antes de convertirse en
puntos, `ingest.go:264-295`). Con el lote hardcodeado en 64 y un archivo grande, el pico sube
sin que el usuario pueda bajarlo.

### Cómo se verifica

`TestUpsertBatchesWaitsOnlyOnTheLastBatch` y `TestRunSplitsUpsertsInBatches`
(`ingest_pipeline_test.go`) fijan el comportamiento del lote (`Options.BatchSize` sí se respeta
dentro del paquete). El cableado desde la config lo fijan los tests de `internal/config`
(`TestDefaultUpsertBatchIsSixtyFour`, `TestUpsertBatchOrDefaultFallsBackToTheDefault`) y los de
`cmd/argosctl` (`TestGetKeyReadsEveryDocumentedKey`, `TestSetKeyWritesEveryDocumentedKey`).

### Qué se esperaba

`cmd/argosctl` debería pasar un valor que venga de la config, en vez de un `64` hardcodeado. El
default interno de 128 debería bajar a algo más conservador, o al menos quedar documentado como
"el lote por defecto cuando no se dice nada".

### El arreglo (aplicado)

Se eligió la **Opción A** de la propuesta: un knob nuevo y explícito para el upsert, separado
del del embedder. `resources.batch` es el lote del **embedder** (por defecto `1`, conservative:
una llamada por vez al modelo). El lote del **upsert** es otra cosa: son puntos que ya están en
memoria, y un lote grande ahí sólo sube el pico de RAM (~1600 MB con 1024 dims, ver `README.md`
§RAM). Mezclarlos en un knob hace que el usuario baje la RAM sin poder y mueva el embedder sin
querer.

La clave vive en la sección `index`, no en `resources`: el lote del upsert describe **cómo se
escribe el índice**, que es lo que hace la sección `index`, y no el consumo de la máquina, que es
lo que hace `resources`.

1. `internal/config/config.go`: `Index.UpsertBatch int` con `yaml:"upsert_batch"`, default
   **64** en `Default()` (`DefaultUpsertBatch`), `Validate()` rechaza los negativos (el `0` es
   legal y significa "el default"), y `Index.UpsertBatchOrDefault()` resuelve el `0`.
2. `cmd/argosctl/cmd_config.go`: `index.upsert_batch` en el `switch` de `set` (entero > 0: un
   lote de cero no escribe nunca un punto) y en el de `get`.
3. `cmd/argosctl/cmd_index.go`: el `BatchSize` de `ingest.Options` pasa a ser
   `cfg.Index.UpsertBatchOrDefault()`.

El **default no cambia**: 64 antes hardcodeado, 64 ahora en la config. Lo que cambia es que
ahora el usuario lo puede mover: `argosctl config set index.upsert_batch 32`.

**Lo que NO cambia:** el `BatchSize` del embedder sigue siendo `cfg.Resources.Batch`, el default
interno de `Options.BatchSize` en `internal/ingest` sigue siendo 128 (sólo aparece si un
llamador no pasa nada) y `resources.batch` sigue significando "lote del embedder".

---

## BUG-10 — Un error de `manifest.Put` deja el archivo indexado sin estado

**Severidad:** LOW
**Estado:** ✅ **arreglado** — commit `44cc074` `fix(ingest): un error del manifiesto no deja puntos sin estado (BUG-10)`
**Dónde:** `internal/ingest/ingest.go:311-321` (el `man.Put` del archivo)

### Qué se rompe

El `man.Put` es la última operación del archivo. Si falla (disco lleno, bbolt bloqueado), el
código devuelve error — pero **los puntos ya están en Qdrant**. El manifiesto no registra el
archivo, así que la próxima corrida lo trata como nuevo: re-embebe todo y hace upsert de los
mismos ids. Sobrescribir es idempotente, así que el resultado final es correcto.

El caso malo es el intermedio: si la corrida se corta antes del `Put` de un archivo y ese
archivo **ya había cambiado** (o sea, hay chunks stale), los puntos viejos siguen en el store
y los nuevos nunca se escribieron. El archivo queda con contenido viejo en el índice y con
contenido nuevo en disco, y el manifiesto tampoco ayuda (no tiene la entrada).

### Por qué importa

Es una ventana de inconsistencia pequeña pero real: entre el upsert y el `Put` el store y el
manifiesto no coinciden. Con `--full` sobre un vault grande, la ventana es de minutos.

No es HIGH porque la siguiente corrida **se recupera**: el archivo no está en el manifiesto, así
que se reindexa completo. Sólo queda inconsistente si la corrida siguiente también falla a
mitad.

### Cómo se verifica

`TestManifestPutErrorIsRecordedPerFile` (`ingest_pipeline_test.go`): el embedder cierra el
manifiesto a mitad de camino; el `Put` falla, el error se registra y el `prune` posterior también
falla porque el manifiesto está cerrado.

`TestAManifestPutErrorLeavesNoUntrackedPoints` (`ingest_pipeline_test.go`) verifica el estado del
store: el manifiesto se cae justo después del upsert, así que el `Put` que viene después falla. El
test comprueba que **el store quedó vacío** (los puntos que se escribieron se revirtieron) y que
el manifiesto **no** dice que el archivo esté indexado.

### Qué se espera

Ninguna corrección urgente. Si se quiere robustez: escribir el estado del manifiesto **antes**
del upsert (con los chunks deseados) y borrarlo si el upsert falla. Así el manifiesto nunca
declara algo que no está en el store. Es el mismo patrón que usa el prune
(`DeleteByPayload` primero, `man.Delete` después).

### El arreglo (aplicado)

Se eligió la otra mitad de la alternativa: en vez de escribir el manifiesto antes, **se revierte
el upsert cuando el manifiesto falla**. `rollbackUntracked` (el mismo helper de BUG-8) borra los
puntos que se escribieron y que ninguna entrada del manifiesto conoce.

Por qué esta y no la otra:

- **Escribir el manifiesto antes rompe el orden que el módulo promete.** El README garantiza que
  "el upsert va antes que el delete": si el embed falla, el archivo conserva sus puntos. Si el
  manifiesto se escribiera primero y el upsert fallara, el manifiesto declararía chunks que
  nunca llegaron al store — y el prune los borraría en la corrida siguiente como si fueran
  basura, dejando el archivo sin nada. El fallo pasa de "queda de más" a "queda de menos".
- **Revertir es local y no cambia el contrato.** `man.Put` sigue siendo la última operación del
  archivo y el manifiesto sigue siendo la memoria del indexador entre corridas.

Lo que cambia: un `Put` fallido ahora cuesta un `DeleteByIDs` extra y el archivo **no** queda
indexado sin estado — la próxima corrida lo indexa desde cero, como si nunca hubiera pasado.

Efecto colateral aceptado: si el rollback también falla (Qdrant caído mientras se guarda el
manifiesto), el error se reporta con los dos: `put: ... (rollback: ...)`. El archivo puede
quedar indexado sin estado, que es la situación que este bug arregla — pero ahora **se dice** en
el error.

---

## BUG-11 — La corrida no es transaccional: el prune no sabe qué falló

**Severidad:** LOW
**Estado:** ✅ **arreglado** — commit `d0428b5` `fix(ingest): una corrida fallida no deja puntos
sin rastrear (BUG-11)`.
**Dónde:** `internal/ingest/ingest.go:116-120` y `ingest.go:322-343`

### Qué se rompe

`Run` acumula los errores por archivo en `stats.Errors` y sigue. Es lo correcto para la
disponibilidad: 500 archivos buenos y 1 malo es un buen día.

Pero el estado que queda después no distingue "falló" de "no existía". El prune corre igual y
borra del store todo lo que el manifiesto diga y no esté en `present`. Un archivo que falló al
embeddearse **sigue en `present`** (el walk lo encontró), así que el prune no lo toca — pero un
archivo que falló *y* además estaba en el manifiesto viejo, con su `file_hash` compartido con
otro archivo, es exactamente el caso de BUG-5 duplicado.

La observación de fondo: `stats.Errors` es la única fuente de verdad sobre qué falló, y esa
información no se usa para proteger el store.

### Por qué importa

Es la causa raíz de BUG-8. Documentado aparte porque el arreglo (pasarle los errores al prune)
es un cambio en la interfaz interna de `prune`, no un parche de una línea.

### Cómo se verifica

`TestAFailedStaleDeleteLeavesNoUntrackedPoints` (`ingest_prune_test.go`): el borrado de los
chunks stale falla **después** de que el upsert ya escribió los puntos nuevos. Esos ids no
están en ninguna entrada del manifiesto, así que el prune no los puede borrar nunca.

El test verifica que **el store quedó como estaba**: ningún punto con el texto nuevo quedó
suelto, el número de puntos de `a.md` es el de antes de la corrida y el manifiesto sigue con
el hash anterior (la próxima corrida lo reindexa).

### Qué se espera

`prune` debería recibir el conjunto de archivos que fallaron y saltárselos, o `Run` debería
dejar el manifiesto de esos archivos marcado para reindexar.

### El arreglo (aplicado)

Ninguna de las dos alternativas: **el prune no necesita saber qué falló** si el store nunca
queda con puntos que el manifiesto no conoce. La garantía se aplica en el punto donde se
decide, no en el prune.

`indexFile` tiene tres momentos en los que puede fallar **después** de haber escrito algo:

| momento | qué queda en el store | arreglo |
|---|---|---|
| el upsert falla a mitad | los lotes que entraron | `rollbackUntracked` (BUG-8) |
| el `manifest.Put` falla | los puntos nuevos, sin entrada que los conozca | `rollbackUntracked` (BUG-10) |
| el borrado de chunks stale falla | los puntos nuevos, sin entrada que los conozca | **`rollbackUntracked` (este)** |

El tercero era el que faltaba: el upsert ya había escrito los puntos nuevos y el borrado de
los stale falla después. El archivo queda con contenido nuevo en el índice y con el manifiesto
sin su entrada — y como el prune borra por los ids del manifiesto, esos puntos son
inborables. El contenido del archivo sobrevive al archivo.

Ahora las tres ramas llaman al mismo `rollbackUntracked`, que borra los ids que ninguna entrada
del manifiesto conoce y deja los que sí (los de la versión anterior del archivo, que el
manifiesto todavía describe).

Lo que **no** cambia: `Run` sigue acumulando los errores por archivo y sigue con los demás.
Una corrida con 500 archivos buenos y 1 malo es un buen día. Lo que se arregla es que el
archivo malo no deja basura.

Efecto colateral: un borrado fallido cuesta un `DeleteByIDs` extra.

---

## BUG-12 — El prune borra los archivos que no están en la lista que recibió `Run`

**Severidad:** HIGH
**Estado:** ✅ **arreglado** — commit `d0bb481` `fix(ingest): no podar cuando la lista de
entrada es parcial`. `Options.Partial` + prune salteado
cuando la lista no es el corpus entero.
**Dónde:** `internal/ingest/ingest.go:110-112` (`present`) y `internal/ingest/ingest.go:343-346`
(`prune`)

### Qué se rompe

`prune` decide qué borrar comparando el manifiesto contra `present`, y `present` es **la lista
que le pasó el llamador**, no el disco:

```go
// ingest.go:110-112
present := make(map[string]bool, len(files))
for i, file := range files {
    present[file.Rel] = true
```

```go
// ingest.go:343-346
for _, st := range all {
    if present[st.Rel] {
        continue
    }
    // ... borra los puntos de st y la entrada del manifiesto
```

Todo lo que el manifiesto registra y **no** viene en `files` se borra del store y del manifiesto.
El comentario de `prune` dice "removes points of files that no longer exist on disk", pero eso
sólo es cierto si la lista es la lista completa.

El CLI rompe esa precondición de tres formas (`cmd/argosctl/main.go`):

- `--path <archivo o carpeta>` → `filterByPath` recorta la lista (`main.go:1346-1350`).
- `--limit N` → `files = files[:*limit]` recorta la lista (`main.go:1352-1354`).
- `--include` / `--exclude` / `--exclude-dir` cambian los filtros del `vault.Walk`, así que la
  lista deja de contener archivos que sí están en disco.

### Por qué importa

**Se borra contenido que está en disco.** `argosctl index --path learning/projects` sobre un
vault indexado completo deja el índice con **sólo** `learning/projects`: todo lo demás se borra
del store y del manifiesto. Y como el manifiesto también se limpia, la próxima corrida completa
no sabe que esos archivos existían: los reindexa desde cero (re-embebe todo) o, si el prune ya
borró sus entradas, los pierde del índice hasta que se reindexen.

El caso peor es una lista vacía: `--limit 0` no, pero un filtro que no deja pasar ningún archivo
(`--include .xyz` en un vault de Markdown) deja `files` vacío, y el prune **borra el índice
entero**: todos los puntos y todas las entradas del manifiesto.

Es la misma clase de bug que BUG-5 (arreglado): el prune usaba la identidad equivocada del
archivo. BUG-5 usaba el **hash del contenido**; BUG-12 usa la **lista de entrada** en vez del
**disco**. Los dos hacen que el prune borre lo que no debe.

### Cómo se reproducía

`TestPruneDeletesFilesMissingFromTheList` (`ingest_regresion_test.go`):

1. Fixture con `a.md` y `sub/b.md`; la primera corrida indexa los dos.
2. Segunda corrida con **sólo** `a.md` en la lista (lo que hace `--path a.md`).
3. El prune borra los puntos de `sub/b.md` y su entrada del manifiesto: `stats.Removed == 1` y
   `b.md` se queda sin puntos, aunque `sub/b.md` **sigue en disco**.

`TestPruneWipesEverythingWhenTheListIsEmpty` (mismo archivo) documenta el extremo: con la lista
vacía, `stats.Removed == 2`, el store queda sin puntos y el manifiesto sin entradas.

### Qué se espera

El prune tiene que distinguir "no está en la lista" de "no está en el disco". Dos salidas
posibles:

- **`Options.Prune bool`** (o `Partial bool`): el prune sólo corre cuando la corrida cubre el
  vault entero. El CLI lo pone en `false` cuando hay `--path`, `--limit` o filtros distintos de
  los de la config.
- **El prune consulta el disco**: en vez de confiar en la lista, el indexador averigua si el
  archivo sigue existiendo (basta con un `os.Stat` por entrada del manifiesto). Es lo correcto,
  pero cuesta una syscall por archivo eliminado — que son pocos.

### El arreglo

Se eligió la primera salida, con el nombre `Partial`:

```go
// Partial marks a list that is not the whole corpus (--path, --limit or
// custom filters). The prune is skipped: anything absent from a partial
// list is still on disk.
Partial bool
```

- **Default `false`**: el prune completo no cambia de comportamiento. Quien no pide una corrida
  parcial obtiene la poda de siempre.
- En `Run`, el prune corre sólo cuando `!opts.Partial`.
- En `cmd/argosctl`, `Partial: true` cuando se usó `--path`, `--limit`, o cuando los filtros
  (`--include`, `--exclude`, `--exclude-dir`) difieren de los de la config. Un `--db` **no** es
  parcial: el manifiesto es por base, y la base entera es el corpus.

Lo que queda como contrato del llamador: `Run` no puede saber si la lista que recibió es el
corpus entero. `Partial` lo dice. Un llamador que recorta la lista y no pone `Partial` sigue
borrando del índice lo que le falta — por eso el flag es explícito y no se deduce.

### Cómo se verifica

`internal/ingest/ingest_partial_test.go`:

- `TestPruneKeepsTheFilesMissingFromTheList` — indexa `a.md` y `sub/b.md`, después corre con
  **sólo** `a.md` en la lista y `Partial: true` (lo que hace `--path a.md`). `sub/b.md`
  conserva sus puntos y su entrada del manifiesto, y `stats.Removed == 0`.
- `TestPruneKeepsTheIndexWhenTheListIsEmpty` — el extremo: una lista parcial vacía deja el
  store y el manifiesto como estaban.
- `TestCompleteIndexStillPrunesFilesThatLeftTheDisk` — `Partial: false` con la lista completa
  **sí** borra el archivo que ya no está en disco. El prune completo no se perdió.

Los dos tests que documentaban el bug (`TestPruneDeletesFilesMissingFromTheList` y
`TestPruneWipesEverythingWhenTheListIsEmpty`, en `ingest_regresion_test.go`) se invirtieron y
se movieron al archivo nuevo.

---

## BUG-13 — Un chunk reusado conserva el payload viejo: `tags`, `file_hash`, `mtime` y `chunk_index` quedan desfasados

**Severidad:** MEDIUM
**Estado:** ✅ **arreglado** — commit `5b9e8ac` `fix(ingest): el payload del chunk reusado se
reescribe entero`. La operación nueva es `SetPayload` en el store.
**Dónde:** `internal/ingest/ingest.go` (el reuso y `payloadFor`) y
`internal/store/qdrant/store.go` (`SetPayload`)

### Qué se rompe

El reuso por chunk es una optimización: si el id del chunk ya está en el manifiesto, no se
re-embebe **y no se re-escribe**. El punto sigue en Qdrant con el payload del momento en que se
escribió:

```go
// ingest.go, el reuso
for _, c := range chunksList {
    if previous[c.ID] && !opts.Full && sameModel {
        reused++
        continue          // <- el punto no se vuelve a escribir
    }
    toEmbed = append(toEmbed, c)
}
```

El id del chunk es `uuid5(rel#hash-de-texto#ocurrencia)` (`internal/chunk/chunk.go`): el
id depende del **texto del chunk**, no del archivo. Entonces hay cambios que **no cambian el
texto del chunk** y por lo tanto **no cambian su id**: el reuso los ignora, pero el payload
guarda datos que sí cambiaron.

El caso limpio: el **frontmatter**. `parse` saca el frontmatter del cuerpo
(`internal/parse/markdown.go`), así que los tags no están en el texto del chunk. Cambiar
`tags: [viejo]` por `tags: [nuevo]` deja los textos de los chunks **idénticos** → los ids
idénticos → los chunks se reusan → **el payload sigue diciendo `viejo`**.

Lo mismo pasa con:

- **`file_hash`**: el payload lleva el hash del contenido del archivo. Si el
  archivo cambió (aunque sea el frontmatter) y el chunk se reusó, el payload lleva el hash viejo
  mientras el manifiesto lleva el nuevo. Los dos no coinciden.
- **`mtime`**: el payload lleva el mtime viejo del archivo.
- **`chunk_index`**: si se inserta una sección **antes**, el texto de las
  secciones siguientes no cambia (el `prefix` es el breadcrumb de esa sección, no su posición) →
  sus ids no cambian → se reusan → pero su posición en el documento **sí** cambió. El
  `chunk_index` del payload queda desfasado en uno.

### Por qué importa

El índice **miente** sobre el contenido del vault, y las mentiras son consultables:

- `tags` es un campo indexado como keyword (`internal/store/qdrant/store.go`). Un filtro por
  tag (`argosctl search --filter tags=nuevo`) **no encuentra** el archivo: el punto todavía
  dice `viejo`. Y `--filter tags=viejo` **sí** lo encuentra, aunque el archivo ya no tenga ese
  tag.
- `file_hash`: el payload y el manifiesto **dejan de coincidir** para el mismo archivo — el
  manifiesto tiene el hash nuevo, el payload el viejo. Y si sólo cambiaron *algunos* chunks del
  archivo, en el store conviven puntos del mismo archivo con los dos hashes: los reusados con el
  viejo, los re-embebidos con el nuevo.
- `chunk_index` es lo que el servicio devuelve en cada resultado de búsqueda
  (`internal/service/engine.go`). Los resultados muestran la posición equivocada.

No es un caso raro: cambiar los tags de una nota es una de las edits más comunes del vault, y
es **exactamente** la que no se propaga al índice.

### Cómo se verifica

`TestReusedChunksGetTheNewPayload` (`ingest_payload_test.go`):

1. `a.md` con `tags: [viejo]` y un cuerpo que produce chunks.
2. Se indexa.
3. Se cambia **sólo** el frontmatter a `tags: [nuevo]`. El mtime se adelanta para que la puerta
   rápida no lo saltee (el caso interesante es el reuso por id, no la puerta rápida).
4. La corrida da `Embed: 0, Reused: N`: los chunks se reusan.
5. El test verifica que **ningún** punto sigue con `tags: ["viejo"]` ni con el `file_hash`
   viejo, mientras el manifiesto ya tiene el hash nuevo.

`TestReusedChunksGetTheNewChunkIndex` (mismo archivo) inserta una sección al principio y
verifica que el `chunk_index` máximo del payload es el nuevo (se reprogramó).

Antes del arreglo, esos dos tests afirmaban lo contrario (`TestReusedChunksKeepTheOldPayload` y
`TestReusedChunksKeepTheOldChunkIndex`): **se invirtieron**, no se borraron.

### Qué se espera

El reuso tiene que **reescribir el payload** aunque no re-embeba: el vector no cambia (es el
mismo texto, el mismo modelo), pero los metadatos sí. Opciones:

- **Upsert del punto reusado con el payload nuevo y el vector viejo.** El store no expone una
  forma de "actualizar sólo el payload", así que esto requiere una operación nueva en
  `store/qdrant`.
- **Cambiar la granularidad del id**: que el id dependa también de los metadatos que se
  guardan en el payload (tags, lang). Es más simple pero re-embebe cuando cambian los tags, que
  es justo lo que se quiere evitar.
- **Sacar del payload lo que depende del archivo** y dejarlo en otro lado (un punto por archivo
  con los metadatos), para que el payload del chunk sea sólo lo intrínseco al chunk.

### El arreglo (aplicado)

Se eligió la **Opción A** de la propuesta: una operación de payload en el store, y reescribir
el payload de los chunks reusados. Es la que respeta el diseño actual: el reuso existe para no
re-embebar, y el vector de un chunk reusado **no cambia** (mismo texto, mismo modelo). Lo único
que cambia son los metadatos, y los metadatos no viven en el vector.

El arreglo tiene tres pasos, en dos paquetes:

1. **`internal/store/qdrant`** — la operación nueva:

   ```go
   // SetPayload rewrites the payload of a point without touching its vector.
   func (s *Store) SetPayload(ctx context.Context, collection string, id string, payload map[string]any) error
   ```

   El cliente de Qdrant ya la trae: `client.OverwritePayload(ctx, &qdrant.SetPayloadPoints{...})`
   (`go-client@v1.20.1/qdrant/points.go`). Sin ella no hay forma de reescribir el payload
   de un punto sin re-embebar.

   Se usa el **overwrite** y no la mezcla: un tag que se saca del frontmatter tiene que
   desaparecer del índice, y con una mezcla seguiría pegado ahí. Por eso el payload que se
   manda es el **completo** (mismos campos que el de un punto nuevo), y no sólo la parte que
   cambió.

2. **`internal/ingest`** — exponerla en la interfaz `Store` y, en el reuso, reescribir el payload
   del chunk reusado.

   El payload del chunk tiene dos mitades — la **intrínseca** (`heading`, `chunk_index`,
   `content_hash`, `tokens`, `text`) y la **del archivo** (`path`, `dirs`, `file_hash`, `mtime`,
   `tags`, `lang`). La del archivo es la que cambia; la intrínseca, no. El `chunk_index` es la
   excepción: si se inserta una sección antes, la posición de las siguientes cambia aunque su
   texto no.

   Como el payload que se manda es el completo, el `chunk_index` va en el mismo `SetPayload` y
   no hace falta una operación aparte.

3. **`internal/ingest`** — la operación va **después** del upsert de los chunks nuevos y antes
   del borrado de los stale. El upsert primero es el invariante del módulo (si el embed falla, el
   archivo conserva sus puntos); la reescritura del payload va en el medio porque el
   `chunk_index` del chunk reusado depende de cuántos chunks hay antes que él.

   Si la reescritura falla, se revierten los puntos nuevos (`rollbackUntracked`), igual que
   después de un upsert o de un `manifest.Put` fallidos: son puntos que ninguna entrada del
   manifiesto nombra y el prune no los puede borrar nunca.

**Lo que NO cambia:** el vector del chunk reusado (mismo texto, mismo modelo), los ids de los
chunks, el contrato de `Run` ni de `Options`, y el payload de los chunks nuevos (sigue siendo el
mismo). `created` y `updated` del frontmatter, que también se tiraban, ahora viajan en el
payload de todos los puntos.

**El costo:** un `SetPayload` por chunk reusado. Sólo afecta a los archivos que cambiaron, y es
el precio de que el índice no mienta sobre los metadatos.

**Por qué no la Opción B** (que el id dependa de los metadatos): re-embebería el archivo entero
cuando cambian los tags — exactamente lo que el reuso por chunk evita — y dejaría ids viejos en
el manifiesto.

**Por qué no la Opción C** (sacar los metadatos del payload del chunk y ponerlos en un punto
por archivo): es un **cambio de contrato**: `internal/service` lee `chunk_index` del payload y
los filtros por `tags` dejarían de funcionar contra los chunks. Toca `internal/service` y el
índice de payload de Qdrant.

---

## BUG-14 — La ruta de "archivo vacío" se come el error del `manifest.Put`

**Severidad:** MEDIUM
**Estado:** ✅ **arreglado** — commit `6d45c75` `fix(ingest): la ruta de archivo vacío reporta el error del manifiesto`
**Dónde:** `internal/ingest/ingest.go:215` (la ruta de "documento sin chunks")

### Qué se rompe

El camino de "documento sin chunks" borra los puntos viejos y después graba el estado, pero el
error del `Put` se descarta:

```go
// ingest.go:194-205
if len(prev.Chunks) > 0 {
    ids := ...
    if err := store.DeleteByIDs(ctx, opts.Collection, ids); err != nil {
        return "", 0, 0, 0, err
    }
}
_ = man.Put(manifest.FileState{Rel: file.Rel, Hash: hash, ...})   // <- el error se descarta
```

El `_ =` es la diferencia con **todas** las demás escrituras del manifiesto del módulo, que
devuelven el error (línea 299-301). El arreglo de BUG-7 (`0a5cbfb`) añadió el `DeleteByIDs` con
el error bien manejado, pero dejó el `Put` sin manejar.

### Por qué importa

Si el `Put` falla (disco lleno, bbolt bloqueado), el estado queda **a medias** y el sistema no
lo sabe:

- Los puntos del store **ya se borraron** (el `DeleteByIDs` corrió antes).
- El manifiesto **conserva la entrada vieja**, con la lista de chunks que ya no existen.

El archivo queda sin puntos en el índice pero el manifiesto dice que tiene N chunks. En la
corrida siguiente, el prune va a intentar borrar esos N ids (que no existen: no rompe) pero
también va a **no borrarlo del manifiesto** si la entrada se considera "presente"... y el
archivo va a seguir apareciendo como indexado cuando no lo está.

Peor: el error **no aparece en `stats.Errors`**. El `Run` devuelve `nil` y la corrida se reporta
exitosa. Un disco lleno o un bbolt trabado pasan desapercibidos, y el índice queda
inconsistente sin que nadie lo note.

### Cómo se verifica

`TestEmptyFileReportsTheManifestPutError` (`ingest_regresion_test.go`):

1. `a.md` con contenido → indexado → 5 puntos y una entrada con 5 chunks en el manifiesto.
2. Se vacía el archivo.
3. El store cierra el manifiesto en el momento del `DeleteByIDs` (`stubStore.onDeleteByIDs`), así
   que el `Put` que viene después falla.
4. El test verifica que `stats.Errors` **lista `a.md`** (el error ya no se traga) y que la entrada
   del manifiesto **sigue con los 5 chunks viejos**, mientras los puntos ya no están en el store.

### Qué se espera

El mismo manejo que el resto del módulo: `man.Put` devuelve el error y `indexFile` lo propaga
como error por archivo.

```go
if err := man.Put(manifest.FileState{...}); err != nil {
    return "", 0, 0, 0, err
}
```

Ojo con el orden: si el `Put` falla **después** del `DeleteByIDs`, los puntos ya se borraron.
El arreglo mínimo (propagar el error) deja el store y el manifiesto desincronizados igual, pero
al menos **lo dice**. El arreglo completo es escribir el estado del manifiesto **antes** de
borrar los puntos y revertirlo si el borrado falla.

### El arreglo (aplicado)

El `_ =` desapareció: la ruta de "documento sin chunks" propaga el error del `Put` como error por
archivo, igual que la ruta normal. `Run` lo mete en `stats.Errors` y sigue con el archivo
siguiente, así que la corrida ya no se reporta exitosa con el manifiesto roto.

Lo que queda (es BUG-10, no este bug): el `DeleteByIDs` ya corrió, así que el store y el
manifiesto pueden quedar desincronizados. La próxima corrida lo arregla sola: el archivo se
reprocesa, `prev.Chunks` sigue listando los ids que ya no existen, el `DeleteByIDs` vuelve a
correr (no-op) y el `Put` reescribe la entrada vacía.

---

## BUG-15 — Vaciar un archivo se reporta como "sin cambios"

**Severidad:** LOW
**Estado:** ✅ **arreglado** — commit `3b48d88` `fix(ingest): vaciar un archivo se reporta como updated (BUG-15)`
**Dónde:** `internal/ingest/ingest.go:201-227` (la ruta de "documento sin chunks")

### Qué se rompe

La ruta de "documento sin chunks" devuelve `"skipped"`:

```go
// ingest.go:205
return "skipped", 0, 0, 0, nil
```

`Run` cuenta `"skipped"` en `stats.Skipped` y emite un `Event` con `Action: "skipped"`
(`ingest.go:124-134`). Pero el archivo **cambió**: sus puntos se borraron del store.

El `stats.Skipped` mezcla dos cosas que no son lo mismo: "no cambió" (el caso normal) y "cambió
y quedó vacío" (este caso). El usuario ve "sin cambios" donde en realidad perdió contenido del
índice.

Es la observación que ya estaba anotada en BUG-7 ("De paso, la acción devuelta debería ser
'updated'"). El arreglo de BUG-7 (`0a5cbfb`) arregló el borrado de los huérfanos pero **no**
corrigió la acción, así que la nota sigue en pie.

### Por qué importa

El reporte de la corrida es la señal que el usuario usa para saber si el índice está al día.
Un "sin cambios" que en realidad borró contenido es peor que un error: el usuario no va a
mirar.

### Cómo se verifica

`TestEmptiedFileIsReportedAsUpdated` (`ingest_regresion_test.go`): se indexa `a.md`, se vacía, se
reindexa. La corrida da `Updated: 1, Skipped: 0` y el store queda sin puntos. El test afirma que
el archivo vaciado **no** se reporta como "sin cambios".

`TestEmptyingAFileDeletesItsPoints` (`ingest_pipeline_test.go`) afirmaba lo contrario
(`Skipped: 2`): su aserción se **invirtió** a `Updated: 1, Skipped: 1` — el fixture tiene dos
archivos y el que no cambió sigue siendo `skipped`.

### Qué se espera

Devolver `"updated"` (o una acción nueva, `"emptied"`), que `Run` cuente aparte:

```go
return "updated", 0, 0, 0, nil
```

Y en `Run`, separar el conteo: `stats.Skipped` para los que no cambiaron, `stats.Updated` (o un
`stats.Emptied`) para los que quedaron vacíos.

### El arreglo (aplicado)

La ruta de "documento sin chunks" calcula la acción **antes** de devolver:

```go
action := "skipped"
if len(prev.Chunks) > 0 {
    action = "updated"
}
```

`prev.Chunks` es el discriminante correcto: si el archivo tenía chunks, sus puntos acaban de
borrarse y el índice cambió → `"updated"`. Si nunca tuvo chunks (un `.docx` vacío, un frontmatter
sin cuerpo), no se borró nada y el archivo sigue igual → `"skipped"`.

Se reutiliza la acción `"updated"`, que ya existe en el contrato de `Event.Action` y en el
conteo de `Stats`: no hace falta una acción nueva ni un `Stats.Emptied`, así que **la API
pública no cambia**. Un archivo vaciado ahora cuenta en `stats.Updated`, que es lo que el
usuario lee para saber si el índice está al día.

---

## BUG-16 — La puerta rápida se come un cambio de contenido si el mtime y el tamaño no cambian

**Severidad:** MEDIUM
**Estado:** ✅ **arreglado** — commit `cbada73` `fix(ingest): el hash del contenido es el único criterio de skip (BUG-16)`
**Dónde:** `internal/ingest/ingest.go:167-180` (el chequeo de skip de `indexFile`)

### Qué se rompe

La puerta rápida compara **mtime y tamaño** y, si coinciden, saltea el archivo sin leerlo:

```go
// ingest.go:162-165
if !opts.Full && known && prev.Model == opts.Model &&
    prev.MTime == file.MTime && prev.Size == file.Size {
    return "skipped", 0, 0, 0, nil
}
```

El `mtime` que se guarda es **en segundos** (`internal/vault/vault.go:198`:
`info.ModTime().Unix()`), y el tamaño es en bytes. La combinación (mtime, tamaño) **no**
determina el contenido: dos contenidos distintos pueden tener el mismo tamaño, y el mtime
puede volver al valor anterior.

El caso real: **`rsync -a`, `cp -p` y `tar -x` restauran el mtime** (`git checkout` no: pone
la hora actual). Un archivo
cuyo contenido cambió pero cuyo mtime fue restaurado al valor que tenía al indexarse, y cuyo
tamaño quedó igual, se saltea para siempre: el índice conserva el texto viejo y el manifiesto
dice que el archivo está al día.

Hay un caso más común y más sutil: **el mtime tiene resolución de un segundo**. Un archivo
editado y re-indexado dentro del mismo segundo, con el mismo tamaño final (un typo de una
letra), tiene el mismo `mtime` en segundos y el mismo tamaño → se saltea.

El README (§2, "La regla de skip") describe la puerta rápida como "una optimización: un
archivo intacto no se vuelve a leer ni a hashear". El problema es que la optimización asume
una premisa que no está garantizada.

### Por qué importa

El índice queda con contenido obsoleto y **no hay forma de recuperarlo** por la vía normal: el
manifiesto dice que el archivo está al día, así que ni un `--full` corto ni una corrida más lo
detectan. Hay que tocar el archivo o forzar un `--full`.

Es la misma clase que el resto de los bugs de "el índice mintiendo": el pipeline cree que sabe
algo que no sabe.

### Cómo se verifica

`TestChangedFileIsReindexedEvenWithTheSameMTimeAndSize` (`ingest_regresion_test.go`):

1. `a.md` con un cuerpo de 266 bytes → indexado.
2. Se reescribe el contenido con **otro** texto del **mismo** tamaño y se le devuelve el mtime
   exacto que tenía al indexarse (`os.Chtimes`).
3. La corrida da `Updated: 1, Embed > 0`: el archivo se reindexa.
4. El test verifica que **ningún** punto del store lleva el texto **viejo** y que todos llevan el
   **nuevo**.

### Qué se espera

La puerta rápida tiene que usar una señal que sí cambie con el contenido. Opciones:

- **Guardar el mtime con resolución fina** (nanosegundos, `info.ModTime().UnixNano()`): elimina
  el caso del mismo segundo, pero **no** el de las herramientas que restauran el mtime.
- **Guardar el tamaño y el mtime, y verificar el hash cuando el archivo es "reciente"**: un
  archivo modificado en los últimos N segundos se hashea siempre. Costo acotado.
- **Dejar de usar la puerta rápida** y hashear siempre: es lo más simple y lo más caro (un
  `sha256` por archivo por corrida). Para 6737 archivos es el precio de correctness.

### El arreglo (aplicado)

Se eligió la tercera: **el hash del contenido es el único criterio de skip**. La puerta rápida
por `mtime+size` desapareció de `indexFile`.

El costo está medido sobre el vault real (16 237 archivos; 65 MB de Markdown y 1 GB de PDF):
leer y hashear todo el corpusindexable son **~1,8 s** por corrida. Contra eso, el índice ya no
puede mentir sobre el contenido del vault: un cambio con el mismo `mtime` y el mismo tamaño se
detecta siempre.

Lo que **no** cambió: `mtime` y `size` siguen en el manifiesto (`manifest.FileState`) y en el
payload. Ya no deciden el skip, pero son datos que el resto del sistema usa y que los tests
miran. El campo `MTime` del manifiesto quedó con la semántica que tenía (`internal/vault` lo
produce en segundos y `internal/ingest` lo copia tal cual): cambiarlo a nanosegundos sería un
arreglo **parcial** — mata el caso del mismo segundo pero no el de `rsync -a`/`cp -p`, que
restituyen el `mtime` completo. Como la regla dura era no tocar `internal/manifest` ni
`internal/vault`, la opción que arregla el bug entero sin tocar otros paquetes es la elegida.

Efecto colateral aceptado: un archivo **tocado** pero con el mismo contenido ahora se hashea
antes de descartarse. El resultado (`skipped`) es el mismo; sólo cambia el costo.

---

## Resumen

| id | severidad | archivo:línea | qué se rompe |
|---|---|---|---|
| BUG-5 | HIGH | `ingest.go:333` | ✅ arreglado: el prune borra por `file_hash`: dos archivos con contenido idéntico se pisan y uno desaparece del índice |
| BUG-6 | HIGH | `ingest.go:215` | ✅ arreglado: cambiar de modelo re-embebe los chunks (antes: el manifiesto declaraba el modelo nuevo, los vectores eran del viejo) |
| BUG-7 | MEDIUM | `ingest.go:189-195` | ✅ arreglado: vaciar un archivo deja sus chunks huérfanos: el manifiesto pierde la lista y nadie borra los puntos |
| BUG-8 | MEDIUM | `ingest.go:322-343` | ✅ arreglado: la corrida fallida dejaba puntos sin rastrear (el upsert a medias no se revertía) y el prune de una entrada vieja borraba por hash de contenido, llevándose los puntos del hermano con el mismo contenido |
| BUG-9 | LOW | `cmd/argosctl/cmd_index.go` | ✅ arreglado: el lote del upsert sale de la config (`index.upsert_batch`, default 64) — `argosctl index` ya no manda un `64` hardcodeado |
| BUG-10 | LOW | `ingest.go:311-321` | ✅ arreglado: un `manifest.Put` fallido dejaba el archivo indexado sin estado — los puntos no los podía borrar el prune nunca |
| BUG-11 | LOW | `ingest.go:116-120` | ✅ arreglado: la corrida no era transaccional — el borrado de chunks stale que fallaba dejaba los puntos nuevos sin entrada en el manifiesto (inborables por el prune) |
| BUG-12 | HIGH | `ingest.go:110-112`, `ingest.go:343-346` | ✅ arreglado (`d0bb481`): el prune borraba del store y del manifiesto todo archivo que no vino en la lista — `--path`, `--limit` o un filtro vacío dejaban el índice a medias o lo borraban entero |
| **BUG-13** | **MEDIUM** | `ingest.go` (el reuso y `payloadFor`) | ✅ **arreglado**: **un chunk reusado conservaba el payload viejo** — `tags`, `file_hash`, `mtime` y `chunk_index` quedaban desfasados; un cambio de frontmatter no llegaba al índice. Ahora el payload se reescribe entero (`SetPayload` en el store) |
| BUG-14 | MEDIUM | `ingest.go:215` | ✅ arreglado: la ruta de archivo vacío descarta el error del `manifest.Put` — el store y el manifiesto quedaban desincronizados y la corrida se reportaba exitosa |
| BUG-15 | LOW | `ingest.go:201-227` | ✅ arreglado: vaciar un archivo se reportaba como "skipped" — el usuario veía "sin cambios" cuando había perdido contenido del índice |
| **BUG-16** | **MEDIUM** | `ingest.go:167-180` | ✅ arreglado: la puerta rápida se comía un cambio de contenido si el mtime y el tamaño no cambiaban (`rsync -a`, `cp -p`, resolución de un segundo) — ahora decide sólo el hash |

### Nota sobre el alcance

BUG-6, BUG-7 y BUG-9 son **hallazgos nuevos** de la pasada anterior, no estaban en
`docs/phase1-bugs.md`. BUG-5 y BUG-8 son de la lista original. BUG-10 y BUG-11 son observaciones
menores, registradas porque el cambio de código que sugieren es el mismo.

**BUG-12 a BUG-16** son de la **revisión de regresión del 2026-11-19** (encargo `regresion.md`,
contexto cero: sin saber qué se había arreglado). Los cinco están **verificados** con tests que
documentan el comportamiento actual; cada mensaje de fallo dice qué invertir cuando se
corrijan. Sus tests están en `ingest_regresion_test.go`.

Ninguno se corrigió en esta pasada: el encargo es **documentar y testear**, no tocar
`ingest.go`. Los tests que los reproducen están en `ingest_pipeline_test.go` y documentan el
comportamiento **actual**; el mensaje de fallo de cada uno dice qué invertir cuando se corrija.

**Excepción:** BUG-6 ya está **arreglado** (commit `fix(ingest): re-embeder cuando cambia el
modelo`, HEAD de `mod/ingest-fixes`): su test documentaba el bug y ahora afirma lo contrario.
BUG-5 y BUG-7 también están arreglados (`f602c2a` y `0a5cbfb`).

### La tanda MED/LOW de `mod/ingest-med2` (2026-11-24)

Ocho entradas (BUG-8 a BUG-16), cada una cerrada con un commit propio. **Ninguna quedó sin
estado.**

| entrada | estado | commit |
|---|---|---|
| BUG-8 | ✅ arreglado | `1db5017` — la corrida fallida no deja puntos sin rastrear |
| BUG-9 | ✅ arreglado | `196cadc` — `index.upsert_batch` (default 64) |
| BUG-10 | ✅ arreglado | `44cc074` — un error del manifiesto no deja puntos sin estado |
| BUG-11 | ✅ arreglado | `d0428b5` — la corrida fallida no deja puntos sin rastrear |
| BUG-13 | ✅ arreglado | `5b9e8ac` — el payload del chunk reusado se reescribe entero (`SetPayload` en el store) |
| BUG-14 | ✅ arreglado | `6d45c75` — la ruta de archivo vacío reporta el error del manifiesto |
| BUG-15 | ✅ arreglado | `3b48d88` — vaciar un archivo se reporta como updated |
| BUG-16 | ✅ arreglado | `cbada73` — el hash del contenido es el único criterio de skip |

**Seis arregladas con test, dos propuestas.** BUG-12 ya estaba cerrado en `d0bb481` y no se
reabrió.

Los tests que documentaban un bug **no se borraron**: se invirtieron. `TestEmptiedFileIsReportedAsUpdated`
afirmaba el "sin cambios" viejo; `TestChangedFileIsReindexedEvenWithTheSameMTimeAndSize` afirmaba
que el cambio con el mismo `mtime` se perdía. Los de BUG-13 (`TestReusedChunksKeepTheOldPayload`,
`TestReusedChunksKeepTheOldChunkIndex`) **siguen documentando el bug** en esta tanda: es lo que
prueba que seguía abierto. Se invirtieron en la tanda siguiente (ver abajo).

Cobertura del paquete: **100.0%** (60 tests), sin bajar de la línea de base.

### La tanda del payload reescrito (2026-11-26)

BUG-9 y BUG-13 se cerraron en dos commits separados:

| entrada | estado | commit |
|---|---|---|
| BUG-9 | ✅ arreglado | `196cadc` — la clave nueva es `index.upsert_batch` (default 64) |
| BUG-13 | ✅ arreglado | `5b9e8ac` — `SetPayload` en `internal/store/qdrant` |

Los tests de BUG-13 se invirtieron y se movieron a `ingest_payload_test.go`:
`TestReusedChunksKeepTheOldPayload` → `TestReusedChunksGetTheNewPayload` y
`TestReusedChunksKeepTheOldChunkIndex` → `TestReusedChunksGetTheNewChunkIndex`.

Cobertura del paquete: **100.0%** (73 tests), sin bajar de la línea de base.


---

## Tanda adversarial `mod/test-documento` (2026-11-26)

Se atacó el pipeline con el corpus roto que el encargo pedía: un archivo
ilegible en el medio, un `Embedder` que falla en un chunk del medio, un
`Store` que falla en el upsert, un recorrido parcial y `Partial: true` con el
prune. Los tests viven en `adversarial_test.go`.

| ID | `archivo:línea` | Sev. | Qué se rompe |
|---|---|---|---|
| BUG-17 | `ingest.go:265-272` | **media** | el pipeline valida el **número** de vectores pero no su **longitud**: un embedder que entrega otra dimensión pasa el control |

### BUG-17 · `ingest.go:265-272` · la dimensión del vector no se valida · **media**

**Dónde:** `internal/ingest/ingest.go:265-272`, el control de la respuesta
del embedder.

```go
vecs, err := emb.EmbedPassages(ctx, textsOf(toEmbed))
if err != nil { return "", 0, 0, 0, nameChunk(err, toEmbed) }
if len(vecs) != len(toEmbed) {
    return "", 0, 0, 0, fmt.Errorf("embedder returned %d vectors for %d chunks", len(vecs), len(toEmbed))
}
```

**Qué se rompe:** se comprueba que el embedder devuelva **tantos** vectores
como chunks hay, pero nunca que cada vector tenga la dimensión que el
embedder declara en `Dim()`. Un embedder que devuelve la dimensión
equivocada pasa el control y los puntos se escriben con una dimensión que
no es la de la colección.

**Cómo se reproduce:** `TestAVectorWithTheWrongDimensionIsAccepted` — un
embedder que declara `Dim() == 4` y devuelve vectores de 3 componentes: la
corrida termina sin errores y los puntos quedan con 3 dimensiones.

**Impacto:** con Qdrant real el error llega tarde, en el upsert, y habla de
la colección y no del modelo: el operador ve "la colección no acepta el
punto" y no "el modelo devolvió otra dimensión". Con un store que no valida
la dimensión (o con una colección que ya tiene esa dimensión), el archivo se
indexa con vectores que no se pueden buscar: el recall del vault entero
cae a cero sin ningún error visible.

**Por qué no lo arregla nadie más:** la validación es del contrato de
`Embedder`, y `ingest` es el único que conoce a la vez la dimensión
declarada y los vectores recibidos.

**Sigue abierto (2026-11-26).** El chequeo nuevo de `Options.Dims` es
**otra** cosa: contrasta la dimensión **declarada** por el embedder contra
la que la base espera, antes de embeber. No mira la **longitud** de los
vectores que llegan, así que BUG-17 sigue tal cual y su test
(`TestAVectorWithTheWrongDimensionIsAccepted`) sigue afirmando el
comportamiento de hoy.

### Lo que NO se rompió

- **Un archivo ilegible en el medio del corpus**
  (`TestTheCorpusContinuesAfterAnUnreadableFileInTheMiddle`): la corrida
  sigue, los otros dos archivos se indexan y el roto queda en
  `stats.Errors`.
- **Un `Embedder` que falla en un chunk del medio**
  (`TestTheEmbedderThatFailsOnOneChunkKeepsThePointsOfTheFile`): el archivo
  no se indexa, **sus puntos anteriores siguen**, y el error queda en
  `stats.Errors` con el nombre del archivo.
- **Un recorrido parcial** (`TestAPartialWalkDoesNotDeleteThePointsOfTheFilesItDidNotSee`):
  con `Partial: true` no se borra lo que la lista no vio.

---

## El guardián de RSS (2026-11-27) — BUG-18

### BUG-18 · el guardián mide contra la RAM del host, no contra el límite de cgroup · **baja**

**Dónde:** `internal/ingest/mem.go` (`totalRAMMB`), `internal/ingest/guardian.go` (`admit`).

**Estado: 📌 PROPUESTA** — el consumidor del guardián corre **en el host** (`argosctl index` es
un comando del host, no del contenedor), así que el límite que lo mata es el del host y no el de
cgroup. Si algún día el indexado corre dentro de un contenedor con tope de memoria, el
porcentaje hay que calcularlo contra ese tope.

**Qué se rompe.** `docs/plan.md:237-238` dice que "si hay límite de cgroup, el porcentaje se
calcula sobre ese límite". Hoy `totalRAMMB()` lee `MemTotal:` de `/proc/meminfo`, que es la RAM
del **host**. En una máquina de 7,4 GB con un contenedor de 4 GB, el guardián cree que hay 7,4 GB
disponibles cuando el proceso tiene 4 GB: frena 100 MB tarde.

**Por qué no lo arregla nadie más.** El paquete no sabe si corre en un contenedor: el índice de
cgroup (`/sys/fs/cgroup/memory.max`) es un dato del entorno, no del pipeline. Lo puede leer
`internal/resources`, que ya sabe de contenedores, y pasarlo por `Options` — o leerlo acá, que
es veinte líneas.

**Lo que sí está resuelto.** La parte que importa para el caso de uso: el guardián frena la
admisión, avisa, espera y aborta con un error claro. Ver `guardian_test.go` y el README.
