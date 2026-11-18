# Tests — `internal/config`

Dos archivos de test, 318 líneas de módulo bajo prueba y **95,6 % de cobertura**
(partía de 63,3 %). 34 tests nuevos (39 funciones, 76 casos con subtests) + los 5 heredados.

```bash
go test ./internal/config/... -cover -count=1
# ok  github.com/Below-Z3R0/argos/internal/config  0.014s  coverage: 95.6% of statements
```

**Todos los tests son deterministas**: sin red, sin Qdrant, sin modelo ONNX, sinleep. Usan
`t.TempDir()` para el disco y `t.Setenv()` para el entorno.

> **`t.Setenv` no es seguro con `t.Parallel()`.** `t.Setenv` muta el entorno del proceso, que
> es estado global compartido; el propio `testing` lo prohíbe en un test paralelo
> (`t.Setenv` + `t.Parallel` → panic "testing: t.Setenv called after t.Parallel"). Por eso
> **ningún test de este módulo se paraleliza**, a propósito. Los subtests de tabla tampoco.

---

## `config_test.go` — lo que ya existía (87 líneas, 5 tests)

| Test | Qué cubre | Nota |
|---|---|---|
| `TestDefaultIsValid` | `Default()` devuelve un home no vacío, valida, y fija un modelo por tarea. | El test de humo del módulo: si `Default()` deja de ser válido, algo se rompió. |
| `TestLoadMissingReturnsDefaults` | Archivo inexistente ⇒ no es error, vuelve `Default()`. | Verifica `Resources.Batch`, un campo arbitrario. |
| `TestSaveLoadRoundTrip` | `Save` → `Load` preserva `Defaults.Reranker` y `Resources.Mode`. | El round-trip mínimo. |
| `TestValidateRejectsBadValues` | 4 casos: home relativa, home vacía, `mode` desconocido, `pause_at_pct` = 150. | Tabla con `map[string]func(*Config)`. |
| `TestSaveIsAtomic` | Después de `Save`, el directorio contiene **sólo** `config.yaml`: no queda el temporal `.config-*.yaml`. | Verifica el `defer os.Remove(tmp.Name())`. |

**Qué no cubrían:** casi toda la resolución de rutas (`Home`, `FilePath`, `defaultHome`,
`defaultVault`, `defaultCompose`), los overrides por env, la precedencia, los errores de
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
| `TestDefaultComposePointsAtTheOldRepoPath` | **Pinea BUG-3**: el default es `~/Documents/Github/argos`. Si alguien arregla el default, este test falla y obliga a actualizarlo a propósito. |
| `TestDefaultComposeEnvOverride` | `ARGOS_COMPOSE_DIR` pisa al default. |
| `TestDefaultVaultEnvOverride` | `ARGOS_VAULT` pisa al default. |
| `TestDefaultVaultFallsBackToUserHome` | Sin `ARGOS_VAULT`: `~/Documents/Knowledge`. |
| `TestDefaultVaultAndComposeAreEmptyWithoutUserHome` | Sin `$HOME`: ambos helpers devuelven `""` en vez de una ruta rota. |

### Defaults y env

| Test | Qué prueba |
|---|---|
| `TestDefaultReadsEnvironmentOverrides` | `ARGOS_QDRANT_URL`, `ARGOS_SERVICE_URL`, `ARGOS_LAYOUT_URL` y `ARGOS_LAYOUT` alimentan `Default()`. Verifica también que a `ARGOS_QDRANT_URL` **se le quita el esquema** (`http://qdrant:6334` → `qdrant:6334`) y que `ARGOS_SERVICE_URL` **conserva** el esquema. |
| `TestDefaultFallsBackWhenEnvIsBlank` | Una variable con sólo espacios (`"   "`) cuenta como vacía: cae al default. Cubre `firstNonEmpty` con `TrimSpace`. |
| `TestEnvOrStripsSchemesAndSpaces` | `envOr` quita `http://`, quita `https://` y recorta espacios. |
| `TestFirstNonEmpty` | `firstNonEmpty` salta los vacíos y devuelve `""` si todos lo están. |

### Carga (`Load`) y precedencia

| Test | Qué prueba |
|---|---|
| `TestLoadFileOverridesEnvironment` | **Pinea BUG-5**: el archivo pisa al env (`qdrant.url` del YAML gana sobre `ARGOS_QDRANT_URL`). |
| `TestLoadKeepsEnvironmentWhenFileOmitsTheKey` | El otro lado de la precedencia: si el archivo **no** menciona la clave, gana el env. Y `search.hybrid: false` sí se aplica. |
| `TestLoadMergesPartialSections` | Un YAML con sólo `paths.home` deja el resto de las secciones con sus defaults (merge, no reemplazo). |
| `TestLoadRejectsInvalidYaml` | YAML roto ⇒ error con el prefijo `parse config`. |
| `TestLoadRejectsSemanticallyInvalidConfig` | YAML válido pero con `resources.mode: turbo` ⇒ error de `Validate()`. |
| `TestLoadFailsOnUnreadablePath` | Un directorio en lugar de un archivo ⇒ error `read config` (no `not exist`). |
| `TestLoadMissingFileSkipsValidation` | **Pinea BUG-7**: archivo inexistente ⇒ devuelve los defaults **sin validarlos**. Con `ARGOS_HOME` relativo el `Load` no se queja, pero el config devuelto no valida. |
| `TestLoadIgnoresUnknownKeys` | **Pinea BUG-8**: `chuncking:` (errata) se ignora en silencio y queda el default. |

### Escritura (`Save`)

| Test | Qué prueba |
|---|---|
| `TestSaveCreatesTheDirectory` | `Save` crea los directorios intermedios (`a/b/`). |
| `TestSaveRejectsAnInvalidConfig` | `Save` valida **antes** de escribir: config inválido ⇒ error y **nada** en disco. |
| `TestSaveFailsWhenTheDirectoryCannotBeCreated` | Si el padre es un archivo, `MkdirAll` falla y `Save` lo reporta. |
| `TestSaveFailsWhenTheDirectoryIsReadOnly` | Directorio sin permisos de escritura ⇒ error. Skipea si corre como root. |
| `TestSaveRoundTripsEverySection` | Round-trip de **todas** las secciones con valores no-default, comparado con `reflect.DeepEqual`. Es el test que detecta que un tag YAML mal puesto pierde el valor en el camino. |
| `TestSaveUsesTheYamlKeys` | El YAML escrito usa las claves documentadas (`paths:`, `defaults:`, …, `pause_at_pct: 42`). Falla si alguien renombra un tag sin actualizar la documentación. |

### Validación (`Validate`)

| Test | Qué prueba |
|---|---|
| `TestValidateRejectsEveryBadValue` | 17 casos, uno por rama de rechazo: home vacía, home relativa, `mode` desconocido, `qdrant.url` vacía, `collection` vacía, `layout.mode` desconocido, `quantization` desconocida, `dims` negativa, `dims` > 8192, device de embed inválido, device de rerank inválido, `min_tokens` > `max_tokens`, `min_tokens` negativa, `overlap` ≥ `max_tokens`, `overlap` negativa, `pause_at_pct` > 100, `pause_at_pct` negativa. |
| `TestValidateAcceptsTheAllowedValues` | Tabla de los valores permitidos por campo: `mode` ∈ {`""`, `auto`, `cpu`, `gpu`, `mixed`}; `layout.mode` ∈ {`""`, `auto`, `always`, `never`}; `quantization` ∈ {`""`, `none`, `int8`}; devices ∈ {`""`, `auto`, `cpu`, `gpu`}. Un test que sólo prueba el rechazo no dice si el conjunto permitido es el correcto. Cada valor es un subtest con nombre (`resources.mode=mixed`). |
| `TestValidateIgnoresChunkingWhenMaxTokensIsZero` | Con `max_tokens: 0` los checks de `chunking` no corren (rama `config.go:247`). |
| `TestValidateAcceptsTheBoundaries` | `dims: 8192`, `pause_at_pct: 0` y `100`, `min_tokens == max_tokens`, `overlap == max_tokens - 1` — los bordes válidos. |
| `TestValidateAcceptsATildePathOnlyAsNonAbsolute` | **Pinea BUG-9**: no hay expansión de `~`; `~/Services/argos` es rechazada como no absoluta y el mensaje dice `must be absolute`. |

---

## Cobertura por función

```
config.go:120  Default              100.0%
config.go:148  FilePath             100.0%
config.go:160  Load                 100.0%
config.go:179  Save                  76.5%   ← las 3 ramas de error de I/O del temporal
config.go:206  Validate             100.0%
config.go:264  Home                 100.0%
config.go:268  defaultHome          100.0%
config.go:280  envOr                100.0%
config.go:287  defaultVault         100.0%
config.go:298  firstNonEmpty        100.0%
config.go:309  defaultCompose       100.0%
total                              95.6%
```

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
| Que `argosctl`/`argosd` **consuman** `config.Index.Collection` con el nombre derivado (`argos_<base>`), no con el default `argos_vault` — es BUG-2 y se verifica en `internal/service` o `internal/db`, no en `config`. |
| Que `resources.pause_at_pct` tenga efecto — BUG-4, se verifica en `internal/ingest` o en el indexer. |
| Que el compose pase a respetar el env sobre el archivo — BUG-5, se verifica en `cmd/argosctl` y `cmd/argosd`. |

Este módulo es código puro: sin I/O de red, sin modelo, sin Qdrant. Todo lo que se puede
testear acá, se testea.
