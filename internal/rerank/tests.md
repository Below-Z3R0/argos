# Tests — `internal/rerank`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/rerank
go test ./internal/rerank/ -cover -count=1
```

| | |
|---|---|
| Cobertura antes | **14.3%** (solo `special_ids_test.go` y un test que skipeaba) |
| Cobertura después | **79.3%** (tras la tanda MED/LOW) |
| Tests | 4 preexistentes + 16 nuevos (2026-11-17) |
| Tests de la tanda MED/LOW | +21 nuevos |
| Pasan | todos |
| Skipean | 2 (por diseño, explicados abajo) |

## La decisión del stub: el binario va commiteado

**El `.onnx` de 319 bytes está commiteado.** El script que lo genera también
(`testdata/generate_stub_model.py`), así que cualquiera puede regenerarlo y
comparar.

Las dos opciones eran:

| | commiteado | generado al vuelo |
|---|---|---|
| `go test` sin Python | funciona | falla |
| red | no hace falta | no hace falta |
| el binario puede divergir del script | sí, si alguien lo edita a mano | no |
| diff del repo | 319 bytes | 0 bytes |

Se commitea porque **el test tiene que correr en cualquier máquina y en CI
sin depender de que `python3` tenga el paquete `onnx`**. En esta máquina
`python3 -c "import onnx"` falla: el paquete no está instalado. Si el test
generara el modelo al vuelo, la mayoría de los entornos lo skipearían y el
camino real del módulo quedaría sin cubrir.

El riesgo de que el binario diverja del script está tapado por
`TestStubModelMatchesGenerator`, que regenera el modelo y compara los scores
contra el commiteado. Ese test **skipea sin el paquete `onnx`** (que es el
caso acá), así que la comparación byte a byte no se pudo hacer en esta
máquina: **queda pendiente** correrlo en un entorno con `onnx` instalado.

Con `onnx` 1.23.2 (venv temporal) se verificó que los dos scripts generan
modelos válidos: `onnx.checker.check_model` pasa y el stub de una columna
produce exactamente los logits que el test espera.

## El fixture del tokenizador

`testdata/tokenizer.json` (941 bytes) es un tokenizador WordLevel mínimo,
escrito a mano:

| token | id |
|---|---|
| `<s>` | 0 |
| `</s>` | 1 |
| `<unk>` | 2 |
| `gato` | 3 |
| `perro` | 4 |
| `cafe` | 5 |
| `el` | 6 |

El pre-tokenizer es `Whitespace`, o sea una palabra = un token. Las palabras
que no están en el vocabulario dan `<unk>`.

Sirve para dos cosas: `specialIDs` puede leer `<s>` y `</s>` de un archivo
real, y los tests pueden **calcular el logit esperado a mano** y compararlo
contra el que devuelve el modelo. Esa es la idea del fixture: el valor
esperado no viene de una constante copiada del output anterior, sale de la
aritmética de la plantilla de par.

## Los stubs

`testdata/stub_reranker.onnx` (319 bytes) es un cross-encoder determinista:
el logit de cada par es la **suma de los ids de token presentes**, con la
máscara aplicada. Dos pasajes distintos dan logits distintos; dos pasajes
idénticos dan el mismo logit.

| | |
|---|---|
| entradas | `input_ids` int64 `[batch, seq]`, `attention_mask` int64 `[batch, seq]` |
| salida | `logits` float32 `[batch, 1]` |
| generador | `testdata/generate_stub_model.py` |

`testdata/stub_reranker_2col.onnx` (374 bytes) es el mismo stub pero con
**dos columnas** de salida. Existe para exponer BUG-1: el módulo leía el
buffer de logits como `data[i*1]`, que con `[batch, 2]` se llevaba el valor
equivocado (la segunda columna de la fila anterior). Ahora `runBatch`
calcula el ancho real de la fila y lee `data[i*width]`.
Generador: `testdata/generate_stub_model_2col.py`.

## Qué prueba cada test

### `stub_test.go` — el camino real del módulo

Estos tests corren la sesión ONNX de verdad, con padding, máscara, sigmoid y
lotes. No tocan el modelo de 570 MB.

| Test | Qué prueba |
|---|---|
| `TestStubScoreMatchesPairTemplate` | El score de cada pasaje es **exactamente** el que sale de la aritmética de la plantilla `<s> q </s> </s> p </s>` sobre el vocabulario del fixture. Detecta un `[CLS]`/`[SEP]` mal puesto, una máscara rota o un sigmoid mal aplicado. |
| `TestStubRelevantPassageScoresHigher` | El pasaje que repite el término de la query puntúa más alto que los otros dos, y los tres scores están en `(0, 1)`. Es un chequeo de orden, no de semántica: el stub no entiende de gatos. |
| `TestStubIdenticalPassagesTie` | Dos pasajes idénticos empatan **exacto** (mismo float32) y dos pasajes distintos no. Detecta que algo se filtre entre filas del lote. |
| `TestStubEmptyPassageList` | Una lista vacía (nil y `[]string{}`) devuelve resultado vacío y **ningún error**. El módulo no debe abrir sesión para nada. |
| `TestStubSinglePassage` | Un pasaje devuelve un score, y es el esperado. |
| `TestStubBatchingIsConsistent` | Los mismos pasajes con `BatchSize: 8` y con `BatchSize: 1` dan **los mismos float32**. Es el chequeo de que el padding y la máscara no se filtran entre filas del lote. |
| `TestStubTopKOrdering` | Fija el contrato con el consumidor: `Score` devuelve un score por pasaje **en el orden de la entrada**, y el orden por score y el corte top-k los hace el caller (`internal/service/engine.go` con `sort.SliceStable` y `RerankDepth`). El test hace el sort y el corte a mano y verifica que salen los pasajes esperados. |
| `TestStubTruncatesPassageToWindow` | Con `PairTokens: 40` y un pasaje de 50 palabras, al modelo le llega el pasaje **truncado al presupuesto** (los tokens que cuentan son los del pasaje recortado, no el original). |
| `TestStubScoreContextCancelled` | Un contexto cancelado corta el lote y devuelve `context.Canceled`. |
| `TestStubProviderIsCPU` | `Provider()` devuelve `"CPU"` cuando se pidió CPU. |
| `TestStubAutoProviderIsKnown` | Con `Device: "auto"`, el provider es uno de los que el módulo sabe adjuntar. No se puede fijar cuál: depende de la GPU de la máquina. |
| `TestStubModelMatchesGenerator` | Regenera el stub con el script de Python y compara los scores con el binario commiteado. **Skipea** si `python3` no tiene el paquete `onnx`. |

### `qwen3_test.go` — la plantilla ChatML y la forma del tensor de salida

| Test | Qué prueba |
|---|---|
| `TestQwen3PairTemplate` | El par qwen3 arranca con el prompt ChatML exacto (system + instruct + query + `<Document>:`) y **termina** con el sufijo del assistant, token por token. El sufijo no se puede cortar: cortarlo cambia la cabeza de score. |
| `TestQwen3TruncatesDocumentNotSuffix` | Con `PairTokens: 96` y un documento de 200 palabras, el documento es lo que se recorta y el sufijo sigue intacto al final. |
| `TestQwen3ScoreIsDeterministic` | Dos corridas del mismo input dan los mismos scores y todos están en `[0, 1]`. |
| `TestStubTwoColumnLogits` | Con un modelo de **dos columnas** de salida, cada fila tiene que llevar su propio logit. |''')

t = t.replace(### `logits_test.go` — la forma del tensor de salida (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestLogitWidthOneColumn` | La forma `[batch, 1]` (la del catálogo) da un ancho de 1. |
| `TestLogitWidthTwoColumns` | La forma `[batch, 2]` da un ancho de 2: el ancho real, no el que se suponía. |
| `TestLogitWidthRejectsUnknownWidth` | Una fila de tres columnas no es una cabeza de score que el módulo sepa leer: error en vez de adivinar. |
| `TestLogitWidthRejectsShapeMismatch` | Cuando la forma que reportó el runtime no coincide con el buffer, error: el módulo no sabe qué fila es cuál. |
| `TestLogitWidthRejectsRaggedBuffer` | Un buffer que no es múltiplo del número de pares significa que falta una fila: error. |
| `TestLogitWidthRejectsEmptyBatch` | Un lote vacío no divide por cero: error. |

### `pair_budget_test.go` — el presupuesto de tokens del par (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestXlmrPairNeverExceedsTheWindow` | Con una query de 400 palabras y una ventana de 64 tokens, **el par no la excede**. Es la garantía de BUG-5. |
| `TestXlmrQueryIsTruncatedToLeaveRoomForThePassage` | Cuando la query no entra, **la query es la que se recorta** (no llega ni la mitad de la ventana) y el pasaje sigue llegando con tokens. |
| `TestXlmrShortQueryKeepsTheWholePassage` | Con una query corta, el pasaje entra entero: el recorte no toca lo que no hace falta. |
| `TestQwen3PairNeverExceedsTheWindow` | La misma garantía en la plantilla ChatML, donde la query vive dentro del prompt. |
| `TestQwen3KeepsTheSuffixWhenTheQueryIsTruncated` | Al recortar la query del prompt, **el sufijo del assistant sigue intacto**: cortarlo cambia la cabeza de score. |

### `defaults_test.go` — los defaults del módulo (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestApplyDefaultsUsesTheCatalogueWindow` | Sin opciones, la ventana es la del catálogo (8192) y `PairTokens` sigue a `MaxTokens`. **BUG-4.** |
| `TestApplyDefaultsKeepsAnExplicitPairBudget` | Un `PairTokens` explícito se respeta: el caller puede pedir un par más chico. |

### `catalog_window_test.go` — la ventana contra el catálogo real (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestDefaultWindowMatchesTheCatalog` | La constante `defaultWindow` es la que declara `internal/registry` para cada reranker. Si un modelo cambia su `max_tokens`, el test lo dice en vez de que el módulo trunque en silencio. |

### `library_test.go` — el runtime de ONNX (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestResolveLibraryPrefersTheBundledRuntime` | Sin ruta explícita, se usa la copia que Argos trae bajo su home, no la del sistema (que puede ser más vieja que el API que pide el binding). **BUG-3.** |
| `TestResolveLibraryKeepsTheExplicitPath` | Una ruta explícita siempre gana. |
| `TestResolveLibraryFallsBackToTheSystemPath` | Sin nada empaquetado, el último recurso es la del sistema. |
| `TestResolveLibraryHonorsTheEnvOverride` | `ARGOS_ORT_LIB` fija el runtime para quien pregunte. |

### `lifecycle_test.go` — la vida del tokenizer (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestNewReleasesTheTokenizerWhenTheSessionFails` | Un modelo que no abre **no deja el tokenizer vivo**: se libera exactamente una vez. **BUG-7.** |
| `TestNewKeepsTheTokenizerOfAWorkingModel` | El tokenizer de un modelo que sí abre queda en el reranker: la ruta de error no lo toca. |
| `TestCloseIsIdempotent` | `Close` dos veces libera el tokenizer **una sola vez**. **BUG-8.** |
| `TestCloseReportsTheErrorOfTheRelease` | El error de la liberación se devuelve, no se traga. |

### `special_ids_scan_test.go` — el escaneo del tokenizador (tanda MED/LOW)

| Test | Qué prueba |
|---|---|
| `TestSpecialIDsOnALargeTokenizer` | El escaneo encuentra los ids en un tokenizador con vocabulario grande, y gana el vocabulario sobre los added tokens. **BUG-6.** |
| `TestSpecialIDsDoesNotMaterializeTheVocabulary` | Un vocabulario 20 veces más grande **no** significa 20 veces más memoria: el escaneo no materializa el vocabulario. |

### `rerank_test.go` — preexistente, sin cambios

### `special_ids_test.go` — preexistente, sin cambios

| Test | Qué prueba |
|---|---|
| `TestSpecialIDsUnigram` | Vocabulario Unigram (lista): el id es el índice en la lista. |
| `TestSpecialIDsBPE` | Vocabulario BPE (mapa): el id es el valor. |
| `TestSpecialIDsAddedTokens` | Los markers declarados en `added_tokens` se leen aunque el vocabulario no los tenga. |
| `TestSpecialIDsMissingMarkers` | Un tokenizador sin `<s>` ni `</s>` da error. |

### `rerank_test.go` — preexistente, sin cambios

| Test | Qué prueba |
|---|---|
| `TestScoresRelevantHigher` | Corre el **modelo real** (bge-reranker-v2-m3) cuando `ARGOS_RERANKER_DIR` apunta a la instalación, y verifica que el pasaje relevante puntúa más alto. Es el test más barato para detectar una plantilla de par rota: con un `[CLS]`/`[SEP]` mal puesto el modelo igual corre, pero el orden deja de tener sentido. **Skipea** sin la variable de entorno. |

## Qué skipea y por qué

| Test | Razón del skip |
|---|---|
| `TestScoresRelevantHigher` | Requiere el modelo real de 570 MB instalado. Se corre con `ARGOS_RERANKER_DIR` apuntando al directorio del modelo. Es el único test que valida la **semántica** (que un gato puntúe más que un índice bursátil); todo lo demás es plumbing. |
| `TestStubModelMatchesGenerator` | Requiere `python3` con el paquete `onnx`, que no está instalado en esta máquina. |

Además, **todos** los tests que abren una sesión ONNX skipean si no se
encuentra un runtime usable. `ortLibrary()` busca, en orden:

1. `ARGOS_ORT_LIB`
2. `/usr/local/lib/libonnxruntime.so` (la imagen Docker)
3. `~/Services/argos/runtime/onnxruntime-linux-x64-*/lib/libonnxruntime.so`
4. `/usr/lib/libonnxruntime.so`

y se queda con el primero que **abre sesión**. El binding pide ORT API 31, así
que el runtime del sistema (1.29 en esta máquina) no sirve y el skip dice
exactamente por qué.

El runtime es un singleton por proceso: la resolución se cachea con un
`sync.Once` para que todos los tests usen la misma librería. Ver BUG-2.

## Qué falta

- **La semántica real.** Todo lo que no sea `TestScoresRelevantHigher` corre
  contra un stub que suma ids. El stub verifica el *plumbing* —plantilla,
  padding, máscara, sigmoid, orden, empates, lotes— pero no que el modelo
  rankee bien. Falta un test con el modelo real que mida el ordering sobre un
  corpus real (el `testdata/eval.yaml` de la raíz tiene los casos de
  evaluación).
- **La cobertura de GPU.** `attachProvider` queda en 55.6%: los caminos de
  CUDA, ROCM y OpenVINO dependen de la GPU de la máquina y de que el build de
  ORT traiga ese provider. En esta máquina hay una iGPU Intel, así que
  `Device: "auto"` cae a `"CPU"`. Con una máquina NVIDIA se podría fijar el
  resultado, pero el test no sería portable.
- **La comparación byte a byte del stub.** `TestStubModelMatchesGenerator` la
  haría, pero acá skipea por falta del paquete `onnx`. Con `onnx` instalado se
  puede agregar la comparación de sha256 entre el binario commiteado y el
  regenerado.
- **La semántica del presupuesto de tokens.** Los tests de `pair_budget_test.go`
  verifican que el par entre en la ventana y que el reparto sea el esperado,
  pero no miden **si el reparto es el bueno**. Eso solo se sabe con el modelo
  real: puntuar el mismo passage con la ventana de 384 y con la de 8192 y
  comparar el ordering.
- **El camino de error de `New` con un modelo que existe pero es inválido**
  (no un path inexistente, sino un archivo que no es un modelo ONNX). El error
  de ORT en ese caso no se verificó.
- **`internal/service`:** el corte top-k y el orden por score se ejercitan
  desde el módulo (`TestStubTopKOrdering` replica lo que hace el engine), pero
  el contrato real está en `internal/service/engine.go` y ese módulo no tiene
  tests de rerank. Verificarlo ahí requiere tocar `internal/service`, que
  está fuera del alcance de este encargo.

## Cobertura por función

```
rerank.go:55   New            73.0%
rerank.go:121  Close         100.0%
rerank.go:127  Provider      100.0%
rerank.go:130  Score          88.9%
rerank.go:159  buildPair      82.6%
rerank.go:209  buildQwenPair  80.8%
rerank.go:244  runBatch       85.7%
rerank.go:293  encode         85.7%
rerank.go:309  specialIDs     80.6%
rerank.go:376  attachProvider 55.6%
total                         79.3%
```

Lo que falta de cada una:

- `New` (73%): las ramas de error del runtime viejo y del modelo inválido.
- `Score` (88.9%): la rama de error de `buildPair` (tokenizador que falla
  durante el encode).
- `buildPair` (82.6%): la rama de `encode` que falla.
- `runBatch` (85.7%): la rama del tipo de salida inesperado
  (`errors.New("rerank: unexpected output type")`), que necesita un modelo que
  no emita float32.
- `specialIDs` (80.6%): el error de JSON roto y el de vocabulario ausente se
  cubrieron en `special_ids_test.go`; lo que falta es la rama de un `vocab`
  con una forma desconocida.
- `attachProvider` (55.6%): ver arriba, los caminos de GPU.

---

## La tanda adversarial (2026-11-26)

### `adversarial_test.go` — las entradas raras y la concurrencia

| Test | Qué afirma |
|---|---|
| `TestUnknownFormatFallsBackToTheXlmrTemplate` | Un `format` que no es `qwen3` toma la plantilla XLM-R sin error (comportamiento actual; ver `bugs.md`) |
| `TestQwen3WithAnEmptyInstructionUsesTheDefault` | La instrucción vacía usa la de por defecto |
| `TestQwen3WithAnInstructionKeepsIt` | La instrucción dada llega al prompt |
| `TestQwen3RejectsAWindowThatCannotHoldThePrompt` | Una ventana menor que el prompt es un error, no un prompt truncado |
| `TestXlmrRejectsAWindowThatCannotHoldTheSpecials` | La ventana tiene que guardar los tokens especiales |
| `TestWindowPrefersTheSmallerOfTheTwoBudgets` | La ventana es el menor de los dos presupuestos |
| `TestShorterQueryWithNothingToCut` | Una query que no se puede recortar se devuelve igual |
| `TestShorterQueryOfAQueryOfSpaces` | Una query de espacios no rompe el recorte |
| `TestShorterQueryCutsAtAWordBoundary` | El recorte cae en un límite de palabra, no en medio de una |
| `TestSpecialIDsRejectsAFileThatIsNotJSON` | Un tokenizer que no es JSON es un error |
| `TestSpecialIDsRejectsATopLevelArray` | Un array de primer nivel es un error |
| `TestSpecialIDsRejectsAModelWithoutAVocabulary` | Un modelo sin vocabulario es un error |
| `TestSpecialIDsRejectsAVocabularyThatIsNotAMapNorAList` | Un `vocab` que no es ni mapa ni lista es un error |
| `TestSpecialIDsRejectsAUnigramEntryThatIsNotAPair` | Una entrada de unigram que no es par es un error |
| `TestSpecialIDsRejectsAVocabularyIdThatIsNotANumber` | Un id que no es número es un error |
| `TestSpecialIDsSkipsNestedValuesInAUnigramEntry` | El escáner salta los valores anidados de una entrada |
| `TestSpecialIDsReadsTheMarkersOfTheAddedTokens` | Los marcadores de los `added_tokens` se leen cuando van **antes** de `model` |
| `TestSpecialIDsMissesTheMarkersWhenTheAddedTokensComeAfterTheModel` | Si van **después**, no se leen (comportamiento actual; ver `bugs.md`) |
| `TestNewRejectsATokenizerWithoutTheMarkers` | Un tokenizer sin los marcadores no abre el reranker |
| `TestScoreAfterCloseIsRefused` | Un `Score` después de `Close` es un error |
| `TestRunBatchOfAClosedRerankerIsRefused` | `runBatch` sin sesión es un error |
| `TestEncodeOfAClosedRerankerIsRefused` | `encode` sin tokenizer es un error |
| `TestCloseWaitsForTheEncoding` | `Close` espera a que termine la codificación antes de liberar el tokenizer (arreglado en `dab88fa`) |
| `TestConcurrentScoresDoNotMixTheirPairs` | Varias goroutines puntúan a la vez y cada una recibe **sus** scores |
| `TestAttachProviderOnCPUIsAlwaysCPU` | `Device: "cpu"` da `CPU` sin tocar el hardware |
| `TestAttachProviderAutoAnswersAKnownProvider` | `Device: "auto"` responde con un provider conocido |
| `TestAttachProviderWithAnOutOfRangeGPUIndex` | Un índice de GPU fuera de rango no rompe la construcción |
| `TestScoreWithAnEmptyDocument` | Un pasaje vacío no rompe el `Score` |
| `TestScoreWithAnEmptyQuery` | Una query vacía no rompe el `Score` |
| `TestScoreWithAWhitespaceOnlyDocument` | Un pasaje de espacios no rompe el `Score` |
| `TestScoreOfTheSamePassageTwiceTies` | El mismo pasaje dos veces da el mismo score |
| `TestScoreWithAHugeDocument` | Un pasaje enorme no cuelga el `Score` |
| `TestScoreOfAnEmptyBatchIsNotAnError` | Un lote de pasajes vacío no es un error |
| `TestScoreOfACancelledContextIsRefused` | Un contexto cancelado corta el `Score` |

### `adversarial_errors_test.go` — los errores de arranque y el tokenizer roto

| Test | Qué afirma |
|---|---|
| `TestNewReportsATokenizerThatDoesNotOpen` | Un tokenizer inexistente da el error crudo del `open` (comportamiento actual; ver `bugs.md`) |
| `TestEncodeReportsAFailureOfTheTokenizer` | Un tokenizer que falla al codificar se reporta como `tokenize: ...` |
| `TestScoreReportsAFailureOfTheTokenizer` | El error llega al `Score`, no sólo al `encode` |
| `TestNewWithThreadsAcceptsTheThreadCount` | La opción `Threads` llega a las opciones de la sesión |
| `TestNewWithAModelThatDoesNotExistIsAnError` | Un modelo inexistente es un error y el tokenizer se libera igual |
| `TestSpecialIDsReportsWhatIsWrongWithABrokenTokenizer` | Diez tokenizers rotos (JSON truncado, `vocab` inválido, id que no es número, …) dan un error que dice qué está mal y nunca un panic |
| `TestSpecialIDsAcceptsATokenizerWithoutTheMarkersInTheVocabulary` | Los marcadores se leen de los `added_tokens` aunque no estén en el `vocab` |
| `TestSpecialIDsIgnoresTheOtherSectionsOfTheTokenizer` | El normalizer, el pre-tokenizer, el post-processor y el decoder no confunden al escáner |
| `TestSpecialIDsReportsAMissingFile` | Un tokenizer que no está en disco es un error |

### `adversarial_faketok_test.go` — un tokenizer que falla a propósito

El `tokenizer` del módulo es una interfaz (`EncodeWithOptionsErr` y `Close`), así que los tests
pueden poner un fake en su lugar. Estos tests usan un tokenizer que **falla con una marca
concreta** en el texto, para poder alcanzar un punto de llamada por vez:

| Test | Qué afirma |
|---|---|
| `TestBuildQwenPairReportsAFailureOfTheSuffix` | El fallo al codificar la cola del prompt llega al caller |
| `TestBuildQwenPairReportsAFailureOfTheDocument` | Lo mismo con el documento del par |
| `TestBuildQwenPairReportsAFailureOfThePrompt` | Lo mismo con la cabeza del prompt |
| `TestShorterQueryReportsAFailureOfTheTokenizer` | El fallo llega al caller del recorte de la query |
| `TestNewReportsATokenizerThatCannotBeOpened` | El constructor dice `rerank: tokenizer:` cuando el tokenizer no abre |
| `TestTokenIDReadsTheIdsOfBothShapes` | El lector de ids acepta las dos formas de número |
| `TestScoreOfARerankerWithoutATokenizerIsRefused` | Un reranker sin tokenizer no puntúa |

### Cobertura

```
antes de la tanda:   79.3 %
después:             90.1 %
```

Lo que sigue fuera: el camino de GPU de verdad (CUDA, ROCm, OpenVINO), el error de `runBatch` cuando
el modelo no emite float32 (haría falta un export que emita otro tipo) y la rama de
`NewSessionOptions` que falla.

