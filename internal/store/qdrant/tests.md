# TESTS — internal/store/qdrant

## Las dos capas

| Archivo | Qué es | Cuándo corre | Resultado |
|---|---|---|---|
| `store_contract_test.go` | Contrato contra un Qdrant falso en proceso | Siempre | 29 tests, todos pasan |
| `store_regresion_test.go` | Comportamiento de los hallazgos de `bugs.md` | Siempre | 5 tests, todos pasan |
| `store_bugfix_test.go` | Los hallazgos de la tanda MED/LOW de 2026-11-23 | Siempre | 14 tests, todos pasan |
| `store_test.go` | Integración contra Qdrant real | Solo con `QDRANT_HOST` | 6 tests, skipean sin la env |

```
go test ./internal/store/qdrant/ -cover
ok  github.com/Below-Z3R0/argos/internal/store/qdrant  0.045s  coverage: 60.7% of statements
```

**Antes de esta pasada la cobertura era 0.0%.** La causa no era falta de tests: los cuatro tests
que existían requerían un Qdrant vivo y skipeaban siempre. Nadie lo notó porque `ok` con skip
también es `ok`.

## `fake_test.go` — el Qdrant falso

Implementa el protocolo gRPC real en proceso, sobre un listener de loopback:

```go
qdrant.RegisterCollectionsServer(srv, &fakeCollections{f: f})
qdrant.RegisterPointsServer(srv, &fakePoints{f: f})
```

Cada RPC registra la petición que recibió (`f.createReqs`, `f.queryReqs`, `f.deleteReqs`, …), así
que los tests no solo comprueban el resultado: comprueban **qué se mandó**.

Dos decisiones de diseño:

**Es un servidor gRPC, no un doble de interfaz.** Las aserciones pasan por serialización proto.
Un doble escrito a mano podría aceptar algo que el servidor real rechazaría.

**Los RPC no implementados quedan `Unimplemented` a propósito.** Si el Store empieza a llamar un
RPC nuevo, el test falla en voz alta en vez de pasar en silencio.

`matchesFilter` implementa el subconjunto de filtros que el Store emite: conjunción de matches
exactos (keyword, entero y grupos de alternativas). Si el Store empieza a emitir rangos o
negaciones, el filtro del falso deja de coincidir y los tests de delete fallan — que es la señal
buscada.

El falso también **valida los ids de punto** como el servidor: un id que no es UUID se rechaza
con `InvalidArgument`. Antes los tests de contrato usaban ids como `id-1`, que Qdrant real nunca
aceptó, así que la suite entera podía pasar en verde con una generación de ids inválida.

### Inyección de fallos

Cada RPC tiene su campo de error (`getErr`, `createErr`, `deleteErr`, `existsErr`, `indexErr`,
`listErr`, `upsertErr`, `queryErr`, `countErr`), que se consume en la llamada correspondiente. Sirve
para probar que los errores del servidor llegan al caller envueltos.

## Qué prueba cada test

### `store_contract_test.go`

| Test | Qué fija |
|---|---|
| `TestEnsureCollectionCreatesWhenMissing` | Crea con dense+sparse, Cosine, dim y nombre correctos |
| `TestEnsureCollectionContractIsIdempotent` | La segunda llamada **no** recrea. Es la garantía de que reindexar dos veces no dropea |
| `TestEnsureCollectionRejectsDimensionMismatch` | 768 vs 512 → error que menciona ambas dims, sin enviar create |
| `TestEnsureCollectionRejectsOldUnnamedSchema` | El esquema pre-Argos se rechaza con mensaje explícito |
| `TestEnsureCollectionRejectsMissingSparseVector` | Sin sparse → error, porque hybrid degradaría en silencio |
| `TestEnsureCollectionQuantization` | int8 → quantization scalar Int8 con cuantil 0.99 |
| `TestEnsureCollectionWithoutQuantization` | "none" → sin bloque de cuantización |
| `TestEnsurePayloadIndexesCreatesTheFilterFields` | Los seis campos con su tipo. `dirs` es el que usa `--path-prefix` |
| `TestEnsurePayloadIndexesIsIdempotent` | La segunda llamada tolera "already exists" |
| `TestUpsertWritesPointsAndPayload` | Los puntos llegan con vectores y payload; el sparse se manda; el entero `tokens` sigue entero |
| `TestUpsertEmptyIsNoop` | Lote vacío → ninguna petición |
| `TestSearchSendsTheFilter` | El filtro llega como conjunción de matches exactos, con `Using: dense` y el limit |
| `TestSearchWithoutFilterSendsNoFilter` | Filtro vacío → **no** manda filtro (una conjunción vacía sería "no coincide nada") |
| `TestSearchHybridPrefetchesBothVectors` | Dos prefetches (dense + sparse) fusionados con RRF |
| `TestSearchHybridWithoutSparseFallsBackToDense` | Sin sparse → búsqueda dense, sin prefetches |
| `TestSearchReturnsHitsWithPayload` | El hit conserva id, score y payload |
| `TestDeleteByPayloadContract` | Borra solo los que coinciden; el resto sigue |
| `TestDeleteByIDs` | Borra los ids indicados, deja los demás |
| `TestDeleteByIDsEmptyIsNoop` | Sin ids → ninguna petición |
| `TestDeleteByIDsChunksLargeLists` | 600 ids → 3 peticiones (256+256+88). El límite de gRPC |
| `TestSetPayloadOverwritesThePayload` | El payload se **sobrescribe** entero (un tag que desaparece, se desaparece), el vector no se toca, y la petición selecciona el punto pedido |
| `TestSetPayloadWithAnEmptyIDIsNoop` | Sin id no hay punto que reescribir: ninguna petición |
| `TestSetPayloadPropagatesTheServerError` | Un error del servidor llega al caller y conserva la causa |
| `TestSetPayloadReturnsErrorOnUnsupportedPayloadType` | Un payload con un tipo que Qdrant no codifica da error, no panic, y no manda nada |
| `TestCountAppliesTheFilter` | El count manda el filtro y devuelve el número |
| `TestDeleteCollectionDropsIt` | La colección y sus puntos desaparecen |
| `TestDeleteCollectionMissingIsNotAnError` | Colección ausente → nil. El base puede haberse borrado fuera de banda |
| `TestCollectionDim` | La dimensión se lee bien |
| `TestCollectionExistsTellsIfTheCollectionIsThere` | El preflight dice sí para la colección que está y no para la que no está, sin fallar |
| `TestCollectionExistsReportsTheTransportFailure` | Un store que no puede contestar **falla**: "no sé" no es "no está" |
| `TestHealthDoesNotNeedACollection` | Health funciona sin ninguna colección |
| `TestErrorsPropagate` | Un error del servidor llega al caller y conserva la causa |

### `store_regresion_test.go`

Tests que documentan el **comportamiento actual** de los hallazgos de la revisión de regresión del
2026-11-19. Cada uno afirmaba el bug, no el comportamiento deseado: cuando el bug se arregle, el
test tiene que cambiar. **Los de la tanda MED/LOW de 2026-11-23 ya están invertidos**: ahora
afirman el comportamiento arreglado. Los que necesitan un servidor con otro esquema de vectores
levantan su propio `grpc.Server` en el test.

| Test | Qué fija |
|---|---|
| `TestCollectionDimExistingCollectionWithOtherVectorNameIsNotCollectionNotFound` | Una colección que existe con el vector `text` **no** se reporta como `ErrCollectionNotFound`: es `ErrCollectionSchema` |
| `TestEnsureCollectionWithOtherVectorNameNamesTheRealVector` | `EnsureCollection` nombra el vector que la colección usa de verdad (`text`), sin culpar al esquema unnamed |
| `TestUpsertReturnsErrorOnUnsupportedPayloadType` | `Upsert` **devuelve error** con un tipo de payload que Qdrant no codifica, en vez de hacer panic |
| `TestFilterForExpressesIntegerFields` | `filterFor` arma un match **entero** para `mtime` (índice entero) |
| `TestPayloadOfKeepsNonStringListItems` | `payloadOf` conserva el tipo de cada elemento: una lista de números vuelve con sus números |

### `store_test.go` (integración, requiere `QDRANT_HOST`)

| Test | Qué fija |
|---|---|
| `TestEnsureCollectionIsIdempotent` | Idempotencia contra el servidor real |
| `TestUpsertCountAndSearch` | El ciclo completo: crear, upsert, contar, buscar y que el más cercano sea el esperado |
| `TestUpsertIsIdempotent` | Re-upsertar el mismo id no duplica puntos |
| `TestDeleteByPayload` | El prune borra por hash y deja el resto |
| `TestEnsureCollectionRejectsAnotherMetricAgainstTheRealServer` | Una colección Euclid creada a mano se rechaza, con el nombre de la métrica en el error |
| `TestFilterOnAnIntegerFieldMatchesAgainstTheRealServer` | Un filtro sobre `mtime` (entero) **matchea** contra el servidor real, y un valor no entero es error |

```bash
# Con un Qdrant corriendo:
docker compose -f compose.yaml -f compose.dri.yml up -d qdrant
QDRANT_HOST=127.0.0.1 go test ./internal/store/qdrant/ -v -count=1
```

Cada test crea una colección con nombre único (`test_<timestamp>`) y la borra al terminar. Los
tests de integración de esta tanda usan el mismo mecanismo, así que el servidor queda como lo
encontraron.

## Qué falta

| Hueco | Por qué importa | Prioridad |
|---|---|---|
| Snapshots (`snapshots.go`) | Sin cobertura. Es el camino de backup y restore | MEDIA |
| `payloadOf` con datetime/bytes | Las clases de valor que el proto no trae (datetime, bytes) no tienen caso; struct sí se cubre | BAJA |
| `DeleteCollection` con `NotFound` real | El caso está cubierto contra el falso, no contra el servidor | BAJA |
| Filtros con listas | `matchesFilter` soporta `ListValue`, pero ningún test del Store lo ejercita | BAJA |
| `SearchHybrid` con RRF real | El falso devuelve los hits predefinidos; la fusión RRF nunca se verifica de verdad | ALTA |

La última es la más importante: **la fusión RRF no está probada**. El falso devuelve
`f.queryHits` tal cual, así que el test verifica que la *petición* dice RRF, no que la *fusión*
funcione. Un cambio en `limit` de los prefetches o en el `Filter` no lo detectaría.

## Por qué el nombre `Contract`

Los tests de `store_test.go` existed antes y prueban comportamiento contra el servidor real. Los
nuevos prueban el **contrato**: qué peticiones envía el Store y cómo las mapea. Son complements,
no sustitutos.

Por eso el nombre duplicado se resolvió así:

- `TestEnsureCollectionIsIdempotent` (integración, preexistente)
- `TestEnsureCollectionContractIsIdempotent` (contrato, nuevo)

Mismo comportamiento, dos ángulos: uno verifica que Qdrant acepta, el otro que Argos manda lo
correcto.

## Los RPC que implementa el falso

El falso en proceso implementa sólo los RPC que el Store usa: `Get`, `Create`,
`List`, `Delete`, `CollectionExists`, `Upsert`, `Count`, `Query`, `CreateFieldIndex` y
`OverwritePayload`. El resto queda `Unimplemented` a propósito: si el código de
producción empieza a llamar un RPC nuevo, el test falla en voz alta en vez de
pasar en silencio contra un stub.

`OverwritePayload` reemplaza el payload del punto: las claves que no están en
el payload nuevo desaparecen, que es lo que significa un overwrite. El falso lo
implementa así a propósito — un `SetPayload` que mezclara en vez de reemplazar
dejaría el tag viejo pegado y el test de contrato no lo vería.

```bash
go test ./internal/store/qdrant/ -v   # 48 pasan, 6 skipean
QDRANT_HOST=127.0.0.1 go test ./internal/store/qdrant/ -v   # los 6 también
```

---

## La tanda adversarial (2026-11-26)

### `adversarial_test.go` — las entradas raras y la concurrencia

| Test | Qué afirma |
|---|---|
| `TestEnsureCollectionWithAnUnknownQuantizationIsCreatedWithoutIt` | Una cuantización desconocida crea la colección **sin** cuantizar (comportamiento actual; ver `bugs.md`) |
| `TestEnsureCollectionOnAMissingCollectionIsCreated` | Una colección que no existe se crea; la segunda llamada no la vuelve a crear |
| `TestEnsureCollectionWithANegativeDimension` | Una dimensión negativa llega envuelta al servidor (comportamiento actual; ver `bugs.md`) |
| `TestEnsureCollectionOnACollectionThatDoesNotExistFailsToBeRead` | La dimensión de una colección inexistente es un error, no un 0 |
| `TestUpsertWithAPointIdTheServerRejects` | Un id de punto que no es UUID da error y el mensaje nombra la colección |
| `TestUpsertWithAnEmptyVector` | Un punto sin vector se sube sin error |
| `TestSearchWithALimitOfZeroOrNegative` | Un límite de cero pide cero puntos; uno negativo llega envuelto al servidor (comportamiento actual; ver `bugs.md`) |
| `TestSearchHybridWithALimitOfZeroOrNegative` | El híbrido manda el límite a los dos prefetch y a la fusión |
| `TestSearchWithACancelledContext` | Un contexto cancelado corta la búsqueda |
| `TestSearchWithADeadline` | Un deadline vencido corta la búsqueda |
| `TestCloseTwiceIsSafe` | Cerrar dos veces no falla ni libera dos veces |
| `TestCountAndDeleteOnACollectionThatDoesNotExist` | Contar y borrar una colección inexistente no son errores |
| `TestPayloadOfDropsTheKindsTheStoreCannotRepresent` | Los tipos que el store no representa desaparecen del hit (comportamiento actual; ver `bugs.md`) |
| `TestPayloadOfKeepsAStruct` | Un payload de tipo struct conserva su forma |
| `TestPayloadOfDropsTheUnsupportedValuesInsideAList` | Una lista con un elemento no representable sale más corta, sin error |
| `TestDeleteByPayloadWithAnEmptyFieldName` | Un filtro con el nombre de campo vacío llega al servidor tal cual |
| `TestFilterForWithAnEmptyMapSendsNoFilter` | Un filtro vacío **no** se manda como conjunción vacía |
| `TestFilterForWithTwoFieldsIsAConjunction` | Dos campos son dos condiciones, no una |
| `TestFilterForWithAValueThatIsNotAnIntegerForAnIntegerField` | Un valor no numérico para un campo entero es un error |
| `TestNewWithRESTKeepsTheConventionalDefaults` | Los defaults del constructor: host, puerto de gRPC, path de snapshots, URL REST |
| `TestNewWithRESTTrimsTheTrailingSlash` | Las URLs y los paths no llevan barra final |

### Los snapshots, por REST

Los snapshots son el único camino del `Store` que **no** va por gRPC: van por la API REST de
Qdrant. Estos tests levantan un `httptest.Server` que habla el protocolo de snapshots y miran lo
que el `Store` pidió:

| Test | Qué afirma |
|---|---|
| `TestCreateSnapshotAsksTheRESTAPI` | El snapshot se crea por `POST /collections/{col}/snapshots` y el nombre, el tamaño y el checksum se leen |
| `TestListSnapshotsAsksTheRESTAPI` | El listado va por `GET` y devuelve las instantáneas |
| `TestDeleteSnapshotAsksTheRESTAPI` | El borrado va por `DELETE /collections/{col}/snapshots/{snap}` |
| `TestRestoreSnapshotAsksTheRESTAPI` | El restore va por `PUT /collections/{col}/snapshots/recover` y manda **la ubicación del archivo del nodo** primero |
| `TestRestoreSnapshotFallsBackToTheURLOfTheCollection` | Si el archivo del nodo falla, se prueba la URL de la colección: dos intentos, en ese orden |
| `TestSnapshotCallsReportTheFailureOfTheServer` | Un 500 del servidor llega al caller con el estado en el mensaje |
| `TestSnapshotCallsWithACancelledContext` | Un contexto cancelado corta la llamada REST |
| `TestSnapshotCallsWithAMalformedAnswer` | Una respuesta que no es el JSON esperado es un error, no un snapshot vacío |

### La concurrencia

| Test | Qué afirma |
|---|---|
| `TestConcurrentUpsertsAndSearchesAreSerialized` | 8 goroutines suben 25 puntos cada una: no se pierde ninguno |
| `TestConcurrentDeletesDoNotLosePoints` | 4 goroutines borran 10 puntos cada una: quedan exactamente los que no se borraron |

Los ids de punto los construye `uuidOf`, un generador determinista (nada de `rand`): los tests
repeten igual en cualquier máquina.

### Un arreglo en el falso

El `Query` del falso en proceso comparaba el límite con `int(lim) < len(out)`. Con un límite que
llega envuelto (un `uint64` enorme) la conversión a `int` da un número negativo y `out[:lim]` corta
el slice con un índice negativo: **panic** en el servidor del falso. Ahora la comparación es
unsigned, que es la cuenta que el protocolo usa. Lo encontró esta tanda, con un límite negativo;
ver `bugs.md`.

### Cobertura

```
antes de la tanda:   69.5 %
después:             93.4 %
```

Lo que sigue fuera: `QueryBatch` (el falso no lo implementa, a propósito) y los caminos de error
del cliente de Qdrant cuando el servidor se cae a mitad de una llamada.

