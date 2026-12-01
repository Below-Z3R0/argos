# tests — `internal/registry`

Qué prueba cada test y por qué. Los archivos del paquete:

| Archivo | Tests | Aporta |
|---|---|---|
| `catalog_test.go` | 9 | preexisting (módulo heredado) |
| `catalog_extra_test.go` | 35 | agregado en esta pasada |
| `effective_test.go` | 5 | agregado en esta pasada |

**Cobertura: 62.2% → 100.0%** de statements (`go test ./internal/registry/... -cover -count=1`).

```
catalog.go:89   EffectiveDims    100.0%
catalog.go:118  Marshal          100.0%
catalog.go:123  Load             100.0%
catalog.go:135  LoadFile          92.3%
catalog.go:160  Merge            100.0%
catalog.go:191  Validate          95.2%
catalog.go:226  Get              100.0%
catalog.go:236  Default          100.0%
catalog.go:246  ByTask           100.0%
catalog.go:267  Tasks            100.0%
catalog.go:281  StoreDir         100.0%
catalog.go:294  UserCatalogPath  100.0%
```

Sin red, sin ONNX, sin Qdrant. Deterministas: `t.TempDir()` para todo lo que toca disco y
`t.Setenv` para todo lo que toca el entorno. **Ningún test usa `t.Parallel()`** — `t.Setenv`
es incompatible con tests paralelos (`go test` lo rechaza con *"testing: t.Setenv called after
t.Parallel"*), y este módulo depende del entorno.

## Helpers de `catalog_extra_test.go`

| Helper | Qué hace |
|---|---|
| `writeUserCatalog(t, body)` | Escribe `body` en `models.yaml` dentro de un `t.TempDir()` y devuelve la ruta. |
| `swapEmbedded(t, body)` | Reemplaza la var de paquete `embedded` (`catalog.go:22`) por el tiempo del test y la restaura con `t.Cleanup`. Permite ejercitar los caminos de error del catálogo embebido **sin tocar código de producción**: `embedded` es una var, no una constante. |

`swapEmbedded` es la única forma de cubrir `Load()` fallando (`catalog.go:125-127`): en
runtime el YAML embebido no puede romperse, así que sin esta inyección esos dos `return`
serían código muerto para el test.

---

## `catalog_test.go` — lo que ya existía

| Test | Qué prueba | Nota |
|---|---|---|
| `TestEmbeddedCatalogLoads` | El catálogo embebido parsea y tiene modelos. | Guard contra un `catalog.yaml` roto. |
| `TestDefaultPerTask` | Hay un default para `embedding` y para `reranker`, y su `Task` coincide. | |
| `TestByTaskOrdersBalancedFirst` | La primera entrada de `ByTask(embedding)` es `balanced` y es default. | **Se skipea** si hay menos de 2 embeddings (`catalog_test.go:41`). Hoy el catálogo tiene 4, así que corre. |
| `TestGetUnknown` | `Get` de un id inexistente devuelve un error que envuelve a `ErrNotFound`. | |
| `TestValidateRejects` | 6 mutaciones inválidas: id duplicado, task desconocido, tier desconocido, sin archivos, URL `http://`, sin `dest`. | Tabla de subtests. |
| `TestStoreDir` | `embedding`→`embeddings`, `reranker`→`rerankers`, task desconocido→error. | |
| `TestCatalogDefaultDims` | Los `EffectiveDims()` de 4 modelos reales contra su valor esperado, y que el default no exceda las dims nativas. | Fija `qwen3-embed-0.6b`=512, `e5-base`=768, `bge-m3`=1024, `embeddinggemma-300m`=768. |
| `TestEffectiveDims` | 3 casos de tabla: default MRL, default igual a nativo, sin default cae a nativo. | |
| `TestMergeOnlyTakesPins` | Un override con tier/default/RAM viejos **no** los filtra, pero sí pinea el `sha256`, y **no** reemplaza la URL. | El test más importante del archivo: fija la política de precedencia. |

**Lo que no cubría `catalog_test.go`:** `Marshal`, `LoadFile`, `Tasks` y `UserCatalogPath`
— los cuatro estaban en **0%**. Tampoco cubría los caminos de error de `Load` ni los de
`Validate` para id/name vacíos.

---

## `catalog_extra_test.go` — lo agregado

### `Marshal` (`catalog.go:118`)

| Test | Qué prueba |
|---|---|
| `TestMarshalRoundTrip` | `Marshal` → `yaml.Unmarshal` conserva versión, `updated`, identidad, `Default`, `Specs` (dims, default_dims, MRL) y `Files` (URL, dest, size_mb, size_bytes, sha256). |
| `TestMarshalEmptyCatalog` | `Marshal(Catalog{})` no falla y devuelve algo. |

### `Load` (`catalog.go:123`) — los caminos de error

| Test | Qué prueba |
|---|---|
| `TestLoadFailsWhenEmbeddedDoesNotParse` | YAML embebido roto → error que contiene `parse embedded catalogue` (`catalog.go:126`). |
| `TestLoadFailsWhenEmbeddedIsInvalid` | YAML embebido válido con dos ids iguales → error `duplicate model id` (`catalog.go:198`). |
| `TestLoadFileFailsWhenEmbeddedIsBroken` | `LoadFile` falla si el embebido está roto, aunque el archivo del usuario sea perfecto (`catalog.go:145-147`). |

### `LoadFile` (`catalog.go:135`) — toda la ruta del catálogo del usuario

| Test | Qué prueba | Bug documentado |
|---|---|---|
| `TestLoadFileMissing` | Archivo inexistente → error que envuelve `os.ErrNotExist`. | |
| `TestLoadFileInvalidYAML` | YAML inválido → error que **incluye la ruta del archivo** (`catalog.go:142`). | BUG-1 |
| `TestLoadFileEmptyFileKeepsEmbedded` | Un `models.yaml` vacío no cambia el número de modelos. | |
| `TestLoadFileUnknownIDIsAppended` | Un id nuevo se agrega **completo** y el embebido sobrevive. `EffectiveDims()` del nuevo = 256. | |
| `TestLoadFileExistingIDOnlyTakesPins` | Para un id existente, **sólo** se toman `sha256` y `size_bytes`; `name`, `task`, `tier`, `default` y `specs` del override se descartan, y las URLs del embebido sobreviven intactas. Compara contra el catálogo embebido, no contra literales. | BUG-2 |
| `TestLoadFileDuplicateNewIDIsCollapsed` | Un id repetido nuevo **no da error**: gana la metadata de la primera entrada y los pines de la última. | BUG-3 |
| `TestLoadFileDuplicateExistingIDIsAccepted` | Un id repetido de un modelo embebido se acepta; gana el último pin. | BUG-3 |
| `TestLoadFileInvalidEntryFailsTheWholeLoad` | Una entrada sin `name` → error que nombra el modelo culpable; la carga entera falla. | BUG-1 |
| `TestLoadFileUnknownTaskIsRejected` | `task: vision` → error `unknown task`. | |
| `TestLoadFileDropsAnEntryWithDefaultDimsAboveTheNativeDims` | `default_dims: 4096` con `dims: 1024` **se descarta** con aviso que nombra el modelo y el campo; el resto del archivo sigue sirviendo. Fixture corregido: antes fijaba la ausencia de validación. | BUG-7 |
| `TestLoadFileIgnoresUnknownFields` | `default_dimss` (typo) se descarta en silencio → `DefaultDims` queda en 0 y `EffectiveDims()` devuelve las dims nativas. | BUG-6 |

### `Merge` (`catalog.go:160`)

| Test | Qué prueba |
|---|---|
| `TestMergeAppendsUnknownID` | Un id desconocido se agrega tal cual, al final. |
| `TestMergeIgnoresUnknownDest` | Un pin para un `dest` que la entrada base no tiene se descarta: no agrega archivos ni toca los existentes. |
| `TestMergeKeepsBaseWhenPinIsEmpty` | Un `sha256: ""` o un `size_bytes: 0` **no** borran el valor base (`catalog.go:179-184`). |

### `Validate` (`catalog.go:191`)

| Test | Qué prueba |
|---|---|
| `TestValidateRejectsEmptyID` | Entrada sin `id` → `catalogue entry without id`. |
| `TestValidateRejectsEmptyName` | Entrada sin `name` → `model %q has no name`. |
| `TestValidateRejectsFileWithoutDest` | Archivo con URL https pero sin `dest` → `has a file without destination` (`catalog.go:218`). |
| `TestValidateAcceptsEmptyCatalogue` | `Catalog{}` es válido. |

### `default_dims_test.go` — lo agregado

| Test | Qué prueba | Bug |
|---|---|---|
| `TestValidateRejectsDefaultDimsBiggerThanTheNativeDims` | `default_dims: 4096` con `dims: 1024` → error que nombra el modelo **y los dos números**. | BUG-7 |
| `TestValidateRejectsNegativeDefaultDims` | `default_dims: -1` → error que nombra el valor y el modelo. | BUG-7 |
| `TestValidateAcceptsDefaultDimsZero` | Sin `default_dims` (0) → válido: 0 significa "usá `dims`". | BUG-7 |
| `TestValidateAcceptsDefaultDimsBelowTheNativeDims` | `default_dims: 512` con `dims: 1024` → válido: es el truncado MRL. | BUG-7 |
| `TestEmbeddedCatalogHasNoDefaultDimsAboveItsNative` | Recorre el catálogo embebido: ninguna entrada declara un `default_dims` por encima de sus dims. La garantía es del módulo, no del dato. | BUG-7 |
| `TestLoadFileRejectsAnOverrideWithDefaultDimsAboveTheNativeDims` | Un `override:` con `default_dims: 4096` sobre un modelo de 1024 dims se descarta con aviso; el catálogo conserva su `default_dims`. | BUG-7 |

### Consultas: `Get`, `Default`, `ByTask`, `Tasks`

| Test | Qué prueba |
|---|---|
| `TestDefaultNotFound` | `Default("translation")` → error que envuelve `ErrNotFound` (`catalog.go:242`). |
| `TestGetReturnsACopy` | `Get` devuelve una **copia**: mutar el `Model` recibido no altera el catálogo. |
| `TestByTaskEmptyReturnsEveryModel` | `ByTask("")` devuelve todos los modelos (`catalog.go:249`). |
| `TestByTaskOrdersByTierThenRAM` | Orden: `tier` primero (balanced→fast→quality), y dentro del mismo tier por `RAMMB` ascendente (`catalog.go:253-262`). |
| `TestByTaskFiltersByTask` | `ByTask(reranker)` no devuelve modelos de embedding. |
| `TestTasks` | `Tasks()` devuelve `["embedding","reranker"]`, ordenado (`catalog.go:276`). |
| `TestTasksIsEmptyForAnEmptyCatalogue` | `Tasks()` de un catálogo vacío → vacío. |

### `EffectiveDims` (`catalog.go:89`)

La matriz de ramas (el default gana / sin default cae a nativo) ya está cubierta por la tabla
de `catalog_test.go:120`. Lo que faltaba eran las entradas degeneradas:

| Test | Qué prueba |
|---|---|
| `TestEffectiveDimsDegenerate` | Sin specs → 0. `DefaultDims` negativo → cae a `Dims` (`catalog.go:90` exige `> 0`). |

### `UserCatalogPath` (`catalog.go:294`)

| Test | Qué prueba |
|---|---|
| `TestUserCatalogPathFollowsArgosHome` | Con `ARGOS_HOME` puesto, la ruta es `$ARGOS_HOME/models.yaml`. |
| `TestUserCatalogPathFollowsTheEnvironmentHome` | **Invertido**: con `ARGOS_HOME` puesto, la ruta es `$ARGOS_HOME/models.yaml` aunque el `config.yaml` diga otra cosa — el entorno gana sobre el archivo (BUG-5). |
| `TestUserCatalogPathFollowsTheConfigHomeWhenTheEnvironmentIsSilent` | Sin `ARGOS_HOME`, el `paths.home` del archivo manda: la raíz del estado la mueve la config. |
| `TestUserCatalogPathKeepsTheOldLocationWhenTheCatalogueIsThere` | Un catálogo escrito antes de que la config moviera la raíz del estado sigue en uso. |
| `TestUserCatalogPathChangesWithTheEnvironment` | La ruta **sigue** al env: `config.Home()` lee `ARGOS_HOME` en cada llamada, no cachea (`config.go:264-276`). |
| `TestUserCatalogPathFailsWithoutHome` | Sin `ARGOS_HOME` ni `HOME` → error `cannot resolve the home directory` (`catalog.go:297`). |
| `TestUserCatalogPathPointsAtALoadableCatalogue` | End-to-end: se escribe el archivo donde dice la ruta y `LoadFile` lo carga. |

### `effective_test.go` — lo agregado

| Test | Qué prueba |
|---|---|
| `TestLoadEffectiveWithoutAUserFileIsTheEmbeddedCatalogue` | Sin archivo del usuario, `LoadEffective()` devuelve el mismo catálogo que `Load()`: mismo número de modelos, mismos ids y mismas dims efectivas. |
| `TestLoadEffectiveAppliesTheUserOverlay` | Un `overrides:` que pisa `specs.default_dims` llega al catálogo efectivo: `DefaultDims` y `EffectiveDims()` son los del override, no los del embebido. |
| `TestLoadEffectiveSurvivesABrokenUserFile` | Un `models.yaml` roto no es fatal: no hay error, sale el catálogo embebido y sale un aviso por stderr. |
| `TestLoadEffectiveFailsWithoutAHome` | Sin home resoluble, `LoadEffective()` da error: sin catálogo no hay nada que servir. |
| `TestLoadEffectiveIgnoresAnUnreadableUserCatalogue` | Un catálogo del usuario que ni siquiera se puede stat-ear se ignora con aviso: sale el embebido y no hay error. |

---

## Qué NO se prueba (y por qué)

| Área | Por qué no |
|---|---|
| `cmd/argosctl` (`models sync`) | Fuera del módulo. El camino que el CLI toma para elegir catálogo ahora es `registry.LoadEffective()`, que está cubierto en `effective_test.go`; `models sync` escribe el archivo del usuario y queda fuera. |
| El contenido de `catalog.yaml` | Se prueba que **carga** y que es **consistente** (`TestCatalogDefaultDims`), no cada valor. Un test que fijara cada `sha256` sería un test de copia: no detectaría nada que un `git diff` no muestre. |
| `effective_dims` vs. el modelo real | Requiere el ONNX de 570 MB. La relación `DefaultDims <= Dims` se verifica sobre el catálogo (`catalog_test.go:114-116`) y se documenta como bug ausente (BUG-7). |
| Concurrencia | El módulo no comparte estado mutable: `Load`/`LoadFile` construyen un `Catalog` nuevo cada vez y `embedded` es de sólo lectura en producción. Los tests que inyectan `embedded` usan `t.Cleanup` para restaurarlo. |

## Cómo correr

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/registry
go test ./internal/registry/... -cover -count=1
go vet ./internal/registry/... && gofmt -l internal/registry/
```

Verificado: `ok ... coverage: 100.0% of statements`, `vet` limpio, `gofmt -l` sin salida.

## Si la cobertura baja

Los tests dependen de datos del catálogo embebido (`qwen3-embed-0.6b`, `bge-m3`,
`e5-base`, `embeddinggemma-300m`). Si `catalog.yaml` cambia:

- `TestCatalogDefaultDims` (`catalog_test.go:95`) falla si cambian los `default_dims`.
- `TestDefaultPerTask` (`catalog_test.go:18`) falla si un task se queda sin default.
- `TestLoadFileExistingIDOnlyTakesPins` y `TestLoadFileDuplicateExistingIDIsAccepted`
  fallan si se renombran los `dest` de `qwen3-embed-0.6b` o `bge-m3`.

Es intencional: son los tests que tienen que avisar cuando el catálogo cambia.
