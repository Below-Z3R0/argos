# Bugs y refactors — internal/embed

Todos verificados contra el modelo real (`qwen3-embed-0.6b`, export ONNX de
ONNX Runtime 1.31) el 2026-11-17. Lo que no está verificado, está marcado
como tal.

**Revisión 2026-11-19 (segunda ronda).** Diez `zz_probe*` temporales
corridos contra los dos modelos del catálogo (`qwen3-embed-0.6b` y
`e5-base`) con los valores que dan la config y el catálogo de verdad. Lo que
sobrevivió está abajo; los probes se borraron. Lo que los probes
descartaron está al final, en "Descartados".

**Nota sobre las líneas.** Las entradas heredadas de la ronda anterior
citan `internal/embed/ort.go` con números que ya no corresponden: el
código de `DiscoverRuntime` y del estado de ONNX Runtime se mudó a
`internal/runtime` (commits `fff4f07` y `720376b`). Los números de línea
de abajo están corregidos contra el archivo actual, y las dos entradas
**ALTO** que describían ese código movido se reconciliaron con lo que
queda vivo (ver "MEDIO — El error de arranque del runtime" y
"Resueltos").

## CRÍTICO — La convivencia en el lote también cambia el vector (sin padding)

**Dónde:** `internal/embed/ort.go:349-375` (`embedBatch`) → `:404-423`
(`embedGrouped`) → `:430-493` (`runGroup`), el forward pass por grupo de
largos iguales.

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

**Afinado el 2026-11-19.** La contaminación es **por grupo** (por forward
pass), no por lote: una fila de **otro** largo no contamina, porque cae en
otro grupo y corre en otro forward pass. Consecuencia práctica: la
contaminación es una función **determinista** del *conjunto* de pasajes del
mismo largo que comparten el grupo — no es ruido. Medido contra
`qwen3-embed-0.6b` con tres textos de 8 tokens cada uno:

| Comparación | Coseno |
|---|---|
| `[A]` sola vs `[A,B]` pos 0 | 0.951520 |
| `[A]` sola vs `[A,B,C]` pos 0 | 0.950620 |
| `[A,B]` pos 0 vs `[A,B,C]` pos 0 | 0.942296 |
| `[A,A]` pos 0 vs `[A]` sola | 1.000000 (bit a bit) |
| `[A,B]` pos 0 vs `[B,A]` pos 1 | 1.000000 (bit a bit) |
| `[A,B]` pos 0 vs `[A,B,X]` pos 0 (X de otro largo) | 1.000000 (bit a bit) |

El vector depende de **quién comparte grupo**, y nadie más. Duplicar una
fila o cambiar el orden no mueve la escala; una fila distinta del mismo
largo, sí.

**Impacto:** el mismo de antes, con un matiz importante. Un índice armado
con `BatchSize > 1` sigue sin coincidir con el mismo índice armado de a
uno **cuando dos pasajes comparten el largo de token**, que es el caso
común: los trozos cortados a `MaxTokens` miden todos lo mismo. Cada
pasaje contaminado queda a ~0.92 del vector que tendría solo.

**Impacto en el reindexado incremental (medido el 2026-11-19).** Esto no
es ruido: es una función determinista del grupo, y por lo tanto **un
índice reconstruido por partes no es igual al índice completo**. Medido
con `qwen3-embed-0.6b` y tres chunks del mismo largo:

| Corrida | Coseno contra el vector del grupo de 3 (índice completo) |
|---|---|
| El chunk solo (batch 1) | **0.950620** |
| El chunk con 1 compañero | **0.949249** |
| El chunk con 2 compañeros (la corrida completa) | 1.000000 (referencia) |

Y como el manifiesto **reutiliza** el vector viejo de los chunks que no
cambiaron (`internal/ingest/ingest.go:229-236`), la colección queda
mezclando vectores calculados con escalas de cuantización distintas: el
mismo texto puede tener dos vectores en la misma colección según cuándo se
indexó. Precondición: `resources.batch > 1`. Con el default
(`resources.batch = 1`, `internal/config/config.go:141`) `EmbedPassages`
cae al camino secuencial (`internal/embed/ort.go:305`), un pasaje por
forward pass, y no hay grupo que contamine.

**Fix propuesto:** para cerrarlo del todo hay que correr **un forward pass
por fila** (o re-exportar el modelo sin cuantización dinámica, que
re-exporta el problema al quantized kernel). Agrupar por largo hace el
tensor exacto, pero mientras dos filas compartan forward pass, se
contaminan.

---

## ALTO — Dos pasajes distintos que sólo difieren después del corte producen el mismo vector

**Dónde:** `internal/embed/ort.go:362-364` (el recorte en `embedBatch`) y
`:506-508` (el recorte en `embedOne`).

**Qué se rompe:** el recorte es `ids = ids[:o.opts.MaxTokens]`, un corte
**por token**, y no avisa. Si dos pasajes son iguales hasta el token 512 y
difieren después, el modelo ve exactamente la misma secuencia en los dos
casos y devuelve **el mismo vector bit a bit**. No es "parecido": es
idéntico. Para el indexador eso son dos puntos de Qdrant con el mismo
vector y el mismo contenido, que no se pueden distinguir en el ranking.

**Medido el 2026-11-19** contra `e5-base` con los valores de producción
(`MaxTokens = 512` del catálogo) y un chunk del tamaño que produce el
config por defecto (`chunking.max_tokens = 800`):

| Pasaje | Tokens alimentados | Tokens que el modelo conserva | Coseno entre los dos vectores |
|---|---|---|---|
| `chunk + " zulu"` | 800 | 512 | **1.00000000** (bit a bit idéntico) |
| `chunk + " yankee"` | 800 | 512 | **1.00000000** (bit a bit idéntico) |

Reproducido dos veces en la misma sesión (corridas independientes): las dos
dan coseno 1.00000000 y `fmt.Sprint(v1[0]) == fmt.Sprint(v2[0])` en true.
El control con un pasaje corto que entra entero da **0.94003471**, o sea
que no es que los dos textos sean equivalentes: es que la diferencia se
queda fuera del corte.

El primer token que difiere entre los dos pasajes está en la posición
**797**, y el corte es en la **512**: la diferencia entera cae del lado
truncado.

**Por qué importa más de lo que parece:** el módulo trunca sin avisar en
ningún lado. `EmbedPassages` devuelve `([][]float32, error)` y el error es
siempre `nil`. El indexador no tiene forma de saber que un chunk perdió
el 36 % de su contenido, y guarda el vector como si fuera el del pasaje
entero. Peor: el `tokens` que se guarda en el payload (`internal/ingest/ingest.go:265`)
es el del chunk sin truncar, así que el índice **miente** sobre cuántos
tokens representa cada vector.

**Detalle que cierra el círculo:** el `MaxTokens` que usa el embedder
viene del catálogo (`m.Specs.MaxTokens`, `cmd/argosctl/main.go:1437` y
`cmd/argosd/main.go:83`), que para `e5-base` dice **512**. El `MaxTokens`
del chunker viene de la config (`chunking.max_tokens`, default **800**,
`internal/config/config.go:135`). Los dos números no se cruzan en ningún
lado: `internal/config/config.go:247-253` valida `min_tokens` y `overlap`
contra `max_tokens`, pero **nadie compara `chunking.max_tokens` contra el
`max_tokens` del modelo**. Con el default de la config, `e5-base` trunca
**288 de 800 tokens (36 %)** de cada chunk largo, en silencio.

El valor del catálogo es el correcto: el export de `e5-base` **no puede**
tomar más de 512 tokens. Alimentado con 2048 tokens, el runtime falla con
`indices element out of data bounds, idx=514 must be within the inclusive
range [-514,513]` (las position embeddings del modelo tienen 512
entradas). O sea que el que está mal es el default del chunker para ese
modelo, no el catálogo: los dos budgets deberían cruzarse en algún lado.

Esto **no** le pasa al modelo por defecto (`qwen3-embed-0.6b`, cuyo
catálogo dice 32768 y el chunker 800: no hay recorte). Le pasa a
`e5-base` y a cualquier modelo cuyo `max_tokens` del catálogo sea menor
que el `chunking.max_tokens` de la config.

**Fix propuesto:** dos cosas, y la segunda es la importante. (a) El
embedder debería avisar cuando trunca, o el truncado debería quedar
registrado en el payload del punto (por ejemplo `tokens_truncados`), para
que el índice no afirme estar completo cuando no lo está. (b) El
indexador debería **rechazar o ajustar** el `chunking.max_tokens` cuando
supera el `max_tokens` del modelo: es la misma clase de bug que el del
`BatchSize` sin tope, pero acá la consecuencia es pérdida de contenido, no
memoria.

---

## MEDIO — `CountTokens` cuenta el pasaje sin el prefijo, y el prefijo se come el presupuesto

**Dónde:** `internal/embed/ort.go:291-299` (`CountTokens`) contra
`:357` (`embedBatch` tokeniza `Prefixes.Passage + text`) y `:329`
(`embedSequential`).

**Qué se rompe:** `CountTokens` cuenta el texto **pelado**, pero lo que
se le pasa al modelo es el texto **con el prefijo**. El chunker mide con
`CountTokens` (`cmd/argosctl/main.go:1451-1456`) y el embedder recorta
sobre la secuencia prefijada. La diferencia no es un detalle: es
exactamente el borde donde cae el recorte.

**Medido el 2026-11-19.** El desajuste no es una constante: depende de
cómo el tokenizer fusiona el prefijo con la primera palabra del pasaje.
Con un cuerpo largo y real (`"alpha beta gamma "` repetido 200 veces):

| Modelo | `CountTokens(pasaje)` | Tokens alimentados (con prefijo) | Delta |
|---|---|---|---|
| `qwen3-embed-0.6b` | 602 | 605 | **+3** |
| `e5-base` | 802 | 804 | **+2** |

Y en el borde exacto del presupuesto, con un cuerpo armado para que
`CountTokens` dé justo `MaxTokens`:

| Modelo | `CountTokens(pasaje)` | Alimentados | Tokens del **pasaje** que se pierden |
|---|---|---|---|
| `qwen3-embed-0.6b` | 511 (= `MaxTokens`) | 515 | **3** |
| `e5-base` | 510 | 512 | 0 (entra justo) |

Para `qwen3-embed-0.6b` el efecto es medible de punta a punta: un pasaje
cuyo `CountTokens` da exactamente `MaxTokens` (512) alimenta 515 tokens,
sobran 3 y **se pierden del pasaje**: los dos pasajes que sólo difieren
en la cola dan **coseno 1.00000000 y vector bit a bit idéntico**, porque
el primer token que difiere entre ellos cae en la posición **514**, ya
fuera del corte de 512. O sea: el chunker respetó el presupuesto al pie
de la letra y aun así el final del pasaje se perdió.

**Impacto:** el presupuesto del chunker es una promesa que el embedder no
puede cumplir cuando el texto está en el borde, porque los dos miden
distintas cosas. `CountTokens` es el número que el indexador usa para
decidir si el chunk entra (`cmd/argosctl/main.go:1451-1456`), y el
embedder recorta sobre otro. El margen de error es de 2 a 4 tokens, así
que es la versión chica del bug de arriba: no tira el 36 % del contenido,
pero come el final del pasaje justo cuando el chunker creía que entraba
entero.

**Fix propuesto:** `CountTokens` debería contar lo mismo que se va a
mandar al modelo (con el prefijo), o el embedder debería exponer un
`CountPassageTokens` que sume el costo del prefijo. Como el prefijo
depende del modelo y de si es query o passage, no puede ser una constante
en el chunker.

## MEDIO — El error de arranque del runtime no dice qué versión se encontró

**Dónde:** `internal/runtime/ort.go:82` (`InitORT`), alcanzable desde
`internal/embed/ort.go:63-65` (`initORT`).

**Qué se rompe (la mitad que queda):** la otra mitad de este bug —que el
error de inicialización quedara pegado para siempre en el proceso— **ya
está arreglada**: `InitORT` usa un mutex y un booleano, no un
`sync.Once`, y devuelve el error **sin** marcar el estado, así que el
siguiente que llama reintenta. El comentario del archivo lo dice
explícito: *"The lock is not a sync.Once on purpose: a failed
initialization must not freeze the error for the whole process"*. Y el
`DiscoverRuntime` que elegía la versión vieja por orden alfabético
también está arreglado (ver "Resueltos").

Lo que sigue abierto es el **mensaje**: `InitORT` devuelve el error crudo
del runtime. Si la inicialización falla, el daemon arranca con

```
The requested API version [31] is not available, only API versions [1, 29]
```

que no dice qué biblioteca se encontró, ni dónde se buscó, ni que puede
haber otra en `$ARGOS_HOME/runtime`. Con el `DiscoverRuntime` arreglado,
el caso que queda es el de una máquina con **una sola** runtime, la del
sistema, que es demasiado vieja.

**Fix propuesto:** envolver el error con la ruta de la biblioteca que se
intentó y con lo que había en `$ARGOS_HOME/runtime`, para que el mensaje
diga qué mirar.

---

## MEDIO — El `BatchSize` por defecto no está acotado

**Dónde:** `internal/embed/ort.go:163-165` (`NewORT`, el default de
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

**Dónde:** `internal/embed/ort.go:291-299` (`CountTokens`).

**Qué se rompe:** si el tokenizer falla, `CountTokens` devuelve 0, que es
exactamente lo que devuelve para un texto vacío.

**Impacto:** el indexador usa este número para trocear. Un error del
tokenizer se convierte en "este documento tiene 0 tokens" y el documento se
indexa como vacío, en silencio.

**Fix propuesto:** cambiar la firma para que devuelva `(int, error)`, o
devolver -1 en el error para que el indexador lo trate distinto de 0.

---

## MEDIO — `NewORT` no valida el modo de pooling contra el modelo

**Dónde:** `internal/embed/ort.go:84-86` (el default de `Pooling`) y
`:596` (el `default` del `switch` en `pool`, donde cae un `Pooling`
desconocido).

**Qué se rompe:** un `Pooling` desconocido no falla: `pool` cae a
`last_token`. Un typo en el catálogo (`"Last_Token"`, `"mean_pooling"`)
produce vectores silenciosamente distintos de los que el modelo pide.

**Impacto:** el mismo bug que el de los prefijos: nada falla, el vector
está mal. Lo cubrí con `TestPoolUnknownPoolingFallsBackToLastToken`, pero
el test fija el comportamiento actual, no lo desirable.

**Fix propuesto:** `NewORT` debería rechazar un `Pooling` que no sea uno de
`last_token`, `mean` o `cls`.

---

## MEDIO — El `max_tokens: 32768` del catálogo no lo aguanta el export de `qwen3`

**Dónde:** `internal/registry/catalog.yaml:21` (el valor) contra
`internal/embed/ort.go:362-364` y `:506-508` (el truncado que lo aplica).

**Qué se rompe:** el catálogo declara `max_tokens: 32768` para
`qwen3-embed-0.6b`, y ese número se pasa tal cual al embedder
(`cmd/argosctl/main.go:1437`, `cmd/argosd/main.go:83`). El export de ONNX
Runtime no lo aguanta: por arriba de ~4096 tokens, el nodo `Tile` que
reformatea la máscara de atención pide un tensor de más de 4 GiB y el
runtime lo rechaza.

**Medido el 2026-11-19** contra `qwen3-embed-0.6b`, un proceso por largo
(cada paso en su propio proceso, porque el fallo se lleva el proceso
entero y no debe tapar los demás):

| Tokens alimentados | Resultado |
|---|---|
| 515 | OK |
| 2051 | OK |
| 4099 | OK |
| 5120 | **no termina**: sigue corriendo a los 7 minutos, matado por el timeout |
| 6144 | ídem (muere por señal, sin error de ORT) |
| 8195 | **Error**: `Tile output tensor would require more than 4294967296 bytes` |

El `Tile` que falla es `/model/attn_mask_reformat/Tile`: la máscara de
atención es cuadrática en el largo de la secuencia, y a 8195 tokens el
tensor que pide pasa de 4 GiB. El tramo entre 4099 y 8195 tokens no es un
error limpio sino un cuelgue: la memoria que pide hace que el proceso se
pase el tiempo (esta máquina tiene 7 GB y el modelo ya ocupa 1,6 GB).

**Impacto:** con la config de fábrica no se llega (el chunker corta a 800
tokens), así que hoy **no rompe nada**. Pero el número del catálogo es
una promesa que el módulo no puede cumplir: si alguien sube
`chunking.max_tokens` por encima de ~4096 con este modelo, el indexado
falla con un error de ONNX Runtime que no menciona los tokens ni el
largo. Y el valor de `e5-base` (512) es el correcto, como se ve arriba:
el export de `e5-base` **falla** con 2048 tokens
(`indices element out of data bounds, idx=514 must be within the
inclusive range [-514,513]`), o sea que su límite real son 512 position
embeddings, no 2048.

**Fix propuesto:** `catalog.yaml` debería declarar el máximo que el
export realmente soporta (≈4096 para `qwen3`, 512 para `e5-base`) y no
el del paper. Como el export se puede re-exportar con el `Tile`
corregido, el número debería venir del propio modelo y no escrito a
mano. Mientras tanto, `NewORT` podría verificar el `MaxTokens` pedido
contra la capacidad declarada del modelo y fallar con un mensaje que
diga "este modelo admite N tokens, pediste M".

**Sospecha (no verificada):** el mismo límite cuadrático debería
aparecer en `bge-m3` (8192) y en `embeddinggemma-300m` (2048), que
tienen el mismo tipo de export int8. No los probé: no están instalados
en esta máquina. Queda anotado para cuando se los instale.

## BAJO — La caché KV mantiene un juego de tensores por cada tamaño de lote usado

**Dónde:** `internal/embed/ort.go:188-195` (`Close`) y `:269-287`
(`kvFor`).

**Qué se rompe:** `Close` **sí** destruye los tensores de `kvTensors` y la
sesión. Lo que no hay es un tope: `kvFor` cachea por tamaño de lote, así
que durante la vida del proceso queda un juego de tensores vivo por cada
tamaño de grupo que se usó. No es una fuga grave (los tensores están
vacíos, con largo de secuencia 0), pero se pueden liberar antes.

**Medido el 2026-11-19:** con `qwen3-embed-0.6b`, `kvTensors` tiene 2
juegos (batch=1 y batch=2) de **56 tensores** cada uno. Con `e5-base`, que
no exporta `past_key_values`, los juegos se crean **vacíos** (0 tensores
por grupo) pero el mapa igual crece.

**Impacto:** ninguno observable hoy. Queda anotado para cuando el modelo
cambie.

---

## BAJO — `Provider` no distingue "CPU pedido" de "CPU por fallback"

**Dónde:** `internal/embed/ort.go:199` (`Provider`).

**Qué se rompe:** `attachProvider` devuelve `"CPU"` tanto si el usuario
pidió CPU como si no había GPU o el provider falló. Los logs no distinguen
"corría en GPU y cayó a CPU" de "el usuario pidió CPU".

**Impacto:** diagnóstico. Cuando el daemon va lento y el log dice `CPU`,
no se sabe si se pidió o si cayó.

**Fix propuesto:** `Provider` podría devolver `"CPU (fallback de CUDA)"`.

---

## Resueltos

### `DiscoverRuntime` elegía la versión del runtime por orden alfabético

- **Causa:** `DiscoverRuntime` ordenaba el glob con `sort.Strings` y
  tomaba el último. Con 1.29 y 1.31 daba igual, pero con 1.9 y 1.10
  elegía la vieja y el binario arrancaba con una biblioteca anterior a la
  que pide el binding (`onnxruntime_go v1.38.0` necesita la API 31).
- **Comportamiento nuevo:** el código vive ahora en
  `internal/runtime/ort.go:39-56` y compara **segmento numérico**
  (`versionOf` + `compareVersions`, `internal/runtime/ort.go:88-125`), no
  texto. `internal/embed/ort.go:75-77` delega en
  `runtime.DiscoverRuntime`, que era el mismo código duplicado.
- **Verificado el 2026-11-19:** el test
  `TestDiscoverRuntimePicksTheNumericNewest`
  (`internal/runtime/ort_version_test.go:11`) arma un `$HOME` falso con
  1.9.0 y 1.10.0 y comprueba que gana la 1.10.0. `TestCompareVersions`
  cubre el comparador.
- **Arreglado en:** `720376b fix(runtime): elegir el runtime por version
  numerica, no alfabetica`.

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

### El reordenamiento de los vectores pierde el orden (no)

`embedGrouped` reacomoda los vectores al orden de entrada
(`internal/embed/ort.go:404-423`). Medido el 2026-11-19: con cuatro
textos de largos distintos, batched contra secuencial da coseno
**1.000000** en los cuatro; y con la entrada **invertida**, cada vector
sigue a su texto (coseno **1.000000** contra la posición que le
corresponde). El mecanismo de reacomodo es correcto.

### La caché KV filtra estado entre llamadas (no)

El mismo texto embebido tres veces seguidas en la misma sesión da
coseno **1.000000** entre la primera y la segunda, y **1.000000** entre
la segunda y la tercera. La caché `past_key_values` se alimenta con
tensores vacíos (`ort.go:269-287`) y no arrastra estado.

### La lista vacía rompe algo (no)

`EmbedPassages(ctx, []string{})` devuelve `vecs=0, err=<nil>`. Sin
división por cero ni índice fuera de rango en el camino batched.

### El `kvTensors` crece sin control (no, por ahora)

Después de 8 embeddings con 8 tamaños de grupo distintos, `kvTensors`
tiene **2** juegos alive (`batch=1` y `batch=3`), no 8. El mapa está
indexado por tamaño de lote, así que sólo se acumulan los tamaños que de
verdad se usaron. Queda anotado porque el `BAJO` de arriba (que `Close`
no los destruye) es el mismo mecanismo.

### El modelo "se equivoca" al truncar (no es un error del modelo)

Cuando la secuencia pasa del límite, el corte es correcto y el modelo
responde bien: no es que el modelo ignore tokens, es que **nadie le
avisó al indexador**. Los dos pasajes que colapsan dan el mismo vector
porque recibieron **exactamente la misma entrada**, que es lo que
corresponde. El bug es el silencio y el descuadre de presupuestos, no el
modelo.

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
