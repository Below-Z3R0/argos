# `internal/rerank`

Cross-encoder que reordena los resultados de una búsqueda. Toma una query y
una lista de pasajes, arma un par por pasaje, lo pasa por un modelo ONNX de
secuencia-clasificación y devuelve **una probabilidad por pasaje, en el mismo
orden de la entrada**.

El módulo no ordena, no corta y no decide el top-k: eso es del consumidor
(`internal/service/engine.go`). Acá solo se scorea.

## Qué export soporta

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

## API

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

`New` es lo único que toca disco y GPU: lee el tokenizador, busca los ids de
`<s>` y `</s>`, inicializa ONNX Runtime y abre la sesión.

`Score` es lo único que corre inferencia: tokeniza, arma los pares, los
pasa por el modelo en lotes de `BatchSize` y aplica un sigmoid a cada logit
para convertirlo en probabilidad.

## Defaults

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

## El camino de `Score`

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

## Requisitos de runtime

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
módulo y el de `internal/embed` son el mismo. El módulo **no** importa
`internal/embed`: `internal/embed` importa a `internal/rerank` en su test de
inicialización y sería un ciclo. Ver `bugs.md`, BUG-3.

## Contrato con el resto del proyecto

El módulo no lo importa nadie dentro de `internal/`. Solo lo usan
`cmd/argosctl/main.go` y `cmd/argosd/main.go`, que lo construyen y lo pasan
como `service.Reranker`.

```go
// internal/service/engine.go
type Reranker interface {
    Score(ctx context.Context, query string, passages []string) ([]float32, error)
    Provider() string
}
```

El contrato es **la interfaz, no la implementación**. `internal/service` no
importa `internal/rerank`: define su propia interfaz y el `cmd` inyecta la
implementación. Cambiar la lógica interna de este módulo no rompe ningún otro
módulo, siempre que se respeten `Score` y `Provider`.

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

## Errores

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

Un tokenizador se acepta si declara `<s>` y `</s>` en `added_tokens` o en
`model.vocab`, en cualquiera de las dos formas: `vocab` como lista Unigram
(`[["<s>", 0.0], ...]`, el id es el índice) o como tabla BPE
(`{"<s>": 0, ...}`, el id es el valor). Cuando están en los dos lados, **gana
el vocabulario**.

El tokenizador se **escanea**, no se parsea entero: el archivo del reranker
tiene 16 MB y 250002 entradas en el vocabulario, y materializarlo costaba
135 MiB de asignaciones por carga. El escaneo se detiene en cuanto encuentra
los dos markers. Ver `bugs.md`, BUG-6.

## Tests

`tests.md` tiene el detalle. La línea de comando:

```bash
go test ./internal/rerank/ -cover -count=1
```

Los tests del camino real corren contra el stub ONNX de `testdata/`, no contra
el modelo de 570 MB. El stub está commiteado (319 bytes) y el script que lo
genera también, así que el fixture es reproducible.
