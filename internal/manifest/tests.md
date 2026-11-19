# Tests — `internal/manifest`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/manifest
go test ./internal/manifest/ -cover -count=1
```

| | |
|---|---|
| Cobertura antes | **81.0%** (2 tests) |
| Cobertura después | **100.0%** |
| Tests | 2 preexistentes + **20 nuevos** |
| Pasan | los 22 |
| Skipean | 0 (`TestSecondOpenOfTheSameFileTimesOut` se skipea solo con `-short`, porque espera 5 s) |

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
| `TestGetFailsOnCorruptValue` | Un valor que no es JSON válido hace fallar `Get` con `manifest: get bad.md: …` y devuelve `found == false`. Un registro corrupto **no** se reporta como encontrado. |
| `TestAllFailsOnCorruptValue` | Un solo valor corrupto hace fallar `All` completo, incluso con un registro sano en el mismo manifiesto. Esto es lo que bloquea el `prune` entero (ver `bugs.md`, BUG-2). |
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

## Cómo se reproducen los escenarios que el encargo pedía

| Escenario del encargo | Test |
|---|---|
| Manifiesto vacío | `TestAllOnEmptyManifestReturnsNoRecords`, `TestGetMissingFileReturnsZeroState` |
| Manifiesto corrupto (JSON inválido) | `TestGetFailsOnCorruptValue`, `TestAllFailsOnCorruptValue` |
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
