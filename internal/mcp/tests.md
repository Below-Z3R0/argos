# Tests — `internal/mcp`

Qué prueba cada test, cuáles skipean y por qué, y qué sigue sin cubrir.

## Reglas de este módulo

- **Sin red, sin `argosd`, sin binario real.** El `Runner` es un tipo
  concreto (`*runner.Runner`), no una interfaz, así que no hay doble que
  mockear: los tests usan un **script falso** como `argosctl`.
- **Deterministas.** Sin reloj ni orden de mapas. El único caso que depende
  del orden de un mapa (`--filter` en `search`) usa **una sola clave** para
  que el argv esperado sea estable.
- **El stack vivo va detrás de una env var** que skipea (`ARGOS_MCP_URL`), y
  solo vive en `tools/live_test.go`.
- **Sin tocar código de producción para testear.** Cuando una tool no se
  puede observar por su resultado (los jobs), se verifica por el lado del
  runner: el script falso graba su argv a un archivo.

## Cobertura

| Paquete | Antes | Ahora |
|---|---|---|
| `internal/mcp/daemon` | 0.0% | **83.3%** |
| `internal/mcp/jobs` | 70.1% | **91.8%** |
| `internal/mcp/runner` | 90.2% | 90.2% |
| `internal/mcp/tools` | 33.5% | **96.6%** |
| **total del módulo** | 46.9% | **93.6%** |

## `runner/runner_test.go` — 90.2%

| Test | Qué prueba |
|---|---|
| `TestRunCapturesOutput` | El runner separa stdout y stderr: el resultado JSON va a stdout, el aviso a stderr |
| `TestRunReportsExitCode` | Un exit code distinto de 0 viaja en `Result.ExitCode`, no como error de Go |
| `TestRunTimesOut` | El timeout corta el proceso y deja `TimedOut` en true |
| `TestOutputIsCapped` | `limitedBuffer` corta la salida en el límite y marca "salida truncada" |
| `TestMissingBinary` | Sin binario configurado, `Run` devuelve error |

**Lo que falta:** el caso en que el binario existe pero no se puede ejecutar
(permisos, no es un ejecutable) — la rama `exec` no-`ExitError` de
`runner.go:73`.

## `jobs/jobs_test.go` — 87.4%

| Test | Qué prueba |
|---|---|
| `TestStartAndPoll` | `Start` devuelve un id y el job termina solo; `Get` ve el `Output` y el `ExitCode` |
| `TestListAndEviction` | Con `max=2` el manager conserva los últimos 2 jobs y `List` devuelve el más reciente primero |
| `TestCancelRunningJob` | `Cancel` corta un job vivo, el job queda `Canceled`, y `Cancel` sobre un job terminado devuelve false |
| `TestUnknownJob` | Un id inexistente no aparece en el mapa |
| `TestGetWindowPaginatesOutput` | `GetWindow` recorta la salida por bytes: `TotalBytes` es el tamaño real, `Offset`/`Limit` el rango pedido, `More` avisa que queda cola |
| `TestGetWindowClampsOffsetAndLimit` | Offset negativo se corrige a 0 y limit no positivo cae a la ventana por defecto; un id inexistente no entra |

**Lo que falta:**

- **Persistencia entre reinicios** (BUG-04): hoy el estado vive en memoria, así
  que no hay nada que testear. Cuando se persista, el test va acá.
- **Un job que falla** (exit code ≠ 0 o binario que no existe): hoy `Start`
  solo se prueba con jobs que terminan en 0.

## `daemon/client_test.go` — 83.3% (nuevo, estaba en 0.0%)

| Test | Qué prueba |
|---|---|
| `TestNewEmptyBaseURLDisablesClient` | `New("")` devuelve `nil`: sin daemon configurado, las tools que lo necesitan fallan solas |
| `TestSearchPostsToDaemon` | `Search` hace `POST /v1/search` con el body JSON y devuelve la respuesta cruda |
| `TestLoadAndUnloadPostTheModel` | `Load` y `Unload` pegan a `/v1/models/load` y `/v1/models/unload` con `{"model":...}` |
| `TestStatusGetsStatus` | `Status` hace `GET /v1/status` |
| `TestNonOKStatusBecomesError` | Un status distinto de 200 se convierte en error que **lleva el status y el cuerpo** de `argosd` |
| `TestUnreachableDaemonBecomesError` | Un daemon muerto produce un error etiquetado `argosd:` en vez de un panic |
| `TestNonOKStatusIsAStatusError` | Un status distinto de 200 devuelve un `*daemon.StatusError` con `Status` y `Body`: el daemon **respondió**, y su error es la respuesta (BUG-01) |
| `TestTransportErrorIsNotAStatusError` | Un daemon que no responde **no** devuelve un `*StatusError`: es el único caso en que el fallback al CLI es legítimo |

**Lo que falta:** el límite de 8 MiB de `io.LimitReader` (`client.go:84`) no se
prueba; haría falta un daemon que devuelva más de 8 MiB.

## `tools/tools_test.go` — 96.6%

### Los fixtures

| Helper | Qué hace |
|---|---|
| `fakeArgosctl` | Script falso que responde por subcomando (`search`, `doctor`, `config`) y ecoa el resto |
| `recordingArgosctl` | Script falso que **graba su argv** en un archivo (un argumento por línea, invocaciones separadas por `---CALL---`) y devuelve la ruta |
| `calls` | Parsea ese archivo y devuelve una lista de invocaciones, cada una con sus argumentos |
| `newToolSession` | Levanta el servidor MCP **en memoria** (`mcp.NewInMemoryTransports`) con las tools registradas y devuelve la sesión de cliente |
| `callTool` | Invoca una tool por MCP con timeout de 20 s |
| `waitJob` | Espera a que un job termine (deadline de 10 s) |
| `daemonStub` | `argosd` falso que registra path, método y body de la última request |

### Integración MCP

| Test | Qué prueba |
|---|---|
| `TestToolsOverMCP` | El servidor expone el juego completo de tools; `search` y `doctor` devuelven la salida del CLI |
| `TestReadOnlyBlocksWrites` | En modo solo lectura, `config_set` devuelve error y no ejecuta nada |
| `TestSearchUsesDaemonWhenAvailable` | Con daemon configurado, `search` **no** llama al CLI: devuelve la respuesta de `argosd` |
| `TestLiveServer` | Contra un `argos-mcp` vivo. **Skipea** salvo que se exporte `ARGOS_MCP_URL` |

### Armado de argumentos

`TestToolArgumentAssembly` (tabla, 20 casos) comprueba el `[]string` exacto que
cada tool pasa al runner: `search` (con todos los flags y sin opcionales),
`db_list`, `db_info`, `db_create` (con y sin `--name`/`--model`), `db_rm`,
`models_install`, `models_use`, `models_catalog`, `config_get`, `config_set`,
`snapshot_create` (con y sin `--db`), `snapshot_list`, `snapshot_delete`,
`snapshot_restore`, `doctor`, `paths` e `index --dry-run` (incluido `--chunks`).

| Test | Qué prueba |
|---|---|
| `TestIndexWithoutDryRunRunsAsJob` | Sin `dry_run`, `index` devuelve un `job_id` y el argv del job es el esperado |
| `TestEvalRunsAsJob` | `eval` corre como job con su argv completo |

### Camino del daemon

| Test | Qué prueba |
|---|---|
| `TestModelsLoadUsesDaemonNotRunner` | `models_load` habla con `argosd` (`POST /v1/models/load`) y **no** ejecuta `argosctl` |
| `TestModelsUnloadUsesDaemonNotRunner` | Ídem para `models_unload` |
| `TestServiceStatusUsesDaemon` | `service_status` hace `GET /v1/status` |
| `TestDaemonErrorIsReportedForStatus` | Un 502 del daemon llega al cliente como error con el status de `argosd` |
| `TestSearchPropagatesDaemonErrorWhenDaemonAnswers` | **Cierra BUG-01**: un 502 del daemon llega al cliente como error (con el status y el cuerpo de `argosd`) y **el CLI no se ejecuta** |
| `TestSearchFallsBackToCLIWhenDaemonIsUnreachable` | Con el daemon caído (error de transporte) la búsqueda **sí** cae al CLI local y funciona |
| `TestMissingDaemonIsReported` | Sin daemon configurado, `service_status`, `models_load` y `models_unload` devuelven error explícito |

### Mapeo de errores

| Test | Qué prueba |
|---|---|
| `TestRunnerExitCodeBecomesToolError` | Un exit code ≠ 0 se convierte en `isError: true` con el texto del CLI |
| `TestRunnerFailureBecomesToolError` | Un fallo de exec (binario inexistente) también se convierte en `isError: true` con el mensaje del runner |

### Guardas

| Test | Qué prueba |
|---|---|
| `TestReadOnlyBlocksEveryWriteTool` | Las 10 tools que escriben (`db_create`, `db_rm`, `models_install`, `models_use`, `config_set`, `snapshot_create`, `snapshot_delete`, `snapshot_restore`, `index`, `eval`) devuelven "solo lectura" y **no** ejecutan nada |
| `TestReadOnlyAllowsIndexDryRun` | `index --dry-run` sí corre en solo lectura: no escribe |
| `TestDbRmRequiresForce` | `db_rm` sin `force=true` no borra nada |
| `TestConfigSetRejectsUnknownKeyOverMCP` | Una clave fuera de los prefijos permitidos no llega al CLI |
| `TestConfigSetRejectsUnknownKey` | `allowedKey` acepta `index.dims` y rechaza `some.unknown` |
| `TestAllowedKeyPrefixes` | Los 8 prefijos permitidos entran; los que no, salen |

### Jobs

| Test | Qué prueba |
|---|---|
| `TestJobTools` | `job_status` y `job_cancel` con id inexistente fallan; `job_list` devuelve un array vacío válido |
| `TestJobStatusReturnsTheJob` | Tras arrancar un `index`, `job_status` devuelve el job terminado con su id |

### Métricas

| Test | Qué prueba |
|---|---|
| `TestMetricsCountCalls` | Se cuenta `argos_mcp_calls_total{status="ok",tool="doctor"}` y `{status="error",tool="db"}` |
| `TestMetricsCountDaemonSearch` | Una búsqueda que va por el daemon cuenta `argos_mcp_search_total{source="daemon"}` |
| `TestMetricsCountCLISearch` | Una búsqueda que cae al CLI local cuenta `argos_mcp_search_total{source="cli"}` y **no** cuenta `source="daemon"` |

### Helpers puros

| Test | Qué prueba |
|---|---|
| `TestSnapshotArgs` | El orden de `snapshotArgs` es `snapshot <acción> [nombre] [--db X]` |
| `TestAllowedKeyPrefixes` | Ver arriba |

## Qué NO se testea (y por qué)

| Falta | Por qué |
|---|---|
| **El JSON real que devuelve `argosctl`** | Los tests usan un script falso. El contrato de salida del CLI se prueba en el módulo del CLI, no acá |
| **La caída del daemon en producción** | `TestSearchPropagatesDaemonErrorWhenDaemonAnswers` y `TestSearchFallsBackToCLIWhenDaemonIsUnreachable` cubren los dos caminos con un daemon falso. El resto (proceso muerto, timeout) lo cubre `daemon/client_test.go` |
| **`models_install` descargando 600 MB** | Requiere red y ~600 MB de disco. El bug (que la descarga es síncrona) está documentado en `bugs.md`; el test que hace falta es de **timeout**, no de descarga, y va con un binario falso que duerme |
| **La collection de Qdrant** | No es de este módulo: es del store |
| **La carga real del modelo (1,66 GB, 14,66 s)** | Verificada contra el stack vivo en `bugs.md`; no es reproducible en CI |

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/mcp
go test ./internal/mcp/... -cover -count=1
```

Contra un servidor vivo:

```bash
ARGOS_MCP_URL=http://127.0.0.1:7711 go test ./internal/mcp/tools/ -run TestLiveServer -v
```

El test vivo **no** corre por defecto: skipea con un mensaje que dice qué
variable falta.
