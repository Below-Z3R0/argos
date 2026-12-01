# internal/rerank

## Qué es y por qué existe

Cross-encoder que reordena los resultados de una búsqueda. Toma una query y
una lista de pasajes, arma un par por pasaje, lo pasa por un modelo ONNX de
secuencia-clasificación y devuelve **una probabilidad por pasaje, en el mismo
orden de la entrada**.

El módulo no ordena, no corta y no decide el top-k: eso es del consumidor
(`internal/service/engine.go`). Acá sólo se scorea.

Existe porque la búsqueda vectorialdense no puede distinguir dos pasajes que
se parecen mucho en significado pero no en forma. Un cross-encoder lee la
query y el pasaje **juntos**, así que puede volver a mirar lo que el primer
embedding aplastó.

Instalación: no hay nada que instalar — el módulo abre el modelo y el tokenizer
que ya están en `$ARGOS_HOME/models`, y usa el runtime de `$ARGOS_HOME/runtime`
o el del sistema; quien instala los modelos es `argosctl install` y quien
descarga el runtime es el compose o el paquete.

## Qué NO hace

- No ordena, no corta y no decide cuántos resultados entran al rerank: eso es
  del consumidor, `internal/service/engine.go` (el `RerankDepth` decide la
  profundidad, el `sort.SliceStable` ordena y el `K` final corta).
- No decide qué modelo se usa: eso es de `internal/registry` y del catálogo
  (`internal/registry/catalog.yaml`).
- No genera vectores densos: `internal/embed` es el módulo denso.
- No inicializa el entorno de ONNX Runtime: eso vive en `internal/runtime` y lo
  comparte con `internal/embed`. Los dos llaman a `runtime.InitORT` y a
  `runtime.DiscoverRuntime`, porque el entorno de ONNX Runtime acepta una sola
  inicialización por proceso y la biblioteca que gana es la del primero que
  abre una sesión.
- No comparte el **ciclo de vida de la sesión** con `internal/embed`: cada
  módulo abre y cierra la suya (el constructor de acá, el NewORT del
  embedder). La duplicación es real y está medida: el bloque de opciones de
  sesión, hilos y optimización
  de grafo es el mismo texto en los dos archivos (46 tokens idénticos), y el
  bloque de armado de tensores (`input_ids`, `attention_mask` y `Destroy`) se
  repite. `dupl` los marca como clones cruzados: `rerank.go:148-152` duplica
  `ort.go:188-192` (el bloque de hilos de la sesión) y `rerank.go:824-828`
  duplica `ort.go:257-261` (la selección de GPU). Unificarlo es la fase F2 del
  plan de refactor; hoy está duplicado y el error se paga una vez, no dos.
- No es el único que habla ONNX: `internal/embed` es el otro, y el módulo no
  lo importa (importarlo sería un ciclo, porque `internal/embed` importa a
  `internal/rerank` en su test de inicialización).
- No persiste scores ni los cachea: el consumidor los guarda en el ranking.

## Features

### Qué export soporta

- **Entrada:** el `Options.Format` que elige la plantilla del par: `""` o `xlmr` para el encoder
  bidireccional, `qwen3` para el prompt ChatML. `Options.Instruction` es la tarea del reranker y
  solo se usa en `qwen3`.
- **Salida:** la forma del par que se arma: una lista de ids de token. Con `qwen3` el prompt
  entero es texto plano; con XLM-R el par es `<s> query </s> </s> passage </s>`.
- **Errores:** ninguno por la elección de formato. La diferencia no es cosmética: el export
  seq-cls de Qwen3-Reranker recibe el prompt entero y su cabeza de score ya está plegada, así que
  **cortar la cola del prompt cambia la cabeza y el score**. Por eso `buildQwenPair` nunca trunca
  el sufijo.

| Formato | Plantilla del par | Modelos del catálogo |
|---|---|---|
| `""` o `xlmr` | `<s> query </s> </s> passage </s>` | `bge-reranker-v2-m3-int8` |
| `qwen3` | ChatML: system + instruct + query + document + cola de assistant | `qwen3-reranker-0.6b` |

El formato se elige con `Options.Format` y llega desde el campo
rerank_format del catálogo de modelos (`internal/registry/catalog.yaml`).

La diferencia entre los dos no es cosmética. El export XLM-R de BGE es un
encoder bidireccional que clasifica el par completo: la plantilla es fija y el
modelo aprende la relación query-pasaje. El export seq-cls de Qwen3-Reranker
recibe el prompt entero como texto plano y su cabeza de score ya está
plegada, así que **cortar la cola del prompt cambia la cabeza y el score**.
Por eso `buildQwenPair` nunca trunca el sufijo.

### Defaults

- **Entrada:** el `Options` que el llamador arma: `ModelPath`, `TokenizerPath`, `LibraryPath`,
  `Device`, `GPUIndex`, `MaxTokens`, `Threads`, `BatchSize`, `PairTokens`, `Format` e
  `Instruction`.
- **Salida:** el `Options` completada con los defaults: `MaxTokens` 8192, `PairTokens` igual a
  `MaxTokens`, `BatchSize` 8 y el proveedor de ejecución elegido (GPU discreta, luego integrada,
  luego CPU).
- **Errores:** ninguno de los defaults: son rellenos, no validaciones. El único default que puede
  fallar es el proveedor de ejecución, y no falla: cae a CPU.

| Opción | Default | Por qué |
|---|---|---|
| `MaxTokens` | 8192 | la ventana del modelo: es lo que declara el catálogo para los rerankers |
| `PairTokens` | `MaxTokens` | tokens por par; 0 usa `MaxTokens` |
| `BatchSize` | 8 | pares por forward pass |
| `Device` | `auto` | GPU discreta, luego integrada, luego CPU |

`PairTokens` es el valor que manda: `buildPair` calcula
`window = min(PairTokens, MaxTokens)` y reparte ese presupuesto entre query y
pasaje. El catálogo declara 8192 tokens de contexto para los rerankers, así que
**los 384 por defecto estaban trimming el pasaje**: con el chunking por
default (800 tokens por chunk) se perdía más de la mitad de cada chunk antes
de puntuarlo. Ver `bugs.md`, BUG-4.

El presupuesto se reparte así:

- la query nunca toma más de la mitad de la ventana, así que una query
  desmedida no deja al pasaje sin nada que puntuar;
- el pasaje se recorta al resto;
- **el par completo nunca excede la ventana**, que es lo que rompía el modelo
  (las position embeddings están dimensionadas para 8192). Ver `bugs.md`,
  BUG-5.

### El camino de `Score`

- **Entrada:** la query y la lista de pasajes a puntuar, más el `context.Context` de la llamada.
  `Score` no muta ninguna entrada y los pares se arman todos antes del primer forward pass.
- **Salida:** un `[]float32` con **un score por pasaje**, en el mismo orden: la probabilidad de
  que el pasaje sea relevante para la query (el logit del modelo pasa por `sigmoid`).
- **Errores:** el error del contexto si se cancela la llamada (se comprueba antes de cada lote);
  `rerank: the reranker is closed` si se puntúa después de `Close`; `rerank: tokenize: <error>`
  si el tokenizer falla; `rerank: run: <error>` si el forward pass falla; y los errores de
  ventana: `rerank: the window of N tokens is too small for a pair` y `rerank: the qwen3 prompt
  does not fit the window of N tokens`.

1. **Armar el par** (`buildPair` o `buildQwenPair`). Cada par es una lista de
   ids de token. El presupuesto de la ventana se reparte entre la query y el
   pasaje: la query nunca pasa de la mitad, el pasaje se recorta al resto, y
   el par completo nunca excede la ventana del modelo.
2. **Correr el lote** (`runBatch`). Se hace padding a la fila más larga del
   lote: `input_ids` con ceros y `attention_mask` con ceros en el padding.
3. **Convertir a probabilidad**. `sigmoid(logit)` sobre el tensor `logits`,
   que el modelo emite con forma `[batch, 1]` (o `[batch, 2]`; el módulo lee
   la primera columna de cada fila).

El padding usa el id 0 como relleno y la máscara lo anula. El stub ONNX de
test suma los ids presentes multiplicados por la máscara, así que reproduce
este camino sin el modelo de 570 MB.

### Lectura del tokenizer

- **Entrada:** el path del archivo `tokenizer.json` del reranker.
- **Salida:** los ids de `<s>` y `</s>`, que son los tokens especiales con que se arma el par.
- **Errores:** `rerank: tokenizer does not declare <s> and </s> (found <v>/<v>)` si el tokenizer no
  declara los dos markers; `rerank: parse tokenizer: <error>` si el archivo no es JSON válido o no
  es un objeto; `rerank: tokenizer has no vocabulary` si el `model` no trae `vocab`; y los errores
  de E/S si el archivo no se puede abrir o leer.

Un tokenizador se acepta si declara `<s>` y `</s>` en `added_tokens` o en
`model.vocab`, en cualquiera de las dos formas: `vocab` como lista Unigram
(`[["<s>", 0.0], ...]`, el id es el índice) o como tabla BPE
(`{"<s>": 0, ...}`, el id es el valor). Cuando están en los dos lados, **gana
el vocabulario**.

El tokenizador se **escanea**, no se parsea entero: el archivo del reranker
tiene 16 MB y 250002 entradas en el vocabulario, y materializarlo costaba
135 MiB de asignaciones por carga. El escaneo se detiene en cuanto encuentra
los dos markers. Ver `bugs.md`, BUG-6.

### Requisitos de runtime

- **Entrada:** el `Options.LibraryPath` (opcional) y las rutas del modelo y del tokenizer.
- **Salida:** un `*Reranker` con la sesión ONNX abierta, el tokenizer cargado y el proveedor de
  ejecución resuelto: `CUDA`, `ROCM`, `OpenVINO` o `CPU`.
- **Errores:** `rerank: onnxruntime <lib>: <error>` si la biblioteca no se puede inicializar (es el
  caso típico de un runtime del sistema más viejo que la API que pide el binding);
  `rerank: tokenizer: <error>` si el tokenizer no se puede abrir; `rerank: open session: <error>`
  si el modelo no se puede abrir; y los errores del tokenizer al leer los ids especiales.

El binding `github.com/yalue/onnxruntime_go` v1.38.0 pide **API 31**, o sea
ONNX Runtime 1.31 o superior. El paquete del sistema puede ser más viejo y
entonces `New` falla con:

```
The requested API version [31] is not available, only API versions [1, 29]
```

El runtime que usa Argos se resuelve con `internal/runtime.DiscoverRuntime`:
primero `ARGOS_ORT_LIB`, después la copia que está bajo `<home>/runtime`, y al
final `/usr/lib/libonnxruntime.so`. `internal/rerank` usa el mismo helper
(una ruta explícita en `LibraryPath` siempre gana), así que el default del
módulo y el de `internal/embed` son el mismo.

## Cómo lo consume otro módulo

```go
type Options struct {
    ModelPath     string
    TokenizerPath string
    LibraryPath   string // ruta a libonnxruntime.so
    Device        string // auto | cpu | gpu
    GPUIndex      int
    MaxTokens     int
    Threads       int
    BatchSize     int    // pares por forward pass
    PairTokens    int    // tokens máximos por par; 0 usa MaxTokens
    Format        string // ""/xlmr o qwen3
    Instruction   string // instrucción de rerank para qwen3
}

func New(opts Options) (*Reranker, error)
func (r *Reranker) Score(ctx context.Context, query string, passages []string) ([]float32, error)
func (r *Reranker) Provider() string
func (r *Reranker) Close() error
```

- `New` es lo único que toca disco y GPU: lee el tokenizador, busca los ids de
  `<s>` y `</s>`, inicializa ONNX Runtime y abre la sesión. Si la sesión
  falla, el tokenizador se libera igual (su memoria es nativa).
- `Score` es lo único que corre inferencia: tokeniza, arma los pares, los
  pasa por el modelo en lotes de `BatchSize` y aplica un sigmoid a cada logit
  para convertirlo en probabilidad. Devuelve **un score por pasaje, en el
  orden de la entrada**.
- `Provider` informa el execution provider en uso.
- `Close` libera la sesión y el tokenizador. Es idempotente: la segunda
  llamada no hace nada y devuelve `nil`.
- `EncodeWithOptionsErr` es el método del tokenizer de Rust que el módulo usa
  para tokenizar; está detrás de la interfaz `tokenizer`, que existe para que
  los tests puedan sustituirla y comprobar que se libera una sola vez.

El contrato con el resto del proyecto es **la interfaz, no la implementación**.
`internal/service` no importa `internal/rerank`: define su propia interfaz y
el `cmd` inyecta la implementación.

```go
// internal/service/engine.go
type Reranker interface {
    Score(ctx context.Context, query string, passages []string) ([]float32, error)
    Provider() string
}
```

Cambiar la lógica interna de este módulo no rompe ningún otro módulo,
siempre que se respeten `Score` y `Provider`.

El consumidor hace el resto (`internal/service/engine.go`):

```go
scores, serr := rr.Score(ctx, req.Query, passages)
if serr == nil && len(scores) == depth {
    for i := 0; i < depth; i++ {
        results[i].Score = float64(scores[i])
    }
    sort.SliceStable(results[:depth], func(i, j int) bool {
        return results[i].Score > results[j].Score
    })
}
```

Ahí están el orden por score y el corte: `RerankDepth` decide cuántos
resultados entran al rerank, `sort.SliceStable` los ordena y el `K` final
corta. El módulo devuelve los scores en el orden de entrada, sin tocar.

### Errores

| Situación | Error |
|---|---|
| tokenizer inexistente | `open <ruta>: no such file or directory` (de `os.ReadFile`, sin prefijo) |
| tokenizer sin `<s>` / `</s>` | `rerank: tokenizer does not declare <s> and </s> (found false/false)` |
| tokenizer con JSON roto | `rerank: parse tokenizer: <detalle>` |
| tokenizer sin vocabulario | `rerank: tokenizer has no vocabulary` |
| modelo inexistente | `rerank: open session: Error creating C session from file: ...` |
| runtime viejo o ausente | `rerank: onnxruntime <ruta>: Platform-specific initialization failed: ...` |
| ventana demasiado chica | `rerank: the window of N tokens is too small for a pair` |
| `Score` después de `Close` | `rerank: the reranker is closed` |
| logits con una forma que no se sabe leer | `rerank: unsupported logits width N: the model must emit one or two columns` |
| contexto cancelado | el `ctx.Err()` crudo, sin prefijo |

`Close` se puede llamar más de una vez: la segunda no hace nada y devuelve
`nil`. Un `Score` posterior devuelve un error, no usa una sesión liberada.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `rerank.go` | 844 | Todo el módulo: la sesión ONNX, el armado del par según el formato, el lote con padding, la lectura de los ids especiales del tokenizer y la elección del execution provider. | `Options`, `Reranker`, `New`, `Score`, `Provider`, `Close` | `internal/config`, `internal/resources`, `internal/runtime` |

### Bloques de `rerank.go`

| Bloque | Qué resuelve |
|---|---|
| `Options` / `applyDefaults` | La configuración del módulo y los defaults que la completan (`defaultWindow`, `BatchSize` 8). |
| `tokenizer` / `openTokenizer` | La interfaz del tokenizer de Rust y el punto de injectable para que los tests usen un doble. |
| `New` | Abre el tokenizer, lee los ids de `<s>` y `</s>`, inicializa ONNX Runtime y arma la sesión. Libera el tokenizer si la sesión falla. |
| `resolveLibrary` | Elige la biblioteca de ONNX Runtime: la ruta explícita gana, si no la descubre `internal/runtime`. |
| `Close` | Libera sesión y tokenizer, y es idempotente. |
| `Score` | El camino completo: armar los pares, correrlos por lotes y devolver un score por pasaje. |
| `window` | El presupuesto de tokens por par: el menor entre `PairTokens` y `MaxTokens`. |
| `buildPair` | La plantilla `<s> q </s> </s> p </s>` con el presupuesto repartido entre query y pasaje. |
| `buildQwenPair` | La plantilla ChatML de Qwen3, donde la cola del assistant nunca se corta. |
| `shorterQuery` | Recorta la query por límites de palabra hasta que el prompt entre en la ventana. |
| `runBatch` | Un forward pass con padding a la fila más larga y el sigmoid sobre el logit. |
| `logitWidth` | Cuántas columnas tiene el tensor de logits, validado contra la forma que reportó el runtime. |
| `encode` | Tokeniza un texto con el tokenizer del módulo. |
| `specialIDs` y sus ayudantes | Leen los ids de `<s>` y `</s>` escaneando el JSON sin materializar el vocabulario. |
| `attachProvider` | Traduce `Device` y `GPUIndex` a un execution provider, con la misma política que el embedder. |

## Decisiones

### Dos plantillas y un solo módulo

- **Por qué:** los dos rerankers del catálogo tienen contratos distintos: el
  export XLM-R de BGE clasifica el par completo con una plantilla fija, y el
  export seq-cls de Qwen3-Reranker lee un prompt entero cuya cabeza de score
  ya está plegada. Un módulo que forzara una de las dos plantillas sobre el
  otro modelo daría scores sin sentido.
- **Alternativa descartada:** un módulo por familia de export. Se descartó
  porque el resto del camino (sesión, lote, padding, sigmoid) es idéntico y
  separarlo duplicaría ese camino una vez más.
- **Costo:** el módulo tiene una rama por formato dentro de `buildPair`, y el
  `Format` es una cadena que el catálogo tiene que acertar.

### El par nunca excede la ventana del modelo

- **Por qué:** las position embeddings del export están dimensionadas para la
  ventana del catálogo (8192). Una secuencia más larga sale del rango y el
  modelo se rompe.
- **Alternativa descartada:** truncar el par a un tamaño que el modelo
  aguantara. Se descartó porque rompe el modelo en vez de degradar.
- **Costo:** un par largo pierde Tokens: el pasaje se recorta al resto de la
  ventana. Es el comportamiento correcto, pero significa que un chunk de 800
  tokens entra completo sólo si la query es corta.

### La cola del prompt de Qwen3 no se corta nunca

- **Por qué:** la cabeza de score está plegada sobre el prompt entero. Cortar
  la cola cambia el score del mismo par, sin avisar.
- **Alternativa descartada:** recortar la cola como a los otros tokens. Se
  descartó porque hace que el score dependa de un detalle del prompt.
- **Costo:** el prompt completo (prefijo + query + documento + sufijo) tiene
  que entrar en la ventana; cuando no entra, la query es la que se recorta,
  por límite de palabra.

### El tokenizer se escanea, no se parsea

- **Por qué:** el archivo tiene 16 MB y 250002 entradas. Materializarlo
  costaba 320 ms y 135 MiB de asignaciones por carga, en un camino que corre
  cada vez que se abre un modelo.
- **Alternativa descartada:** parsear el JSON entero con `encoding/json`. Se
  descartó por el costo de memoria.
- **Costo:** hay dos formatos de vocabulario (Unigram y BPE) y dos lugares
  posibles (`added_tokens` y `model.vocab`), así que el escaneo tiene cuatro
  combinaciones que cubrir.

### El módulo no implementa la interfaz del consumidor

- **Por qué:** `internal/service` define su propia interfaz `Reranker` y el
  `cmd` inyecta la implementación. Así el servicio no depende de este módulo
  y el módulo se puede cambiar sin romper a nadie.
- **Alternativa descartada:** que `internal/service` importe `internal/rerank`
  para usar el tipo concreto. Se descartó porque acopla el servicio al
  módulo de inferencia.
- **Costo:** hay dos tipos con el mismo nombre en dos paquetes, y el que
  importa el `cmd` tiene que ser explícito sobre cuál usa.

### El contrato es la interfaz, no la implementación

- **Por qué:** el módulo se puede reescribir por dentro (ONNX Runtime,
  batching, tokenización) mientras `Score` y `Provider` sigan igual.
- **Alternativa descartada:** exponer structs y funciones sueltas. Se
  descartó porque no hay estado que compartir: el módulo entero es una
  sesión.
- **Costo:** una función más (`Provider`) que no scorea, y que existe para que
  el consumidor pueda informar de dónde salían los scores.
