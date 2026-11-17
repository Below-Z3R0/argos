# Bugs y refactors — internal/embed

Todos verificados contra el modelo real (`qwen3-embed-0.6b`, export ONNX de
ONNX Runtime 1.31) el 2026-11-17. Lo que no está verificado, está marcado
como tal.

## CRÍTICO — El padding cambia el vector del pasaje

**Dónde:** `internal/embed/ort.go:390-403` (`embedBatch`, armado de
`input_ids`, `attention_mask` y `position_ids`).

**Qué se rompe:** el mismo pasaje embebido con `BatchSize=1` y con
`BatchSize=N` produce vectores distintos. Con el modelo real, el coseno
entre ambos es **0.88 a 0.97**, no 1.0.

**Cómo se reproduce:**

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/embed
ARGOS_TEST_MODEL_DIR=$HOME/Services/argos/models/embeddings/qwen3-embed-0.6b \
ARGOS_ORT_LIB=$HOME/Services/argos/runtime/onnxruntime-linux-x64-1.31.0/lib/libonnxruntime.so \
  go test ./internal/embed/ -run TestBatchOneEqualsBatchN -v
```

Falla con `cosine 0.899753 between batch=1 and batch=5, want >= 0.999`.

**Lo que se verificó, paso a paso:**

| Corrida | Coseno |
|---|---|
| `batch=1` (sin padding) | 1.000000 (referencia) |
| `batch=2`, dos filas de **igual** largo | 1.000000 |
| `batch=2`, filas de **distinto** largo (padding) | 0.905 |
| Fila corta sola, pero con la fila larga al lado | 0.905 |
| Fila corta sola, tensor estirado al largo de la otra | 0.708 |

La segunda fila de la tabla es la clave: **batching sin padding es
bit-exacto**. El lote no es lo que rompe; el padding lo es.

Y el padding rompe incluso sin lote: estirar el tensor de la fila corta al
largo de la otra (0.708) cambia el vector de una fila que no comparte nada
con nadie. O sea: la corrupción no viene de que una fila "vea" a otra, sino
de que **estar en un tensor más ancho cambia el resultado de los tokens
reales**.

**Por qué pasa:** el export usa cuantización dinámica int8
(`DynamicQuantizeLinear` y `MatMulInteger` aparecen 112 y 196 veces en el
grafo). La escala de cuantización se calcula sobre el tensor, así que al
cambiar el ancho del tensor cambian las escalas y cambian los tokens
reales. Medido: con el mismo relleno pero distinto contenido, el resultado
también cambia (0.932 entre dos rellenos distintos), lo que confirma que
lo que pesa es el tensor completo y no el contenido del relleno.

**Impacto:** esto es el peor tipo de falla silenciosa.

- Un índice armado con `BatchSize > 1` **no coincide** con el mismo índice
  armado de a uno. Cambiar el `BatchSize` de la config reinicia la
  búsqueda.
- El vector de un pasaje depende de **qué otros pasajes comparten su
  lote**. Indexar los mismos documentos en dos corridas con distinto
  `BatchSize` produce dos bases distintas.
- Ningún error: el vector sigue siendo válido, sólo es otro punto del
  espacio. La búsqueda se degrada sin que nadie lo note.
- El golden test (`TestGoldenVectors`) **pasa**, porque el camino
  secuencial sí coincide con la referencia de Python. El problema está
  únicamente en el camino batched.

**Fix propuesto:** en `embedBatch`, no rellenar. Opciones, de la más segura
a la más rápida:

1. **Agrupar por largo de token** antes de lotear: cada lote tiene filas
   del mismo largo, no hay padding y el resultado es bit-exacto (verificado:
   1.000000). Cuesta una pasada de `sort` por lote.
2. **Rellenar con el contenido del último token real y `attention_mask=0`
   en el relleno**: no sirve, el ancho del tensor sigue cambiando las
   escalas (verificado: 0.937 con relleno de contenido real).
3. **Rellenar a la izquierda** para que el último token real quede al
   final: tampoco sirve sola (verificado: 0.933 a 0.949).

Mientras tanto, la alternativa inmediata es dejar `BatchSize` en 1 para
embeddings. El batching queda documentado como no equivalente hasta que se
resuelva.

**Test que lo cubre:** `TestBatchOneEqualsBatchN` y
`TestBatchOneEqualsBatchNChunked` (en `ort_batch_test.go`, ya commiteados
en `9957638`). Hoy **fallan** contra el modelo real: no es un test roto,
es el testdetectando el bug.

---

## ALTO — `DiscoverRuntime` ordena las versiones por texto

**Dónde:** `internal/embed/ort.go:92` (`DiscoverRuntime`, el `sort.Strings`
sobre el glob).

**Qué se rompe:** con varias versiones del runtime instaladas, se elige la
**última en orden alfabético**, no la más nueva. `sort.Strings` pone
`onnxruntime-1.9.0` después de `onnxruntime-1.31.0`, porque compara
carácter por carácter: `"3" < "9"`.

Verificado:

```
sorted: [.../onnxruntime-1.22.0/... .../onnxruntime-1.31.0/... .../onnxruntime-1.9.0/...]
picked: .../onnxruntime-1.9.0/...
```

**Cómo se reproduce:** instalar dos runtimes con versiones donde el orden
alfabético no coincida con el numérico y llamar a `DiscoverRuntime`.

**Impacto:** se arranca con un runtime viejo. Con el binding de Go
`onnxruntime_go v1.38.0` hace falta la API 31, y la 1.29 del sistema
falla con:

```
The requested API version [31] is not available, only API versions [1, 29]
```

Es decir: la máquina puede tener el runtime correcto instalado y Argos
elegir el equivocado, y el error que sale dice "API muy vieja" en vez de
"hay dos installs y elegí mal".

**Fix propuesto:** en `DiscoverRuntime`, parsear la versión del nombre del
directorio y comparar numéricamente por segmentos, no con `sort.Strings`.

**Test que lo cubre:** falta. Se puede probar sin modelo: `DiscoverRuntime`
con un `home` temporal que tenga dos versiones. Lo dejo pendiente porque
arreglar el bug y el test son el mismo cambio.

---

## ALTO — El runtime con la API vieja rompe el arranque, y el error no dice por qué

**Dónde:** `internal/embed/ort.go:65-77` (`initORT`).

**Qué se rompe:** `initORT` cachea el error con un `sync.Once`. Si la
primera llamada falla (el runtime del sistema es el 1.29 y la API que pide
el binding es la 31), **el error queda pegado para siempre** en el
proceso. No hay reintento.

**Cómo se reproduce:** correr cualquier cosa que abra un embedder en una
máquina donde `/usr/lib/libonnxruntime.so` sea más viejo que la API que
pide el binding, sin `ARGOS_ORT_LIB` ni un `$ARGOS_HOME/runtime` con una
versión compatible.

**Impacto:** el daemon no arranca con un error que dice "API version [31]
not available", que no dice "hay un runtime mejor en
`$ARGOS_HOME/runtime`, andá a usarlo". El `DiscoverRuntime` de arriba debería
haber elegido el bundled, pero si el glob no lo encuentra (por el bug
alfabético o porque no está instalado) el error es opaco.

**Fix propuesto:** dos cosas. (a) `initORT` no debería cachear el error:
si la inicialización falla, el próximo que llame debería reintentar.
(b) El mensaje de error debería decir qué versión se encontró y qué se
pidió.

---

## MEDIO — El `BatchSize` por defecto no está acotado

**Dónde:** `internal/embed/ort.go:185-187` (`NewORT`, el default de
`BatchSize`).

**Qué se rompe:** `BatchSize <= 0` se convierte en 1, lo cual está bien.
Pero `ORTOptions.BatchSize` no tiene un tope superior: un `BatchSize` de
512 con pasajes de 512 tokens son 512 × 512 × 1024 floats de estados
ocultos, más los tensores `present.*` que el export devuelve.

**Impacto:** con `BatchSize` alto y textos largos, la memoria se dispara
sin error. El comentario del `ort.go` dice que el spike decide si el
batching conviene; hoy el default de la config decide sin tope.

**Fix propuesto:** un tope configurable, o al menos un warning cuando
`BatchSize * MaxTokens` supere cierto tamaño de tensor.

---

## MEDIO — `CountTokens` no distingue un error de un texto vacío

**Dónde:** `internal/embed/ort.go:313-321` (`CountTokens`).

**Qué se rompe:** si el tokenizer falla, `CountTokens` devuelve 0, que es
exactamente lo que devuelve para un texto vacío.

**Impacto:** el indexador usa este número para trocear. Un error del
tokenizer se convierte en "este documento tiene 0 tokens" y el documento se
indexa como vacío, en silencio.

**Fix propuesto:** cambiar la firma para que devuelva `(int, error)`, o
devolver -1 en el error para que el indexador lo trate distinto de 0.

---

## MEDIO — `NewORT` no valida el modo de pooling contra el modelo

**Dónde:** `internal/embed/ort.go:106-108` (`NewORT`).

**Qué se rompe:** un `Pooling` desconocido no falla: `pool` cae a
`last_token`. Un typo en el catálogo (`"Last_Token"`, `"mean_pooling"`)
produce vectores silenciosamente distintos de los que el modelo pide.

**Impacto:** el mismo bug que el de los prefijos: nada falla, el vector
está mal. Lo cubrí con `TestPoolUnknownPoolingFallsBackToLastToken`, pero
el test fija el comportamiento actual, no lo desirable.

**Fix propuesto:** `NewORT` debería rechazar un `Pooling` que no sea uno de
`last_token`, `mean` o `cls`.

---

## BAJO — `Close` no destruye los tensores de la caché KV por lote

**Dónde:** `internal/embed/ort.go:210-218` (`Close`).

**Qué se rompe:** `Close` destruye los tensores de `kvTensors` y la sesión.
Como `kvFor` cachea por tamaño de lote, con varios `BatchSize` distintos
en el mismo proceso quedan varios juegos de tensores vivos. No es una fuga
grave (los tensores están vacíos, con largo de secuencia 0), pero se
pueden liberar.

**Impacto:** ninguno observable hoy. Queda anotado para cuando el modelo
cambie.

---

## BAJO — `Provider` no distingue "CPU pedido" de "CPU por fallback"

**Dónde:** `internal/embed/ort.go:220-221` (`Provider`).

**Qué se rompe:** `attachProvider` devuelve `"CPU"` tanto si el usuario
pidió CPU como si no había GPU o el provider falló. Los logs no distinguen
"corría en GPU y cayó a CPU" de "el usuario pidió CPU".

**Impacto:** diagnóstico. Cuando el daemon va lento y el log dice `CPU`,
no se sabe si se pidió o si cayó.

**Fix propuesto:** `Provider` podría devolver `"CPU (fallback de CUDA)"`.

---

## Resueltos

### El golden vector no encontraba el archivo de datos

- **Causa:** `TestGoldenVectors` lee `testdata/golden_vectors.json`, y el
  archivo estaba en otro directorio.
- **Comportamiento anterior:** el test no encontraba el golden vector.
- **Comportamiento nuevo:** el test pasa contra el modelo real (verificado
  el 2026-11-17: `--- PASS: TestGoldenVectors`).
- **Test que lo cubre:** `TestGoldenVectors`.

---

## Descartados

Estas cosas parecían bugs y no lo son. Quedan anotadas para que nadie las
vuelva a investigar.

### El prefijo de passage en el camino batched

`embedBatch` **sí** aplica `o.opts.Prefixes.Passage` (ort.go:370): lo
verifiqué con un tokenizer de prueba, la fila llega al tokenizer con el
prefijo puesto. `TestEmbedBatchPrefixesEveryRow` lo cubre.

### El prefijo de query cuando hay instrucción

La instrucción gana sobre el prefijo de query, y es lo que dice la
documentación. `TestQueryInstructionOverridesTheQueryPrefix` (modelo real) y
`TestEmbedQueryInstructionOverridesTheQueryPrefix` (puro) lo fijan.

### El vector cero con NaN

`pool` calcula la norma y sólo divide si es mayor que cero, así que un
vector de pooling todo cero se queda en cero y no se vuelve NaN. Está
cubierto por `TestPoolZeroVectorStaysZeroWithoutNaN`. Un NaN acá sería
silencioso: el coseno queda NaN y el resultado desaparece del ranking sin
error.
