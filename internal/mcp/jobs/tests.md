# Tests — `internal/mcp/jobs`

## Cómo correrlos

```bash
cd <repo>/argos
go test ./internal/mcp/jobs/ -v -count=1
go test ./internal/mcp/jobs/ -cover -count=1
go test ./internal/mcp/jobs/ -race -count=1
```

Sin red, sin Qdrant, sin modelo. El doble es un **binario de shell falso**:
cada test escribe un script en `t.TempDir()` y lo pasa al runner real. El
script decide si duerme o no según los argumentos, así que un solo binario
sirve para el job largo y el corto.

## Estado

```
Cobertura: 96.9 % de statements del paquete
Tests:     29 funciones (6 originales + 20 adversariales + 3 de la foto)
```

## Casos

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestStartAndPoll` | Un job arranca, corre y termina con su salida | `index --db knowledge` | `job.ID` no vacío y `Done` false al arrancar; al terminar, `Output` con `index --db knowledge` y `ExitCode` 0 |
| `TestListAndEviction` | Con `max = 2`, no sobreviven más de 2 jobs | 3 jobs de `doctor` | `len(list) ≤ 2` y el primero está `Done` |
| `TestCancelRunningJob` | `Cancel` detiene un job vivo | `sleep 5` | `Cancel` devuelve `true`; al terminar, `Canceled` es `true` y un `Cancel` posterior devuelve `false` |
| `TestUnknownJob` | Un id inexistente no existe | `Get("nope")` | `ok` es `false` |
| `TestGetWindowPaginatesOutput` | La salida se pagina por bytes | salida de 10 bytes | Ventana completa: `TotalBytes` 10, `Output` completa, `More` false. Ventana de 4: `Output` "0123", `More` true. Cola: "456789", `More` false |
| `TestGetWindowClampsOffsetAndLimit` | Un rango inválido se acota y no entra en panic | `GetWindow(id, -5, -1)` | `ok` true, `Offset` 0; un id inexistente devuelve `ok` false |

## La foto del job (`snapshot_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestStartReturnsASnapshotNotTheLiveJob` | `Start` no devuelve el struct que la goroutine muta (carrera de datos, BUG-01) | job con `sleep 0.05` | el `*Job` devuelto se puede serializar sin carrera mientras el job corre |
| `TestStartSnapshotDoesNotChangeWhileTheJobRuns` | la foto queda congelada en el arranque | job con `sleep 0.05` | la foto tiene `Done` false después de que el job terminó |
| `TestGetReturnsACopy` | `Get` también devuelve una copia | job terminado | mutar la copia no cambia el estado del manager |

## Los adversariales (`adversarial_test.go`)

Llegaron con la pasada adversarial del 2026-11-26 y atacan lo que los de arriba dan por sano:

| Test | Qué rompe a propósito |
|---|---|
| `TestCancelOnAFinishedJobReturnsFalse`, `TestCancelTwiceOnTheSameRunningJob`, `TestCancelOnAnUnknownJobReturnsFalse` | cancelar lo que ya no está |
| `TestCanceledJobIsNotMarkedAsCanceled` | el flag `Canceled` cuando el proceso ya arrancó (BUG-02) |
| `TestListWithTenThousandJobsDoesNotBlowUp` | `List` con 10 000 jobs |
| `TestEvictionNeverDropsARunningJob` | el tope con jobs corriendo (BUG-03: el tope es blando) |
| `TestJobWithOneMegabyteOfOutputIsCapped` | 1 MB de salida contra el tope del runner |
| `TestJobOutputKeepsStdoutAndStderr` | stdout y stderr pegados, en ese orden |
| `TestJobCommandIsTheJoinedArgv`, `TestStartWithNoArgumentsJoinsToTheBareBinary` | cómo se arma `Command` |
| `TestFailedJobKeepsTheExitCode` | el código de salida se propaga |
| `TestGetWindow*` (cinco) | offset negativo, offset más allá del final, límite negativo, id desconocido, `TotalBytes` |
| `TestNewWithANonPositiveMaxUsesTwenty` | `max <= 0` cae al default |
| `TestJobsAreEvictedOnceTheyFinish`, `TestGetOnAnUnknownJobReturnsFalse`, `TestListIsEmptyForAFreshManager` | los bordes del manager |

## `ETXTBSY`: por qué los helpers esperan 20 ms

Los tests escriben un script en `t.TempDir()` y lo ejecutan. En Linux, un archivo recién escrito puede
devolver `fork/exec …: text file busy` durante unos milisegundos: el kernel todavía lo ve abierto para
escritura. No es un bug del manager —el job termina con `Error` y salida vacía, correctamente— sino una
ventana del arnés, y aparecía 1 de cada 5 corridas con `-count=5`.

`advBin` y `fakeRunner` esperan 20 ms después de escribir. Si vuelve a aparecer en otro paquete, el
arreglo va en el helper que crea el script, no en el runner.

## Qué NO está cubierto

- **La carrera entre la goroutine del job y el puntero que devuelve `Start`.**
  Los tests leen el job por `Get` y `GetWindow`, que devuelven **copias**; el
  puntero vivo que devuelve `Start` no lo serializa ningún test de este paquete.
  El detector de carreras no tiene nada que ver. La carrera sí aparece en
  `internal/mcp/tools`, que serializa ese puntero (ver BUG-01 en `bugs.md`).
- **El flag `Canceled` con el proceso ya en marcha.** `TestCancelRunningJob`
  cancela **inmediatamente** después de `Start`, que es la ventana en que el
  proceso todavía no arrancó y el error que vuelve sí es `context.Canceled`.
  Cancelar un job **ya corriendo** produce `Canceled = false` y `ExitCode = -1`.
  Ver BUG-02 en `bugs.md`.
- **El tope blando.** `TestListAndEviction` verifica el límite con jobs cortos
  (todos terminados). Con un job **largo** en la cabeza, la expulsión se detiene
  y sobreviven más jobs que el tope. Ver BUG-03 en `bugs.md`.
- **El error de `randomID`.** El camino que devuelve error de `crypto/rand` no
  tiene test (requiere inyectar el fallo).
- **La copia de `GetWindow`.** El test verifica el `Output` recortado, pero no
  que el `Job` original siga intacto después de la llamada.
- **El campo `Offset`/`Limit` del `Job` devuelto por `Get`.** Solo se verifica
  el de la ventana.
- **La colisión de ids.** Con 4 bytes de entropía, dos ids iguales no tienen
  test (y el manager sobrescribiría el job anterior sin avisar).
