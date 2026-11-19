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

No hay test que lo dispare de forma aislada (haría falta un store que mezclase un prune exitoso
con un upsert fallido para el mismo archivo, lo que BUG-5 ya impide). Se documenta por lectura
del orden de `Run`: `indexFile` (que hace el upsert) para todos los archivos, y `prune` después.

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

---

## BUG-9 — `resources.batch` no controla el tamaño del lote de upsert

**Severidad:** LOW
**Dónde:** `internal/ingest/ingest.go:89-91` y `cmd/argosctl/main.go:1495-1505`

### Qué se rompe

Hay **tres** números distintos para "tamaño de lote" y ninguno es el que el usuario cree:

| número | valor | de dónde sale |
|---|---|---|
| `Options.BatchSize` por defecto | **128** | `ingest.go:89-91` (cuando es `<= 0`) |
| `Options.BatchSize` que manda `argosctl index` | **64** | `cmd/argosctl/main.go:1502`, hardcodeado |
| `cfg.Resources.Batch` | **1** (default de la config) | `internal/config/config.go:141` |

`cfg.Resources.Batch` **no** se pasa a `ingest.Options.BatchSize`: se pasa al **embedder**
(`cmd/argosctl/main.go:1442`). El `BatchSize: 64` de la llamada a `ingest.Run` es un literal.

### Por qué importa

`argosctl config set resources.batch 32` no cambia nada en el indexado. El usuario ajusta un
knob documentado y no pasa nada — y si lo que quería era bajar el consumo de RAM, no lo logró.

La consecuencia práctica es la RAM: el pico de memoria del indexado es el lote de upsert
(los vectores de todos los chunks del archivo se materializan juntos antes de convertirse en
puntos, `ingest.go:227-255`). Con el lote hardcodeado en 64 y un archivo grande, el pico sube
sin que el usuario pueda bajarlo.

### Cómo se verifica

`TestUpsertBatchesWaitsOnlyOnTheLastBatch` y `TestRunSplitsUpsertsInBatches`
(`ingest_pipeline_test.go`) fijan el comportamiento del lote (`Options.BatchSize` sí se respeta
dentro del paquete). La falta de cableado en `argosctl` se ve leyendo `main.go:1495-1505`.

### Qué se espera

`cmd/argosctl/main.go` debería pasar `BatchSize: cfg.Resources.Batch` (o un `resources.upsert_batch`
nuevo y explícito), en vez de un `64` hardcodeado. El default interno de 128 debería bajar a
algo más conservador, o al menos quedar documentado como "el lote por defecto cuando no se
dice nada".

---

## BUG-10 — Un error de `manifest.Put` deja el archivo indexado sin estado

**Severidad:** LOW
**Dónde:** `internal/ingest/ingest.go:284-286`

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

### Qué se espera

Ninguna corrección urgente. Si se quiere robustez: escribir el estado del manifiesto **antes**
del upsert (con los chunks deseados) y borrarlo si el upsert falla. Así el manifiesto nunca
declara algo que no está en el store. Es el mismo patrón que usa el prune
(`DeleteByPayload` primero, `man.Delete` después).

---

## BUG-11 — La corrida no es transaccional: el prune no sabe qué falló

**Severidad:** LOW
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

No hay test aislado: es la lectura conjunta de `ingest.go:117-120` (se acumula el error y se
sigue) y `ingest.go:322-343` (el prune no recibe esa lista).

### Qué se espera

`prune` debería recibir el conjunto de archivos que fallaron y saltárselos, o `Run` debería
dejar el manifiesto de esos archivos marcado para reindexar.

---

## Resumen

| id | severidad | archivo:línea | qué se rompe |
|---|---|---|---|
| BUG-5 | HIGH | `ingest.go:333` | el prune borra por `file_hash`: dos archivos con contenido idéntico se pisan y uno desaparece del índice |
| BUG-6 | HIGH | `ingest.go:215` | ✅ arreglado: cambiar de modelo re-embebe los chunks (antes: el manifiesto declaraba el modelo nuevo, los vectores eran del viejo) |
| BUG-7 | MEDIUM | `ingest.go:189-195` | vaciar un archivo deja sus chunks huérfanos: el manifiesto pierde la lista y nadie borra los puntos |
| BUG-8 | MEDIUM | `ingest.go:322-343` | el prune borra archivos cuyo upsert falló: una corrida fallida deja el índice peor |
| BUG-9 | LOW | `ingest.go:89-91` | `resources.batch` no controla el lote de upsert: `argosctl index` manda un `64` hardcodeado |
| BUG-10 | LOW | `ingest.go:284-286` | un `manifest.Put` fallido deja el archivo indexado sin estado (se recupera en la corrida siguiente) |
| BUG-11 | LOW | `ingest.go:116-120` | la corrida no es transaccional: el prune no sabe qué archivos fallaron |

### Nota sobre el alcance

BUG-6, BUG-7 y BUG-9 son **hallazgos nuevos** de esta pasada, no estaban en
`docs/phase1-bugs.md`. BUG-5 y BUG-8 son de la lista original. BUG-10 y BUG-11 son observaciones
menores, registradas porque el cambio de código que sugieren es el mismo.

Ninguno se corrigió: el encargo es **documentar y testear**, no tocar `ingest.go`. Los tests que
los reproducen están en `ingest_pipeline_test.go` y documentan el comportamiento **actual**; el
mensaje de fallo de cada uno dice qué invertir cuando se corrija.

**Excepción:** BUG-6 ya está **arreglado** (commit `fix(ingest): re-embeder cuando cambia el
modelo`, HEAD de `mod/ingest-fixes`): su test documentaba el bug y ahora afirma lo contrario.
BUG-5, BUG-7, BUG-8, BUG-9, BUG-10 y BUG-11 siguen **sin corregir**.
