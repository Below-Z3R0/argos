# Bugs y refactors — `internal/rerank`

Encontrados leyendo el código y verificados con el stub ONNX de `testdata/` o
con el modelo real instalado. Cada uno dice **por qué importa**: un bug sin
impacto explicado no es un bug.

Fecha de verificación: 2026-11-17. Entorno: ORT 1.31, Go 1.27.3, modelo real
`bge-reranker-v2-m3-int8` instalado en
`~/Services/argos/models/rerankers/bge-reranker-v2-m3-int8/`.

---

## BUG-1 — `runBatch` lee el buffer de logits como si tuviera una sola columna

**Estado:** ✅ **arreglado** — `fix(rerank): los logits se leen por fila, no como una
columna`. `runBatch` calcula el ancho de la fila (`logitWidth`) y toma
`data[i*width]`: el primer elemento de la fila del par `i`. Antes leía
`data[i*1]`, que con un tensor `[batch, 2]` daba la **segunda columna de la fila
anterior**. Cubierto por `TestStubTwoColumnLogits` (que ya no skipea: skipeaba
mientras el bug estaba abierto) y por `TestLogitWidth*` en `logits_test.go`.

**Severidad:** MEDIUM
**Archivo:** `internal/rerank/rerank.go:288`

```go
out[i] = float32(1 / (1 + math.Exp(-float64(data[i*1]))))
```

`data` es el buffer plano del tensor `logits`. La forma real que emite el
modelo del catálogo (`bge-reranker-v2-m3-int8`) es `[batch_size, 1]`, así que
`data[i*1]` coincide con `data[i]` y el resultado era correcto **por suerte**,
no por construcción.

El bug aparecía en cuanto el tensor tenía más de una columna por fila: la
expresión `i*1` no multiplicaba por el ancho de la fila, así que con `[batch, 2]`
leía `data[0]` para la fila 0 y `data[1]` para la fila 1, que es la **segunda
columna de la fila 0**.

**Verificado** con `testdata/stub_reranker_2col.onnx` (374 bytes, generado por
`testdata/generate_stub_model_2col.py`), que emite `[batch, 2]` duplicando la
suma de la fila. Antes del arreglo (test en rojo):

```
passage "cafe":  score 0.99999386, want 0.99999917
passage "perro": score 0.99999917, want 0.99999774
```

La fila 1 se llevaba el valor de la columna 2 de la fila 0 y la fila 2 el de la
columna 1 de la fila 1. **Los scores quedaban corridos una fila**: el resultado
era un rerank con la fila equivocada, sin error ni warning.

**Por qué importa:** hoy no disparaba porque los dos modelos del catálogo
exportan `[batch, 1]`. Pero la sesión se abre con
`ort.NewDynamicAdvancedSession(..., []string{"logits"}, ...)`, que no valida
la forma, y el chequeo `if len(data) < rows` (línea 283) solo verificaba que
hubiera suficientes valores, no que la forma fuera la correcta. Cualquier export
futuro con cabeza de dos clases —el caso normal de un clasificador
yes/no— entraba por la puerta y rerankeaba con valores corrida.

**Arreglo:** `runBatch` ahora calcula el ancho real de la fila con
`logitWidth(logits.GetShape(), len(data), rows)` y lee `data[i*width]`. La
función además **rechaza con un error claro** lo que no sabe leer:

| Situación | Error |
|---|---|
| el buffer no es múltiplo del número de pares | `rerank: output has N values for M pairs` |
| la forma que reportó el runtime no coincide con el buffer | `rerank: logits shape [..] does not match N values for M pairs` |
| la fila tiene más de dos columnas | `rerank: unsupported logits width 3: the model must emit one or two columns` |
| el lote está vacío | `rerank: no pairs to score` |

La forma del tensor se lee del tensor (`GetShape()`), no de una constante: así
el chequeo aguanta un export cuya cabeza cambie de columnas.

---

## BUG-2 — Cargar el reranker primero deja muerto al embedder para siempre

**Estado:** ✅ **arreglado** — `fff4f07` `fix(rerank): un solo estado de ONNX Runtime en todo el
proceso`. `internal/rerank` y `internal/embed` llaman a `runtime.InitORT`, que serializa la
inicialización con un mutex y recuerda el resultado en `ortInitialized`; ya no hay un `sync.Once`
por paquete ni un error "already initialized" congelado. Cubierto por
`internal/runtime/ort_test.go` y los tests de `rerank`.

**Severidad:** HIGH
**Archivo:** `internal/rerank/rerank.go:85-88`

```go
ort.SetSharedLibraryPath(lib)
if err := ort.InitializeEnvironment(); err != nil && !strings.Contains(strings.ToLower(err.Error()), "already") {
    return nil, fmt.Errorf("rerank: onnxruntime: %w", err)
}
```

ONNX Runtime es un singleton por proceso: `InitializeEnvironment` se puede
llamar una sola vez. `internal/rerank` lo inicializa **sin guardar el estado**
y tolera el error "already initialized" para poder convivir con
`internal/embed`.

El problema está del otro lado. `internal/embed/ort.go:65-77` hace:

```go
ortOnce.Do(func() {
    ...
    ortErr = ort.InitializeEnvironment()
})
return ortErr
```

`ortOnce` es un `sync.Once`: el **primer** resultado queda congelado para
siempre. Si el reranker inicializó el entorno primero, la llamada del embedder
recibe "The onnxruntime has already been initialized", lo guarda en `ortErr` y
**no vuelve a intentar nunca**.

**Verificado** en este repo, con el modelo real:

```
rerank.New err=<nil>
embed.NewORT after rerank: err=onnxruntime: The onnxruntime has already been initialized
```

**Por qué importa:** no es teórico. `argosd` acepta `--preload rerank`
(`cmd/argosd/main.go:121`), que llama `engine.Load(ctx, "rerank")` y por lo
tanto `e.rerankerFor()` **antes** de cualquier embedder
(`internal/service/engine.go:469-471`). Con ese flag, el embedder queda
roto para el resto de la vida del proceso: toda búsqueda falla con
`reranker no disponible` o con un error de embedder, y el daemon no se
recupera. Lo mismo pasa con `--preload <id-de-rerank>`.

El bug es de `internal/embed`, no de este módulo, pero **este módulo lo
dispara**: es el que inicializa el singleton sin dejar constancia. La
documentación del módulo tiene que dejarlo escrito y el arreglo es que
`internal/embed` trate "already" como éxito, igual que ya hace
`internal/rerank`.

**Test:** no hay test en este módulo que lo cubra, porque el síntoma aparece
en `internal/embed`. `TestProbeORTInitOrder` (usado durante la verificación,
no commiteado) lo reproduce en 2.8 s.

**Arreglo:** en `internal/embed/ort.go`, aceptar el error "already
initialized" como éxito, o mejor, que ambos módulos compartan un único
`initORT` (por ejemplo en `internal/resources` o un paquete nuevo) que
inicialice una vez y devuelva la ruta usada.

---

## BUG-3 — El módulo no usa el discovery del runtime: cae al del sistema, que puede ser viejo

**Estado:** ✅ **arreglado** — `fix(rerank): el runtime se resuelve con el discovery del
proyecto`. `New` llama a `resolveLibrary(opts.LibraryPath)`: una ruta explícita gana; si
no, usa `runtime.DiscoverRuntime(config.Home())`, que prefiere la copia que Argos trae
bajo `<home>/runtime` sobre el paquete del sistema. El error de inicialización ahora
**nombra la librería** que se intentó cargar. Cubierto por `TestResolveLibrary*` en
`library_test.go`.

**Severidad:** MEDIUM
**Archivo:** `internal/rerank/rerank.go:78-84`

```go
lib := opts.LibraryPath
if lib == "" {
    lib = os.Getenv("ARGOS_ORT_LIB")
}
if lib == "" {
    lib = "/usr/lib/libonnxruntime.so"
}
```

`internal/embed` tiene `DiscoverRuntime(home)`, que busca la copia que Argos
trae bajo `<home>/runtime` y la prefiere sobre la del sistema, porque el
paquete del sistema puede ser más viejo que el API que el binding pide.
`internal/rerank` no lo usa: si `LibraryPath` viene vacío, va derecho a
`/usr/lib/libonnxruntime.so`.

**Verificado** en esta máquina:

```
$ ls -la /usr/lib/libonnxruntime.so*
/usr/lib/libonnxruntime.so -> libonnxruntime.so.1 -> libonnxruntime.so.1.29.0
```

ORT 1.29 expone API 29, y `onnxruntime_go` v1.38.0 pide API 31. Con la
librería del sistema, `New` falla:

```
rerank: onnxruntime: Platform-specific initialization failed: Error setting ORT API base: 2
```

El runtime que sí funciona está en
`~/Services/argos/runtime/onnxruntime-linux-x64-1.31.0/lib/libonnxruntime.so`,
que es exactamente lo que `embed.DiscoverRuntime` encuentra.

**Por qué importa:** los dos `cmd` pasan `LibraryPath: lib` con
`lib := embed.DiscoverRuntime(cfg.Paths.Home)`
(`cmd/argosd/main.go:66`, `cmd/argosctl/main.go:1598`), así que **hoy el
daemon y la CLI están a salvo**. El problema es el default del módulo: cualquier
tercer consumidor, o un test, que llame `New` sin `LibraryPath` recibe un
error confuso ("Error setting ORT API base: 2") en vez de "el runtime del
sistema es viejo, instalá el de Argos". El error no dice nada del origen real
del problema.

**Arreglo:** `resolveLibrary` (en `internal/rerank/rerank.go`) delega en
`internal/runtime.DiscoverRuntime`, el helper compartido que `internal/embed`
ya usa. El módulo **no importa `internal/embed`**: `internal/embed` importa a
`internal/rerank` en su test de inicialización, así que importarlo desde acá
sería un ciclo.

El mensaje de error ahora incluye la librería:

```
rerank: onnxruntime /usr/lib/libonnxruntime.so: Platform-specific initialization failed: ...
```

---

## BUG-4 — `PairTokens` default 384 recorta el pasaje a un cuarto de lo que el modelo aguanta

**Estado:** ✅ **arreglado** — `fix(rerank): el presupuesto del par sale de la ventana
del catálogo`. El default de `PairTokens` ya no es 384: `applyDefaults` deja
`PairTokens` en `MaxTokens`, y `MaxTokens` default es 8192, la ventana que
declara el catálogo para los dos rerankers. Con el chunking por default (800
tokens por chunk) el pasaje **deja de truncarse**. Cubierto por
`TestApplyDefaults*` y `TestDefaultWindowMatchesTheCatalog` (que ata la
constante al catálogo real).

**Severidad:** MEDIUM
**Archivo:** `internal/rerank/rerank.go:59-61` y `internal/rerank/rerank.go:175-181`

```go
if opts.PairTokens <= 0 {
    opts.PairTokens = 384
}
```

El catálogo declara `max_tokens: 8192` para los dos rerankers
(`internal/registry/catalog.yaml`), y el modelo real tiene las position
embeddings dimensionadas para 8192 posiciones:

```
INIT roberta.embeddings.position_embeddings.weight_quantized [8194, 1024]
```

O sea: el modelo acepta 8192 tokens por par, y el módulo le pasa 384. El
recorte pasa en el lado del pasaje:

```go
budget := limit - len(q) - 4
if len(p) > budget {
    p = p[:budget]
}
```

Con `PairTokens = 384` y una query corta, el pasaje se queda con ~379 tokens
y **se pierden los últimos ~440 tokens de cada chunk**. El chunking por
default produce chunks de hasta 800 tokens
(`internal/config/config.go:135`, `Chunking{MaxTokens: 800}`), así que la
mayoría de los chunks pierde más de la mitad antes de puntuar.

**Por qué importa:** el rerank es justamente el paso donde el texto largo
importa. Recortar la mitad del pasaje significa puntuar contra un texto que
el usuario no escribió, y el orden que sale es peor que el que daría el
modelo entero. El costo de subirlo es tiempo de inferencia (que es lineal en
los tokens), pero el default anterior no es "el más barato que funciona": es
"el más barato que nadie midió".

Ojo con el otro extremo: `limit = min(PairTokens, MaxTokens)` y
`MaxTokens` default es 1024, así que el default efectivo es 384, no 1024.

**Verificado:** con `PairTokens = 384` y una query de 10 palabras, el par
sale de 15 tokens; con una query de 500 palabras el par sale de **505**,
porque el recorte es solo del lado del pasaje y la query no se recorta nunca.
Ver `TestStubTruncatesPassageToWindow`, que mide el recorte real.

**Arreglo:** `applyDefaults` (en `internal/rerank/rerank.go`) pone
`MaxTokens = 8192` (la constante `defaultWindow`) y `PairTokens = MaxTokens`
cuando el caller no dice nada. La constante está atada al catálogo real por
`TestDefaultWindowMatchesTheCatalog`, que lee `internal/registry` y falla si
un reranker cambia su `max_tokens`: el catálogo es la fuente y el test lo
hace notar.

El recorte del pasaje se conserva, pero ahora contra la ventana real: un
chunk de 800 tokens entra entero.

---

## BUG-5 — La query no se recorta nunca: un par puede exceder la ventana

**Estado:** ✅ **arreglado** — con BUG-4, `fix(rerank): el presupuesto del par sale de
la ventana del catálogo`. `buildPair` recorta **las dos** claves del par y
garantiza que el par completo entre en la ventana; `buildQwenPair` hace lo
mismo rebuilding el prompt. Cubierto por `TestXlmrPairNeverExceedsTheWindow`,
`TestXlmrQueryIsTruncatedToLeaveRoomForThePassage`,
`TestQwen3PairNeverExceedsTheWindow` y
`TestQwen3KeepsTheSuffixWhenTheQueryIsTruncated`.

**Severidad:** MEDIUM
**Archivo:** `internal/rerank/rerank.go:159-189` (`buildPair`) y `internal/rerank/rerank.go:209-243` (`buildQwenPair`)

El presupuesto se repartía entre query y pasaje, pero **solo el pasaje se
recortaba**:

```go
budget := limit - len(q) - 4
if budget < 16 {
    budget = 16
}
```

`len(q)` entra en el cálculo pero la query no se toca. Con una query más larga
que la ventana, `budget` da negativo, el `if budget < 16` lo sube a 16, y el
par sale más largo que `limit`.

**Verificado** con `PairTokens = 384`:

```
qwords= 10 qlen= 10 pairlen= 15   (ok)
qwords=100 qlen=100 pairlen=105   (ok)
qwords=300 qlen=300 pairlen=305   (ok)
qwords=400 qlen=400 pairlen=405   (excede 384)
qwords=500 qlen=500 pairlen=505   (excede 384)
```

El desborde crece con la query, sin tope. `buildQwenPair` tiene el mismo
patrón: `budget := limit - len(pre) - len(suf)`, donde `pre` ya incluye la
query, y el `if budget < 16` salva el caso de "no entra" letting al par
quedar largo.

**Por qué importa:** el modelo tiene 8192 posiciones, así que un par de 505
tokens no lo rompe hoy. Pero el par puede llegar a miles de tokens si la
query es larga, y ahí el modelo **sí** revienta (position embedding fuera de
rango). Una query de 9000 palabras genera un par de ~9000 tokens contra un
modelo que tiene 8192. Con el `PairTokens` default tampoco hay red de
contención: nada en el módulo ni en `internal/api` limita el largo de la
query (`internal/api/server.go:63` solo rechaza la query vacía).

Verificado contra el modelo real: una query de 400 palabras y un pasaje de
2000 palabras **no** rompen (el par se recorta a 384 por el lado del pasaje
y la query de 400 entra), scores `0.0011584647` y `0.0037356562`. El
problema aparece cuando la query sola excede la ventana.

**Arreglo:** el par se recorta **de las dos lados**, con una regla que se
puede escribir en una línea:

- la query nunca toma más de la mitad de la ventana (`buildPair`), así que
  una query desmedida no deja al pasaje sin nada que puntuar;
- el pasaje se recorta al resto;
- el par completo queda dentro de la ventana, siempre.

En el formato qwen3 la query es parte del prompt (`pre`), así que no se puede
recortar sin reconstruirlo: `buildQwenPair` recorta la query por **palabras**
(`shorterQuery`, con búsqueda binaria sobre el prefijo más largo que entra) y
vuelve a armar el prompt. El sufijo del assistant nunca se toca: cortarlo
cambia la cabeza de score.

---

## BUG-6 — `specialIDs` parsea el tokenizer entero para leer dos ids

**Estado:** ✅ **arreglado** — `fix(rerank): el tokenizador se escanea sin materializar el
vocabulario`. `specialIDs` ahora recorre el archivo con un decoder de streaming:
los `added_tokens` se leen primero y el vocabulario se camina **solo hasta
encontrar los dos markers**, que en el tokenizer real están en los índices 0 y
2. Sobre el tokenizer real de `bge-reranker-v2-m3-int8` (16 MB): **982 µs y
1.3 MiB** de asignaciones, contra los 320 ms y 135 MiB que documentaba esta
misma entrada. Los ids siguen siendo los mismos (`[0 2]`). Cubierto por
`TestSpecialIDsOnALargeTokenizer` y
`TestSpecialIDsDoesNotMaterializeTheVocabulary`.

**Severidad:** LOW
**Archivo:** `internal/rerank/rerank.go:309-372`

`specialIDs` hace `json.Unmarshal` de los 17 MB del `tokenizer.json` del
bge-reranker-v2-m3 para encontrar el id de `<s>` y `</s>`. El `Vocab` se
guarda como `json.RawMessage` y después se re-parsea como lista de
`json.RawMessage` — un `RawMessage` por entrada, 250002 entradas.

**Verificado** con el tokenizer real:

```
specialIDs -> [0 2] err=<nil> elapsed=320.17943ms
alloc=134.9 MiB
```

**Por qué importa:** 320 ms y 135 MiB de asignaciones **por cada `New`**. En
un daemon que carga y descarga modelos, o que carga el reranker para cada
consulta (que es lo que pasa con el modelo no cacheado), son 135 MiB de
basura por carga. No es un bug de correctitud —el resultado es correcto—,
es un costo que se paga en el camino caliente.

**Arreglo:** recorrer el archivo con `json.Decoder` en modo streaming:

- los `added_tokens` se leen primero (son una lista corta);
- el `vocab` se camina entrada por entrada y el recorrido **termina en
  cuanto aparecen los dos markers**: en el tokenizer real son los índices 0 y
  2, así que de 250002 entradas se leen tres;
- el resto del archivo (el `normalizer` con su charmap de varios megabytes,
  el `pre_tokenizer`, el `decoder`) se salta token por token, sin
  materializarlo;
- la precedencia no cambia: **el vocabulario gana sobre los added tokens**,
  como antes.

La librería de Rust que carga el tokenizer no expone los ids de los tokens
added (`tokenizers.Tokenizer` solo ofrece `VocabSize`, `Encode` y `Decode`),
así que el escaneo del JSON es la vía.

---

## BUG-7 — `New` no libera el tokenizer si la sesión falla

**Estado:** ✅ **arreglado** — `fix(rerank): el tokenizer se libera cuando el modelo no
abre`. `New` marca el tokenizer como suyo desde el momento en que lo carga y
lo libera en el camino de error (`defer` con el flag `opened`). El campo
`tok` pasó a ser una interfaz mínima (`tokenizer`) para que el test pueda
poner un fake que cuenta las liberaciones. Cubierto por
`TestNewReleasesTheTokenizerWhenTheSessionFails` y
`TestNewKeepsTheTokenizerOfAWorkingModel`.

**Severidad:** LOW
**Archivo:** `internal/rerank/rerank.go:73-112`

```go
tok, err := tokenizers.FromFile(opts.TokenizerPath)
if err != nil { ... }
...
session, err := ort.NewDynamicAdvancedSession(...)
if err != nil {
    return nil, fmt.Errorf("rerank: open session: %w", err)
}
```

Si la sesión falla (modelo corrupto, ruta mal, modelo de otra arquitectura),
`New` devuelve error **sin cerrar `tok`**. El tokenizer es un objeto de Rust
y su memoria queda viva hasta que el proceso termine.

**Por qué importa:** cada intento fallido de cargar un modelo deja basura
nativa. Con un modelo roto y un daemon que reintenta, se acumula. Es
menor que BUG-2 y BUG-6, pero es el mismo patrón: los errores de `New`
limpian a medias.

**Verificado:** no medido directamente (la fuga no es observable desde Go sin
instrumentar el allocator de Rust). **No verificado en ejecución**: queda
como lectura de código.

**Arreglo:** un `defer` con un flag `opened` apenas se carga el tokenizer:
en el camino feliz el flag queda en `true` y el `defer` no hace nada; en
cualquier error el tokenizer se libera.

El campo `tok` pasó de `*tokenizers.Tokenizer` a una interfaz con los dos
métodos que el módulo usa (`EncodeWithOptionsErr` y `Close`). La firma
pública de `New` no cambia: es un cambio interno que además permite
verificar la liberación con un fake.

---

## BUG-8 — `Close` no es idempotente: el segundo llamado puede liberar dos veces

**Estado:** ✅ **arreglado** — con BUG-7, `fix(rerank): el tokenizer se libera cuando
el modelo no abre`. `Close` libera la sesión y el tokenizer **una sola vez**:
después de liberar, `session` y `tok` quedan en `nil`, así que el segundo
llamado no hace nada y devuelve `nil`. El error de la liberación ya no se
traga: se devuelve. Un `Score` después de un `Close` da un error claro
("the reranker is closed") en vez de llegar a una sesión liberada. Cubierto
por `TestCloseIsIdempotent` y `TestCloseReportsTheErrorOfTheRelease`.

**Severidad:** LOW
**Archivo:** `internal/rerank/rerank.go:121-124`

```go
func (r *Reranker) Close() error {
    _ = r.tok.Close()
    return r.session.Destroy()
}
```

`tokenizers.Tokenizer.Close` (Rust) hace `tokenizers_free_tokenizer(t.tokenizer)`
y después pone `t.tokenizer = nil`. Un segundo `Close` pasa `nil` a la
función de Rust, que tiene guarda `if ptr.is_null() { return; }` — o sea,
**el tokenizer sí está protegido**. Pero `session.Destroy()` llama a
`ReleaseOrtSession` y `AdvancedSession.Destroy` sí tiene guarda
(`if s.ortSession != nil`), que también lo cubre.

**Por qué importa:** poco. Es más una observación de que `Close` depende de
que las dos librerías tengan guards para no hacer doble free. No es un bug
verificado: **no verificado en ejecución**, queda como lectura de código, y
las guardas de ambas librerías existen.

**Arreglo:** `Close` libera la sesión y el tokenizer y deja los dos en
`nil`. El segundo llamado ve que no hay nada que liberar y devuelve `nil`.
El estado del objeto dice que ya no sirve, y `runBatch` y `encode` lo
comprueban: un `Score` posterior al `Close` devuelve un error en vez de
usar una sesión liberada.

El `defer so.Destroy()` y el `defer` del tokenizer liberan cosas de
distinto: el primero las opciones de la sesión (que son de ORT) y el segundo
el tokenizer (que es de Rust).

---


---

## Tanda adversarial (2026-11-26) — la suite nueva

Cuatro hallazgos, fijados por tests que afirman el comportamiento actual (llevan el comentario
`// BUG:` con la inversión pendiente). Ningún código de producción se tocó.

## ✅ ALTO — `Close` liberaba el tokenizer mientras `Score` todavía estaba codificando

> **Estado: ✅ ARREGLADO** en `dab88fa`. `Score` tokeniza dentro de `r.mu`
> (`buildPairs`), así que `Close` espera a que termine la codificación; el test
> se invirtió a `TestCloseWaitsForTheEncoding`.

**Dónde:** `internal/rerank/rerank.go:198-216` (`Close`) contra `:222-249` (`Score`).

**Qué se rompe:** `Close` toma `r.mu`, pero **`Score` no la toma para codificar**: arma los pares
con `r.buildPair(query, p)` **antes** de cualquier lock, y `buildPair` llama al tokenizer de Rust.
Un `Close` que cae en esa ventana libera el tokenizer (`r.tok.Close()`) mientras la librería nativa
está codificando sobre él.

**Impacto:** la memoria del tokenizer es nativa y la librería no es reentrante: codificar sobre un
tokenizer cerrado es un `SIGSEGV` o una corrupción de memoria, no un error. Es la misma clase de
problema que el ALTO de `internal/embed` (`Close` sin `o.mu`), pero acá el hueco es más ancho:
toda la codificación de los pasajes queda fuera del lock.

**Test:** `TestCloseWaitsForTheEncoding`
(`internal/rerank/adversarial_test.go`). El test exige que `Close` **no** espere a la codificación:
eso es lo que hace hoy. Cuando se arregle, invertirlo: `Close` tiene que serializarse con el
encoding.

**Fix propuesto:** `Score` tiene que tomar `r.mu` (o un `RLock`) alrededor de `buildPair`, o
`buildPair` tiene que tomar el lock por sí mismo. Con un `sync.RWMutex` el `Close` esperaría a los
lectores.

---

## MEDIO — El escáner del tokenizer depende del orden de las claves: los `added_tokens` que van después de `model` no se leen

**Dónde:** `internal/rerank/rerank.go:556-720` (`specialIDs` y sus escáneres).

**Qué se rompe:** el escáner lee el archivo de arriba abajo y **se detiene en la clave `model`**. Los
`added_tokens` que están **después** de `model` en el archivo nunca se leen. Un tokenizer que
declara los marcadores (`<s>`, `</s>`) **sólo** en los `added_tokens`, y que pone `model` primero,
es rechazado aunque el archivo declare los dos marcadores: el error dice que el tokenizer no
declara `<s>` y `</s>`.

**Impacto:** el tokenizer de un modelo cuyo archivo tenga ese orden no carga y el reranker se niega
a abrir. Hoy no muerde al catálogo: los dos tokenizers del catálogo declaran los marcadores **en el
vocabulario** además de en los `added_tokens`, y ponen `added_tokens` antes de `model`. Es una
trampa para el próximo modelo que se agregue al catálogo.

**Test:** `TestSpecialIDsMissesTheMarkersWhenTheAddedTokensComeAfterTheModel`
(`internal/rerank/adversarial_test.go`). El test exige el **error** ("does not declare"): eso es lo
que pasa hoy. Cuando se arregle, invertirlo: los ids tienen que aparecer.

**Fix propuesto:** el escáner tiene que recorrer el archivo entero, o leer `added_tokens` con un
`json.RawMessage` y deserializarlo en un segundo pase.

---

## MEDIO — Un `format` que no es `qwen3` se trata como XLM-R sin error ni aviso

**Dónde:** `internal/rerank/rerank.go:115-122` (`New`) y `:334-360` (`buildPair`).

**Qué se rompe:** la condición es `if opts.Format != "qwen3"`. Cualquier otra cosa --`"Qwen3"`,
`"qwen-3"`, `"qwen3 "`, `"xlmr2"`, `""`-- toma el camino de la plantilla XLM-R, sin error y sin
aviso. Un typo en el `rerank_format` del catálogo convierte un reranker ChatML en uno de
cross-encoder: los scores salen, pero el modelo no está receives la consulta como una instrucción.

**Impacto:** silencioso y con resultados plausibles. El modelo equivocado no falla: rankea. Es la
misma clase de bug que el "MEDIO — `NewORT` no valida el modo de pooling contra el modelo" de
`internal/embed`, del mismo autor y con la misma consecuencia.

**Test:** `TestUnknownFormatFallsBackToTheXlmrTemplate`
(`internal/rerank/adversarial_test.go`). El test exige la plantilla XLM-R para un format
inventado: eso es lo que pasa hoy. Cuando se arregle, invertirlo: un format desconocido tiene que
ser un error.

**Fix propuesto:** `New` valida `opts.Format ∈ {"qwen3", "xlmr"}` y falla con el resto.

---

## BAJO — El error de un tokenizer que no existe no dice qué archivo faltó

**Dónde:** `internal/rerank/rerank.go:115-122` (`New`), el camino de `specialIDs`.

**Qué se rompe:** cuando el archivo del tokenizer no está, el error que sale es el crudo del
`open`: `open /ruta/al/tokenizer.json: no such file or directory`. Nunca dice que el archivo que
falta es el *tokenizer*, y el constructor lo propaga sin envolver (el camino de `openTokenizer` sí
dice `rerank: tokenizer: ...`).

**Impacto:** diagnóstico. El caller ve una ruta y tiene que adivinar si el archivo que falta es el
modelo o el tokenizer. Con las dos rutas en la misma configuración, la adivinanza es fácil de
equivocar.

**Test:** `TestNewReportsATokenizerThatDoesNotOpen`
(`internal/rerank/adversarial_errors_test.go`). El test exige el error crudo de hoy. Cuando se
arregle, invertirlo: el error tiene que decir "tokenizer".

**Fix propuesto:** envolver el error de `specialIDs` en `New` con `fmt.Errorf("rerank: tokenizer: %w", err)`.

## Refactors (no son bugs)

### R-1 — `runBatch` recalcula el batch y el tensor en cada llamada

`Score` arma los pares y después llama a `runBatch` por lote. Cada llamada
a `runBatch` recorre los pares otra vez para calcular `maxLen` y llena los
tensors. El costo es despreciable al lado de la inferencia, pero
`maxLen` se podría calcular una vez en `Score`.

### R-2 — El nombre `PairTokens` no dice que es un tope del *par* completo

`PairTokens` limita el par entero (query + pasaje + 4 tokens especiales), no
el pasaje. El nombre sugiere lo segundo, y la diferencia es la que hace que
BUG-4 duela: con `PairTokens = 384` el pasaje se queda con ~379, no con 384.

### R-3 — `attachProvider` no puede probar su camino de GPU

La cobertura de `attachProvider` (55.6%) es la más baja del módulo: los
caminos de CUDA, ROCM y OpenVINO dependen de la GPU de la máquina y de que
el build de ORT traiga ese provider. En esta máquina hay una Intel iGPU
(`0x8086`), así que `Device: "auto"` cae a `"CPU"` porque el build de ORT
usado no trae el provider de OpenVINO. Los tests no pueden fijar ese
resultado sin una máquina con NVIDIA o AMD.

### R-4 — El módulo y `internal/embed` repiten el patrón de sesión ONNX

Los dos abren una sesión, eligen provider, inicializan el singleton y
resuelven el runtime por su cuenta. La duplicación es la causa directa de
BUG-2 y BUG-3: dos copias de la misma lógica, con defaults distintos, que
compiten por el mismo singleton global. Un `internal/ort` compartido
(resolver runtime, inicializar una vez, abrir sesión, elegir provider)
eliminaría los dos bugs de una.
