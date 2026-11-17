# Tests — `internal/rerank`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/rerank
go test ./internal/rerank/ -cover -count=1
```

| | |
|---|---|
| Cobertura antes | **14.3%** (solo `special_ids_test.go` y un test que skipeaba) |
| Cobertura después | **79.3%** |
| Tests | 4 preexistentes + 16 nuevos |
| Pasan | todos |
| Skipean | 3 (por diseño, explicados abajo) |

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
**dos columnas** de salida. Existe para exponer BUG-1: el módulo lee el
buffer de logits como `data[i*1]`, que con `[batch, 2]` se lleva el valor
equivocado. Generador: `testdata/generate_stub_model_2col.py`.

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
| `TestStubTwoColumnLogits` | Con un modelo de **dos columnas** de salida, cada fila tiene que llevar su propio logit. **Skipea** mientras BUG-1 esté abierto, con el detalle de la fila equivocada en el mensaje. Cuando se arregle `runBatch`, el mismo test pasa. |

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
| `TestStubTwoColumnLogits` | Es un bug abierto (BUG-1). El skip lleva el detalle de la fila equivocada. Cuando se arregle, el test pasa. |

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
