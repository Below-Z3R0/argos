# Tests — internal/embed

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/embed
go test ./internal/embed/ -cover -count=1
```

Sin nada más, corren **sólo los tests puros**: no cargan el modelo ni
necesitan el runtime de ONNX. Cobertura: **36.3 %** de las sentencias del
paquete (antes: 4.1 %).

Con el modelo instalado, corren además los que lo necesitan:

```bash
ARGOS_TEST_MODEL_DIR=$HOME/Services/argos/models/embeddings/qwen3-embed-0.6b \
ARGOS_ORT_LIB=$HOME/Services/argos/runtime/onnxruntime-linux-x64-1.31.0/lib/libonnxruntime.so \
  go test ./internal/embed/ -cover -count=1 -v
```

Con el modelo, la cobertura sube a **75.4 %**.

## Las tres capas

| Capa | Archivo | Qué necesita | Cuándo corre |
|---|---|---|---|
| Puro | `ort_pure_test.go`, `ort_group_test.go` | Nada | Siempre |
| Con tokenizer | `ort_tokenizer_test.go` | La librería de tokenizers (nativa, ya está en el sistema) | Siempre |
| Con modelo | `ort_test.go`, `ort_batch_test.go` | El modelo ONNX | Sólo con `ARGOS_TEST_MODEL_DIR` |

### La capa pura

`ort_pure_test.go` no carga nada: arma un `ORT` a mano con `modelDims`,
`dims` y `opts`, y ejercita la aritmética del módulo.

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestPoolMeanPooling` | El modo `mean` promedia los tokens reales y el padding no cuenta | 2 tokens reales + 1 de relleno | Vector normalizado de la media |
| `TestPoolCLSPooling` | El modo `cls` toma el primer token | `Pooling: "cls"` | El primer token, normalizado |
| `TestPoolLastTokenPooling` | El modo `last_token` toma el último token real | `Pooling: "last_token"` | El último token, normalizado |
| `TestPoolUnknownPoolingFallsBackToLastToken` | Un modo desconocido cae a `last_token` en vez de devolver basura | `Pooling: "Last_Token"` | Igual que `last_token` |
| `TestPoolEmptyPoolingNameUsesLastToken` | Un modo vacío (catálogo sin `pooling`) también cae a `last_token` | `Pooling: ""` | Igual que `last_token` |
| `TestPoolTruncatesMatryoshkaAndRenormalizes` | El truncado Matryoshka recorta a `dims` y renormaliza | 4 dims, `dims: 2` | Vector de 2 componentes, norma 1 |
| `TestPoolKeepsFullVectorWhenDimsMatch` | Con `dims` igual al ancho del modelo no se recorta | 4 dims, `dims: 4` | Vector de 4 componentes |
| `TestPoolWithoutDimsDoesNotTruncate` | `dims: 0` significa "ancho nativo", no "vector vacío" | `dims: 0` | Vector de 4 componentes |
| `TestPoolZeroVectorStaysZeroWithoutNaN` | Un vector de pooling todo cero **no** se vuelve NaN | Todo ceros, los 3 modos | Ceros, sin NaN ni Inf |
| `TestPoolNormalizesToUnitLength` | Todos los modos devuelven norma 1 | Varios | Norma 1 |
| `TestEmbedderAccessors` | `Dim`, `Name`, `MaxTokens` y `Provider` devuelven lo que se les puso | `ORT` a mano | Los valores esperados |
| `TestDiscoverRuntimePrefersExplicitEnv` | `ARGOS_ORT_LIB` gana sobre todo lo demás | Env seteada | La ruta explícita |
| `TestDiscoverRuntimeFindsBundledCopy` | Sin env, gana la copia bundled bajo `<home>/runtime` | `home` temporal | La ruta bundled |
| `TestDiscoverRuntimeFallsBackToSystemPath` | Sin env y sin bundled, va a la del sistema | `home` vacío | `/usr/lib/libonnxruntime.so` |
| `TestDiscoverRuntimeIgnoresMissingHome` | Un `home` inexistente no rompe nada | `home` inexistente | La ruta del sistema |
| `TestDiscoverRuntimeReadsArgosHome` | `discoverRuntime` lee `ARGOS_HOME` | Env seteada | La ruta bundled |
| `TestEmbedQueryHonoursCancelledContext` | Un contexto cancelado corta la query antes del modelo | Contexto cancelado | `context.Canceled` |
| `TestEmbedPassagesHonoursCancelledContext` | Y lo mismo para los pasajes, en los dos modos | Contexto cancelado | `context.Canceled` |
| `TestEmbedPassagesWithoutTokenizerFails` | Sin tokenizer, un error y no un panic | `ORT` sin `tok` | Error de tokenización |
| `TestEmbedBatchWithoutTokenizerFails` | Y lo mismo en el camino batched | `ORT` sin `tok` | Error de tokenización |

### La capa del tope de la caché KV

`ort_kvcap_test.go` cubre el bug de `bugs.md`: la caché de tensores KV
guardaba un juego por cada tamaño de lote y no los soltaba hasta
`Close`. Ahora tiene un tope de 4 tamaños y desaloja el menos usado
recientemente.

Los tests no cargan nada: el embedder se arma a mano sin entradas de KV,
así que cada "juego" está vacío y no se crea ningún tensor.

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestKVCacheKeepsAtMostFourSizes` | La caché no crece más allá del tope | 8 tamaños distintos | Como mucho 4 tamaños; quedan los 4 más nuevos |
| `TestKVCacheKeepsTheSizeThatWasJustUsed` | El desalojo es por uso, no por inserción: el tamaño recién usado sobrevive | Se llenan 4, se vuelve al 1, se pide un 5º | El 1 sigue, el 2 (el más viejo) se va |
| `TestKVCacheReusesTheTensorsOfASize` | Pedir dos veces el mismo tamaño no arma un segundo juego | `kvFor(3)` dos veces | 1 tamaño en la caché |
| `TestKVEvictionDestroysTheFreedTensors` | Los tensores desalojados se **destruyen**, no se dejan vivos | Tensor falso con contador | 1 destrucción, el más viejo fuera del mapa |
| `TestKVEvictionNeverFreesTheBatchInFlight` | La expulsión nunca toca el lote en vuelo (destruirlo sería un segfault) | Tope de 2 con 2 tamaños | El tamaño nuevo sigue intacto |
| `TestKVDestroyAllFreesEveryTensorOnce` | `Close` destruye lo que queda, cada tensor una vez | 3 tensores falsos | 3 destrucciones |
| `TestKVTouchMovesTheSizeToTheEnd` | El uso de un tamaño lo manda al final del orden | `kvTouch([1 2 3], 1)` | `[2 3 1]` |

El tensor del runtime de ONNX es un valor de cgo que no se puede armar a
mano, así que los tres tests de destrucción usan un tensor falso que
cuenta las llamadas a `Destroy`. Esa es la costura que permite observar
el desalojo sin el runtime.

**El RED:** contra el código viejo (sin tope), `TestKVCacheKeepsAtMostFourSizes`
falla con `the KV cache holds 8 batch sizes, want at most 4` y
`TestKVCacheKeepsTheSizeThatWasJustUsed` falla con `batch 2 is still
cached, want it evicted`.

### La capa del rechazo (el ALTO del truncado)

`ort_truncation_test.go` cubre el bug de `bugs.md`: el embedder cortaba la
secuencia de tokens a `MaxTokens` **sin avisar**, así que dos pasajes que
sólo diferían después del corte llegaban al modelo como la misma secuencia y
salían con **el mismo vector bit a bit**.

Los tests del refusal usan el tokenizer BPE en memoria (la costura de
`ort_tokenizer_test.go`), así que corren **sin modelo**: el rechazo pasa
**antes** de la sesión.

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestEmbedPassagesRefusesToTruncate` | Un pasaje sobre el límite es un error, no un vector recortado | 6 palabras, `MaxTokens: 4` | Error con el índice del pasaje y los dos números (6 y 4) |
| `TestEmbedBatchRefusesToTruncate` | Lo mismo en el camino batched | 6 palabras, `MaxTokens: 4`, `BatchSize: 4` | Error con los dos números |
| `TestEmbedBatchNamesTheOffendingRow` | El error señala la fila que no entra, no la primera | 2 filas, la segunda con 6 palabras | Índice 1 |
| `TestEmbedQueryRefusesToTruncate` | La query sobre el límite también se rechaza | 6 palabras, `MaxTokens: 4` | Error con los dos números |

Con el modelo real (`ARGOS_TEST_MODEL_DIR`):

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestTwoPassagesThatDifferAfterTheCutDoNotShareTheVector` | **El ALTO**: dos pasajes de 1504 tokens que sólo difieren al final no pueden salir con el mismo vector | `e5-base`, `MaxTokens: 512` | Error de rechazo (antes: coseno **1.00000000**, bit a bit idéntico) |
| `TestPassagesThatDifferBeforeTheCutGetDifferentVectors` | El control: el modelo **sí** lee la cola, así que la igualdad anterior no era del modelo | 2 pasajes cortos distintos | Coseno **0.87913334**, bien debajo de 1 |

### La capa con tokenizer

`ort_tokenizer_test.go` arma un tokenizer BPE en memoria con un
vocabulario que el test controla. El modelo BPE no tiene `unk_token` ni
`byte_fallback`: **una palabra que no está en el vocabulario se pierde**, y
un texto hecho sólo de palabras desconocidas tokeniza a cero tokens.

Esa es la costura que hace observable el armado de la query sin cargar el
modelo: si el texto que llega al tokenizer tiene al menos una palabra
conocida, el embedder avanza al paso siguiente (que falla porque no hay
modelo); si no tiene ninguna, el embedder lo rechaza con
`embed: empty input`.

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestEmbedQueryUsesTheInstructionTemplate` | Con instrucción, el texto que llega al tokenizer es `"Instruct: <instr>\nQuery: <texto>"` | Vocabulario con sólo el template | Avanza más allá del tokenizer |
| `TestEmbedQueryInstructionOverridesTheQueryPrefix` | Y el prefijo de query **no** llega | Vocabulario con sólo el prefijo | `embed: empty input` |
| `TestEmbedQueryUsesThePrefixWithoutInstruction` | Sin instrucción, el prefijo sí llega | Vocabulario con el prefijo | Avanza más allá del tokenizer |
| `TestEmbedQueryWithoutPrefixAndWithoutInstruction` | Sin prefijo ni instrucción, llega el texto pelado | Vocabulario con el texto | Avanza más allá del tokenizer |
| `TestEmbedPassagesUseThePassagePrefix` | Los pasajes llevan el prefijo de passage | Vocabulario con el prefijo | Avanza más allá del tokenizer |
| `TestEmbedPassagesRejectAnEmptyPassage` | Un pasaje que tokeniza a nada es un error, no un vector cero | Texto desconocido | `embed: empty input` |
| `TestEmbedBatchRejectsAnEmptyPassage` | Lo mismo en el camino batched | Texto desconocido | `embed: empty input` |
| `TestEmbedBatchPrefixesEveryRow` | En el camino batched, **todas** las filas llevan el prefijo | Dos pasajes | Avanza más allá del tokenizer |
| `TestCountTokens` | `CountTokens` cuenta tokens, no palabras | `"query: chunking"` | 3 |
| `TestCountTokensIgnoresUnknownWords` | Las palabras desconocidas no cuentan | `"qqqq wwww"` | 0 |

Estos tests se saltan (`t.Skip`) si el runtime de ONNX ya está inicializado
en el proceso, porque en ese caso el embedder avanzaría hasta la sesión y
haría falta un modelo.

### La capa con modelo

Necesitan `ARGOS_TEST_MODEL_DIR` (o `ARGOS_MODEL_DIR` como fallback). Sin
ella **skipean**, no fallan.

| Test | Qué prueba | Skip sin modelo | Estado |
|---|---|---|---|
| `TestGoldenVectors` | Los vectores contra la referencia de Python | Sí | **Pasa** con el modelo |
| `TestBatchOneEqualsBatchN` | `batch=1` y `batch=N` dan el mismo vector | Sí | **Pasa**: coseno 1.000000 |
| `TestBatchOneEqualsBatchNChunked` | Lo mismo con lotes de 2, 3 y 4 | Sí | **Pasa** |
| `TestBatchPassagesReturnsOneVectorPerText` | Un vector por texto, en orden y normalizado | Sí | **Pasa** |
| `TestPrefixesAreApplied` | Los prefijos cambian el vector | Sí | **Pasa** |
| `TestQueryInstructionOverridesTheQueryPrefix` | La instrucción gana sobre el prefijo | Sí | **Pasa** |

Los dos que fallaban eran el bug, no tests rotos: detectaban que el
padding cambiaba el vector del pasaje. Ver el bug CRÍTICO **resuelto** en
`bugs.md`.

## La equivalencia `batch=1` vs `batch=N`

Es el test que más importa del módulo, y está en `ort_batch_test.go`
(commit `9957638`).

**Por qué importa:** `embedBatch` agrupa las filas por largo de token y
arma `input_ids`, `attention_mask` y `position_ids` por grupo, sin padding.
Si el reensamblado, la máscara o los offsets se rompen, el vector de un
pasaje cambia según cuántos otros comparten su lote. **Nada falla**: el
vector sigue siendo válido, sólo es otro punto del espacio, y la búsqueda
se degrada en silencio. Peor: un índice armado con batching no coincide con
el mismo índice armado de a uno.

**Lo que mide:** coseno, no igualdad exacta, porque los kernels int8
cuantizan distinto según la forma del input. El umbral es 0.999.

**Cómo correrlo:**

```bash
ARGOS_TEST_MODEL_DIR=$HOME/Services/argos/models/embeddings/qwen3-embed-0.6b \
ARGOS_ORT_LIB=$HOME/Services/argos/runtime/onnxruntime-linux-x64-1.31.0/lib/libonnxruntime.so \
  go test ./internal/embed/ -run 'TestBatch' -v
```

**Estado actual:** pasa, con coseno **1.000000** entre `batch=1` y
`batch=5` (antes: 0.882372).

**Ojo:** los cinco textos del test tienen largos distintos, así que cada
grupo de largos queda con una sola fila. Con dos textos del **mismo**
largo, el coseno entre `batch=1` y `batch=N` baja a 0.919: el export
calcula una sola escala de cuantización por forward pass, así que la
convivencia también contamination. Ver `bugs.md`.

## La capa pura de la agrupación

`ort_group_test.go` no carga nada: ejercita la agrupación por largo de
token y el reensamblado, que es la parte del arreglo que se puede testear
sin modelo.

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestGroupByLengthGroupsRowsByWidth` | Las filas del mismo largo caen en el mismo grupo | Largos 1, 5, 1, 12, 5 | Grupos `{0,2}`, `{1,4}`, `{3}` |
| `TestEmbedGroupedKeepsTheOrderOfTheInput` | Un lote de largos mezclados vuelve en el orden de la entrada, con el vector que tendría cada fila sola | Largos 1, 5, 1, 12, 5 | Vectores en orden, un forward pass por largo, nunca un lote de largos mezclados |
| `TestEmbedGroupedRejectsAWrongVectorCount` | Un grupo que devuelve la cantidad equivocada de vectores es un error, no un descolocamiento silencioso | 2 filas | Error |
| `TestEmbedGroupedPropagatesTheError` | Un forward pass que falla corta todo el lote | 5 filas | El error original |

## Qué NO está cubierto

- **El padding en sí.** No hay forma de testear el bug de padding sin el
  modelo, porque el bug vive en la cuantización dinámica del export. La
  agrupación lo evita por construcción (cada tensor es exacto), y el test
  con el modelo real (`TestBatchOneEqualsBatchN`) es el que lo cierra.
- **`attachProvider` con GPU de verdad.** `attachProvider` elige el
  execution provider según el hardware; en esta máquina hay una GPU
  Intel, así que un test del camino CUDA/ROCm dependería de la máquina.
  El camino de CPU sí se ejercita (los tests puros).
- **`AvailableProviders`**: llama a `initORT`, que inicializa el runtime
  global del proceso. Un test que lo llame dejaría el runtime
  inicializado para el resto de la corrida y rompería los tests puros que
  asumen que no lo está.
- **`NewORT` con un modelo real**: abrir la sesión, leer los
  `last_hidden_state`, calcular `modelDims`, el cache de la caché KV. Todo
  eso se ejercita a través de los tests con modelo, pero no de forma
  aislada: si `NewORT` fallara, los tests con modelo no podrían distinguir
  "el modelo no abre" de "el embedding está mal".
- **El truncado a `MaxTokens` en el camino batched**: sé que existe
  (`ort.go:375-377`) pero no lo afirmo en un test porque no encontré la
  forma de observarlo sin el modelo.
- **El error de `NewORT` cuando el modelo no tiene `last_hidden_state`**:
  el mensaje existe (`ort.go:150`) pero no hay fixture con un modelo
  roto.

---

## La tanda adversarial (2026-11-26)

### El stub ONNX y el tokenizer de prueba

La suite nueva **no** carga el modelo de 570 MB. Carga un export ONNX de 40 KB generado por
`testdata/generate_stub_embedder.py` y un tokenizer WordLevel de 80 líneas (`testdata/tokenizer.json`).
Ambos están commiteados, así que `go test` no necesita Python ni red.

El stub tiene una propiedad que permite afirmar **números exactos** en vez de "dos vectores parecidos":
la fila de salida del token `t` es `[t+1, t+2, ..., t+8]`, independiente de la posición. Con eso:

- el pooling por último token da una dirección función del último token;
- el vector normalizado es el mismo para el mismo texto, y distinto para textos distintos;
- el agrupamiento por largo se puede comprobar comparando el vector de una fila del lote con el
  vector de esa fila **sola**.

El vocabulario del tokenizer de prueba es `gato`, `perro`, `cafe`, `el` más los especiales `<s>`,
`</s>` y `<unk>` (ids 0, 1 y 2).

### `stub_test.go` — el camino real de ONNX

| Test | Qué afirma |
|---|---|
| `TestStubEmbedderAnswersOneVectorPerText` | Un vector por texto, con el número de componentes del modelo |
| `TestStubEmbedderPoolingModes` | `last_token`, `mean` y `cls` dan vectores distintos y cada uno es el que corresponde |
| `TestStubEmbedderTruncatesMatryoshka` | La dimensión `Dims` recorta el vector y lo renormaliza |
| `TestStubEmbedderRejectsAnEmptyText` | Un texto vacío es un error, no un vector de ceros |
| `TestStubEmbedderRefusesToTruncate` | Un texto que no entra en `MaxTokens` es un `TooLongError` con los tres números, no un truncado silencioso |
| `TestStubEmbedderRefusesATextOfOneMegabyte` | El texto enorme se rechaza sin colgar el proceso |
| `TestStubEmbedderAcceptsInvalidUTF8` | Los bytes inválidos se aceptan (comportamiento actual; ver `bugs.md`) |
| `TestStubEmbedderNormalizesTheBatchOptions` | `BatchSize` de 1 o menor cae al camino de a uno |
| `TestStubEmbedderUsesTheModelWidthWhenDimsIsZero` | `Dims: 0` toma la dimensión del modelo |
| `TestNewORTRejectsDimsAboveTheModel` | Una dimensión mayor que la del modelo es un error |
| `TestNewORTRejectsAModelWithoutLastHiddenState` | Un export sin `last_hidden_state` es un error (fixture `stub_embedder_nohidden.onnx`) |
| `TestNewORTReportsAMissingModelAndATokenizer` | Modelo y tokenizer que faltan dan error, no panic |
| `TestStubEmbedderCloseTwiceIsSafe` | Cerrar dos veces no falla |
| `TestStubEmbedderAfterCloseFails` | Un embedder cerrado no devuelve vectores (comportamiento actual; ver `bugs.md`) |
| `TestStubEmbedderEmptyBatchAnswersNothing` | Un lote vacío devuelve lista vacía, no error |
| `TestStubEmbedderBatchedEqualsSequential` | El lote da el mismo vector que el camino de a uno, texto por texto |
| `TestStubEmbedderConcurrentCallsAreSerialized` | Varias goroutines embeben a la vez y cada una recibe **su** vector (no uno compartido) |
| `TestStubEmbedderCloseWaitsForTheEmbedderLock` | `Close` espera al lock del módulo antes de liberar la sesión (arreglado en `dab88fa`) |
| `TestAvailableProvidersReportsKnownProviders` | El probe de providers responde con nombres conocidos y no falla sin GPU |

### `stub_provider_test.go` — provider, opciones y errores

| Test | Qué afirma |
|---|---|
| `TestAttachProviderOnCPUIsAlwaysCPU` | `Device: "cpu"` da `CPU` sin tocar el hardware |
| `TestAttachProviderNeverSilentlyRunsOnCPUWhenTheGPUIsAskedFor` | `Device: "gpu"` sin GPU es un error, no un fallback a CPU |
| `TestAttachProviderAutoAnswersAKnownProvider` | `Device: "auto"` responde con un provider conocido |
| `TestAttachProviderWithAnOutOfRangeGPUIndex` | Un índice de GPU fuera de rango no rompe la construcción |
| `TestTooLongErrorNamesThePositionOfTheOffendingInput` | El error de truncado dice **qué** input offender y cuál era el límite |
| `TestTooLongErrorWithoutALabelStillReads` | El error sin etiqueta sigue siendo legible |
| `TestEmbedQueryRefusesToTruncateWithTheLoneForm` | `EmbedQuery` con `MaxTokens` chico se niega a truncar |
| `TestEmbedQueryUsesThePrefixOfTheFamily` | El prefijo de query de la familia se aplica |
| `TestEmbedPassagesCarryThePassagePrefix` | El prefijo de passage se aplica a cada fila |
| `TestEmbedQueryHonoursACancelledContext` | Un contexto cancelado corta la llamada |
| `TestEmbedPassagesHonoursACancelledContextInBothModes` | Lo mismo en el camino de a uno y en el de lote |
| `TestCountTokensCountsTheWordsOfTheFixture` | `CountTokens` cuenta las palabras del tokenizer de prueba |
| `TestCountTokensOfAClosedEmbedderIsZero` | `CountTokens` de un embedder cerrado es 0 (comportamiento actual; ver `bugs.md`) |

### El orden de los archivos importa

`stub_provider_test.go` va **después** de `ort_tokenizer_test.go` y **antes** de `stub_test.go` a
propósito. `ort_tokenizer_test.go` exige que el runtime de ONNX **no** esté inicializado (prueba el
camino de error del arranque), y Go corre los tests de un paquete en el orden de sus archivos. Un
test de provider que inicializara el runtime antes de tiempo rompe los tests de arranque.

### Cobertura

```
antes de la tanda:   47.0 %
después:             86.7 %
```

Lo que sigue fuera: el modelo real (el padding y la cuantización dinámica del export), el camino de
GPU de verdad, y el truncado en el camino batched.

## `arena_test.go` (2026-11-26)

| Test | Qué fija |
|---|---|
| `TestTheStubEmbedderWorksWithAndWithoutTheCPUArena` | `ORTOptions.CPUArena` en `false` y en `true` llega a la sesión y el stub embebe igual: apagar el arena no rompe el modelo |
