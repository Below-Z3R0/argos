# Tests — cmd/argosctl

> 14 archivos de test, 4.001 líneas. Cobertura: **66,9 %** de las sentencias
> (`go test ./cmd/argosctl/ -cover -count=1`). Sin red, sin Qdrant y sin ONNX:
> los dobles son el `HOME` temporal, un puerto cerrado, un daemon falso de
> `httptest` y scripts falsos.

```bash
go test ./cmd/argosctl/ -cover -count=1
go test ./cmd/argosctl/ -run TestDBDocs -v -count=1
```

## Casos

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestRunWithoutArgumentsIsAUsageError` | el despacho sin argumentos | `run([])` | error de uso |
| `TestRunWithAnUnknownCommandIsAUsageError` | comando inexistente | `run(["nope"])` | error de uso |
| `TestRunVersionPrintsTheVersion` | `version` | `run(["version"])` | la versión en stdout |
| `TestRunVersionAliases` | los alias del mapa | `-v`, `--version` | la misma salida |
| `TestRunHelpPrintsTheUsageAndSucceeds` | `help` | `run(["help"])` | el texto de uso, sin error |
| `TestRunHelpListsEveryCommand` | el uso lista los 13 comandos | `run(["help"])` | cada nombre presente |
| `TestRunDBWithoutArgumentsIsAUsageError` | `db` sin subcomando | `run(["db"])` | error de uso |
| `TestRunDBWithAnUnknownSubcommandIsAUsageError` | `db` con subcomando inválido | `run(["db","nope"])` | error de uso |
| `TestRunDBListUsesTheBasesOfTheConfiguredHome` | `db list` mira el home configurado | home temporal | las bases de ese home |
| `TestRunDBInfoThroughTheDispatch` | `db info` por el mapa | base creada | sus metadatos |
| `TestRunModelsWithoutArgumentsIsAUsageError` | `models` sin subcomando | `run(["models"])` | error de uso |
| `TestRunModelsWithAnUnknownSubcommandIsAUsageError` | subcomando inválido | `run(["models","nope"])` | error de uso |
| `TestRunModelsShowThroughTheDispatch` | `models show` por el mapa | id del catálogo | la ficha |
| `TestRunModelsShowFailsOnAnUnknownID` | id inexistente | id inventado | error |
| `TestRunConfigWithoutArgumentsIsAUsageError` | `config` sin subcomando | `run(["config"])` | error de uso |
| `TestRunConfigPathThroughTheDispatch` | `config path` | `run(["config","path"])` | la ruta del archivo |
| `TestRunPathsThroughTheDispatch` | `paths` | `run(["paths"])` | las 7 rutas |
| `TestRunCompletionPrintsTheScriptForEachShell` | `completion` | `bash`, `zsh`, `fish` | el script de cada shell |
| `TestRunCompletionWithAnUnknownShellIsAUsageError` | shell inválido | `run(["completion","nope"])` | error de uso |
| `TestRunCompletionWithoutArgumentsIsAUsageError` | `completion` sin shell | `run(["completion"])` | error de uso |
| `TestExitCodeTellsTheUsageApartFromTheRest` | el código de salida | error de uso vs. otro | 1 vs. 2 |
| `TestExitCodeSeesThroughAWrappedError` | un error envuelto sigue siendo de uso | `fmt.Errorf("%w", errUsage)` | 1 |
| `TestPathsShowsEveryPathInUse` | `paths` no deja ninguna ruta afuera | config con home y vault | config, home, models, data, qdrant, vault, compose |
| `TestModelsListNeedsASubcommand` | `models list` sin nada más | catálogo vacío | mensaje que apunta a `models catalog` |
| `TestModelsListRejectsAnUnknownSubcommand` | subcomando inválido | `models nope` | error de uso |
| `TestModelsListRejectsAnUnknownTask` | `--task` inválido | `--task inventado` | error de uso |
| `TestModelsListWithoutInstalledModelsExplainsWhereToLook` | catálogo sin instalados | store vacío | mensaje con `models catalog` |
| `TestModelsListShowsTheInstalledOnes` | lista los instalados | store con un modelo | el id en la tabla |
| `TestModelsListWithAllShowsTheCatalogToo` | `--all` incluye los no instalados | `--all` | el catálogo completo |
| `TestModelsListFiltersByTask` | `--task` filtra | `--task embedding` | solo embedders |
| `TestModelsListReportsAnInterruptedDownload` | descarga en curso | estado `downloading` | el porcentaje |
| `TestModelsListReportsAFailedDownload` | descarga fallada | estado `failed` | "incompleta" |
| `TestModelsCatalogShowsTheWholeCatalog` | `models catalog` | catálogo con tareas | una fila por modelo |
| `TestModelsCatalogFiltersByTier` | `--tier` | tier existente | solo ese tier |
| `TestModelsCatalogMarksTheDefaultOfItsTask` | el default de su tarea | config con default | el `*` en el tier |
| `TestModelsShowNeedsExactlyOneID` | `models show` con dos ids | dos args | error de uso |
| `TestModelsShowFailsOnAnUnknownID` | id inexistente | id inventado | error |
| `TestModelsShowDescribesTheModel` | la ficha completa | id del catálogo | params, dims, RAM, disco, licencia |
| `TestModelsShowSaysThatTheModelIsNotInstalled` | sin instalar | store vacío | "instalado no" |
| `TestModelsShowSaysThatTheModelIsInstalled` | instalado | store con el modelo | fecha y bytes |
| `TestModelsShowDescribesAReranker` | un reranker | id de reranker | capas y contexto, no dims |
| `TestDoctorReportsEverySection` | `doctor` imprime todas las secciones | config válida | config, home, vault, catálogo, tareas, qdrant, runtime, gpu, docker |
| `TestDoctorReportsAValidConfiguration` | todo en orden | config válida | "todo en orden" |
| `TestDoctorReportsAnUnwritableHome` | home no escribible | `ARGOS_HOME` apunta a un archivo | sección `home` con ✗ |
| `TestDoctorSaysThatTheQdrantCollectionDoesNotExistYet` | colección todavía inexistente | Qdrant sin colección | "todavía no existe", no error |
| `TestGetKeyReadsEveryDocumentedKey` | `getKey` cubre cada clave | config completa | el valor de cada clave |
| `TestGetKeyRejectsAnUnknownKey` | clave inexistente | `clave.inventada` | error de uso |
| `TestSetKeyWritesEveryDocumentedKey` | `setKey` cubre cada clave | config completa | el valor escrito y releído |
| `TestSetKeyTreatsAutoAsTheModelDefault` | `index.dims auto` | `auto` | dims 0 |
| `TestSetKeyRejectsWhatCannotBeParsed` | valor no parseable o no positivo | `"abc"`, `0` y `-8` en `index.upsert_batch` | error |
| `TestSetKeyRejectsAnUnknownKey` | clave inexistente | `clave.inventada` | error de uso |
| `TestSetKeyRejectsAValueThatDoesNotValidate` | el valor no valida la config | ruta inválida | error |
| `TestConfigWithoutArgumentsIsAUsageError` | `config` sin subcomando | `config` | error de uso |
| `TestConfigWithAnUnknownSubcommandIsAUsageError` | subcomando inválido | `config nope` | error de uso |
| `TestConfigPathPrintsThePathOfTheConfiguration` | `config path` | config temporal | la ruta |
| `TestConfigListPrintsTheWholeConfiguration` | `config list` | config completa | el YAML |
| `TestConfigGetNeedsExactlyOneKey` | `config get` sin clave | `config get` | error de uso |
| `TestConfigGetPrintsTheValueOfTheKey` | `config get` | clave válida | el valor |
| `TestConfigGetFailsOnAnUnknownKey` | clave inexistente | `config get nope` | error de uso |
| `TestConfigSetNeedsAKeyAndAValue` | `config set` incompleto | sin valor | error de uso |
| `TestConfigSetWritesTheFileAndTheValueIsReadBack` | el valor queda en disco | clave y valor | el archivo actualizado |
| `TestConfigSetRejectsAnUnknownKey` | clave inexistente | `config set nope 1` | error de uso |
| `TestConfigSetOnIndexDimsWarnsAboutTheExistingBases` | cambiar `index.dims` avisa | bases registradas | el aviso por base |
| `TestResetKeyNeedsAKey` | `config reset` sin clave | `config reset` | error de uso |
| `TestResetKeyBringsBackTheDefault` | la clave vuelve al default | clave escrita | el valor del código |
| `TestResetKeyOnlyRemovesThatOneKey` | el resto de la config no se toca | dos claves escritas | solo falta la borrada |
| `TestResetKeyFailsWhenTheFileDoesNotExist` | sin archivo de config | home vacío | error |
| `TestResetKeyFailsWhenTheKeyIsNotThere` | clave inexistente | clave inventada | error |
| `TestResetKeyFailsWhenTheSectionIsNotThere` | sección inexistente | `no.existe.clave` | error |
| `TestDBDocsRejectsNegativeWindowValues` | `--limit`/`--offset` negativos o no numéricos | seis casos | error de uso, nunca panic (BUG-1) |
| `TestDBDocsAcceptsAnEmptyWindowAndAnOffsetPastTheEnd` | los bordes válidos | `--limit 0`, `--offset 10` | ventana vacía, sin panic |
| `TestDBRemoveDeletesABaseWithCorruptMetadata` | borrar una base con `meta.json` ilegible y Qdrant caído | base rota + `--force` | la base desaparece (R-1) |
| `TestDBCreateNeedsExactlyOnePath` | `db create` con cero o dos rutas | args variables | error de uso |
| `TestDBCreateRefusesAModelThatIsNotInstalled` | modelo no instalado | id ausente | error |
| `TestDBCreateRollsBackWhenQdrantIsUnreachable` | Qdrant caído | URL cerrada | la base no queda registrada |
| `TestDBCreateAcceptsTheFlagsBeforeOrAfterThePath` | el orden de los flags | `--name` antes o después | el mismo resultado |
| `TestDBListWithoutBasesExplainsHowToCreateOne` | sin bases | manager vacío | mensaje con `db create` |
| `TestDBListShowsEveryBase` | lista las bases | dos bases | las dos filas |
| `TestDBInfoNeedsExactlyOneName` | `db info` con args de más | dos nombres | error de uso |
| `TestDBInfoShowsTheMetadataAndTheCountsOfTheManifest` | metadata y manifiesto | base sembrada | nombre, colección, archivos, chunks |
| `TestDBInfoFailsOnAnUnknownBase` | base inexistente | nombre inventado | error |
| `TestDBStatsNeedsAName` | `db stats` sin nombre | sin args | error de uso |
| `TestDBStatsGroupsTheFilesByExtension` | el agrupado por extensión | manifiesto con dos tipos | dos filas y el total |
| `TestDBStatsAsJSONCountsTheFilesAndTheChunks` | la salida JSON | `--json` | `files`, `chunks`, `by_ext` |
| `TestDBDocsNeedsAName` | `db docs` sin nombre | sin args | error de uso |
| `TestDBDocsListsTheFilesAndHowManyThereAre` | lista y cuenta | manifiesto sembrado | los archivos y "N de N" |
| `TestDBDocsRespectsTheOffsetAndTheLimit` | la ventana | `--offset`, `--limit` | solo la ventana pedida |
| `TestDBDocsAsJSONCarriesThePathTheChunksAndTheHash` | la salida JSON | `--json` | `path`, `chunks`, `hash` |
| `TestDBReindexNeedsAName` | `db reindex` sin nombre | sin args | error de uso |
| `TestDBReindexCreatesANewGenerationOverTheSameCorpus` | crea la generación nueva | base existente | `nombre-v2` con su colección |
| `TestDBReindexWithANewModelNeedsThatModelInstalled` | modelo nuevo no instalado | `--new-model` | error |
| `TestDBReindexFailsOnAnUnknownBase` | base inexistente | nombre inventado | error |
| `TestDBRemoveWithoutForceExplainsWhatItIsAboutToDo` | `db rm` sin `--force` | sin la flag | error que pide `--force` |
| `TestDBRemoveFailsOnAnUnknownBase` | base inexistente | nombre inventado | error |
| `TestInitCreatesTheStateRootAndTheConfig` | `init` arma el estado | home y vault | los directorios y la config |
| `TestInitWritesTheEnvOfTheStack` | el `.env` del stack | compose presente | `ARGOS_HOME` y `VAULT_PATH` |
| `TestInitWithoutComposeDoesNotWriteTheEnv` | sin compose | `paths.compose` vacío | no escribe `.env` |
| `TestInitAcceptsAnotherHomeAndVault` | `--home` y `--vault` | rutas alternativas | la config las refleja |
| `TestInitRejectsARelativeVault` | vault relativo | ruta relativa | error |
| `TestDoctorCannotReportAnInvalidConfigBecauseLoadingRejectsItFirst` | una config inválida no llega a `doctor` | config rota | falla al cargar |
| `TestDoctorKeepsWorkingWhenTheUserCatalogIsBroken` | catálogo del usuario ilegible | `meta.json` inválido | `doctor` no se cae |
| `TestConfigSetOnAnUnreadableConfigFileFails` | config no legible | permisos denegados | error |
| `TestConfigSaveKeepsTheFileValid` | la config guardada sigue siendo YAML válido | `config set` | el archivo se puede leer |
| `TestConfigSaveKeepsTheFileValid` | la config guardada sigue siendo YAML válido | `config set` | el archivo se puede leer |
| `TestStdlibFlagErrorsAreNotUsageErrors` | una flag mal escrita no es un error de uso | `init`, `index`, `paths`, `models list`, `eval`, `search` | error de parseo, código de salida 2 (BUG-5) |
| `TestHelpFlagOnASubcommandIsAnError` | `-h` en un subcomando | `init -h`, `paths -h`, `models show --help` | `flag.ErrHelp`, código de salida 2 (BUG-6) |
| `TestFlagErrorsDoNotSayHowToUseThemselves` | el mensaje de una flag mal escrita | `index --no-existe` | el mensaje de la biblioteca, sin el nombre del comando (BUG-5) |
| `TestDBDocsTakesTheLastPositionalAsTheName` | dos nombres en `db docs` | `db docs notas otro` | busca "otro" y no menciona "notas" (BUG-7) |
| `TestDBStatsTakesTheLastPositionalAsTheName` | dos nombres en `db stats` | `db stats notas otro` | busca "otro" y no menciona "notas" (BUG-7) |
| `TestDBDocsTreatsAnUnknownFlagAsTheBaseName` | una flag desconocida en `db docs` | `db docs notas --limitt` | busca una base llamada "--limitt" (BUG-7) |
| `TestDBReindexWithANewModelFlagWithoutAValueKeepsTheOldModel` | `--new-model` sin valor | `db reindex notas --new-model` | reindexa con el modelo viejo, en silencio (BUG-8) |
| `TestDBCreateWithANameFlagWithoutAValueUsesTheFolderName` | `--name` sin valor | `db create <corpus> --name` | la flag se tira, el nombre sale de la carpeta (BUG-8) |
| `TestModelsRemoveNeedsTheFlagBeforeTheId` | la flag después del id | `models remove <id> --force` | error de uso (BUG-11) |
| `TestDBRemoveAcceptsTheFlagAfterTheName` | la flag después del nombre | `db rm notas --force` | la flag se entiende (BUG-11) |
| `TestSearchSwallowsTheFlagAfterAFlagWithAValue` | `--db --json` | `search q --db --json` | "--json" es el nombre de la base, la salida es la tabla (BUG-9) |
| `TestSearchJSONPrintsWhateverTheDaemonAnswers` | el daemon responde algo que no es JSON | daemon falso con "esto no es json" | se imprime tal cual, sin error (BUG-10) |
| `TestNoPanicOnMalformedInvocations` | la matriz de invocaciones raras | 74 invocaciones de las 12 familias | ninguna entra en panic |
| `TestDBDocsDoesNotPanicWhenTheWindowOverflows` | la ventana desborda el int | `db docs notas --offset 1 --limit 9223372036854775807` | lista el corpus entero, sin panic (BUG-2, arreglado en `dab88fa`) |
| `TestDBDocsDoesNotPanicWhenTheWindowIsInRange` | el borde que sí tiene que funcionar | `--offset 1 --limit 9223372036854775806` | la ventana vacía, sin panic |
| `TestModelsShowDoesNotPanicWithAShortPin` | un pin corto en la sección `models:` | `models.yaml` con `sha256: "cafe"` | imprime `cafe`, sin panic (BUG-3, arreglado en `dab88fa`) |
| `TestModelsShowDoesNotPanicWithAShortPinInAnOverride` | un pin corto en la sección `overrides:` | `models.yaml` con `sha256: "cafe"` | imprime `cafe`, sin panic (BUG-3, arreglado en `dab88fa`) |
| `TestModelsShowWithAWholePinDoesNotPanic` | un pin entero | `models.yaml` con el sha256 completo | el pin se imprime, sin panic |
| `TestIndexWithABaseNamedAllFailsInsteadOfRecursing` | una base llamada "all" | binario real con `index --db all --dry-run` | error que nombra el nombre reservado, sin recursión (BUG-4, arreglado en `dab88fa`) |
| `TestSearchJSONPrintsValidJSONWhenTheDaemonAnswersJSON` | el JSON de `search --json` | daemon falso que responde JSON | la salida parsea con `json.Valid` |
| `TestSearchTableShowsTheHitsOfTheDaemon` | la tabla de `search` | daemon falso con un hit | score, archivo, encabezado y sección |
| `TestSearchSendsTheQueryToTheDaemon` | lo que el CLI pide al daemon | `search "mi consulta" --db notas --k 3` | la consulta, la base y el número de pasajes llegan |
| `TestServiceStatusPrintsTheStatusOfTheDaemon` | `service status` | daemon falso | el estado del daemon, en JSON |
| `TestServiceLoadAndUnloadAskTheDaemon` | `service load` y `service unload` | daemon falso | las dos rutas y el modelo pedido |
| `TestServiceStatusFailsWhenTheDaemonIsDown` | el daemon no responde | `service.url` en un puerto cerrado | el error lo dice, sin colgar |
| `TestEvalMeasuresRecallAndMRR` | `eval` con dos consultas | daemon falso con un hit | recall@8 1/2 y MRR 0.500 |
| `TestEvalFailsOnAnEmptySet` | `eval` sin consultas | set vacío | error, no división por cero |
| `TestIndexDryRunListsTheVaultWithoutTouchingTheStore` | `index --dry-run` | vault con dos archivos | el reporte del corpus, sin modelo ni store |
| `TestIndexDryRunWithAPathFilterListsOnlyThatPath` | `index --dry-run --path` | vault con una subcarpeta | un archivo, no dos |
| `TestIndexDryRunWithAPathThatMatchesNothingFails` | un filtro que no matchea | `--path` de una carpeta inexistente | error que lo dice |
| `TestSnapshotFailsWhenTheStoreIsDown` | `snapshot create` y `list` | Qdrant caído | el error del store, sin panic |
| `TestSnapshotWithAnUnknownActionIsAUsageError` | una acción inventada | `snapshot inventado` | error de uso |
| `TestModelsInstallOfAnInstalledModelDoesNothing` | `models install` de lo que ya está | modelo instalado | "ya instalado", sin red |
| `TestModelsUseSetsTheDefault` | `models use` | modelo instalado | el default de la tarea cambia |
| `TestModelsVerifyReportsTheFilesThatAreMissing` | `models verify` | modelo instalado sin archivos | el archivo que falta, nombrado |
| `TestModelsRemoveDeletesTheModel` | `models remove --force` | modelo instalado | el modelo sale del store |
| `TestModelsRemoveRefusesTheDefaultWithoutForce` | el default está protegido | modelo que es el default | error que lo dice |
| `TestModelsSyncWithoutTargetsIsAUsageError` | `models sync` sin modelo | sin argumentos | error de uso |
| `TestModelsSyncWithAnUnknownModelIsAnError` | `models sync` de lo que no existe | id inventado | error |
| `TestDBDocsJSONIsValidJSON` | el JSON de `db docs --json` | base sembrada | la salida parsea con `json.Valid` |
| `TestDBStatsJSONIsValidJSON` | el JSON de `db stats --json` | base sembrada | la salida parsea con `json.Valid` |
| `TestConfigListIsYAMLThatParses` | la salida de `config list` | config del home temporal | parsea como YAML y tiene `paths` |
| `TestConfigSetWithAValueThatHasNewlines` | un valor con saltos de línea | `config set qdrant.snapshots_path` | el valor sobrevive el viaje |
| `TestConfigSetOnEveryDocumentedKeySurvivesTheRoundTrip` | las 26 claves documentadas | `config set` + relectura del archivo | cada valor se escribe y se lee igual |
| `TestConfigSetWarnsWhenTheEnvironmentPinsTheKey` | una variable pisa la clave escrita | `config set qdrant.url` con `ARGOS_QDRANT_URL` | aviso a stderr y la escritura no se bloquea |
| `TestConfigSetDoesNotWarnWhenNoVariablePinsTheKey` | ninguna variable pisa la clave | `config set index.collection` | sin aviso |
| `TestConfigSetDoesNotFreezeTheEnvironmentInTheFile` | el entorno no se congela en el archivo | `config set` con `ARGOS_QDRANT_URL` exportada | el archivo conserva su `qdrant.url` |
| `TestValidateDimsChecksTheEffectiveValueAgainstTheCatalogue` | las dims contra la entrada del catálogo | seis casos: sin dims, más que el modelo, truncado con y sin MRL, las del modelo y un reranker | error de uso o ninguna |
| `TestDBCreateRefusesDimsTheModelCannotProduce` | `db create` con dims imposibles | `index.dims: 2048` sobre un modelo de 1024 | error con las dos cifras y la base no queda en disco |
| `TestDBCreateRefusesToTruncateAModelWithoutMRL` | `db create` truncando un modelo que no es MRL | `index.dims: 512` sobre `e5-base` (768) | error que lo dice y la base no queda en disco |

## Qué NO está cubierto

- **`index`**: no hay test del indexado real (el que escribe en Qdrant). El
  camino que necesita ONNX, un modelo instalado y Qdrant se ejercita a mano;
  lo que sí está fijado son el `--dry-run`, los filtros y los bordes de la
  lista parcial y el prune, que viven en `internal/ingest`.
- **`search`**: el camino del daemon está cubierto con un daemon falso de
  `httptest`. El camino local (el que carga el modelo en el proceso) no:
  requiere un modelo cargado y un Qdrant vivo.
- **`snapshot`, `service`, `eval`, `completion`** (salvo el `completion` por el
  despacho): dependen de Qdrant o de `argosd` en ejecución.
- **`doctor`**: se cubren la salida y los bordes del home y de la colección;
  no se prueba la detección de GPU ni la del runtime de ONNX.
- **`models install`**: está cubierto el caso de "ya instalado" (sin red) y el
  de "el modelo no existe". La descarga real no: toca la red.
- **`models sync`**: está cubierto el caso sin modelos y el de un id que no
  existe. El hash de los archivos, no: `models sync --from-store` sobre un
  modelo con los archivos en disco.

## `doctor --mem` (2026-11-26)

| Test | Qué fija |
|---|---|
| `TestSizeMB`, `TestMemUsageMB` | el parser de `docker stats` (`210MiB / 2GiB`) y las unidades que no conoce |
| `TestMBNeverPrintsAZeroForUnknown` | `-1` se imprime `---`; `0` es `0 MB` |
| `TestPrintMemNestsTheModelsUnderTheProcess` | los modelos van debajo de `argosd` con su delta y la tabla dice que no se suman |

## `index.collection` (2026-11-27, `mod/errores-default`)

La colección del indexado y de la búsqueda sin base: vacía por default, la
primera base la deja como configuración inicial y `config set` la cambia siempre.

| Test | Qué fija |
|---|---|
| `TestConfigSetIndexCollectionChangesItAlways` | `config set index.collection` cambia el valor siempre: un segundo set lo cambia otra vez |
| `TestConfigSetIndexCollectionRefusesAnEmptyValue` | un `set` con valor vacío falla y dice que la vuelta al default es `config reset`; la config no se toca |
| `TestSetInitialCollectionSetsItWhenItIsEmpty` | la primera base deja su colección como `index.collection` y lo dice |
| `TestSetInitialCollectionLeavesAConfiguredCollectionAlone` | una colección ya configurada no se toca: la primera base no pisa la elección del usuario |
| `TestTheDefaultConfigHasNoCollection` | el default de `index.collection` es vacío: `argos_vault` no era una colección del sistema |
| `TestAConfigWithoutACollectionIsValid` | una config sin colección es legal (`Validate()` no la rechaza) |
| `TestTheConfigFileWithoutACollectionLoads` | un archivo sin la clave `collection` carga con el default vacío |
| `TestTheConfigFileWithACollectionLoads` | un archivo con la clave sigue mandando |
| `TestTheIndexOfAConfigWithoutACollectionFails` | indexar sin base y sin colección falla con un error que lo dice (no escribe en una colección "") |
| `TestTheIndexDryRunWithoutACollectionStillListsTheVault` | el dry-run no necesita colección: no escribe nada, así que no hay destino que revisar |
| `TestConfigGetPrintsTheEmptyCollectionWhenThereIsNone` | **el test invertido**: `config get index.collection` devuelve vacío, no `argos_vault` |
| `TestResetKeyBringsBackTheDefault` | **el test invertido**: `config reset index.collection` vuelve al default vacío |

## Los errores del daemon (2026-11-27, `mod/errores-default`)

El camino por `argosd` y los errores que el daemon devuelve.

| Test | Qué fija |
|---|---|
| `TestSearchShowsTheRealErrorOfTheDaemon` | el mensaje del daemon llega como vino (sin el prefijo `argosd:`) cuando el cuerpo trae el sobre |
| `TestSearchDoesNotFallBackWhenTheDaemonAnswersAnError` | un 5xx del daemon es un error: **no** hay fallback local (una sola llamada al daemon) |
| `TestSearchFailsWhenTheDaemonAnswersSomethingThatIsNotTheAnswer` | un 200 que no parsea es un error (`respuesta ilegible`), no un motivo para el camino local |
| `TestSearchFallsBackWhenTheDaemonIsNotThere` | el daemon que no contesta sí cae al motor local, y el error no es del daemon |
| `TestServiceErrorKeepsTheRawBodyWhenItIsNotTheEnvelope` | un cuerpo que no es el sobre se muestra crudo, con el prefijo |
| `TestServiceErrorPrefersTheMessageOverTheCode` | el `code` no le llega a la persona: el mensaje es el que se muestra |
| `TestIsTransportError` | qué fallos habilitan el fallback local: `connection refused`, `ECONNRESET`, timeout. Un `os.ErrNotExist` no |

## `--pause-at-pct` (2026-11-27)

El flag que sobreescribe `resources.pause_at_pct` en la propia corrida de indexado. El guardián
que lo aplica vive en `internal/ingest` (`guardian.go`); acá se fija el **cableado** del flag.

| Test | Qué fija |
|---|---|
| `TestPauseAtPctForResolvesTheThresholdOfTheRun` | la resolución del umbral: `-1` deja el valor de la config (90), `0` desactiva el guardián y `1..100` sobreescribe la config para esa corrida |
| `TestIndexRejectsAPauseAtPctOutOfRange` | `--pause-at-pct 101` y `--pause-at-pct -2` son error de uso: el rango es el de la config (0..100) |
| `TestIndexDocumentsThePauseAtPctFlag` | la ayuda del comando menciona el flag y dice que `0` lo desactiva |
| `TestThePauseAtPctOfTheFlagReachesTheConfig` | el flag sobreescribe la config **sin modificarla**: la config sigue con 90 después de la corrida |
| `TestTheIndexRunCarriesTheThresholdOfTheGuardian` | `index --dry-run --pause-at-pct 0` corre: el flag no rompe el comando |
