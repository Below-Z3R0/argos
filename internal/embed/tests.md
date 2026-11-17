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

Con el modelo, la cobertura sube a **75.4 %** (y la corrida **falla**, pero
por el bug de padding: ver más abajo).

## Las tres capas

| Capa | Archivo | Qué necesita | Cuándo corre |
|---|---|---|---|
| Puro | `ort_pure_test.go` | Nada | Siempre |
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
| `TestBatchOneEqualsBatchN` | `batch=1` y `batch=N` dan el mismo vector | Sí | **Falla**: coseno 0.88-0.97, se pide ≥ 0.999 |
| `TestBatchOneEqualsBatchNChunked` | Lo mismo con lotes de 2, 3 y 4 | Sí | **Falla**, por la misma razón |
| `TestBatchPassagesReturnsOneVectorPerText` | Un vector por texto, en orden y normalizado | Sí | **Pasa** |
| `TestPrefixesAreApplied` | Los prefijos cambian el vector | Sí | **Pasa** |
| `TestQueryInstructionOverridesTheQueryPrefix` | La instrucción gana sobre el prefijo | Sí | **Pasa** |

**Los dos que fallan no son tests rotos: son el bug.** Ver el bug CRÍTICO
en `bugs.md`: con este export, el padding cambia el vector del pasaje. El
test lo detectó. Los números que saqué investigando:

- `batch=2` con dos filas del **mismo** largo: coseno **1.000000**
- `batch=2` con filas de **distinto** largo: coseno **0.905**

O sea, el lote funciona; el padding no.

## La equivalencia `batch=1` vs `batch=N`

Es el test que más importa del módulo, y está en `ort_batch_test.go`
(commit `9957638`, ya commiteado; no lo toqué).

**Por qué importa:** el lote rellena a la derecha y arma `attention_mask` y
`position_ids` por fila (`ort.go:390-403`), y el pooling toma sólo los
tokens reales (`ort.go:450`). Si el padding, la máscara o los offsets se
rompen, el vector de un pasaje cambia según cuántos otros comparten su
lote. **Nada falla**: el vector sigue siendo válido, sólo es otro punto
del espacio, y la búsqueda se degrada en silencio. Peor: un índice armado
con batching no coincide con el mismo índice armado de a uno.

**Lo que mide:** coseno, no igualdad exacta, porque los kernels int8
cuantizan distinto según la forma del input. El umbral es 0.999.

**Cómo correrlo:**

```bash
ARGOS_TEST_MODEL_DIR=$HOME/Services/argos/models/embeddings/qwen3-embed-0.6b \
ARGOS_ORT_LIB=$HOME/Services/argos/runtime/onnxruntime-linux-x64-1.31.0/lib/libonnxruntime.so \
  go test ./internal/embed/ -run 'TestBatch' -v
```

**Estado actual:** falla. Ver `bugs.md`.

## Qué NO está cubierto

- **El padding en sí.** No hay forma de testear el bug de padding sin el
  modelo, porque el bug vive en la cuantización dinámica del export. Está
  documentado con los números medidos, no con un test.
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
