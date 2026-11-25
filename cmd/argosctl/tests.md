# Tests — cmd/argosctl

> 8 archivos de test, 2.206 líneas. Cobertura: **43,4 %** de las sentencias
> (`go test ./cmd/argosctl/ -cover -count=1`). Sin red, sin Qdrant y sin ONNX:
> los dobles son el `HOME` temporal, un puerto cerrado y scripts falsos.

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
| `TestDoctorReportsAnUnwritableHome` | home no escribible | home con permiso denegado | sección `home` con ✗ |
| `TestDoctorSaysThatTheQdrantCollectionDoesNotExistYet` | colección todavía inexistente | Qdrant sin colección | "todavía no existe", no error |
| `TestGetKeyReadsEveryDocumentedKey` | `getKey` cubre cada clave | config completa | el valor de cada clave |
| `TestGetKeyRejectsAnUnknownKey` | clave inexistente | `clave.inventada` | error de uso |
| `TestSetKeyWritesEveryDocumentedKey` | `setKey` cubre cada clave | config completa | el valor escrito y releído |
| `TestSetKeyTreatsAutoAsTheModelDefault` | `index.dims auto` | `auto` | dims 0 |
| `TestSetKeyRejectsWhatCannotBeParsed` | valor no parseable | `"abc"` en `chunking.max_tokens` | error |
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

## Qué NO está cubierto

- **`index`**: no hay test del indexado real. El camino que necesita ONNX, un
  modelo instalado y Qdrant se ejercita a mano; lo que sí está fijado son los
  bordes de la lista parcial y el prune, que viven en `internal/ingest`.
- **`search`**: no hay test del camino local ni del daemon. Requieren un modelo
  cargado y un Qdrant vivo.
- **`snapshot`, `service`, `eval`, `completion`** (salvo el `completion` por el
  despacho): dependen de Qdrant o de `argosd` en ejecución.
- **`doctor`**: se cubren la salida y los bordes del home y de la colección;
  no se prueba la detección de GPU ni la del runtime de ONNX.
- **`models install`, `models verify`, `models sync`**: no hay test; los tres
  tocan la red.
