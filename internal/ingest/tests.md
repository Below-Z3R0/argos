# Tests de `internal/ingest`

> **91 tests, 100% de cobertura de statements.** Antes: 8 tests, 78.4%.
> Todo con dobles: **sin Qdrant, sin modelo, sin red, sin `~/.config`**.
> Cada test corre en milisegundos y es determinista.

```
go test ./internal/ingest/... -cover -count=1
go test ./internal/ingest/... -cover -coverprofile=/tmp/cov -count=1 && go tool cover -func=/tmp/cov
```

| | antes | después |
|---|---|---|
| tests | 8 | **91** |
| cobertura | 78.4% | **100.0%** |
| `ingest_test.go` | 273 líneas | 288 líneas (doble con `SetPayload`) |
| `adversarial_test.go` | — | 202 líneas (nuevo, `mod/test-documento`) |
| `ingest_pipeline_test.go` | — | 1014 líneas (nuevo) |
| `ingest_prune_test.go` | — | 420 líneas (nuevo) |
| `ingest_regresion_test.go` | — | 214 líneas (nuevo, 2026-11-19) |
| `ingest_partial_test.go` | — | 124 líneas (nuevo, 2026-11-19) |
| `ingest_walk_partial_test.go` | — | 88 líneas (nuevo) |
| `ingest_payload_test.go` | — | 406 líneas (nuevo, 2026-11-26) |
| `ingest_overlimit_test.go` | — | 105 líneas (nuevo) |
| `ingest_dims_test.go` | — | 84 líneas (nuevo) |
| `guardian_test.go` | — | 353 líneas (nuevo, 2026-11-27, el guardián de RSS) |

---

## 1. Los dobles

Todo lo que el pipeline toca por fuera está fingido. `ingest.go` define las interfaces
`Embedder` y `Store` justo para eso: son estrechas a propósito.

### `fakeStore` (`ingest_test.go:45`)

Store en memoria: `map[string]runtime.Point`. `DeleteByPayload` **recorre el mapa** comparando el
payload, que es la semántica real de Qdrant para un filtro de payload — no una aproximación.
Contadores: `upserts`, `deletes`.

### `fakeEmbedder` (`ingest_test.go:20`)

Embedder de dims fijas. Vectores deterministas: `v[0] = len(text) % 100`, `v[1] = i`. El flag
`fail` simula la caída. Contadores: `calls` (cuántas veces se embebió), `texts` (cuántos textos
pasaron).

### `stubStore` (`ingest_pipeline_test.go`) — el store con fallas

Extiende `fakeStore` con un flag de error por operación (`ensureCollectionErr`,
`ensurePayloadErr`, `upsertErr`, `deleteByIDsErr`, `deleteByPayloadErr`) y dos registros:
`calls` (la secuencia de operaciones, para verificar el orden) y `deletedIDs` (qué ids se
borraron). Es lo que permite ejercitar **cada rama de error** del pipeline sin Qdrant.

Además tiene dos flags que cuentan llamadas, para fallar **una** de un tipo y dejar pasar las
demás: `failUpsertAfter` (el upsert número N+1 falla) y `failDeleteByIDsCall` (el
`DeleteByIDs` número N falla). Con el segundo se puede hacer que el borrado de los chunks stale
falle mientras el rollback que viene después sí pasa — y al revés, que el rollback falle
mientras el borrado stale pasa.

### `batchStore` (`ingest_pipeline_test.go`)

Store que sólo recuerda los lotes: `batches []int` (tamaño de cada lote) y `waits []bool` (si ese
lote esperó). Sirve para fijar el contrato de `upsertBatches`.

### `shortEmbedder`, `closingEmbedder`

Dos embedder con historial: uno devuelve **menos vectores que textos** (mismatch que el pipeline
debe detectar); el otro **cierra el manifiesto** en el momento del embed, para que el `man.Put`
posterior falle.

### `failParser`, `docParser`

Parsers registrados a mano en un `parse.Registry` (no el de fábrica): `failParser` rompe el
parseo de `.boom`; `docParser` devuelve un `parse.Document` fijo para `.docx`, con
`Meta["needs_ocr"]` controlable — necesario para probar la rama de Docling.

### Archivos reales y manifiesto real

Los archivos se escriben de verdad en `t.TempDir()` y se recorren con `vault.Walk`. No se
inventan `vault.File` a mano en los tests que dependen del mtime o del tamaño: **la regla de skip
compara contra el mtime y el size reales**, así que un `vault.File` inventado no probaría nada.

El manifiesto es un **bbolt real** (`manifest.Open` sobre un archivo en `t.TempDir()`). No hace
falta fingirlo: el paquete es chico y su API es estable.

### Layout: un `httptest.Server` local

Para la rama de Docling hace falta un servidor HTTP. Se usa `httptest.NewServer` — un servidor
real en `127.0.0.1` que corre dentro del proceso del test. **No es red externa**: no sale a
internet, no depende de que haya un `docling-serve` arriba, y es determinista. Un server que
devuelve `text/markdown` y otro que devuelve 500 cubren los dos desenlaces.

---

## 2. Qué cubre cada test

### `ingest_test.go` — los 8 originales (sin tocar)

| test | qué fija |
|---|---|
| `TestFullReindexKeepsPointsWhenEmbeddingFails` | **el orden upsert→delete**: si el embed falla en un `--full`, el archivo conserva sus puntos. Es el invariante más importante del módulo. |
| `TestFirstRunIndexesEverything` | la primera corrida indexa todo: `Added == 2`, los puntos existen, el payload trae `text` y `file_hash`. |
| `TestSecondRunSkipsEverything` | la segunda corrida no embebe nada: `Skipped == 2`, `Embed == 0`, el embedder no fue llamado. |
| `TestChangedFileReusesUnchangedChunks` | un archivo editado re-embebe **sólo** lo nuevo: `Updated == 1`, `Reused > 0`, `Embed > 0`. |
| `TestDeletedFileIsPruned` | un archivo borrado del disco se prunea: `Removed == 1` y no queda ningún punto suyo. |
| `TestDryRunTouchesNothing` | el dry run no escribe: `Added == 2` pero el store queda vacío. |
| `TestParentDirsListsEveryAncestor` | `parentDirs` devuelve **todos** los ancestros: `learning`, `learning/projects`, `learning/projects/argos`. |
| `TestParentDirsIgnoresTopLevelFiles` | un archivo en la raíz no tiene ancestros → `nil`, no lista vacía. |

### `ingest_overlimit_test.go` — el rechazo del embedder

Cuando el embedder rechaza un pasaje porque no entra en el modelo
(`internal/embed`), el error tiene que decir **qué archivo** y **qué chunk**
era: el embedder sabe cuántos tokens tenía y cuál era el límite, pero no
sabe de qué chunk vino.

| test | qué fija |
|---|---|
| `TestTheErrorNamesTheFileAndTheChunk` | el error por archivo nombra el `.md` y el chunk: `a.md: chunk 0 (A): embed: passage 0 of the batch has 800 tokens, the model accepts at most 512`. |
| `TestNameChunkLeavesOtherErrorsAlone` | un error que **no** es un rechazo viaja sin tocar: el texto no cambia. |
| `TestNameChunkIgnoresAnIndexOutOfRange` | un índice que el caller no puede resolver no inventa un chunk: el mensaje no nombra ninguno. |

### `ingest_pipeline_test.go` — los 28 nuevos

#### Colección y contexto

| test | qué fija |
|---|---|
| `TestEnsureCollectionErrorAbortsTheRun` | si la colección no se puede crear, la corrida **aborta** y no se escribe nada. |
| `TestEnsurePayloadIndexesErrorAbortsTheRun` | si los índices de payload fallan, la corrida **aborta**: sin `dirs` indexado, `--path-prefix` no funciona. |
| `TestCanceledContextStopsTheRun` | cancelar el contexto corta la corrida entre archivos y devuelve `context.Canceled`. |
| `TestProgressReportsEveryFile` | el callback `Progress` se emite una vez por archivo, con `Current` 1..N y `Total` = N. |

#### Errores por archivo (no abortan la corrida)

| test | qué fija |
|---|---|
| `TestClosedManifestRecordsAnErrorPerFile` | un manifiesto cerrado → un error por archivo en `Stats.Errors`, con el nombre del archivo; la corrida no se detiene. |
| `TestHashErrorIsRecordedPerFile` | un archivo que desaparece entre el walk y el hash → error por archivo. |
| `TestParseErrorIsRecordedPerFile` | un parser que falla → error por archivo (`bad.boom`). |
| `TestUnsupportedExtensionIsSkipped` | una extensión sin parser se cuenta como **omitida**, no como error: ni puntos ni error. |
| `TestEmbedderWithWrongVectorCountIsAnError` | el embedder devuelve menos vectores que chunks → error explícito, no vectores cruzados. |
| `TestUpsertErrorIsRecordedPerFile` | un upsert que falla → error por archivo, la corrida sigue. |
| `TestDeleteStaleErrorIsRecordedPerFile` | un borrado de chunks stale que falla → error por archivo. |
| `TestManifestPutErrorIsRecordedPerFile` | un `manifest.Put` que falla → error por archivo (y el prune posterior también falla, porque el manifiesto quedó cerrado). |

#### La regla de skip

| test | qué fija |
|---|---|
| `TestTouchedFileWithSameContentIsSkipped` | un archivo **tocado** (mtime nuevo) pero con el **mismo contenido** se saltea por hash: no se re-embebe. |
| `TestModelChangeReEmbedsChunksWithTheNewModel` | **BUG-6 (arreglado)**: cambiar de modelo **re-embebe** los chunks (el id del chunk no lleva el modelo, así que el reuso exige que el modelo coincida): el embedder vuelve a ser llamado, `Embed > 0`, `Reused == 0`, los vectores guardados son del modelo nuevo y el manifiesto declara el modelo nuevo. |
| `TestFullRunReEmbedsWithTheNewModel` | `--full` también re-embebe con el modelo nuevo. |

#### Chunks: reuso, stale, documentos vacíos

| test | qué fija |
|---|---|
| `TestStaleChunkIsDeletedAfterTheUpsert` | cambiar el texto de un chunk cambia su id → el id viejo queda stale, se borra **después** del upsert (se verifica el orden con `store.calls`) y el punto viejo desaparece. |
| `TestDocumentWithoutChunksIsRecordedAndSkipped` | un documento sin chunks se registra igual en el manifiesto, así la próxima corrida lo saltea sin parsearlo de nuevo. |
| `TestEmptyingAFileDeletesItsPoints` | **BUG-7 (arreglado)**: vaciar un archivo **borra sus chunks huérfanos** del store antes de grabar el manifiesto (los ids viejos se borran primero): el archivo vacío no deja puntos en el índice y el manifiesto ya no lista chunks. Se reporta como `updated`, no como `skipped` (BUG-15). El test que afirmaba el bug se **invirtió y se renombró**: antes se llamaba `TestEmptyingAFileLeavesOrphanPoints`. |

#### Layout (Docling)

| test | qué fija |
|---|---|
| `TestLayoutConversionReplacesTheDocument` | con `needs_ocr`, el documento pasa por docling y **el markdown convertido** es el que se indexa (el original no). |
| `TestLayoutFailureKeepsTheOriginalDocument` | si docling falla, el documento original se indexa igual: el error de layout **no es fatal**. |
| `TestActiveLayoutModes` | `activeLayout` en sus cuatro modos: `never` nunca, `always` siempre, `auto` sólo con `needs_ocr == "true"`. |

#### Prune

| test | qué fija |
|---|---|
| `TestPruneStoreErrorAbortsTheRun` | un prune que falla en el store **aborta** la corrida. |
| `TestPruneManifestErrorAbortsTheRun` | si el manifiesto no se puede actualizar después de borrar en el store, la corrida falla (el archivo se vuelve a prunear en la próxima). |
| `TestDryRunCountsPrunedFilesWithoutDeletingThem` | el dry run **cuenta** lo que se borraría (`Removed == 1`) pero no borra ni del store ni del manifiesto. |
| `TestPruneKeepsTheIdenticalSibling` | **BUG-5 (arreglado)**: dos archivos con contenido idéntico; al borrar uno, el prune borra **por id de chunk**, así que los puntos del hermano quedan intactos. El test que afirmaba el bug se **invirtió y se renombró**: antes se llamaba `TestPruneByFileHashAlsoRemovesTheIdenticalSibling`. |

#### Lotes

| test | qué fija |
|---|---|
| `TestUpsertBatchesWaitsOnlyOnTheLastBatch` | los lotes se escriben en trozos del tamaño pedido y **sólo el último espera** (`wait=true`): esperar por lote es 3–5x más lento. |
| `TestRunSplitsUpsertsInBatches` | el pipeline respeta `Options.BatchSize`: con `BatchSize: 1` hay un lote por chunk. |

---

## 2 bis. La regresión del 2026-11-19 (`ingest_regresion_test.go`) y el prune por id (`ingest_prune_test.go`)

Estos tests **documentaban bugs abiertos**: cada uno **fallaba** cuando el bug se corrige, y el
mensaje dice qué invertir. Están en archivos aparte para que se distingan de los tests que
afirman el comportamiento correcto. Los tres de `ingest_regresion_test.go` y los ocho de
`ingest_prune_test.go` que se listan abajo.

| test | qué fija |
|---|---|
| `TestEmptyFileReportsTheManifestPutError` | **BUG-14 (MEDIUM, arreglado)**: la ruta de archivo vacío **propaga** el error del `manifest.Put` (`_ =` → `if err := ...; err != nil`): `Stats.Errors` lista `a.md` y el manifiesto sigue con los chunks que ya no existen (el `Put` falló). |
| `TestEmptiedFileIsReportedAsUpdated` | **BUG-15 (LOW, arreglado)**: vaciar un archivo se reporta como `updated` (`Updated: 1, Skipped: 0`), no como "sin cambios", aunque sus puntos se acabaron de borrar. |
| `TestChangedFileIsReindexedEvenWithTheSameMTimeAndSize` | **BUG-16 (MEDIUM, arreglado)**: un archivo cuyo contenido cambió pero conserva el `mtime` y el tamaño (`rsync -a`, `cp -p`, resolución de un segundo) **se reindexa**: el índice deja de llevar el texto viejo. |
| `TestAFailedUpsertLeavesNoUntrackedPoints` | **BUG-8 (MEDIUM, arreglado)**: un upsert que falla a mitad se revierte — el store queda como antes, sin puntos cuyos ids no están en el manifiesto (esos puntos no los puede borrar el prune nunca). |
| `TestAManifestPutErrorLeavesNoUntrackedPoints` | **BUG-10 (LOW, arreglado)**: un `manifest.Put` fallido revierte el upsert — el store queda vacío y el manifiesto no dice que el archivo esté indexado. |
| `TestPruneOfALegacyEntryDoesNotTakeThePointsOfASibling` | **BUG-8 (MEDIUM, arreglado)**: el prune de una entrada del manifiesto sin ids de chunk borra por `path`, no por `file_hash` — el hermano con el mismo contenido conserva sus puntos. |
| `TestRenameKeepsThePointsOfTheRenamedFile` | un **rename** conserva el hash del contenido: el prune borra los puntos de la ruta vieja y el archivo renombrado conserva los suyos (antes, al borrar por `file_hash`, se llevaba los recién escritos). |
| `TestDeletingADuplicateKeepsTheOtherCopy` | dos archivos con **contenido idéntico**: borrar uno no se lleva los puntos del otro (el prune borra por id de chunk, no por hash de contenido). |
| `TestEmptyingAFileFailsWhenTheDeleteFails` | si el borrado de los chunks viejos **falla**, el error queda por archivo y la corrida sigue: el manifiesto no olvida los ids mientras los puntos siguen ahí. |
| `TestPruneFallsBackToFileHashForEntriesWithoutIDs` | una entrada vieja del manifiesto (sin ids de chunk) no tiene otro handle: el prune cae al hash de contenido, que es lo único que trae. |
| `TestAFailedStaleDeleteLeavesNoUntrackedPoints` | **BUG-11 (LOW, arreglado)**: el borrado de los chunks stale falla **después** del upsert → se revierte también — el store queda como antes, sin puntos cuyos ids no están en el manifiesto. |
| `TestARollbackFailureIsReportedWithTheUpsertError` | el rollback **también** puede fallar: el error nombra las dos cosas — el que pasó y el del rollback (`"… (rollback: …)"`), en vez de tapar el primero. |
| `TestARollbackFailureIsReportedWithTheManifestError` | lo mismo cuando lo que falla es el `manifest.Put`: el error del rollback no tapa el del manifiesto. |
| `TestARollbackWithoutPointsDoesNothing` | un rollback sin puntos que borrar **no toca** el store: no borra de más. |
| `TestARollbackWithOnlyKnownIDsDoesNothing` | un rollback cuyos ids ya conoce el manifiesto **no borra nada**: son los puntos de la versión anterior del archivo, que el manifiesto todavía describe. |

## 2 ter. El indexado parcial (`ingest_partial_test.go`)

Estos tests **afirman el comportamiento correcto** de `Options.Partial`: cuando la lista que
recibe `Run` no es el corpus entero, el prune no corre. Los dos primeros **documentaban el
BUG-12** y estaban en `ingest_regresion_test.go`; se invirtieron y se movieron acá.

| test | qué fija |
|---|---|
| `TestPruneKeepsTheFilesMissingFromTheList` | **BUG-12 (HIGH, arreglado)**: con `Partial: true` y una lista recortada (lo que hace `--path a.md`), el archivo que quedó fuera de la lista **conserva sus puntos y su entrada del manifiesto**; `stats.Removed == 0`. |
| `TestPruneKeepsTheIndexWhenTheListIsEmpty` | **BUG-12b (HIGH, arreglado)**: el extremo — una lista parcial vacía deja el store y el manifiesto como estaban. |
| `TestCompleteIndexStillPrunesFilesThatLeftTheDisk` | el prune completo **no se perdió**: `Partial: false` con la lista completa sí borra del índice y del manifiesto el archivo que ya no está en disco. |

## 2 quater. El recorrido parcial (`ingest_walk_partial_test.go`)

Estos tests cubren el HIGH de `internal/vault`: un recorrido que **no pudo leer todo** deja una
lista incompleta, y el prune no puede borrar del índice lo que solo faltó en la lista.

| test | qué fija |
|---|---|
| `TestPruneIsSkippedWhenTheWalkWasPartial` | **HIGH de `vault` (arreglado)**: con un `vault.WalkResult` que tiene `Skipped` (el recorrido no pudo leer un subdirectorio), el prune **no corre**: el archivo que quedó fuera de la lista conserva sus puntos y su entrada del manifiesto; `stats.Removed == 0`. Sin el arreglo, `removed=1` y el archivo desaparecía del índice aunque siguiera en disco. |
| `TestPruneStillRunsWhenTheWalkWasComplete` | el prune completo **no se perdió**: con un `WalkResult` sin `Skipped`, `RunWalk` sí borra del índice el archivo que ya no está en disco. |

## 2 quínto. El payload del chunk reusado (`ingest_payload_test.go`)

Estos tests cubren el **BUG-13 (MEDIUM)**, que ya está **arreglado**: el payload de un chunk
reusado se reescribe entero. Los dos tests que documentaban el bug (`TestReusedChunksKeepTheOldPayload`
y `TestReusedChunksKeepTheOldChunkIndex`) se **invirtieron** y se movieron acá.

| test | qué fija |
|---|---|
| `TestReusedChunksGetTheNewPayload` | **BUG-13 (MEDIUM, arreglado)**: sólo cambia el frontmatter → los chunks se reusan (`Embed: 0`) y el payload queda al día: los tags nuevos y el `file_hash` del manifiesto. |
| `TestReusedChunksGetTheNewChunkIndex` | **BUG-13 (MEDIUM, arreglado)**: al insertar una sección al principio, los `chunk_index` se renumeran: el máximo es el nuevo, no el viejo. |
| `TestARemovedTagDisappearsFromTheIndex` | El payload se **sobrescribe**: un tag que sale del frontmatter desaparece del punto (si fuera una mezcla, seguiría ahí). |
| `TestTheFrontmatterDatesReachThePayload` | `created` y `updated` del frontmatter viajan en el payload: antes se tiraban. |
| `TestAnUnquotedDateStillReachesThePayload` | Una fecha YAML sin comillas también llega: el valor es el que `internal/parse` dejó en `doc.Meta`. |
| `TestADocumentWithoutDatesHasNoDateFields` | Un documento sin fechas no inventa los campos: no aparecen `created` ni `updated`. |
| `TestAFailedPayloadRewriteRollsBackTheNewPoints` | Si la reescritura del payload falla, los puntos nuevos se revierten (nadie los conoce en el manifiesto) y el error queda por archivo. |
| `TestARollbackFailureIsReportedWithThePayloadError` | Si el rollback **también** falla, el error nombra las dos cosas (`"... (rollback: ...)"`). |
| `TestThePayloadRewriteHappensAfterTheUpsert` | El **orden**: el upsert va antes de la reescritura del payload. |
| `TestTheDryRunDoesNotRewriteThePayload` | El `--dry-run` no escribe nada: ni el upsert ni el payload. |
| `TestTheReusedChunkKeepsItsVector` | La reescritura del payload **no toca el vector**: el chunk reusado conserva el suyo. |

## 2 quinquies. Las dims contra la base (`ingest_dims_test.go`)

Estos tests fijan el contrato nuevo de `Options.Dims`: la medida que la base espera y la que
el modelo produce tienen que ser la misma.

| test | qué fija |
|---|---|
| `TestTheRunRefusesToIndexAVectorOfAnotherWidth` | un embedder de 768 contra una base de 512 → la corrida se corta con `ingest: la base espera 512 dims y el modelo dims-model produce 768`, y **el store no se toca**: no hay ni un punto escrito |
| `TestTheRunIndexesWhenTheWidthMatches` | 512 contra 512 → la corrida sigue y escribe los puntos: el chequeo no rompe el camino normal |
| `TestTheRunWithoutAKnownWidthDoesNotCheck` | `Options.Dims` en 0 → el chequeo se saltea: el que no dice qué medida espera, no rompe |

---

## 2 sexties. El guardián de RSS (`guardian_test.go`)

Estos tests fijan el contrato nuevo de `Options.PauseAtPct`: la admisión de archivos se frena
cuando la memoria del proceso pasa el umbral, y una medición imposible no frena nada.

| test | qué fija |
|---|---|
| `TestTheGuardianWaitsUntilTheMemoryDropsAndThenContinues` | la secuencia de RSS inyectada (95, 95, 50 con umbral 90) produce **2 esperas** y la corrida sigue: los dos archivos se indexan y el aviso `index: RSS 0,1/0,1 GB (95%) > 90%, esperando…` sale |
| `TestTheGuardianAbortsWhenTheMemoryNeverDrops` | con la memoria siempre arriba el guardián aborta: el error dice el porcentaje (95%), el RSS, el total y **2 archivo(s) sin procesar**, y esperó las veces del presupuesto |
| `TestTheGuardianDoesNotBlockWhenTheMemoryCannotBeMeasured` | si la RSS no se puede medir, la corrida **no** se frena: los 2 archivos se indexan y el aviso `no pude medir la memoria` sale **una sola vez** |
| `TestTheGuardianDoesNotBlockWhenTheTotalCannotBeMeasured` | lo mismo cuando el total de RAM falla: el guardián no duerme y la corrida termina |
| `TestTheGaugesFailWhenTheFileIsNotThere` | los medidores reales fallan con un error cuando `/proc/self/status` o `/proc/meminfo` no se pueden leer |
| `TestTheWarningOfAFailedMeasurementGoesOutOnce` | el aviso de una medición fallida sale **una sola vez**, aunque el guardián se vuelva a preguntar |
| `TestTheGuardianIsOffWhenTheThresholdIsZero` | `PauseAtPct: 0` → los medidores **no** se leen nunca: el guardián está apagado |
| `TestTheRealGaugesReadTheMemoryOfTheMachine` | los medidores reales leen la máquina: el RSS del proceso es positivo y el total de RAM es mayor a 1 GB |
| `TestTheParsersReadTheLinesTheyNeed` | `VmRSS:` y `MemTotal:` se parsean en MB; los cuatro casos de error (línea ausente, valor vacío, valor no numérico) fallan |
| `TestThePercentageIsTheShareOfTheTotal` | el porcentaje es la parte del total, y un total desconocido da 0 |
| `TestTheBytesAreWrittenInGigabytes` | los megabytes salen en gigabytes con un decimal y coma: 7168 MB → `7,0` |
| `TestTheDefaultBudgetIsFiveMinutes` | el presupuesto por defecto son 150 intentos de 2 s: 5 minutos |
| `TestTheEnvironmentVariableLowersTheBudget` | `ARGOS_PAUSE_MAX_RETRIES` baja el presupuesto (y un valor roto o negativo deja el default) |
| `TestTheGuardianMeasuresBeforeEachFile` | el guardián mide **una vez por archivo**, nunca en medio de uno |
| `TestTheGuardianWritesToStderrByDefault` | sin `Options.Log` el guardián escribe en `stderr` y usa los medidores reales |

**Sin `time.Sleep` real.** El `Sleep` inyectado registra las esperas y no duerme: los tests
corren en milisegundos.

---

## 3. Cobertura por función

```
Run             100.0%
indexFile       100.0%
upsertBatches   100.0%
parentDirs      100.0%
prune           100.0%
activeLayout    100.0%
actionFor       100.0%
textsOf         100.0%
nameChunk       100.0%
rollbackUntracked 100.0%
payloadFor      100.0%
newGuardian     100.0%
admit           100.0%
disable         100.0%
rssMB           100.0%
totalRAMMB      100.0%
parseRSSMB      100.0%
parseMemTotal   100.0%
memoryPct       100.0%
formatGB        100.0%
envInt          100.0%
total           100.0%
```

Las funciones del módulo están cubiertas por completo, incluyendo todas las ramas de error.

---

## 4. Qué falta (y por qué no se testea)

Estas cosas **no** se cubren aquí, y no es un agujero de cobertura sino de alcance:

1. **El `Store` real de Qdrant.** `internal/store/qdrant` tiene su propio fake gRPC en proceso y
   22 tests de contrato (`store_contract_test.go`). El contrato indexador↔store está probado
   ahí; este paquete prueba la *lógica de diff* contra una interfaz.

2. **El embedder real.** Requiere el modelo (570 MB) y la máquina ONNX. El módulo define la
   interfaz `Embedder` justamente para que esto no haga falta.

3. **`vault.Walk`.** Es de otro módulo (`internal/vault`) y tiene sus propios tests. Acá sólo se
   usa para generar archivos de verdad.

4. **El `chunk.Splitter`.** Idem: `internal/chunk` tiene sus tests. Acá se usa para producir
   chunks con IDs deterministas, que es lo que hace posible el diff.

5. **El prune contra Qdrant real.** Es BUG-5: el fake lo reproduce con exactitud (borra por
   `file_hash` comparando el payload), pero el comportamiento real de Qdrant con un filtro de
   payload merece una prueba de contrato en `store/qdrant`.

6. **La corrida completa con `argosctl index`.** Es un test de integración, no de unidad, y
   necesita el stack (Qdrant + modelo). `cmd/argosctl` no tiene tests de integración.

---

## 5. Convenciones

- Los tests que **documentan un bug** lo dicen en el nombre y en el comentario, y el mensaje de
  fallo indica **qué invertir** cuando se corrija. Ejemplo:

  ```go
  if len(store.points) != before {
      t.Fatalf("BUG-7 was fixed: update this test to assert the orphan points are deleted (%d points left)", len(store.points))
  }
  ```

  Así el test falla cuando el bug se arregla, y el mensaje dice exactamente qué cambiar.
  (BUG-6 ya está arreglado: su test afirmaba lo contrario y ahora afirma lo correcto.)

- Los tests que fijan un invariante explican **por qué** importa, no sólo qué se comprueba.
  Ejemplo: `TestFullReindexKeepsPointsWhenEmbeddingFails` existe porque un `--full` usado para
  reindexar **borraba por path antes de embeber**: si el modelo fallaba, el archivo perdía todos
  sus puntos.

- Nada de `time.Sleep`, nada de puertos, nada de red externa, nada de rutas absolutas fuera de
  `t.TempDir()`. Los tests corren en ~0.2 s en total.

- Los archivos se modifican con `os.WriteFile` / `os.Chtimes` sobre el archivo real, y después
  se vuelve a correr `vault.Walk` para obtener el `vault.File` actualizado. El `mtime` y el
  `size` que ve el pipeline son los de verdad.


---

## `adversarial_test.go` (nuevo, `mod/test-documento`)

Ataque al pipeline con el corpus roto del encargo.

| Test | Qué afirma |
|---|---|
| `TestAVectorWithTheWrongDimensionIsAccepted` | **BUG-17**: un embedder que entrega la dimensión equivocada pasa el control y los puntos se escriben con esa dimensión |
| `TestTheCorpusContinuesAfterAnUnreadableFileInTheMiddle` | un archivo que no se puede parsear no aborta la corrida: los otros se indexan y el error queda en `stats.Errors` |
| `TestTheEmbedderThatFailsOnOneChunkKeepsThePointsOfTheFile` | un embedder que falla a mitad de camino deja los puntos anteriores del archivo en el store |
| `TestAPartialWalkDoesNotDeleteThePointsOfTheFilesItDidNotSee` | con `Partial: true` el prune no borra los archivos que la lista no vio |

Cobertura del paquete: **100,0 %** (mismo piso que antes de la tanda).

---

## El payload del chunk reusado (2026-11-26)

`ingest_payload_test.go` (406 líneas, 11 tests) cubre el **BUG-13**, que ya está **arreglado**.
Los dos tests que documentaban el bug se **invirtieron** y se movieron de
`ingest_regresion_test.go` a ese archivo:

| Test antes | Test ahora |
|---|---|
| `TestReusedChunksKeepTheOldPayload` | `TestReusedChunksGetTheNewPayload` |
| `TestReusedChunksKeepTheOldChunkIndex` | `TestReusedChunksGetTheNewChunkIndex` |

Cobertura del paquete: **100,0 %** (el piso se mantiene: la rama de rollback que acompaña a la
reescritura del payload está cubierta por `TestARollbackFailureIsReportedWithThePayloadError`).
