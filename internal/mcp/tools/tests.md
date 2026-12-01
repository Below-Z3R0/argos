# Tests — `internal/mcp/tools`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/docs-readmes-6
go test ./internal/mcp/tools/ -v -count=1
go test ./internal/mcp/tools/ -cover -count=1
```

Sin red, sin `argosd` real, sin Qdrant, sin modelo. Los tres dobles:

| Doble | Qué simula |
|---|---|
| `fakeArgosctl` | Un `argosctl` de shell que responde según el subcomando |
| `recordingArgosctl` | Un `argosctl` de shell que **graba cada invocación** (un argumento por línea, separadas por `---CALL---`) en un archivo |
| `daemonStub` + `httptest.NewServer` | Un `argosd` en proceso que registra path, método y body |

El `argosd` falso se levanta con `httptest`, así que vive en el proceso del test:
no hay puerto fijo ni dependencias externas. El transporte MCP es
`mcp.NewInMemoryTransports()`, y un test usa `httptest` con el handler
Streamable HTTP para probar el camino HTTP completo.

## Estado

```
Cobertura: 92.8% de statements del paquete
Tests:     107 test funs (26 + 1 de contrato en vivo + 5 de anotaciones + 11 de salida + 7 de superficie + 4 de progreso + 2 del golden + 9 de auth + 15 del resource + 3 del prompt + el resto de adversarial/contrato)
```

## Las anotaciones (`annotations_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestEveryToolHasAnnotations` | ninguna tool se publica sin anotaciones | el catálogo completo | toda tool tiene `annotations`, `title` y `openWorldHint` |
| `TestReadOnlyToolsAreMarkedAsSuch` | las 12 lecturas se declaran de solo lectura | `search`, `db_list`, `eval`, … | `readOnlyHint: true` y `openWorldHint: false` |
| `TestWriteToolsAreNotMarkedAsReadOnly` | las 12 escrituras no se camuflan de lectura | `db_rm`, `config_set`, `index`, … | `readOnlyHint: false` |
| `TestDestructiveToolsAreMarked` | solo las 4 destructivas lo dicen | `db_rm`, `snapshot_delete`, `snapshot_restore`, `config_set` | `destructiveHint: true` y ninguna otra |
| `TestIdempotentToolsAreMarked` | las idempotentes lo dicen | `models_load`, `config_get`, `config_set`, `job_cancel` | `idempotentHint: true` |

## La salida estructurada y el presupuesto (`output_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestSearchStructuredContentHasTheHits` | `search` devuelve los hits como objeto tipado | daemon con un hit | `structuredContent.hits[0].path` y `.snippet` |
| `TestSearchStructuredContentKeepsTheText` | el texto sigue siendo el JSON crudo | daemon con un hit | el texto trae el JSON del daemon |
| `TestSearchDefaultBudgetIsFiveHits` | sin `k` el cliente recibe 5 hits, no 20 | daemon con 20 hits | 5 hits, `total` 20, `truncated` true |
| `TestSearchRefusesMoreThanTwentyHits` | pedir más de 20 es un error | `k: 21` | error con `k máximo` |
| `TestSearchCutsTheSnippetAtFourHundredChars` | el snippet se corta a 400 caracteres | hit de 1000 caracteres | snippet de 400 runes, `truncated` true |
| `TestSearchSnippetNeverCutsARune` | el corte no parte un rune | texto de acentos | el snippet termina en un rune entero |
| `TestSearchWithGarbageHasNoStructure` | lo que no parsea no se inventa | daemon con HTML | texto crudo + `warning`, sin `hits` |
| `TestDBListStructuredContent` | `db_list` devuelve las bases tipadas | tabla del CLI | `dbs[0]` con name, model, dims, collection, source |
| `TestDBInfoStructuredContent` | `db_info` devuelve el detalle tipado | detalle del CLI | `db` con name, source, model, dims, quant, files, chunks |
| `TestDBListWithAnUnknownTableHasNoStructure` | una tabla desconocida no se inventa | texto que no es tabla | texto crudo + `warning`, sin `dbs` |
| `TestJobStatusStructuredContent` | `job_status` devuelve el job tipado | job terminado | `id`, `done` y el resto de los campos |

## El resource del vault (`resources_test.go`)

Los cuatro casos de seguridad corren **antes** del camino feliz: cada uno tiene que fallar
con error y sin contenido.

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestVaultDocRejectsTraversal` | **defensa 1**: `..` no escapa, ni percent-encoded | `../etc/passwd`, `..%2F..%2Fetc%2Fpasswd`, `sub%2F..%2F..%2Fetc%2Fpasswd` | error que nombra el vault |
| `TestVaultDocRejectsAbsolutePath` | **defensa 3**: una ruta absoluta se rechaza, no se une a la raíz | `/etc/passwd` y `/etc/passwd.md` | error con `absoluta` |
| `TestVaultDocRejectsSymlinkOutside` | **defensa 2**: un symlink que apunta afuera no se sigue | `link.md` → archivo en otro `t.TempDir` | error que nombra el vault |
| `TestVaultDocRejectsOversizeFile` | **defensa 4**: el tope de 1 MiB | archivo de 2 MB | error con `2097152` |
| `TestVaultDocRejectsForeignExtension` | sólo `.md` y `.txt` | `config.yaml` | error con `extensión` |
| `TestVaultDocReadsMarkdown` | la plantilla se lista y un archivo anidado se lee por MCP | `vault://doc/sub%2Fnota.md` | texto completo y `text/markdown` |
| `TestVaultDocReadsNestedPathWithoutEncoding` | `{+path}` enruta una ruta de varios segmentos con `/` crudos | `vault://doc/learning/ia/archivo.md` | texto completo y `text/markdown` |
| `TestVaultDocMissingFileIsAnError` | un archivo inexistente no es un documento vacío | `no-existe.md` | error |
| `TestVaultDocRejectsEmptyURI` | una URI sin path no resuelve a la raíz | `vault://doc/` | error |
| `TestVaultDocNeedsAVault` | sin `Deps.Vault` no se lee del filesystem | `Deps{}` | error |
| `TestVaultDocReadsText` | la rama `.txt` y su MIME | `plano.txt` | `texto plano` y `text/plain` |
| `TestVaultDocRejectsDirectory` | un directorio no es un documento, aunque se llame `.md` | `carpeta.md/` | error |
| `TestVaultDocAcceptsExactlyOneMiB` | el borde exacto del tope | archivo de `1<<20` bytes | se lee entero |
| `TestVaultDocRejectsAMissingVaultRoot` | un `paths.vault` inexistente no es un vault vacío | raíz que no existe | error |
| `TestVaultDocRejectsAnotherScheme` | el resource sólo acepta `vault://doc` | `http://doc/nota.md` | error |

## El prompt `buscar-y-citar` (`prompts_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestBuscarYCitarPromptIsListed` | el prompt se publica con sus argumentos | `prompts/list` | `tema` requerido y `db` opcional |
| `TestBuscarYCitarBuildsGroundedInstructions` | el texto pide buscar, citar y admitir el vacío | `tema`, `db=knowledge` | menciona `search`, `path`, `heading`, `no devuelve resultados` |
| `TestBuscarYCitarNeedsTema` | `tema` se exige de verdad | sin `tema` y con `tema` en blanco | error del servidor en los dos |

## La superficie (`surface_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestAllGroupsPublishEveryTool` | la superficie completa publica 13 tools | `all` | los 13 nombres, uno por tool |
| `TestTheRemoteProfilePublishesFiveTools` | el perfil remoto publica 5 tools | `search,status,jobs` | search, service_status y los tres jobs |
| `TestNilGroupsMeansEverything` | un `Groups` nil publica todo | `nil` | 13 tools |
| `TestParseGroupsRejectsAnUnknownFamily` | una familia mal escrita no pasa | `search,busqueda` | error que nombra la familia |
| `TestParseGroupsRejectsAnEmptySpec` | un flag vacío no pasa | `""` | error |
| `TestParseGroupsAllIsEveryFamily` | `all` son todas las familias | `all` | 11 familias |
| `TestTheCollapsedToolsCarryTheirAction` | las familias colapsadas son 4 tools | `db,config,models,snapshot` | 4 tools con nombre de familia |
| `TestTheActionEnumIsInTheSchema` | el cliente ve las acciones en el schema | el catálogo | la descripción de `action` lista las acciones |

## El progreso de los jobs (`progress_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestIndexWithWaitSendsProgressNotifications` | el cliente que pide progreso recibe notificaciones | `index` con `wait` y `progressToken` | una notificación con el mensaje del job |
| `TestIndexWithWaitReturnsTheFinishedJob` | esperar devuelve el job terminado | `index` con `wait` | `structuredContent.done` en true |
| `TestIndexWithoutWaitReturnsImmediately` | sin `wait` la llamada vuelve al instante | `index` | el `job_id` sin esperar |
| `TestCancellingTheCallCancelsTheJob` | cancelar la llamada para el job | `index` con `wait` y el cliente se va | el job termina antes de su timeout |

## Los tokens (`auth_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestTheValidTokenIsAccepted` | el token bueno entra y trae su nombre | `Bearer <token de escritura>` | la identidad con `ReadOnly` en false |
| `TestTheInvalidTokenIsRejected` | un token que no existe no entra | tokens parecidos al bueno | `Authorize` devuelve false |
| `TestTheMissingHeaderIsRejected` | sin header no hay token | request sin `Authorization` | `Authorize` devuelve false |
| `TestTheReadOnlyTokenIsResolved` | el token `:ro` es de solo lectura | `Bearer <token de lectura>` | la identidad con `ReadOnly` en true |
| `TestTheWriteTokenCanWrite` | el token de escritura pasa el control | una tool de escritura | sin error |
| `TestTheReadOnlyTokenCannotWrite` | el token `:ro` no escribe | una tool de escritura | error |
| `TestTheGlobalReadOnlyStillBlocks` | el modo solo lectura del servidor manda | servidor en read-only | error |
| `TestOneHeavyJobPerToken` | un index o un eval por token | dos llamadas al mismo token | la segunda entra con 429 |
| `TestTheHeavyJobIsRejectedForABusyToken` | la tool responde 429 al token ocupado | un token con un job corriendo | error con el código 429 |

## El golden del catálogo (`golden_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestToolsListMatchesTheGolden` | el catálogo es el del snapshot: nombres y anotaciones | `testdata/tools_list.golden.json` | falla si cambió una tool o su anotación |
| `TestTheSchemaDoesNotGrowWithoutReview` | el schema no crece más de 20% sin revisar | el tamaño del golden | falla si el schema pasó el 120% del golden |

El golden se regenera con `UPDATE_GOLDEN=1 go test ./internal/mcp/tools/ -run Golden`.

## Casos

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestToolsOverMCP` | El servidor publica las tools y las dos primeras responden por HTTP | `search` con `query`,`db`,`k`; `doctor` | JSON con `a.md`; texto `todo en orden` |
| `TestReadOnlyBlocksWrites` | El modo solo lectura corta `config_set` | `key=index.dims`, `value=512` | Error con `solo lectura` |
| `TestConfigSetRejectsUnknownKey` | `allowedKey` acepta claves conocidas y rechaza las demás | `index.dims` / `some.unknown` | Acepta la primera, rechaza la segunda |
| `TestConfigSetRejectsUnknownKeyOverMCP` | Lo mismo, pero por el camino MCP completo | `unknown.key` | Error `no permitida` y **0 llamadas** al CLI |
| `TestSearchUsesDaemonWhenAvailable` | Con daemon vivo, `search` va al daemon | `query=x` | El hit viene del daemon, no del CLI |
| `TestSearchOverTheDaemonCarriesThePathPrefix` | **BUG-01 cerrado** (invierte `...LosesThePathPrefix`): el body lleva `path_prefix` | `query=hola`, `path_prefix=work` | `path_prefix:"work"` en el JSON del daemon; 0 llamadas al CLI |
| `TestToolArgumentAssembly` | **El argv exacto** de cada tool (20 casos en tabla) | Flags de `search`, `db`, `models`, `config`, `snapshot`, `doctor`, `paths`, `index` | Cada argv, comparado con `reflect.DeepEqual` |
| `TestIndexWithoutDryRunRunsAsJob` | `index` sin `dry_run` arranca un **job** y devuelve `job_id` | `db`, `path`, `full` | JSON con `id`; argv `index --db kb --path /tmp/x --full` |
| `TestEvalRunsAsJob` | `eval` arranca un job | `db`, `file`, `k`, `rerank`, `mode` | JSON con `id`; argv `eval --file q.yaml --db kb --k 5 --rerank off --mode dense` |
| `TestModelsLoadUsesDaemonNotRunner` | `models_load` habla con el daemon y **no** con el CLI | `model=embed` | `POST /v1/models/load` con `{"model":"embed"}`; 0 llamadas al CLI |
| `TestModelsUnloadUsesDaemonNotRunner` | Lo mismo para descargar | `model=embed` | `POST /v1/models/unload`; 0 llamadas al CLI |
| `TestServiceStatusUsesDaemon` | `service_status` va al daemon | sin argumentos | `GET /v1/status` con `argos_knowledge` |
| `TestDaemonErrorIsReportedForStatus` | Un error del daemon llega al cliente | daemon 502 | Error con `argosd:` |
| `TestSearchPropagatesDaemonErrorWhenDaemonAnswers` | **BUG-01**: si el daemon responde con error, su error es la respuesta | daemon 502 con `doesn't exist` | Error con el cuerpo del daemon y `502`; **0 llamadas** al CLI |
| `TestSearchFallsBackToCLIWhenDaemonIsUnreachable` | El fallback al CLI queda para el daemon inalcanzable | daemon con el puerto cerrado | La búsqueda funciona por el CLI |
| `TestRunnerExitCodeBecomesToolError` | Un exit code distinto de 0 es un error de tool | `doctor` con `exit 3` | Error con el texto del CLI (`boom`) |
| `TestRunnerFailureBecomesToolError` | Un fallo del runner es un error de tool | binario inexistente | Error con `runner:` |
| `TestMissingDaemonIsReported` | Sin daemon, las tres tools que lo necesitan lo dicen | `service_status`, `models_load`, `models_unload` | Error con `argosd` en los tres |
| `TestReadOnlyBlocksEveryWriteTool` | Las **10 tools que escriben** están bloqueadas (tabla con subtests) | `db_create`, `db_rm`, `models_install`, `models_use`, `config_set`, `snapshot_create`, `snapshot_delete`, `snapshot_restore`, `index`, `eval` | Error `solo lectura` y **0 llamadas** al CLI en todas |
| `TestReadOnlyAllowsIndexDryRun` | `index --dry-run` **sí** corre en modo solo lectura | `db`, `dry_run` | Sin error; argv `index --db kb --dry-run` |
| `TestDbRmRequiresForce` | `db_rm` exige `force=true` | `name=kb`, `force=false` | Error `force=true` y 0 llamadas al CLI |
| `TestJobTools` | `job_status` y `job_cancel` con id inexistente; `job_list` vacío | `id=nope` | Errores `no existe`; lista vacía |
| `TestJobStatusReturnsTheJob` | `job_status` devuelve el job que arrancó `index` | id real | JSON con `done:true` y el mismo `id` |
| `TestMetricsCountCalls` | `argos_mcp_calls_total` cuenta `ok` y `error` por tool | `doctor` + `db_rm` sin force | `status="ok",tool="doctor" 1` y `status="error",tool="db" 1` |
| `TestMetricsCountDaemonSearch` | Una búsqueda por daemon cuenta `source="daemon"` | `query=hola` | `argos_mcp_search_total{source="daemon"} 1` |
| `TestMetricsCountCLISearch` | Una búsqueda por CLI cuenta `source="cli"` y **no** `daemon` | daemon inalcanzable | `source="cli" 1` y sin `source="daemon"` |
| `TestSnapshotArgs` | El argv de las cuatro tools de snapshot | 5 combinaciones de acción/base/nombre | `snapshot create`, `snapshot list --db kb`, `snapshot delete s1 --db kb`, … |
| `TestAllowedKeyPrefixes` | Los prefijos de clave permitidos y los rechazados | 8 permitidas, 5 rechazadas | Acepta las primeras, rechaza las otras |
| `TestLiveServer` | Contrato contra un `argos-mcp` **real** | `ARGOS_MCP_URL` | Ver abajo |

`TestLiveServer` **skipea** salvo que se exporte `ARGOS_MCP_URL`: es el único test
del paquete que no corre siempre, y por eso está al final de la lista.

```
go test ./internal/mcp/tools/ -run TestLiveServer -v   # skipea
ARGOS_MCP_URL=http://127.0.0.1:7711 go test ./internal/mcp/tools/ -run TestLiveServer -v
```

## Qué NO está cubierto

- **El camino del daemon con `path_prefix`.** El schema lo publica y el body que se
  manda a `argosd` no lo incluye; no hay test que lo afirme. Ver BUG-01 en
  `bugs.md`.
- **`Deps.Jobs == nil`.** No hay test que arme un `Deps` incompleto: el crash se
  ve solo si alguien lo escribe. Ver BUG-03 en `bugs.md`.
- **La carrera entre la goroutine del job y quien serializa el `*Job`.** Los tests
  leen el job por `jobs.Manager.Get` (que devuelve una copia), nunca por el
  puntero que devuelve `Start`. Con `-race` la suite pasa; el problema aparece
  cuando el consumidor usa el puntero. Ver `internal/mcp/jobs/bugs.md`.
- **El error de `json.MarshalIndent`.** El `err` se descarta en las tres tools que
  serializan un job (`tools.go:228`, `:240`, `:248`): si el job tuviera un campo
  no serializable, la tool devolvería un resultado vacío en vez de un error. Hoy
  no puede pasar (todos los campos son primitivos), pero el error está descartado.
- **El contrato completo de las 24 tools.** `TestToolArgumentAssembly` fija el
  argv de 20 de ellas; las que dependen del daemon y las de job se cubren en
  tests propios. La lista de tools publicada al cliente se verifica solo por
  conteo (`len(tools.Tools) < 10`), no nombre por nombre.
- **El schema JSON que ve el cliente.** Ningún test inspecciona el `jsonschema` que
  el SDK deriva de los `*Input`: un cambio de tag no lo detecta nadie.
