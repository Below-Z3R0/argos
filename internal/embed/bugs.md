# Bugs y refactors — internal/embed

Todos verificados contra el modelo real (`qwen3-embed-0.6b`, export ONNX de
ONNX Runtime 1.31) el 2026-11-17. Lo que no está verificado, está marcado
como tal.

## CRÍTICO — La convivencia en el lote también cambia el vector (sin padding)

**Dónde:** `internal/embed/ort.go` (`embedBatch` → `runGroup`, el forward
pass por grupo de largos iguales).

**Qué se rompe:** aunque el lote **no** rellene, el vector de una fila
depende de las otras filas del mismo forward pass. El export calcula **una
sola escala de cuantización por forward pass** sobre el tensor completo,
así que agregar filas cambia la escala y cambia los tokens reales de
todas. Agrupar por largo evita el relleno, pero no la convivencia.

**Medido el 2026-11-19** contra `qwen3-embed-0.6b`, con filas del **mismo**
largo (cero padding en todo el lote):

| Corrida | Coseno vs la fila sola |
|---|---|
| `[A]` sola | 1.000000 (referencia) |
| `[A,A]` (la misma fila dos veces) | **1.000000** (idéntico bit a bit) |
| `[A,B,B]` contra `[A,B]` | **1.000000** (idéntico bit a bit) |
| `[B,A]` fila 1 contra `[A,B]` fila 0 | **1.000000** (idéntico bit a bit) |
| `[A,B]` (contenidos distintos, mismo largo) | **0.925** |

Las tres filas del medio son la prueba del mecanismo: duplicar una fila,
repetir una fila o cambiar el **orden** no cambia ni un bit, pero agregar
una fila **distinta** sí. Si el efecto fuera la atención, el orden y la
repetición importarían. Lo que se mueve es la escala global de
cuantización, que es función del conjunto de filas del forward pass.

**Impacto:** el mismo de antes, con un matiz importante. Un índice armado
con `BatchSize > 1` sigue sin coincidir con el mismo índice armado de a
uno **cuando dos pasajes comparten el largo de token**, que es el caso
común: los trozos cortados a `MaxTokens` miden todos lo mismo. Cada
pasaje contaminado queda a ~0.92 del vector que tendría solo.

**Fix propuesto:** para cerrarlo del todo hay que correr **un forward pass
por fila** (o re-exportar el modelo sin cuantización dinámica, que
re-exporta el problema al quantized kernel). Agrupar por largo hace el
tensor exacto, pero mientras dos filas compartan forward pass, se
contaminan.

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

### El padding cambia el vector del pasaje (CRÍTICO) — cerrado en el eje del padding

- **Causa:** `embedBatch` armaba un solo tensor con todas las filas
  rellenadas al largo de la más larga. El export cuantiza de forma
  dinámica (int8), así que la escala se calcula sobre el tensor completo:
  al cambiar el ancho cambiaban las escalas y cambiaban los tokens reales.
  Medido contra el modelo real: coseno **0.88 a 0.97** entre `batch=1` y
  `batch=N`, y **0.708** para una fila corta estirada al largo de otra.
- **Comportamiento anterior:** el vector de un pasaje dependía del largo
  de las otras filas del lote. Un índice armado con `BatchSize > 1` no
  coincidía con el mismo índice armado de a uno, sin ningún error.
- **Comportamiento nuevo:** `embedBatch` agrupa las filas por largo de
  token (`groupByLength`) y corre un forward pass por grupo, sin padding:
  cada tensor es exacto. Los vectores se reensamblan en el orden de
  entrada (`embedGrouped`).
- **Verificado el 2026-11-19** contra `qwen3-embed-0.6b`: `batch=1` vs
  `batch=5` da coseno **1.000000** (antes 0.882372). `TestGoldenVectors`
  sigue pasando.
- **Arreglado en:** `fix(embed): agrupar las filas por largo de token para
  que el lote no rellene` (rama `mod/embed-padding`). El diagnóstico
  original quedó en `733c8ce`.
- **Ojo con el número:** el coseno 1.000000 de `TestBatchOneEqualsBatchN`
  sale porque los cinco textos del test tienen **largos distintos** (12,
  22, 2, 31 y 16 tokens), así que cada grupo queda con una sola fila y
  cada forward pass lleva una fila. El mecanismo de fondo —la escala
  global de cuantización— sigue abierta: ver la sección de arriba.
- **Alcance real:** esto cierra el eje del *padding*. No cierra el de la
  *convivencia*: el export calcula una sola escala de cuantización por
  forward pass, así que dos filas que comparten forward pass se contaminan
  aunque no haya relleno. Ver la sección siguiente.
- **Test que lo cubre:** `TestBatchOneEqualsBatchN` y
  `TestBatchOneEqualsBatchNChunked` (con el modelo real) y
  `TestEmbedGroupedKeepsTheOrderOfTheInput` (puro, sin modelo).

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
