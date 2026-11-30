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

**Dónde:** `internal/embed/ort.go:424-442` (`embedBatch`) → `:468-493`
(`embedGrouped`) → `:494-558` (`runGroup`), el forward pass por grupo de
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
cambiaron (`internal/ingest/ingest.go:224-231`), la colección queda
mezclando vectores calculados con escalas de cuantización distintas: el
mismo texto puede tener dos vectores en la misma colección según cuándo se
indexó. Precondición: `resources.batch > 1`. Con el default
(`resources.batch = 1`, `internal/config/config.go:141`) `EmbedPassages`
cae al camino secuencial (`internal/embed/ort.go:395`), un pasaje por
forward pass, y no hay grupo que contamine.

**Fix propuesto:** para cerrarlo del todo hay que correr **un forward pass
por fila** (o re-exportar el modelo sin cuantización dinámica, que
re-exporta el problema al quantized kernel). Agrupar por largo hace el
tensor exacto, pero mientras dos filas compartan forward pass, se
contaminan.

---

## MEDIO — `CountTokens` cuenta el pasaje sin el prefijo, y el prefijo se come el presupuesto

**Dónde:** `internal/embed/ort.go:363-375` (`CountTokens`) contra
`:432` (`embedBatch` tokeniza `Prefixes.Passage + text`) y `:401`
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
`internal/embed/ort.go:102-104` (`initORT`).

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

**Dónde:** `internal/embed/ort.go:202-204` (`NewORT`, el default de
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

**Dónde:** `internal/embed/ort.go:363-375` (`CountTokens`).

**Qué se rompe:** si el tokenizer falla, `CountTokens` devuelve 0, que es
exactamente lo que devuelve para un texto vacío.

**Impacto:** el indexador usa este número para trocear. Un error del
tokenizer se convierte en "este documento tiene 0 tokens" y el documento se
indexa como vacío, en silencio.

**Fix propuesto:** cambiar la firma para que devuelva `(int, error)`, o
devolver -1 en el error para que el indexador lo trate distinto de 0.

---

## MEDIO — `NewORT` no valida el modo de pooling contra el modelo

**Dónde:** `internal/embed/ort.go:123-125` (el default de `Pooling`) y
`:653` (el `default` del `switch` en `pool`, donde cae un `Pooling`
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

> **Estado: ✅ CERRADO** en `bb1b5b1`. El catálogo declara **4096** para
> `qwen3-embed-0.6b` y `config.Validate` rechaza un `chunking.max_tokens` mayor.

**Dónde:** `internal/registry/catalog.yaml:21` (el valor) contra
`internal/embed/ort.go:316-340` (`encode`, que hoy rechaza en vez de
truncar).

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

**Fix aplicado:** el catálogo declara el máximo que el export soporta (4096
para `qwen3`, 512 para `e5-base`) y no el del paper. Además, `config.Validate`
compara `chunking.max_tokens` con `defaultEmbeddingMaxTokens` (la constante que
el test externo mantiene atada al `max_tokens` del modelo default) y rechaza
la config con un mensaje que dice los dos números:

```
chunking.max_tokens is 8192 but the default embedding model accepts at most 4096
```

El límite se chequea al cargar la config, no en el embedder: una config que
pide pasajes que el modelo no puede embeber no llega al indexado. Test:
`TestValidateRejectsChunkingAboveTheDefaultModelMaxTokens`
(`internal/config/catalog_bounds_test.go`). No se tocaron `bge-m3` ni
`embeddinggemma-300m`: no hay medición de su export en esta máquina.

**Sospecha (no verificada):** el mismo límite cuadrático debería
aparecer en `bge-m3` (8192) y en `embeddinggemma-300m` (2048), que
tienen el mismo tipo de export int8. No los probé: no están instalados
en esta máquina. Queda anotado para cuando se los instale.

## BAJO — `Provider` no distingue "CPU pedido" de "CPU por fallback"

**Dónde:** `internal/embed/ort.go:238-242` (`Provider`).

**Qué se rompe:** `attachProvider` devuelve `"CPU"` tanto si el usuario
pidió CPU como si no había GPU o el provider falló. Los logs no distinguen
"corría en GPU y cayó a CPU" de "el usuario pidió CPU".

**Impacto:** diagnóstico. Cuando el daemon va lento y el log dice `CPU`,
no se sabe si se pidió o si cayó.

**Fix propuesto:** `Provider` podría devolver `"CPU (fallback de CUDA)"`.

---


---

## Tanda adversarial (2026-11-26) — la suite nueva

Los tres hallazgos de abajo los fijaron tests que corren contra el stub ONNX de `testdata/`, no
contra el modelo de 570 MB. Los tests **afirman el comportamiento actual** y llevan el comentario
`// BUG:` con la inversión pendiente; ningún código de producción se tocó.

## ✅ ALTO — `Close` no tomaba el lock del módulo: destruía la sesión y los tensores KV debajo de un embedding en curso

> **Estado: ✅ ARREGLADO** en `dab88fa`. `Close` toma `o.mu` y espera a que el
> embedding en curso salga; el test se invirtió a
> `TestStubEmbedderCloseWaitsForTheEmbedderLock`.

**Dónde:** `internal/embed/ort.go:231-237` (`Close`).

```go
func (o *ORT) Close() error {
	kvDestroyAll(o.kvTensors)
	o.kvTensors = map[int][]ort.Value{}
	o.kvOrder = nil
	_ = o.tok.Close()
	return o.session.Destroy()
}
```

**Qué se rompe:** `Close` no toma `o.mu`, el lock que **cada** camino de embedding tiene. Un `Close`
que cae en medio de un `EmbedPassages` libera los tensores de la caché KV que la sesión está
leyendo y destruye la sesión con los pies de la llamada. El detector de carreras lo reporta y el
runtime puede tumbar el proceso.

**Impacto:** en el daemon, el `Close` llega cuando el proceso termina o cuando el modelo se
reconfigura. Si hay un embedding en curso, es una carrera sobre memoria nativa: no es un error
limpio, es un `SIGSEGV` sin traza útil. `internal/rerank` sí toma su lock en `Close`
(`rerank.go:198-216`); los dos módulos no hacen lo mismo.

**Test:** `TestStubEmbedderCloseWaitsForTheEmbedderLock`
(`internal/embed/stub_test.go`). El test toma `o.mu`, llama a `Close` en otra goroutine y exige
que `Close` **no** espere al lock: eso es lo que hace hoy. Cuando se arregle, invertir el test:
`Close` tiene que esperar al lock.

**Fix propuesto:** `Close` toma `o.mu` como el resto de los caminos, y después destruye.

---

## MEDIO — El embedder no tiene estado "cerrado": `CountTokens` contesta 0 para cualquier texto

**Dónde:** `internal/embed/ort.go:378-386` (`CountTokens`) y `:231-237` (`Close`).

**Qué se rompe:** después de un `Close`, `CountTokens` devuelve `0` para cualquier texto, y `0` es
justo lo que devuelve para un texto vacío. El indexador usa ese número para trocear: un error se
convierte en "este documento no tiene tokens" y el documento se indexa como vacío, en silencio. Es
la misma trampa que ya está documentada como "MEDIO — `CountTokens` no distingue un error de un
texto vacío", pero por el camino de la sesión cerrada: el error del tokenizer no es lo que se ve,
es el `0`.

Además, el error de `EmbedPassages` después de `Close` dice *"tokenizer is closed"*, que es un
detalle de la librería nativa: el mensaje no dice que el **embedder** está cerrado.

**Impacto:** diagnóstico. Un daemon que reindexa con el embedder ya cerrado indexa documentos vacíos
en vez de fallar.

**Test:** `TestStubEmbedderAfterCloseFails` y `TestCountTokensOfAClosedEmbedderIsZero`
(`internal/embed/stub_test.go`, `internal/embed/stub_provider_test.go`).

**Fix propuesto:** un flag `closed` en `ORT`; `CountTokens` no puede devolver un `int` y un error
al mismo tiempo, así que el arreglo completo es el de la entrada ya existente (cambiar la firma a
`(int, error)`).

---

## MEDIO — El UTF-8 inválido se reemplaza en silencio: dos textos distintos producen el mismo vector

**Dónde:** el camino de tokenización, `internal/embed/ort.go` (`encode`).

**Qué se rompe:** los bytes que no son UTF-8 válido se sustituyen por `<unk>` (o por el carácter de
reemplazo) sin ningún error. Dos secuencias de bytes distintas --una con los bytes inválidos y otra
con el carácter de reemplazo-- llegan al modelo como el mismo texto y reciben el **mismo vector**.

**Impacto:** con el mismo vector, dos PassagePoints distintos son indistinguibles para el
buscador. En un vault con PDF (donde los bytes inválidos son comunes) es una fuente de resultados
falsos que no se puede distinguir de un acierto.

**Test:** `TestStubEmbedderAcceptsInvalidUTF8` (`internal/embed/stub_test.go`). El test exige que el
embedder **acepte** los bytes inválidos y que el vector sea el del texto con `<unk>`. Cuando se
arregle, invertirlo: los bytes inválidos tienen que ser un error.

**Fix propuesto:** `EncodeWithOptionsErr` noAvisa del reemplazo; hay que validar el UTF-8 antes de
tokenizar (`utf8.Valid`) y devolver un error tipado.

## Resueltos

### La caché KV no tenía tope de tamaños de lote (BAJO)

- **Causa:** `kvFor` cacheaba un juego de tensores KV por cada tamaño de
  lote que se usaba, y **no los soltaba hasta `Close`**. El mapa crecía
  con la cantidad de tamaños distintos que tocaba la corrida, y esa
  memoria vive fuera del heap de Go (es memoria del runtime de ONNX), así
  que el guard de RAM no la veía.
- **Por qué importa:** un indexado de 6.700 archivos con `resources.batch`
  variable crea un juego por cada tamaño distinto. Con 114.000 chunks y
  lotes de 1 a 16 eso son decenas de MB que nadie liberaba.
- **Comportamiento anterior:** `kvTensors` guardaba un juego por tamaño
  para siempre. Medido el 2026-11-19 con `qwen3-embed-0.6b`: 2 juegos
  (batch=1 y batch=2) de **56 tensores** cada uno.
- **Comportamiento nuevo:** la caché tiene un tope de **4** tamaños y el
  que se desaloja es el **menos usado recientemente** (LRU), no el más
  viejo por inserción: un indexado que vuelve siempre al mismo tamaño no
  lo pierde por uno que se usó una vez. Los tensores desalojados se
  **destruyen** (no se sacan del mapa y se dejan vivos) y `Close` sigue
  destruyendo lo que queda.
- **Por qué 4:** los lotes reales son pocos (el de `resources.batch`, el 1
  del camino secuencial y los restos de cada tanda). Cuatro cubre el caso
  normal sin crecer sin control. Si un perfil usa más, el costo es
  reconstruir un tensor vacío, que es barato comparado con retener
  memoria que nadie ve.
- **La seguridad del lote en vuelo:** la expulsión ocurre **antes** de que
  el tamaño pedido entre en la caché, así que el juego de tensores que la
  sesión está por usar nunca es uno de los que se destruyen. Destruir un
  tensor en uso es un segfault.
- **Test que lo cubre:** `TestKVCacheKeepsAtMostFourSizes` (el que falla
  contra el código viejo: la caché veía 8 tamaños en vez de 4),
  `TestKVCacheKeepsTheSizeThatWasJustUsed` (el LRU),
  `TestKVCacheReusesTheTensorsOfASize`,
  `TestKVEvictionDestroysTheFreedTensors`,
  `TestKVEvictionNeverFreesTheBatchInFlight`,
  `TestKVDestroyAllFreesEveryTensorOnce` y `TestKVTouchMovesTheSizeToTheEnd`
  (los tres últimos con un tensor falso que cuenta las destrucciones:
  el tipo real del runtime es un valor de cgo que no se puede armar a
  mano). Todos corren sin modelo y sin runtime de ONNX.
- **Arreglado en:** `8cbb585 fix(embed): la caché KV tiene tope de tamaños
  de lote` (rama `mod/embed-kvcap`).

### Dos pasajes distintos que sólo difieren después del corte producen el mismo vector (ALTO)

- **Causa:** el embedder recortaba la secuencia de tokens a `MaxTokens` sin
  avisar (`ids = ids[:o.opts.MaxTokens]`, en `embedBatch` y en `embedOne`).
  Dos pasajes iguales hasta el token 512 y distintos después llegaban al
  modelo como la **misma** secuencia, así que el modelo devolvía el **mismo
  vector bit a bit**. El `tokens` del payload era el del chunk sin truncar,
  así que el índice además mentía sobre cuántos tokens representaba.
- **Comportamiento anterior:** `EmbedPassages` devolvía `err == nil` siempre.
  El indexador no tenía forma de saber que un chunk había perdido el 36 % de
  su contenido, y guardaba el vector como si fuera el del pasaje entero.
- **Comportamiento nuevo:** el embedder **rechaza** el pasaje. `encode`
  (`internal/embed/ort.go`) cuenta los tokens **con el prefijo puesto** (lo
  que de verdad va al modelo) y si superan `MaxTokens` devuelve un
  `*TooLongError` en vez de cortar. El error dice cuántos tokens tenía el
  pasaje, cuál era el límite y **qué pasaje del lote** era; el indexador
  (`internal/ingest`) le agrega el **archivo y el chunk**. El mensaje
  completo queda así:
  `a.md: chunk 0 (A): embed: passage 0 of the batch has 800 tokens, the model accepts at most 512`.
- **Por qué (a) y no (b):** el límite real del modelo **no viaja en la
  config**. El `MaxTokens` del embedder viene del catálogo
  (`m.Specs.MaxTokens`) y el del chunker de `chunking.max_tokens`, y nadie
  los cruza. Propagarlo al chunker tocaría `internal/chunk` **y** la
  config, y además no cerraría el agujero: `CountTokens` cuenta el pasaje
  **sin** el prefijo (el MEDIO de más abajo), así que un chunk que "entra"
  por el conteo puede no entrar por el del embedder. El recorte en el borde
  es el único punto donde los dos presupuestos se cruzan de verdad.
- **Verificado el 2026-11-22** contra `e5-base` (el modelo del catálogo con
  `max_tokens: 512`), con dos pasajes de 1504 tokens que sólo difieren en la
  última palabra:

  | Corrida | Coseno entre los dos vectores |
  |---|---|
  | Antes (recorte silencioso) | **1.00000000** (bit a bit idéntico) |
  | Después (el embedder rechaza) | error: `passage 0 of the batch has 1504 tokens, the model accepts at most 512` |

  El control (dos pasajes que difieren **antes** del corte) da **0.87913334**:
  el modelo sí lee la cola, así que la igualdad anterior no era una
  limitación del modelo sino del recorte.
- **Arreglado en:** `fix(embed): rechazar el pasaje que no entra en vez de
  truncarlo en silencio` (rama `mod/embed-trunc`). El diagnóstico original
  quedó en `4afbbc6`.
- **Test que lo cubre:** `TestTwoPassagesThatDifferAfterTheCutDoNotShareTheVector`
  (con el modelo real), `TestEmbedPassagesRefusesToTruncate`,
  `TestEmbedBatchRefusesToTruncate`, `TestEmbedBatchNamesTheOffendingRow` y
  `TestEmbedQueryRefusesToTruncate` (sin modelo), más
  `TestTheErrorNamesTheFileAndTheChunk` en `internal/ingest`.
- **Efecto colateral aceptado:** un `chunking.max_tokens` mayor que el
  `max_tokens` del modelo ahora **rompe el indexado** en vez de truncar en
  silencio. Con los defaults (`chunking.max_tokens: 800` y
  `qwen3-embed-0.6b`, cuyo catálogo decía 32768 entonces) no pasa; con `e5-base`
  (512) sí, y el error dice qué archivo y qué chunk. Es visible a
  propósito: el índice ya no afirma estar completo cuando no lo está.

### `DiscoverRuntime` elegía la versión del runtime por orden alfabético

- **Causa:** `DiscoverRuntime` ordenaba el glob con `sort.Strings` y
  tomaba el último. Con 1.29 y 1.31 daba igual, pero con 1.9 y 1.10
  elegía la vieja y el binario arrancaba con una biblioteca anterior a la
  que pide el binding (`onnxruntime_go v1.38.0` necesita la API 31).
- **Comportamiento nuevo:** el código vive ahora en
  `internal/runtime/ort.go:39-56` y compara **segmento numérico**
  (`versionOf` + `compareVersions`, `internal/runtime/ort.go:88-125`), no
  texto. `internal/embed/ort.go:114-116` delega en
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
(`internal/embed/ort.go:468-493`). Medido el 2026-11-19: con cuatro
textos de largos distintos, batched contra secuencial da coseno
**1.000000** en los cuatro; y con la entrada **invertida**, cada vector
sigue a su texto (coseno **1.000000** contra la posición que le
corresponde). El mecanismo de reacomodo es correcto.

### La caché KV filtra estado entre llamadas (no)

El mismo texto embebido tres veces seguidas en la misma sesión da
coseno **1.000000** entre la primera y la segunda, y **1.000000** entre
la segunda y la tercera. La caché `past_key_values` se alimenta con
tensores vacíos (`ort.go:341-362`) y no arrastra estado.

### La lista vacía rompe algo (no)

`EmbedPassages(ctx, []string{})` devuelve `vecs=0, err=<nil>`. Sin
división por cero ni índice fuera de rango en el camino batched.

### El `kvTensors` crece sin control (no, por ahora)

Después de 8 embeddings con 8 tamaños de grupo distintos, `kvTensors`
tiene **2** juegos alive (`batch=1` y `batch=3`), no 8. El mapa está
indexado por tamaño de lote, así que sólo se acumulan los tamaños que de
verdad se usaron.

**Actualizado el 2026-11-24:** la observación era cierta pero la conclusión
era incompleta. Que el mapa crezca con la cantidad de **tamaños usados**
sí es un problema cuando la corrida toca muchos: ahora la caché tiene un
tope de 4 tamaños y desaloja el menos usado recientemente. Ver el BAJO
resuelto más arriba.

### El modelo "se equivoca" al truncar (no es un error del modelo)

Cuando la secuencia pasa del límite, el corte es correcto y el modelo
responde bien: no es que el modelo ignore tokens, es que **nadie le
avisó al indexador**. Los dos pasajes que colapsan dan el mismo vector
porque recibieron **exactamente la misma entrada**, que es lo que
corresponde. El bug es el silencio y el descuadre de presupuestos, no el
modelo.

### El prefijo de passage en el camino batched

`embedBatch` **sí** aplica `o.opts.Prefixes.Passage` (ort.go:432): lo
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
