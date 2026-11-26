# Tests — `internal/manifest`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/manifest
go test ./internal/manifest/ -cover -count=1
```

| | |
|---|---|
| Cobertura | **100.0%** |
| Tests | 2 preexistentes + 25 de contrato + **10 de regresión** |
| Pasan | los 37 |
| Skipean | 0 (`TestSecondOpenOfTheSameFileTimesOut` se skipea solo con `-short`, porque espera 5 s) |

Última verificación: 2026-11-24 (tanda MED/LOW: BUG-11, BUG-12 y BUG-13).

Todo corre con `t.TempDir()`. **No hay test que dependa de Qdrant, de un modelo ni de un
archivo fuera del temp dir.** El módulo no habla con nada externo: es un archivo bbolt en
disco, y eso es todo lo que un test necesita.

El paquete es `package manifest` (test interno), no `manifest_test`: los tests necesitan
tocar `m.db` para inyectar valores corruptos, que es la única forma de reproducir un
manifiesto dañado en disco.

## Qué prueba cada test

### `manifest_test.go` (preexistentes, sin tocar)

| Test | Qué prueba |
|---|---|
| `TestPutGetAllDelete` | El ciclo completo: `Get` de un manifiesto vacío devuelve `(zero, false, nil)`, `Put` + `Get` devuelven el estado con sus chunks, `All` ve un registro, `Delete` saca el registro. |
| `TestReopenKeepsData` | Cerrar y reabrir el mismo path conserva los datos. Es el contrato de persistencia. |

### `manifest_contract_test.go` (nuevos)

#### El ciclo de vida del archivo

| Test | Qué prueba |
|---|---|
| `TestOpenCreatesMissingParentDirectories` | `Open` crea el directorio padre (`data/<coleccion>/`) si no existe. Es lo que permite indexar una colección nueva sin preparar el disco a mano. |
| `TestOpenFailsWhenParentPathIsAFile` | Si el padre es un archivo regular, `Open` falla con `manifest: create directory: …` y **no** crea nada. Cubre la rama de error de `os.MkdirAll`. |
| `TestOpenFailsOnGarbageFileAndKeepsIt` | Un archivo que no es un bbolt falla con `invalid database` **y el archivo queda intacto**: un manifiesto corrupto nunca se resetea en silencio. Si se reseteara, el `ingest` creería que la colección está vacía y dejaría todos los puntos viejos huérfanos en Qdrant. |
| `TestCorruptManifestCanBeReplacedAfterRemoval` | La recuperación manual: borrar el archivo y volver a abrir funciona. Es el único camino de salida que hoy existe (ver `bugs.md`, BUG-2). |
| `TestOpenFailsWhenBucketNameIsTaken` | Si el nombre `files` está ocupado por una clave que no es un bucket, `Open` falla con `manifest: bucket: incompatible value` y cierra la base. Cubre la rama de error de `CreateBucketIfNotExists`. El test desactiva a mano el bit `BucketLeafFlag` del elemento de página porque bbolt no tiene API pública para escribir una clave en la raíz. |
| `TestEmptyFileIsOpenedAsANewManifest` | Un archivo de 0 bytes es una base bbolt válida y vacía: `Open` funciona y no hay registros. Un `truncate` a cero no rompe nada. |
| `TestSecondOpenOfTheSameFileTimesOut` | Un segundo `Open` del mismo path **espera 5 segundos y falla con `timeout`**. Fija el contrato de un escritor por archivo. Se skipea con `-short` porque la espera son 5 s. |

#### El contrato de `Get` / `Put` / `Delete` / `All`

| Test | Qué prueba |
|---|---|
| `TestGetMissingFileReturnsZeroState` | Un archivo ausente devuelve `(FileState{}, false, nil)`: estado cero, `found` en false, **sin error**. El zero value de `FileState` tiene `Chunks == nil`. |
| `TestGetTreatsADamagedRecordAsAbsent` | **BUG-7 (arreglado).** Un valor que no es JSON válido **no** hace fallar `Get`: devuelve `(FileState{}, false, nil)` —estado cero, `found == false`, sin error— para que el archivo se reindexe, y `AllWithCorrupt` sigue nombrando la clave para que el operador la vea. |
| `TestAllSkipsCorruptValue` | Un valor ilegible **no** hace fallar `All`: se saltea y se loguea, y el resto de los registros se devuelve. Es el arreglo de BUG-2 (`7767617`). |
| `TestAllWithCorruptReportsTheUnreadableEntries` | `AllWithCorrupt` devuelve, aparte de los registros sanos, **las claves** que no pudo leer. |
| `TestAllFailsOnDatabaseError` | Un error de la **base** (no del valor) sí hace fallar `All`: la distinción entre "registro roto" y "base rota" se mantiene. |
| `TestPutFailsOnUnmarshalableTime` | `Put` falla antes de tocar la base si el estado no se puede serializar (año fuera de `[0,9999]` en `Indexed`), y **no** escribe nada. |
| `TestPutRejectsEmptyRel` | `Put` con `Rel` vacío falla con `key required`: el `rel` es la clave. |
| `TestPutReplacesTheWholeRecord` | Un segundo `Put` del mismo `rel` **reemplaza** el registro: no fusiona. Fija el comportamiento que hace peligroso forgetting de `Chunks` (ver `bugs.md`, BUG-1). |
| `TestDeleteMissingKeyIsNotAnError` | Borrar algo que no existe no es error. `prune` llama `Delete` sobre archivos que ya no están en disco y no debe fallar por eso. |
| `TestAllOnEmptyManifestReturnsNoRecords` | `All` sobre un manifiesto vacío devuelve cero registros sin error. |

#### Varios archivos, listas de ids y orden

| Test | Qué prueba |
|---|---|
| `TestSeveralFilesRoundTrip` | Tres archivos (incluido uno en un subdirectorio) con `Hash`, `MTime`, `Size` y `Model` distintos: cada uno vuelve con su estado intacto y `All` los ve a todos. |
| `TestFileWithEmptyChunkListRoundTrips` | Un archivo que no produjo chunks: el registro existe, la lista de ids está vacía y el resto del estado sobrevive. Es el caso "lista de ids vacía" del encargo: **no es lo mismo que no estar**. |
| `TestChunkListSurvivesReopen` | La lista de ids de chunks sobrevive al cierre y reapertura. Es el contrato que hace posible el prune: sin esto, los puntos viejos quedan huérfanos para siempre. |
| `TestAllReturnsRecordsSortedByKey` | `All` devuelve los registros en **orden de clave** (byte a byte: `C.md` antes que `a.md`), no en orden de inserción ni sin distinguir mayúsculas. Fija el orden para que nadie dependa de otra cosa. |

#### Robustez

| Test | Qué prueba |
|---|---|
| `TestConcurrentPutsAreSerialized` | 8 goroutines × 20 `Put` sobre la misma instancia: bbolt serializa las transacciones de escritura, no se pierde ni se corrompe ningún registro, y `All` ve los 160. La API es segura para uso concurrente desde un mismo proceso. |

### `manifest_regresion_test.go` (revisión de regresión del 2026-11-19)

Estos tests **documentan el comportamiento actual**, incluidos los bugs. No
assertan lo que el módulo *debería* hacer: assertan lo que *hace*, para que un
arreglo futuro los haga fallar y no pase inadvertido. Cada uno dice a qué bug
pertenece.

**Los de BUG-7, BUG-8, BUG-9, BUG-10 y BUG-11 están invertidos**: esos bugs
están arreglados, así que el test asserta el comportamiento nuevo y el nombre
dice lo que verifica. El de BUG-11 pasó de "el mensaje culpa a otro proceso
siempre" a "el mensaje culpa a otro proceso solo cuando es el lock".

| Test | Qué prueba |
|---|---|
| `TestGetDoesNotMarkDatabaseErrorsAsCorruptValue` | **BUG-8 (arreglado).** Sobre una base **cerrada**, `Get` devuelve un error que **no** es `ErrCorruptValue` y **sí** es `ErrDatabase`: un fallo de la base no vuelve dañado al dato. `All` marca el mismo error de base con la misma marca, así que los dos verbos del módulo dan el mismo veredicto sobre la misma taxonomía. La aserción original (que `Get` marcara el error de base como `ErrCorruptValue`) quedó invertida. |
| `TestCorruptRecordIsTreatedAsAbsentByGetAndRepairedByPut` | **BUG-7 (arreglado).** Un valor ilegible es invisible para `All()` (el prune no lo ve), pero `Get()` lo trata como **ausente** (`found == false`, sin error) y el `Put` siguiente **repara** el registro: la entrada vuelve a `All()` y la lista de corruptos queda vacía. |
| `TestDeleteRepairsACorruptRecord` | **BUG-7.** `Delete(rel)` **sí** borra un registro corrupto, porque borra por clave y no mira el valor. Es el primitivo de reparación que existe en la API pero que ningún comando del producto usa. |
| `TestEmptyJSONValueIsReportedAsACorruptRecord` | **BUG-10 (arreglado).** Un valor `null` (JSON válido) decodifica sin error a un `FileState` vacío y **no** se reporta como registro sano: no describe ningún archivo, así que va a la lista de corruptos **con su clave** (que sí se conoce y sí se puede borrar con `Delete`). `Get` lo trata como ausente, igual que un valor ilegible. La aserción original (que fuera un registro sano con `rel` vacío) quedó invertida. |
| `TestRecordWithoutHashNorChunksIsReportedAsACorruptRecord` | **BUG-10 (arreglado).** Un valor que decodifica pero no trae ni `hash` ni ids de chunks tampoco describe un archivo indexado: no se puede comparar con el hash nuevo para saber si el archivo cambió, ni borrar por id. Va a la lista de corruptos y `Get` lo da como ausente. |
| `TestRecordWithHashAndNoChunksIsHealthy` | **BUG-10 (arreglado).** Un archivo que produjo **cero chunks** sí es un archivo: tiene su `hash` y solo le falta la lista de ids. El arreglo de BUG-10 no puede confundirlo con un registro fantasma. |
| `TestPutRejectsAStateThatDescribesNoFile` | **BUG-10 (arreglado).** Defensa de fondo: `Put` no puede dejar un registro que el módulo no va a poder leer después (ni hash ni ids). El que escribe y el que leen tienen que hablar del mismo registro. |
| `TestAllReturnsTheRelOfTheKeyNotTheValue` | **BUG-9 (arreglado).** `All()` devuelve el `rel` de la **clave** del bucket, no el que dice el valor. Con la clave `clave.md` y el valor diciendo `otro.md`, `All` devuelve `clave.md`, la lista de chunks sobrevive, `Delete(st.Rel)` borra la entrada real, y el log nombra la divergencia. La aserción original (que `All` devolviera el `rel` del valor) quedó invertida. |
| `TestGetReturnsTheRelOfTheKeyNotTheValue` | **BUG-9 (arreglado).** `Get("clave.md")` devuelve `Rel == "clave.md"` aunque el valor JSON diga `otro.md`: la clave es la identidad en los dos verbos del módulo, no solo en `All`. |
| `TestOpenDoesNotBlameAnotherProcessWhenTheFileIsNotADatabase` | **BUG-11 (arreglado).** `Open` sobre un archivo que no es una base bbolt devuelve `invalid database` **sin** el sufijo "(otro proceso puede tenerlo abierto)". Ese sufijo sale solo con `bolt.ErrTimeout`, que es el error del lock: culpar a otro proceso cuando el archivo está dañado mandaba al operador a buscar un proceso fantasma. La aserción original (que el sufijo apareciera siempre) quedó invertida. El caso del lock sigue cubierto por `TestOpenSaysWhenAnotherProcessHoldsTheManifest`. |

## Cómo se reproducen los escenarios que el encargo pedía

| Escenario del encargo | Test |
|---|---|
| Manifiesto vacío | `TestAllOnEmptyManifestReturnsNoRecords`, `TestGetMissingFileReturnsZeroState` |
| Manifiesto corrupto (JSON inválido) | `TestGetTreatsADamagedRecordAsAbsent`, `TestGetDoesNotFailOnACorruptValue`, `TestCorruptRecordIsTreatedAsAbsentByGetAndRepairedByPut`, `TestAllSkipsCorruptValue`, `TestAllWithCorruptReportsTheUnreadableEntries` |
| `Put` / `Get` | `TestPutGetAllDelete` (preexistente) + toda la sección de contrato |
| Varios archivos | `TestSeveralFilesRoundTrip`, `TestAllReturnsRecordsSortedByKey` |
| Archivo con lista de ids vacía | `TestFileWithEmptyChunkListRoundTrips` |
| Escritura concurrente | `TestConcurrentPutsAreSerialized` |
| Escritura atómica / corte a mitad | No hay test: bbolt garantiza la atomicidad del commit y no se puede simular un corte a mitad desde el paquete. Lo que **sí** se testea es el resultado: `TestOpenFailsOnGarbageFileAndKeepsIt` (archivo inválido detectado, no pisado) y `TestOpenFailsWhenBucketNameIsTaken` (base abierta pero inutilizable, error claro). Ver `bugs.md`, BUG-4, para el ángulo que falta. |
| Manifiesto inexistente | `TestOpenCreatesMissingParentDirectories`, `TestEmptyFileIsOpenedAsANewManifest` |

## Lo que no se testea (y por qué)

- **Integración con Qdrant.** `internal/manifest` no conoce Qdrant. Que los ids del
  manifiesto borren los puntos correctos se verifica en `internal/ingest`, no acá.
- **Prune end-to-end.** Igual motivo: el prune es de `ingest`.
- **Multi-proceso.** El test del lock cubre el caso de un segundo `Open` en el mismo
  proceso, que es el mismo `flock`. Dos procesos reales se comportan igual.


---

## `adversarial_test.go` (nuevo, `mod/test-documento`)

Ataque a la base del manifiesto.

| Test | Qué afirma |
|---|---|
| `TestPutOnAClosedManifestIsNotADatabaseError` | **BUG-14**: `Put` sobre un manifiesto cerrado no marca la falla con `ErrDatabase` |
| `TestDeleteOnAClosedManifestIsNotADatabaseError` | **BUG-14**: lo mismo en `Delete` |
| `TestTheManifestDoesNotNoticeThatItsFileWasReplaced` | **BUG-15**: con el archivo borrado a mano, el `Put` sale bien y el estado se pierde: el manifiesto nuevo queda vacío |
| `TestOpenOnADirectoryFailsWithAClearError` | `Open` sobre un directorio falla con un error que dice qué pasó |
| `TestOpenOnAPathWhoseParentIsAFileFails` | `Open` con un padre que es un archivo falla al crear el directorio |

Cobertura del paquete: **100,0 %** (mismo piso que antes de la tanda).
