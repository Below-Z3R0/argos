# Tests — `internal/config`

Tres archivos de test, 441 líneas de módulo bajo prueba y **96,3 % de cobertura**
(partía de 63,3 %).

```bash
go test ./internal/config/... -cover -count=1
# ok  github.com/Below-Z3R0/argos/internal/config  0.016s  coverage: 96.3% of statements
```

**Dos paquetes de test.** `config_paths_test.go` y `config_test.go` son el paquete interno
(`package config`) y tocan lo que no se exporta. `catalog_bounds_test.go` es el paquete
**externo** (`package config_test`): hace falta porque `internal/registry` importa
`internal/config`, así que un test interno que importara el catálogo sería un ciclo de
imports. Ahí viven las tres comprobaciones contra el catálogo real.

**Todos los tests son deterministas**: sin red, sin Qdrant, sin modelo ONNX, sinleep. Usan
`t.TempDir()` para el disco y `t.Setenv()` para el entorno.

> **`t.Setenv` no es seguro con `t.Parallel()`.** `t.Setenv` muta el entorno del proceso, que
> es estado global compartido; el propio `testing` lo prohíbe en un test paralelo
> (`t.Setenv` + `t.Parallel` → panic "testing: t.Setenv called after t.Parallel"). Por eso
> **ningún test de este módulo se paraleliza**, a propósito. Los subtests de tabla tampoco.

---

## `config_test.go` — lo que ya existía (126 líneas, 8 tests)

| Test | Qué cubre | Nota |
|---|---|---|
| `TestDefaultIsValid` | `Default()` devuelve un home no vacío, valida, y fija un modelo por tarea. | El test de humo del módulo: si `Default()` deja de ser válido, algo se rompió. |
| `TestLoadMissingReturnsDefaults` | Archivo inexistente ⇒ no es error, vuelve `Default()`. | Verifica `Resources.Batch`, un campo arbitrario. |
| `TestSaveLoadRoundTrip` | `Save` → `Load` preserva `Defaults.Reranker` y `Resources.Mode`. | El round-trip mínimo. |
| `TestValidateRejectsBadValues` | 4 casos: home relativa, home vacía, `mode` desconocido, `pause_at_pct` = 150. | Tabla con `map[string]func(*Config)`. |
| `TestDefaultUpsertBatchIsSixtyFour` | `Default()` trae `index.upsert_batch = 64` y `DefaultUpsertBatch` es 64. | El default del lote del upsert: el que usa `argosctl index` cuando la config no dice nada. |
| `TestUpsertBatchOrDefaultFallsBackToTheDefault` | `Index.UpsertBatchOrDefault()` devuelve 64 con 0 y el valor configurado con 32. | El 0 significa "el default": es lo que permite que un archivo escrito a mano valgue. |
| `TestValidateRejectsANegativeUpsertBatch` | `index.upsert_batch` negativo no valida, y el error nombra la clave. | Un lote negativo es una errata: el upsert no escribiría ningún punto. |
| `TestSaveIsAtomic` | Después de `Save`, el directorio contiene **sólo** `config.yaml`: no queda el temporal `.config-*.yaml`. | Verifica el `defer os.Remove(tmp.Name())`. |

**Qué no cubrían:** casi toda la resolución de rutas (`Home`, `FilePath`, `defaultHome`,
`vaultDefault`, `composeDefault`), los overrides por env, la precedencia, los errores de
`Load` (YAML inválido, error de lectura, error de validación), los overrides por env, y 15 de
las 20 ramas de `Validate()`.

---

## `config_paths_test.go` — lo agregado (574 líneas, 34 tests)

### Andamiaje

| Helper | Qué hace |
|---|---|
| `configEnvVars` | Las 8 variables que lee el paquete: `ARGOS_HOME`, `ARGOS_CONFIG`, `ARGOS_COMPOSE_DIR`, `ARGOS_VAULT`, `ARGOS_QDRANT_URL`, `ARGOS_SERVICE_URL`, `ARGOS_LAYOUT_URL`, `ARGOS_LAYOUT`. |
| `clearConfigEnv(t)` | Pone todas a `""` con `t.Setenv` (restauradas al terminar). Sin esto, el shell del desarrollador cambiaría el resultado — en esta máquina `ARGOS_HOME` está seteado. |
| `writeConfig(t, body)` | Escribe un `config.yaml` con el YAML dado en un temp dir nuevo y devuelve la ruta. |
| `validConfig(t)` | `Default()` con `Paths.Home` absoluto (un temp dir): la línea base de todos los tests de `Save` y `Validate`. |
| `loadConfig(t, body)` | Escribe el YAML y lo carga. Colapsa el par `writeConfig` + `Load` que se repetía en todos los tests de carga. |

`clearConfigEnv` + `t.Setenv` es la razón por la que estos tests son deterministas en
cualquier máquina: no heredan ni una variable del entorno del que los lanza.

### Resolución de rutas (`Home`, `FilePath`, defaults de path)

| Test | Qué prueba |
|---|---|
| `TestHomeUsesArgosHome` | `ARGOS_HOME` gana: `Home()` es exactamente ese valor. |
| `TestHomeFallsBackToUserHome` | Sin `ARGOS_HOME`: `Home()` = `$HOME/Services/argos`. |
| `TestHomeIsEmptyWithoutUserHome` | Sin `$HOME`: `Home()` = `""` (string vacío, no error). Cubre la rama `os.UserHomeDir()` fallando. |
| `TestFilePathPrefersArgosConfig` | `ARGOS_CONFIG` pisa a `ARGOS_HOME`: la ruta del config es la explícita. |
| `TestFilePathLivesInsideArgosHome` | Sin `ARGOS_CONFIG`: el config vive en `$ARGOS_HOME/config.yaml`. |
| `TestFilePathFailsWithoutHome` | Sin `$HOME` ni `ARGOS_HOME`: `FilePath()` devuelve error (`cannot resolve the home directory`). |
| `TestFilePathRejectsARelativeArgosHome` | **BUG-10**: un `ARGOS_HOME` relativo ⇒ `FilePath()` falla. Antes devolvía una ruta relativa al cwd. |
| `TestHomeIsEmptyWithARelativeArgosHome` | **BUG-10**: `Home()` devuelve `""` con un `ARGOS_HOME` relativo (una raíz relativa no es una raíz). |
| `TestDefaultComposePointsAtAnExistingCheckout` | **BUG-3**: el default es el checkout que **existe y tiene `compose.yaml`**; si no hay ninguno, es `""`. El test que pineaba el literal roto se invirtió. |
| `TestComposeDefaultIgnoresTheEnvironment` | **Invertido**: `ARGOS_COMPOSE_DIR` **no** pisa al default: los defaults son los del binario y el env lo aplica `Load()`. |
| `TestVaultDefaultIgnoresTheEnvironment` | **Invertido**: `ARGOS_VAULT` **no** pisa al default, por la misma razón. |
| `TestDefaultVaultFallsBackToUserHome` | Sin `ARGOS_VAULT`: `~/Documents/Knowledge`. |
| `TestDefaultVaultAndComposeAreEmptyWithoutUserHome` | Sin `$HOME`: ambos helpers devuelven `""` en vez de una ruta rota. |
| `TestLoadExpandsTildeInThePathFields` | **BUG-9**: `~/Knowledge` en el archivo se expande al home del usuario en los tres paths. |
| `TestDefaultHomeExpandsATilde` | **BUG-9**: `ARGOS_HOME=~/x` también se expande. |
| `TestExpandTildeLeavesTheOtherPathsAlone` | `~user/x`, `a~b` y `""` no se tocan: sólo se expande un `~` inicial. |
| `TestExpandTildeKeepsThePathWhenTheHomeIsUnknown` | Sin `$HOME` el path vuelve intacto y `Validate()` lo rechaza como antes. |

### Defaults y env

| Test | Qué prueba |
|---|---|
| `TestDefaultIgnoresTheEnvironment` | **Invertido**: `Default()` **no** lee el entorno. `ARGOS_QDRANT_URL`, `ARGOS_SERVICE_URL`, `ARGOS_LAYOUT_URL` y `ARGOS_LAYOUT` no lo tocan: son los valores del binario. |
| `TestLoadIgnoresABlankEnvironment` | **Invertido**: una variable con sólo espacios (`"   "`) no está puesta: no pisa el archivo, que gana. Cubre el `TrimSpace` del override. |
| `TestEnvOrStripsSchemesAndSpaces` | `envOr` quita `http://`, quita `https://` y recorta espacios. |
| `TestFirstNonEmpty` | `firstNonEmpty` salta los vacíos y devuelve `""` si todos lo están. |

### Carga (`Load`) y precedencia

| Test | Qué prueba |
|---|---|
| `TestLoadEnvironmentOverridesFile` | **BUG-5, invertido**: el env pisa al archivo (`qdrant.url` del YAML pierde contra `ARGOS_QDRANT_URL`). |
| `TestLoadEnvironmentOverridesEachKey` | **BUG-5**: el env pisa al archivo en las siete claves con override (`qdrant.url`, `service.url`, `layout.url`, `layout.mode`, `paths.home`, `paths.vault`, `paths.compose`). |
| `TestArgosConfigStillChoosesTheFile` | `ARGOS_CONFIG` sigue eligiendo **qué archivo** se lee: no es un override de clave, se resuelve antes de leer. |
| `TestLoadKeepsEnvironmentWhenFileOmitsTheKey` | El otro lado de la precedencia: si el archivo **no** menciona la clave, gana el env. Y `search.hybrid: false` sí se aplica. |
| `TestLoadStoredIgnoresTheEnvironment` | `LoadStored` lee el archivo **sin** el entorno: es la vista que `config set` escribe, para no congelar el valor del despliegue en el archivo. |
| `TestLoadMergesPartialSections` | Un YAML con sólo `paths.home` deja el resto de las secciones con sus defaults (merge, no reemplazo). |
| `TestLoadRejectsInvalidYaml` | YAML roto ⇒ error con el prefijo `parse config`. |
| `TestLoadRejectsSemanticallyInvalidConfig` | YAML válido pero con `resources.mode: turbo` ⇒ error de `Validate()`. |
| `TestLoadFailsOnUnreadablePath` | Un directorio en lugar de un archivo ⇒ error `read config` (no `not exist`). |
| `TestLoadMissingFileValidatesTheDefaults` | **BUG-7**: archivo inexistente ⇒ devuelve los defaults, **validados**. Con `ARGOS_HOME` relativo el `Load` falla. El test que documentaba el comportamiento viejo se invirtió. |
| `TestLoadRejectsUnknownKeys` | **BUG-8**: `chuncking:` (errata) ⇒ error de parseo con el nombre de la clave. El test que documentaba el comportamiento viejo se invirtió. |
| `TestLoadAcceptsAnEmptyFile` | Un archivo vacío no es un error: quedan los defaults. |
| `TestLoadRejectsTwoDocuments` | Dos documentos YAML en un archivo ⇒ error, no un merge silencioso. |

### Escritura (`Save`)

| Test | Qué prueba |
|---|---|
| `TestSaveDoesNotPersistAnEmptyCompose` | **BUG-3**: un compose vacío **no** se escribe: si se guardara, taparía el default detectado para siempre (el archivo gana sobre el default). |
| `TestLoadKeepsTheDetectedComposeWhenTheFileHasNone` | Un archivo sin `compose` conserva el default detectado. |
| `TestLoadFallsBackToTheDetectedComposeWhenTheFileSetsItEmpty` | Un `compose: ""` explícito en el archivo significa "no está puesto": manda el default detectado. |
| `TestSaveCreatesTheDirectory` | `Save` crea los directorios intermedios (`a/b/`). |
| `TestSaveRejectsAnInvalidConfig` | `Save` valida **antes** de escribir: config inválido ⇒ error y **nada** en disco. |
| `TestSaveFailsWhenTheDirectoryCannotBeCreated` | Si el padre es un archivo, `MkdirAll` falla y `Save` lo reporta. |
| `TestSaveFailsWhenTheDirectoryIsReadOnly` | Directorio sin permisos de escritura ⇒ error. Skipea si corre como root. |
| `TestSaveRoundTripsEverySection` | Round-trip de **todas** las secciones con valores no-default, comparado con `reflect.DeepEqual`. Es el test que detecta que un tag YAML mal puesto pierde el valor en el camino. |
| `TestSaveUsesTheYamlKeys` | El YAML escrito usa las claves documentadas (`paths:`, `defaults:`, …, `pause_at_pct: 42`). Falla si alguien renombra un tag sin actualizar la documentación. |

### Validación (`Validate`)

| Test | Qué prueba |
|---|---|
| `TestValidateRejectsEveryBadValue` | 19 casos, uno por rama de rechazo: home vacía, home relativa, **vault vacía**, **vault relativa**, **compose relativa**, `mode` desconocido, `qdrant.url` vacía, `layout.mode` desconocido, `quantization` desconocida, `dims` negativa, `dims` > 1024, device de embed inválido, device de rerank inválido, `min_tokens` > `max_tokens`, `min_tokens` negativa, `overlap` ≥ `max_tokens`, `overlap` negativa, `pause_at_pct` > 100, `pause_at_pct` negativa. |
| `TestValidateAcceptsAnEmptyCollection` | **El caso invertido** (`mod/errores-default`): la `collection` vacía ya no es un rechazo. `index.collection` es vacío por default (no hay colección hasta que se crea una base) y una config así es legal. El test que afirmaba el comportamiento viejo se invirtió y renombró. |
| `TestValidateAcceptsTheAllowedValues` | Tabla de los valores permitidos por campo: `mode` ∈ {`""`, `auto`, `cpu`, `gpu`, `mixed`}; `layout.mode` ∈ {`""`, `auto`, `always`, `never`}; `quantization` ∈ {`""`, `none`, `int8`}; devices ∈ {`""`, `auto`, `cpu`, `gpu`}. Un test que sólo prueba el rechazo no dice si el conjunto permitido es el correcto. Cada valor es un subtest con nombre (`resources.mode=mixed`). |
| `TestValidateIgnoresChunkingWhenMaxTokensIsZero` | Con `max_tokens: 0` los checks de `chunking` no corren (rama `config.go:247`). |
| `TestValidateAcceptsTheBoundaries` | `dims: 1024` (el máximo del catálogo), `pause_at_pct: 0` y `100`, `min_tokens == max_tokens`, `overlap == max_tokens - 1` — los bordes válidos. `dims: 1025` se rechaza. |
| `TestValidateAcceptsAnAbsoluteVaultAndAnEmptyCompose` | **BUG-6**: un vault absoluto y un compose vacío son válidos (compose vacío = "no hay checkout"). |
| `TestValidateAcceptsATildePathOnlyAsNonAbsolute` | `Validate()` **no** expande (recibe un `Config` ya construido): `~/Services/argos` sigue siendo rechazada como no absoluta. La expansión es de `Load()`. |

---

## Cobertura por función

```
config.go:133  Default              100.0%
config.go:161  FilePath             100.0%
config.go:176  Load                 100.0%
config.go:214  decodeStrict          91.7%   ← el error de yaml del 2º documento
config.go:237  Save                  76.5%   ← las 3 ramas de error de I/O del temporal
config.go:264  Validate             100.0%
config.go:340  Home                 100.0%
config.go:348  defaultHome          100.0%
config.go:362  expandTilde          100.0%
config.go:378  envOr                100.0%
config.go:385  defaultVault         100.0%
config.go:396  firstNonEmpty        100.0%
config.go:419  defaultCompose       100.0%
config.go:438  isComposeCheckout    100.0%
total                              96.3%
```

### `catalog_bounds_test.go` (paquete externo `config_test`)

| Test | Qué prueba |
|---|---|
| `TestDefaultEmbeddingIsCoherentWithTheCatalog` | **BUG-12**: `index.dims` del default sigue siendo 0, `defaults.embedding` existe en el catálogo y es un embedding, y sus dims efectivas caen dentro del techo del validador. |
| `TestValidateRejectsDimsAboveTheCatalogMax` | **BUG-11**: `dims` = el máximo real del catálogo se acepta; `dims` = máximo + 1 se rechaza. El techo de `Validate()` queda atado al catálogo de verdad. |
| `TestValidateRejectsChunkingAboveTheDefaultModelMaxTokens` | `chunking.max_tokens` = el `max_tokens` real del embedding default se acepta; el mismo número + 1 se rechaza, y el mensaje nombra los dos. |

### Lo que falta cubrir y por qué no se cubre

| Rama no cubierta | Motivo |
|---|---|
| `Save`: `os.CreateTemp` falla (`config.go:190-192`) | Requiere que `filepath.Dir(path)` no sea escribible **después** de que `MkdirAll` tuvo éxito. Difícil de construir de forma portable. |
| `Save`: `tmp.Write` falla (`config.go:196-198`) | Un `Write` a un `*os.File` sobre un filesystem sano no falla. Habría que inyectar un writer. |
| `Save`: `tmp.Close` falla (`config.go:200-201`) | Ídem. |
| `yaml.Marshal` falla (`config.go:186-188`) | `Config` sólo tiene tipos primitivos y `[]string`: `yaml.Marshal` no puede fallar con este tipo. |

Ninguna de las ramas no cubiertas esconde un comportamiento observable por el usuario: son
fallos de I/O en sistemas de archivos healthy. Cubrirlas exigiría refactorizar `Save` para
inyectar el writer, lo que **no** está en el alcance de este encargo (y `config.go` es
intocable).

---

## Qué falta testear en el futuro (no en este módulo)

| Qué | Dónde |
|---|---|
| Que `argosctl`/`argosd` **consuman** `config.Index.Collection` con el nombre derivado (`argos_<base>`), no con un default que no corresponde a ninguna base — era BUG-2, **cerrado** en `mod/errores-default`: el default es vacío y `db create` deja su colección como configuración inicial. Se verifica en `cmd/argosctl` y `internal/service`, no en `config`. |
| Que `resources.pause_at_pct` tenga efecto — BUG-4 (propuesto), se verifica en `internal/ingest` o en el indexer. |

| Que `argosctl`/`argosd` **consuman** `config.Index.Collection` con el nombre derivado (`argos_<base>`), no con el default `argos_vault` — es BUG-2 (propuesto) y se verifica en `internal/service` o `internal/db`, no en `config`. |
| ~~Que `resources.pause_at_pct` tenga efecto~~ — BUG-4 **cerrado** (`88409cc`): el guardián de RSS vive en `internal/ingest` (`guardian.go`) y se verifica en `internal/ingest/guardian_test.go` y en `cmd/argosctl/cmd_index_pause_test.go`. |
| Que el compose pase a respetar el env sobre el archivo — BUG-5 (propuesto), se verifica en `cmd/argosctl` y `cmd/argosd`. |
| Que `argosctl init` distinga "el usuario pidió `--no-compose`" de "el directorio no existe" — es la parte de BUG-3 que quedó en `cmd/argosctl`. |

Este módulo es código puro: sin I/O de red, sin modelo, sin Qdrant. Todo lo que se puede
testear acá, se testea.
