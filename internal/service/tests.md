# Tests — `internal/service`

> 88 tests, 2.663 líneas, **cobertura 98,9 %** de las sentencias de `internal/service`.
> Todo es determinista: **sin red, sin Qdrant, sin `argosd`, sin modelo ONNX, sin `argosd`**.
> La suite corre en ~0,5 s.

```
cd /home/b3low-z3r0/Documents/Github/Argos/branches/service
go test ./internal/service/... -cover -count=1
go test ./internal/service/... -race -count=1
```

| Archivo | Tests | Qué cubre |
|---|---|---|
| `engine_test.go` | 12 | Lo que ya existía: el camino feliz de `Search`, el selector de bases y el guard de RAM |
| `fuse_test.go` | 2 | La fusión RRF (dos bases) |
| `lifecycle_test.go` | 29 | **Nuevo.** Ciclo de vida: `Load`/`Unload`/`Close`, `LoadModel`/`UnloadModel`, `Status`, `Metrics`, `Ready`, `Resolve`/`targets`, el guard de RAM y la caché de embedders |
| `search_test.go` | 24 | **Nuevo.** El pipeline de `Search`: errores centinela, modo, pool, filtros, rerank y conversión de payload |
| `concurrency_test.go` | 7 | **Nuevo.** Cargas concurrentes, deduplicación, `Status` durante una carga y carreras controladas |
| `adversarial_test.go` | 10 | La pasada adversarial: K enorme, K negativo, query vacía, timeouts, cierre en uso, carreras y bases con el mismo modelo y dims distintas |
| `status_degraded_test.go` | 3 | **Nuevo** (`mod/dims-status`). El `degraded` del estado: sin embedder hay degradación y motivo; con embedder no la hay; con el store caído tampoco |

---

## 1. Los dobles

Todos los tests usan fakes; ninguno toca la red ni el disco de estado real.

| Doble | Dónde | Qué simula |
|---|---|---|
| `fakeEmbedder` | `engine_test.go` | Un embedder que devuelve `[1, 0]` y cuenta las llamadas a `EmbedQuery` |
| `fakeStore` | `engine_test.go` | Un store que devuelve hits fijos y cuenta `Search`/`SearchHybrid` |
| `fakeReranker` | `engine_test.go` | Un reranker que scorea por posición (el último pasaje gana) |
| `errStore` | `lifecycle_test.go` | Un store que falla en `Search`, `SearchHybrid` o `Health`, y **graba el `limit` que recibió** (sirve para verificar `pool = K*3`) |
| `countingEmbedder` | `lifecycle_test.go` | Un embedder que cuenta cuántas veces se construyó |
| `closeEmbedder` / `closeReranker` | `lifecycle_test.go` | Implementan `Close() error` para verificar que el motor cierra las sesiones |
| `blockingEmbedder` / `blockingReranker` | `lifecycle_test.go` | Se quedan bloqueados dentro de la factory hasta que el test los libera |
| `failingEmbedder` | `search_test.go` | Falla al **embeber** la query (no al cargarse): dispara el `ErrModelUnavailable` de `engine.go:290` |
| `brokenEmbedder` | `search_test.go` | Falla al **construirse**: dispara el `ErrModelUnavailable` de `embedderFor` |
| `brokenReranker` | `search_test.go` | Falla al **scorear**: dispara el warning de `engine.go:332` |
| `shortReranker` | `search_test.go` | Devuelve un score menos que passages: reproduce BUG-8 |
| `countingReranker` | `search_test.go` | Cuenta los pasajes que recibió: mide la profundidad del rerank |
| `raceStore` + `atomicCounter` | `concurrency_test.go` | Contadores atómicos para poder correr con `-race` |

El catálogo (`catalog()`) y la config (`testConfig(t)`) son de `engine_test.go` y se reutilizan:
catálogo con un embedder (`"embed"`, 2 dims) y un reranker (`"rr"`), y una config con
`Home` en un `t.TempDir()`, `index.collection = "c"` e `index.dims = 2`.

**Los tests que necesitan el modelo real no existen.** El motor no depende del modelo: la
factory (`Factories.Embedder`) es la costura. Ningún test la exercise con ONNX.

---

## 2. Qué prueba cada test

### 2.1 `engine_test.go` (preexistente, 12 tests)

| Test | Qué prueba |
|---|---|
| `TestSearchUsesDefaults` | El camino feliz: K default, `MaxPerFile` default, `collection`/`model` en la respuesta, y **una sola** inferencia para la query |
| `TestRerankerReordersAndLoadsOnce` | El reranker reordena (el fake scorea por posición) y queda **un** reranker cargado |
| `TestRerankOnWithoutModelFails` | `rerank: "on"` sin reranker → error duro |
| `TestSearchModeSelectsStorePath` | `dense` va a `Search`, `hybrid` va a `SearchHybrid`, `bm25` → `ErrInvalidRequest` |
| `TestSearchEmbedsOncePerModelAcrossDBs` | **Dos bases del mismo modelo → una sola inferencia** (el cache `queryVectors`) |
| `TestSearchDifferentModelsLoadsEachOnce` | Dos modelos distintos → una inferencia cada uno; `Status.provider == "mixed"` |
| `TestLoadModelAndUnloadModel` | Precarga, descarga y recarga: la descarga deja el mapa vacío y la recarga **crea una sesión nueva** |
| `TestLoadModelRejectsWhenRAMIsTight` | Con `RAMMB=1024` y 512 MB disponibles → error, y `Status.models[0].State == "error"` |
| `TestStatusDoesNotBlockWhileModelLoads` | `Status` devuelve `"loading"` **sin bloquearse** mientras la factory corre |
| `TestTargetsSelector` | El selector: `all`, uno, lista con coma, `exclude_dbs`, filtro por modelo y el error sin match |
| `TestResolveNamedDB` | `Resolve("notas")` devuelve la colección y el modelo de la base registrada |
| `TestRejectsEmptyQuery` | Una query de espacios → error |

### 2.2 `fuse_test.go` (preexistente, 2 tests)

| Test | Qué prueba |
|---|---|
| `TestFuseHitsKeepsBothDatabases` | El mismo path en dos bases son **dos** resultados con el mismo score y distinto `db` |
| `TestFuseHitsToleratesShortRankings` | Menos listas que targets → no hay panic |

> Nota: `TestFuseHitsKeepsBothDatabases` **fija el comportamiento de BUG-1** como si fuera la
> intención. Si se corrige la clave de fusión, ese test tiene que cambiar.

### 2.3 `lifecycle_test.go` (nuevo, 29 tests)

**Carga y descarga**

| Test | Qué prueba |
|---|---|
| `TestLoadKinds` | `Load("embed")`, `Load("rerank")`, `Load("all")` (el embedder ya está en cache → no se reconstruye) y `Load("bogus")` → error |
| `TestLoadAllFailsWhenEmbedderFails` | Si el embedder falla, `"all"` falla antes de llegar al reranker; `"rerank"` sigue funcionando |
| `TestUnloadKinds` | `Unload("embed")` cierra **solo** el embedder (el reranker sobrevive), resetea el estado a `not_loaded` y llama a `Close()`; después `Unload("rerank")` y `Unload("all")` |
| `TestCloseReleasesModels` | `Close()` cierra ambas sesiones y vacía los mapas. **Reproduce BUG-10**: el estado queda en `"ready"` (el test lo registra con `t.Log`, no falla) |
| `TestMetricsAndReady` | `Metrics()` vacío sin actividad y con contenido después de una search; `Ready()` propaga el error del store y `Status.ready` queda en `false` |

**`LoadModel` / `UnloadModel`**

| Test | Qué prueba |
|---|---|
| `TestLoadModelUnknownID` | Un id que no está en el catálogo → `ErrInvalidRequest` (400 en el API) |
| `TestLoadModelUnknownTask` | Un modelo que no es embedding ni reranker → `ErrInvalidRequest` |
| `TestLoadModelRerankerAndUnload` | Cargar y descargar un reranker; `UnloadModel` de un reranker ausente es **idempotente** |
| `TestUnloadModelUnknownID` | `UnloadModel` con id inexistente → `ErrInvalidRequest` |
| `TestUnloadModelOnlyTouchesThatModel` | Descargar `embed-a` **no** toca `embed-b`: se cierra una sesión y queda la otra |
| `TestLoadModelLoadsEveryDimsOfTheModel` | Un modelo con una base a 4 dims y el default a 2 → se cargan **las dos** sesiones |
| `TestDimsForModelUsesRegisteredBases` | `dimsForModel` junta los dims de las bases registradas con el default |
| `TestDimsForModelFallsBackToEffectiveDims` | Sin bases ni default → `EffectiveDims()` |
| `TestDefaultDims` | `defaultDims()` usa `cfg.Index.Dims`, si no `EffectiveDims()`, y sin catálogo devuelve `0` |

**Resolución de targets**

| Test | Qué prueba |
|---|---|
| `TestResolveDefaultUsesEffectiveDims` | `Resolve("")` con `index.dims = 0` → `EffectiveDims()`, `Name = "default"` |
| `TestResolveDefaultUnknownModel` | Catálogo vacío → error |
| `TestResolveUnknownBase` | Base inexistente → error. **Reproduce BUG-5**: el error no es `ErrInvalidRequest`, así que el API lo responde 500 |
| `TestTargetsNoBasesRegistered` | `db: "all"` sin bases → `"no hay bases registradas"` |
| `TestTargetsListError` | El directorio de bases es un archivo → el error de `List()` se propaga |
| `TestTargetsFiltersByNameModelAndExclude` | Lista con coma, `dbs`, filtro por modelo, `exclude_dbs` y `model: "all"` |

**Caché de modelos y guard de RAM**

| Test | Qué prueba |
|---|---|
| `TestEmbedderCacheKeyIsModelAndDims` | **La clave es `embed:<modelo>/<dims>`**: mismo modelo con otros dims → **otra** sesión y otra clave |
| `TestEmbedderSecondCallHitsTheCache` | 5 llamadas a `embedderFor` → **1** construcción de sesión |
| `TestEmbedderFactoryReturningNilIsAnError` | Una factory que devuelve `(nil, nil)` → error (`"sin fábrica"`), envuelto en `ErrModelUnavailable` |
| `TestRerankerFactoryReturningNilIsAnError` | Idem para el reranker |
| `TestConcurrentEmbedderLoadIsDeduplicated` | 4 goroutines → **una** sesión (el lock de carga por clave) |
| `TestConcurrentRerankerLoadIsDeduplicated` | 3 goroutines → **un** reranker |
| `TestCheckRAM` | Las cinco ramas del guard: sin `ram_mb` → pasa; RAM suficiente → pasa; insuficiente → error; `available = 0` (**agotada**) → **bloquea** con `ErrInsufficientRAM`; `available = -1` (`resources.UnknownRAMMB`, **no pude medir**) → **no bloquea**; `ramAvailable = nil` → tampoco bloquea (BUG-15) |
| `TestEmbedderRAMErrorIsModelUnavailable` | El error del guard se envuelve en `ErrModelUnavailable` (503 en el API) |

**Config**

| Test | Qué prueba |
|---|---|
| `TestNewUsesTheConfiguredHome` | `New` crea el `db.Manager` en `<home>/dbs` |

### 2.4 `search_test.go` (nuevo, 24 tests)

**Errores centinela — el contrato con `internal/api`**

| Test | Qué prueba |
|---|---|
| `TestSearchStoreErrorIsStoreUnavailable` | Un fallo del store → `ErrStoreUnavailable` (**502**), y **no** `ErrModelUnavailable` |
| `TestSearchHybridStoreErrorIsStoreUnavailable` | Idem en el camino híbrido |
| `TestSearchEmbedFailureIsModelUnavailable` | Un fallo al embeber → `ErrModelUnavailable` (**503**) |
| `TestSearchEmbedderLoadFailureIsModelUnavailable` | Un fallo al cargar el modelo → `ErrModelUnavailable` (503) |
| `TestSearchUnknownModelIsModelUnavailable` | El catálogo vacío falla en `Resolve("")` antes de tocar el embedder. El error sale crudo (`registry.ErrNotFound`) → el API lo responde 500 (ver BUG-11) |
| `TestSearchUnknownBaseIsInvalidRequest` | Base inexistente → error. **Reproduce BUG-5** (el API lo responde 500) |

**Modo y pool**

| Test | Qué prueba |
|---|---|
| `TestSearchModeDefaultsToConfig` | `mode` vacío → `"dense"` si `search.hybrid = false`, `"hybrid"` si es `true`; y el store recibe la llamada correcta |
| `TestSearchPoolIsThreeTimesK` | El `limit` que recibe el store es **`K * 3`** (21 con K=7) |
| `TestSearchHybridPassesSparseVector` | El camino híbrido pasa el vector denso **y** el sparse no vacío |

**Filtros de la respuesta**

| Test | Qué prueba |
|---|---|
| `TestMinScoreDropsEverythingOnRRFScale` | **Reproduce BUG-2**: `min_score = 0.5` descarta todo (el score es RRF ≈ 0,0164); `min_score = 0.01` deja pasar el primero |
| `TestMaxPerFileLimitsHitsPerFile` | `max_per_file = 1` deja un chunk por archivo |
| `TestSearchCutsAtK` | La respuesta se corta en K |

**Rerank**

| Test | Qué prueba |
|---|---|
| `TestRerankErrorBecomesAWarning` | Un reranker que falla al scorear → **warning**, la búsqueda sigue y devuelve los hits |
| `TestRerankerUnavailableBecomesAWarning` | Un reranker que no se puede cargar → warning con `"auto"`; **error duro** (503) con `"on"` |
| `TestRerankDepthLimitsPassages` | `rerank_depth = 2` rerankea 2 pasajes; **sin** profundidad rerankea todo el pool (**BUG-7**) |
| `TestRerankScoreReplacesTheFusedScore` | El score del reranker **reemplaza** al score RRF (la escala cambia: **BUG-2**) |
| `TestRerankWithMismatchedScoreCountIsSilent` | **Reproduce BUG-8**: la longitud equivocada se pierde en silencio, sin warning |

**Fusión RRF**

| Test | Qué prueba |
|---|---|
| `TestFuseHitsUsesReciprocalRankFusion` | **La fórmula exacta**: `1/61`, `1/62`, `1/63` para los ranks 0, 1 y 2 |
| `TestFuseHitsDoesNotAccumulateAcrossBases` | **Reproduce BUG-1**: el mismo chunk en dos bases da dos entradas con el mismo score, no se suman |
| `TestFuseHitsAccumulatesWithinTheSameBase` | Dentro de una misma base, la misma clave **sí** acumula: `1/61 + 1/62` |
| `TestFuseHitsKeepsTheChunkIndexInTheKey` | Distinto chunk index → resultado distinto |

**Payload y etiquetas**

| Test | Qué prueba |
|---|---|
| `TestToHitsConvertsPayloadTypes` | `int64`, `int` y `float64` se convierten; los tipos raros se silencian a `0` (**BUG-17**) |
| `TestToHitsIgnoresMissingPayloadFields` | Un payload vacío → strings vacíos y ceros, sin panic |
| `TestSearchResponseLabelsForOneAndManyTargets` | Una base → `default`/`c`/`embed`; varias → `all`/`all`/`mixed` |

### 2.5 `concurrency_test.go` (nuevo, 7 tests)

| Test | Qué prueba |
|---|---|
| `TestEmbedderDoubleCheckUnderTheLoadLock` | El **doble check** de `embedderFor`: el segundo llamador encuentra el modelo en el mapa después de esperar el lock y **no** reconstruye la sesión |
| `TestRerankerDoubleCheckUnderTheLoadLock` | Idem para el reranker |
| `TestLoadBlocksConcurrentSearch` | **Reproduce BUG-4**: una búsqueda queda bloqueada mientras `Load` carga el modelo (el test lo registra con `t.Log`) |
| `TestFailedEmbedderLoadIsRetriedOnEveryCall` | **Reproduce BUG-6**: 3 llamadas → **3** construcciones fallidas (el error no se cachea), el estado queda en `"error"` y el embedder no queda cargado |
| `TestFailedRerankerLoadIsRetriedOnEveryCall` | Idem para el reranker |
| `TestConcurrentSearchesAreSafe` | 8 búsquedas en paralelo → 8 llamadas al store y **una** sesión (corre limpio con `-race`) |
| `TestConcurrentStatusDuringLoadDoesNotDeadlock` | `Status` durante una carga devuelve `"loading"` sin deadlock |

### 2.6 `status_degraded_test.go` (nuevo, 3 tests — `mod/dims-status`)

| Test | Qué prueba |
|---|---|
| `TestStatusIsDegradedWhenTheStoreAnswersWithoutAnEmbedder` | **BUG-14 (parcial)**: Qdrant responde (`ready: true`) y no hay embedder → `degraded: true` y `degraded_reason: "embedder no cargado"` |
| `TestStatusIsNotDegradedWithAnEmbedderLoaded` | Con el embedder cargado: `degraded: false` y `degraded_reason` vacío |
| `TestStatusIsNotDegradedWhenTheStoreIsDown` | Con el store caído: `ready: false` y **no** degradado — la degradación es del embedder, no del store |

---

### 2.7 `collection_test.go` (nuevo, 4 tests — `mod/errores-default`)

| Test | Qué prueba |
|---|---|
| `TestSearchSaysTheCollectionIsMissingBeforeLoadingTheModel` | **El error enmascarado.** Sin colección y sin RAM, el error es `ErrCollectionNotFound` y no "RAM insuficiente": el preflight va antes de cargar el modelo |
| `TestSearchWithAMissingCollectionDoesNotTouchTheModel` | La colección que no está corta la búsqueda y el embedder nunca se construye |
| `TestSearchWithoutACollectionConfiguredIsAnInvalidRequest` | Sin `index.collection` el error es `ErrInvalidRequest` y el mensaje dice qué configurar |
| `TestSearchTellsWhichCollectionIsMissing` | El mensaje nombra la colección que falta |
| `TestResolveWithoutACollectionFailsWithAnActionableMessage` | `Resolve("")` sin colección configurada falla con `ErrInvalidRequest` y el hint de `index.collection` |
| `TestResolveWithACollectionUsesIt` | La colección configurada es la que resuelve la base por defecto |

## 3. Qué se skipea y por qué

**Nada se skipea.** No hay `t.Skip` en el paquete.

Los tests que necesitarían el modelo real o un Qdrant vivo **no existen**: el motor no los
necesita. La costura está en `Factories{Embedder, Reranker}` y en la interfaz `Store`, y todos
los tests usan fakes.

Si en el futuro hace falta un test end-to-end con el modelo real, la convención del proyecto es
ponerlo detrás de una env var que skipea (por ejemplo `ARGOS_TEST_REAL_MODEL=1`) y que diga en
este documento qué cubre y qué no. Ese test **no** se escribió en este ciclo.

---

## 4. Qué falta

1. **El contrato HTTP vive en otro paquete.** El mapeo `ErrModelUnavailable → 503` y
   `ErrStoreUnavailable → 502` está en `internal/api/server.go:70-81`, fuera de este módulo.
   Acá se prueba la **precondición**: que el motor envuelva el error en el centinela correcto
   (`errors.Is` da `true`). Que el API lo traduzca a 503/502 no está probado desde acá — es un
   test de `internal/api`.
2. **El guard de RAM real.** `resources.AvailableRAMMB` (la lectura de `/proc/meminfo`) no está
   probada acá: `e.ramAvailable` se inyecta con un closure en todos los tests. El **valor por
   defecto** (`New` → `resources.AvailableRAMMB`) no se ejercita.
3. **`trimHeap()` en Linux.** La función está cubierta (100 %), pero solo porque `Unload` la
   llama; no se verifica que la memoria baje de verdad (eso necesita medir el RSS del proceso).
4. **El overhead real del RRF.** La fórmula está verificada con valores exactos, pero no se
   prueba que el orden final sea el que un usuario espera en un corpus real.
5. **Los bugs findings quedan como `t.Log`, no como `t.Fail`.** Los tests que reproducen BUG-1,
   BUG-2, BUG-4, BUG-5, BUG-7, BUG-8, BUG-10 y BUG-15 **documentan el comportamiento actual**:
   pasan hoy. Cuando se corrija el bug, el test tiene que cambiar de `t.Log` a `t.Fatalf` (o
   al revés). Cada uno dice en el mensaje qué bug está reproduciendo.
6. **`Status` con dos proveedores distintos** ya está cubierto (`TestSearchDifferentModelsLoadsEachOnce`
   verifica `"mixed"`), pero no con un embedder y un reranker de proveedores distintos.

---

## 5. Números

| Métrica | Antes de este ciclo | Después |
|---|---|---|
| Cobertura de sentencias | 73,7 % | **100,0 %** |
| Tests | 14 | **74** |
| Líneas de test | 437 | 2.089 |
| Funciones de producción cubiertas al 100 % | 5 / 24 | **24 / 24** |
| Tests con `-race` | — | verdes |

Comandos de verificación:

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/service
go test ./internal/service/... -cover -count=1     # ok  coverage: 100.0% of statements
go test ./internal/service/... -race -count=1      # ok
go vet ./internal/service/... && gofmt -l internal/service/   # limpio
```

## `warnings_test.go` (2026-11-26)

| Test | Qué fija |
|---|---|
| `TestStatusWarnsWhenTheSameModelIsResidentAtTwoDims` | el mismo modelo a 1 y a 2 dims → un warning que nombra las dos medidas y los dos pesos |
| `TestStatusDoesNotWarnWithASingleDims` | una sola dims → sin warnings |
| `TestSplitEmbedKey` | el parser de `embed:<modelo>/<dims>`: rechaza `rerank:`, sin `/` y dims no numéricas |

## `rss_test.go` (2026-11-26)

| Test | Qué fija |
|---|---|
| `TestParseRSSMB` | el parser de `/proc/self/status`: valor normal, ausente, basura y vacío → `-1` |
| `TestRSSDelta` | el delta nunca se inventa: si falta una punta, `-1`; si bajó, `0` |
| `TestStatusReportsTheProcessRSS` | en Linux `Status().RSSMB` es un número medido, no el marcador de desconocido |
