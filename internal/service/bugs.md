# Bugs y refactors — `internal/service`

> Hallazgos leídos del código de `engine.go` (843 líneas) y verificados con tests donde se pudo.
> Severidad: **HIGH** (rompe el resultado o tumba el servicio en un camino normal) ·
> **MEDIUM** (comportamiento incorrecto o ciego, con workaround) · **LOW** (limitación, ruido o
> inconsistencia menor).
>
> `archivo:línea` es la línea **en el momento de escribirse este documento** (`mod/service`).
> Nada de esto se arregló: este ciclo no toca código de producción.

---

## Resumen

| # | Severidad | Ubicación | Qué se rompe |
|---|---|---|---|
| BUG-1 | MEDIUM | `engine.go:390` | La fusión RRF nunca acumula la coincidencia entre bases: la clave incluye el DB. El comentario de `fuseHits` describe un comportamiento que el código no tiene. |
| BUG-2 | MEDIUM | `engine.go:346` | `min_score` se compara contra el score RRF (máx ≈ 0,0164). Cualquier umbral > 0,0164 vacía la respuesta; y tras el rerank la escala es otra, dentro del mismo filtro. |
| BUG-3 | MEDIUM | `engine.go:805` | El guard de RAM no lleva cuenta global: N modelos residentes pueden superar la RAM física. |
| BUG-4 | MEDIUM | `engine.go:462`, `engine.go:486` | `Load`/`LoadModel` toman el lock de escritura de `e.use`: bloquean **todas** las búsquedas durante los ~14,7 s de la carga. |
| BUG-5 | MEDIUM | `engine.go:171` | Pedir una base inexistente devuelve un error sin centinela → el API responde **500** en vez de 400/404. |
| BUG-6 | MEDIUM | `engine.go:679-710` | El error de carga **no** se cachea: cada búsqueda reintenta la carga completa (guard + sesión ONNX) y pisa el estado. Un fallo permanente se convierte en un bucle caro. |
| BUG-7 | MEDIUM | `engine.go:315-318` | El rerank por defecto rerankea **todo** el pool fusionado, y **antes** de los filtros `min_score`/`max_per_file`/corte en K: rerankea pasajes que después se descartan. |
| BUG-8 | LOW | `engine.go:325` | Si el reranker devuelve otra cantidad de scores sin error, el rerank se pierde en silencio y sin warning. |
| BUG-9 | LOW | `engine.go:399-409` | El orden de los empates no es determinista (`sort.Slice` + orden de mapa aleatorio): la misma query puede devolver los resultados en otro orden en cada corrida. |
| BUG-10 | LOW | `engine.go:637-652` | `Close()` vacía los mapas pero deja `states` en `"ready"`: `Status` reporta modelos cargados que ya no están. |
| BUG-11 | LOW | `engine.go:689` vs `engine.go:490` | Un id de modelo inexistente da 503 desde `embedderFor` y 400 desde `LoadModel`, para la misma condición. |
| BUG-12 | LOW | `engine.go:461`, `engine.go:485` | `ctx` no se usa en `Load` ni en `LoadModel`: una request cancelada no puede abortar una carga de 14,7 s. |
| BUG-13 | LOW | `engine.go:416-421` | `Status.embedders_loaded` usa claves `embed:model/dims` y `Status.rerankers_loaded` usa ids pelados: dos formatos en la misma respuesta. |
| BUG-14 | LOW | `engine.go:456` | `Status.ready` solo mira Qdrant: un daemon "ready" sin embedder responde el primer search en 14,7 s. **Parcialmente arreglado**: `Status` gana `degraded` + `degraded_reason` (el `ready` no cambia) |
| BUG-15 | LOW | `engine.go:840` | El guard de RAM es *fail-open* solo cuando **no se pudo medir** (`available = -1`): se carga igual y sin avisar. Con `available = 0` (agotada) **sí bloquea** |
| BUG-16 | LOW | `engine.go:126`, `engine.go:153` | `ramAvailable` no es configurable desde afuera del paquete: no hay env var ni campo de config para ajustarlo en producción. |
| BUG-17 | LOW | `engine.go:827-842` | `str()`/`num()` silencian los tipos de payload inesperados: un `path` ausente o de tipo raro produce un hit con `path` vacío. |
| BUG-18 | MEDIUM | `engine.go:714-716`, `engine.go:797-810` | El guard de RAM comparte el centinela `ErrModelUnavailable` con el resto de los fallos de carga: el cliente no puede distinguir "no hay RAM" de "el modelo no existe" ni de "la sesión ONNX falló". El mensaje "RAM insuficiente" viaja en el body de un 503. |
| BUG-20 | HIGH | `engine.go:325` | **La colección que no existe salía como "RAM insuficiente"**: el motor cargaba el modelo antes de tocar la colección, así que con poca RAM el guard ganaba y la causa real nunca se veía. **Arreglado** (`mod/errores-default`): el preflight va antes de `embedderFor`. |

---

## Detalle

### BUG-1 — La fusión RRF no cruza bases (MEDIUM)

**Dónde:** `engine.go:375-396` (`fuseHits`), clave en `engine.go:390`.

**Qué se rompe.** El doc comment de `fuseHits` promete:

> "A chunk that appears in two bases adds both contributions, which is intentional:
> agreement between independent indexes is a stronger signal."

El código no hace eso. La clave de fusión es:

```go
h.DB = target.Name
key := h.DB + "|" + h.Path + "|" + fmt.Sprint(h.ChunkIndex)
```

Como el nombre de la base es parte de la clave, un chunk presente en la base `a` y en la base `b`
produce **dos entradas distintas**, cada una con su propia contribución `1/(60+rank+1)`. Nunca se
suman. La acumulación de contribuciones solo puede darse **dentro de una misma base** (dos hits
idénticos en la misma lista, lo que no pasa).

**Por qué importa.** El argumento de diseño del RRF en multi-base es exactamente la señal de
acuerdo entre índices independientes. Lo que el motor hace hoy es una **intercalación** (interleaving)
de las listas por base: el resultado es "el chunk de la base que estaba en rank 1 de la base a, y
el de la base b", no "el chunk que las dos bases trova". Un documento que dos bases sugieren
con fuerza queda igual detasado que uno que solo sugiere una. Además el usuario ve **el mismo
path dos veces** en la respuesta, con `db` distinto, y el `MaxPerFile` los cuenta como archivos
distintos (la clave incluye el DB), así que el corte por archivo no los agrupa.

**Cómo se ve.** `fuse_test.go:20-43` (`TestFuseHitsKeepsBothDatabases`) ** fija el comportamiento
actual: 4 hits, "the same path in two bases is two results". O sea: el test documenta el bug
como si fuera la intención. Cualquier corrección exige cambiar ese test.

**Arreglo posible (no aplicado).** Sacar el DB de la clave de fusión y, si se quiere conservar la
separación, agrupar después por `(DB, Path)` para el `MaxPerFile`. También hay que decidir si dos
hits del mismo chunk en dos bases son 1 hit con score doble o 2 hits con score simple.

---

### BUG-2 — `min_score` mide una escala que no es la del score (MEDIUM)

**Dónde:** `engine.go:346` (filtro), `engine.go:407` (score fusionado), `engine.go:327` (score del
reranker).

**Qué se rompe.** Tras `fuseHits`, `Hit.Score` **es** el score RRF: `1/(60+rank+1)`, o sea
`1/61 ≈ 0,01639` para el primer puesto y menos de `1/63` para el último del pool. El score de
similitud del vector (el que devolvió Qdrant) se **descarta**.

El filtro de `Search` hace:

```go
if req.MinScore > 0 && r.Score < req.MinScore { continue }
```

Con el score RRF, cualquier `min_score` mayor que ~0,0164 descarta **todos** los hits: la
respuesta viene vacía sin error. Un cliente que calibrate `min_score` con scores de similitud
(0..1) — que es lo que ve en otro motor — se queda sin resultados siempre.

Peor: si el reranker está activo, `engine.go:327` **reemplaza** el score de los primeros `depth`
resultados por el score del reranker (otra escala, típicamente logits), y el filtro de
`min_score` corre **después** (línea 346). Si `rerank_depth` es menor que el número de hits, el
filtro mezcla dos escalas en la misma comparación: los rerankeados se miden en escala de reranker
y los demás en escala RRF. `min_score = 0.02`, por ejemplo, deja pasar los rerankeados (score
0.8) y descarta todos los no rerankeados (0.016).

**Por qué importa.** `min_score` es un parámetro público del contrato HTTP (`SearchRequest.MinScore`,
`search.min_score`). Un parámetro que responde con una lista vacía en vez de un error es un
fallo silencioso: el usuario cree que no hay resultados relevantes cuando el problema es la escala.

**Cómo se ve.** `TestSearchUsesDefaults` no setea `MinScore`, así que el caso no está cubierto.
Agregado en `tests.md` → `TestMinScoreDropsEverythingOnRRFScale`.

**Arreglo posible (no aplicado).** Preservar el score del vector en un campo aparte
(`Score` = RRF, `VectorScore` = similitud) y aplicar `min_score` contra la escala que el
cliente espera, documentando cuál es. O aplicar `min_score` **antes** de fusionar.

---

### BUG-3 — El guard de RAM no es un presupuesto global (MEDIUM)

**Dónde:** `engine.go:797-810` (`checkRAM`), `engine.go:691` (único lugar donde se llama).

**Qué se rompe.** `checkRAM` compara `m.Specs.RAMMB + 256` contra la RAM **disponible ahora**,
pero el motor **no lleva la cuenta de lo que ya tiene cargado**. Cada carga pasa el filtro por
separado.

Consecuencia medida en esta máquina: un embedder deja ~1,66 GB anónimos residentes. Con
`available = 1,8 GB` (el host tiene menos libre de lo que el proceso ya committed, o hay otro
proceso que crece entre una carga y la siguiente), la **segunda** carga pasa el guard
(`1,66 GB + 256 MB < 1,8 GB`) y el proceso queda con ~3,3 GB de anónimos: por debajo de la RAM
física, pero por encima de lo que el guard pretendía garantizar, y con el OOM killer como
juez final.

`LoadModel` agrava esto: `dimsForModel` (`engine.go:557`) carga **todos** los dims usados por las
bases registradas de ese modelo. Un modelo con bases a 512 y a 768 dims son **dos** sesiones
(~3,3 GB) para el mismo `LoadModel`.

**Por qué importa.** El guard existe para que el daemon no muera por OOM en una máquina chica.
Un guard que se puede saltar cargando dos veces el mismo budget no previene el OOM: solo lo
retrasa hasta la segunda carga.

**Arreglo posible (no aplicado).** Restar de `available` lo que el motor ya tiene residente
(sumando `ModelStatus.LoadMS` no alcanza: hay que sumar bytes) y evaluar el conjunto, no el
modelo. Alternativa simple: un contador `residentMB` en el `Engine`, incrementado con
`m.Specs.RAMMB` al cargar y decrementado al descargar.

---

### BUG-4 — Cargar un modelo bloquea las búsquedas (MEDIUM)

**Dónde:** `engine.go:462` (`Load`), `engine.go:486` (`LoadModel`), contra `engine.go:241`
(`Search`, `e.use.RLock()`).

**Qué se rompe.** `e.use` es un `sync.RWMutex` pensado (según su comentario, línea 127) para que
un unload no corte una búsqueda en vuelo:

```go
// use keeps a search from running while a model is being unloaded.
use sync.RWMutex
```

Pero `Load` y `LoadModel` toman también el **lock de escritura** (`e.use.Lock()`), no el de
lectura. `Search` toma `e.use.RLock()`. Consecuencia: mientras una carga está en curso
(~14,7 s medidos), **toda** búsqueda nueva queda esperando en `RLock`. Un `argosctl models load`
en un daemon con tráfico bloquea el servicio entero 15 segundos.

Lo grave: el propio motor provee la alternativa correcta y no la usa. `embedderFor`
(`engine.go:664`) carga el modelo **sin** tomar `e.use`, precisamente porque la carga es
lenta y no debe bloquear. `Load`/`LoadModel` podría delegar en `embedderFor`/`rerankerForID`
—que son seguros para carga concurrente— y tomar solo `e.use` para el estado.

**Por qué importa.** Es el modo de falla más fácil de encontrar en producción: no es un error,
es una pausa de 15 s que aparece cuando el operador precarga un modelo para "no tener que
esperar en la primera query", y el precio lo pagan todas las queries que están corriendo.

**Cómo se ve.** `TestStatusDoesNotBlockWhileModelLoads` prueba que `Status` no se bloquea
durante la carga — el caso correcto está covered. El caso del `Search` bloqueado no está
cubierto. Agregado en `tests.md` → `TestLoadBlocksConcurrentSearch`.

---

### BUG-5 — Base inexistente → 500 en vez de 400/404 (MEDIUM)

**Dónde:** `engine.go:171-174`.

**Qué se rompe.**

```go
meta, err := e.dbs.Get(name)
if err != nil {
    return Target{}, err        // ← sin centinela
}
```

El error de `internal/db` sale crudo. En `internal/api/server.go:70-81` el mapeo es:

```go
case errors.Is(err, service.ErrInvalidRequest):  status = 400
case errors.Is(err, service.ErrModelUnavailable): status = 503
case errors.Is(err, service.ErrStoreUnavailable): status = 502
// por defecto: 500
```

Un `errors.Is(err, ErrInvalidRequest)` sobre este error da `false` → **500 Internal Server Error**
para un pedido del cliente que pidió una base que no existe. El cliente ve un error del servidor
por un error de tipeo.

La misma función `Resolve` tiene el otro camino (`name == ""`, línea 158) que sí devuelve
`ErrInvalidRequest` cuando el catálogo no tiene el modelo default. O sea: el default mal
configurado da 400, y una base mal nombrada da 500.

**Por qué importa.** El mapeo de centinelas a status es el contrato con el cliente
(documentado en `README.md` §10). Romperlo en un camino hace que el cliente no pueda distinguir
"me equivoqué" de "se cayó el servidor", y hace que los 500 del API sean ruido difícil de
alertar.

**Cómo se ve.** Cubierto en `tests.md` → `TestResolveUnknownBaseIsInvalidRequest` (el test
falla hoy con la implementación actual: documenta el comportamiento, no el deseado).

**Arreglo posible (no aplicado).** Envolver: `fmt.Errorf("%w: base %q no existe", ErrInvalidRequest, name)`.

---

### BUG-6 — El error de carga no se cachea: cada búsqueda reintenta todo (MEDIUM)

**Dónde:** `engine.go:664-722` (`embedderFor`), `engine.go:679-686` (doble check), `engine.go:707-710`
(estado `error`).

**Qué se rompe.** La pregunta que dejó el encargo ("verificar si además bloquea reintentos")
tiene respuesta: **no bloquea los reintentos, y ese es el problema**.

En el camino de error, el motor:
1. escribe `states[key] = {State:"error", Error:...}`,
2. **no** mete nada en `e.embedders`,
3. devuelve `ErrModelUnavailable`.

En la llamada siguiente, `embedderFor` no encuentra la clave en `e.embedders` → vuelve al camino
lento → **crea un `ModelStatus` nuevo** (pisando el anterior) → vuelve a chequear RAM → vuelve a
llamar a la factory. Es decir: **cada búsqueda repite el guard de RAM y el intento de crear la
sesión ONNX**. Con el modelo real, un fallo por RAM insuficiente es barato (el guard falla
antes de tocar ONNX), pero un fallo **dentro** de la factory (ONNX no encuentra el archivo, el
proveedor CUDA no está) significa reintentar la carga completa —potencialmente los 14,7 s— en
cada request, para siempre.

Efectos secundarios observables:
- `argos_model_load_total{state="error"}` se incrementa una vez por request fallido: la métrica
  de errores de carga **no cuenta cargas**, cuenta intentos.
- El estado en `Status.models` es el del **último** intento: parpadea entre "loading", "error" y
  "ready" según el tráfico, en lugar de mostrar un estado estable.
- Un error transitorio (RAM ocupada por otro proceso) se convierte en un reintento silencioso
  en cada request, sin backoff.

**Por qué importa.** Un fallo permanente de carga debería ser un fallo permanente y barato de
observar. Hoy es un fallo caro que se repite con cada request y que infla las métricas.

**Arreglo posible (no aplicado).** Registrar el fallo en una tabla `failed map[string]error` con
un TTL, o al menos no reintentar si el error no es transitorio. Con un `states[key].State ==
"error"` y `LoadMS == 0` como señal de "ya falló, no reintentar salvo que se lo pida".

---

### BUG-7 — El rerank rerankea la basura que después se descarta (MEDIUM)

**Dónde:** `engine.go:315-335` (cálculo de `depth` y rerank) contra `engine.go:343-358`
(filtros).

**Qué se rompe.** El pool por base es `pool = req.K * 3` (`engine.go:271`), o sea 60 candidatos
con el K default. Con varias bases, `fuseHits` devuelve hasta `60 × nº bases` hits. El rerank se
calcula **antes** de aplicar `min_score`, `max_per_file` y el corte en `K`:

```go
depth := req.RerankDepth
if depth <= 0 || depth > len(results) {
    depth = len(results)     // ← rerankea TODO
}
```

Con el default (`rerank_depth` vacío) el motor manda **todos** los candidatos al reranker ONNX
—60, 120, 300 pasajes— y después tira casi todos. Con `rerank_depth` explícito (ej. 20) el
problema se invierte: rerankea 20, ordena solo esos 20 (`results[:depth]`) y deja el resto en
orden de fusión, así que un hit con score RRF 0,016 puede terminar **por debajo** de 20 hits
rerankeados con score de reranker. Son dos escalas mezcladas en el mismo ranking final.

**Por qué importa.** El reranker es la parte cara por token de la búsqueda (un forward pass por
pasaje). Rerankear 300 pasajes para devolver 20 multiplica el costo y la latencia por 15, y lo
hace en cada query. Y el ranking final mezcla dos escalas, que es la misma causa raíz que BUG-2.

**Cómo se ve.** Cubierto en `tests.md` → `TestRerankDepthLimitsPassages` y
`TestRerankScoreReplacesFusedScore`.

**Arreglo posible (no aplicado).** Recortar a K (más un margen) **antes** del rerank, y documentar
que el score final es del reranker cuando hubo rerank.

---

### BUG-8 — Rerank descartado en silencio (LOW)

**Dónde:** `engine.go:325`.

```go
scores, serr := rr.Score(ctx, req.Query, passages)
if serr == nil && len(scores) == depth {
    // se aplica
} else if serr != nil {
    warnings = append(warnings, "reranker: "+serr.Error())
}
```

Si `serr == nil` pero `len(scores) != depth`, **no pasa nada**: no se reordena, no se agrega
warning, y el cliente cree que hubo rerank. Un reranker que devuelve un score por cada token en
vez de uno por pasaje (o al revés) degrada la calidad de la búsqueda de forma invisible.

**Arreglo posible.** Agregar el warning también para el caso de la longitud.

---

### BUG-9 — El orden de los empates no es determinista (LOW)

**Dónde:** `engine.go:399-409`.

Las claves salen del mapa `merged` en **orden aleatorio** (Go randomiza la iteración de mapas) y
se ordenan con `sort.Slice` — que **no** es estable — por score. Dos hits con el mismo score
(p happen de dos bases con la misma estructura, o el mismo chunk en dos bases con el mismo rank)
 quedan en un orden que cambia en cada corrida.

**Por qué importa.** La reproducibilidad es una propiedad esperada de un RAG: la misma query
contra el mismo índice debería devolver los mismos resultados en el mismo orden. Hoy no se puede
escribir un test de regresión que compare el orden completo.

**Arreglo posible.** `sort.SliceStable` + un desempate determinista por clave
(`DB|Path|ChunkIndex`), que además da un orden lexicográfico estable.

---

### BUG-10 — `Close()` deja `states` en "ready" (LOW)

**Dónde:** `engine.go:637-652`.

`Close()` vacía `e.embedders` y `e.rerankers` pero **no toca `e.states`**. Después de un
`Close()`, `Status` devuelve `embedders_loaded: []` y `models: [{state: "ready", ...}]`: se
reportan modelos cargados que ya no existen. También `Unload`/`UnloadModel` resetean el estado a
`"not_loaded"` pero **dejan la entrada en `states`**, así que `Status.models` crece sin límite
con cada modelo que se probó.

**Por qué importa.** `Status` es lo que el operador mira para diagnosticar. "ready" para un
modelo que se descargó es información falsa.

---

### BUG-11 — Modelo inexistente: 503 desde un camino, 400 desde otro, 500 desde un tercero (LOW)

**Dónde:** `engine.go:689-692` (`embedderFor`) contra `engine.go:488-491` (`LoadModel`) y
`engine.go:161-163` (`Resolve`).

`LoadModel` envuelve el error del catálogo con `ErrInvalidRequest` → 400 (correcto: el cliente
eligió un id que no existe). `embedderFor` deja que el error del catálogo llegue al bloque
`if err != nil` y lo envuelve con `ErrModelUnavailable` → **503** (incorrecto: es un error de
configuración o de pedido, no una indisponibilidad temporal).

Y hay un tercer camino: `Resolve("")` (`engine.go:161`) devuelve el error del catálogo **crudo**
(`registry.ErrNotFound`, "model not found: embed"), sin centinela. Un `search` con un
`defaults.embedding` que no existe en el catálogo sale por ahí → el API lo responde **500**.

Un `search` contra una base cuyo `meta.Model` no está en el catálogo devuelve 503 "service
unavailable" cuando el problema es que la base apunta a un modelo inexistente. El cliente va a
reintentar y va a seguir recibiendo 503 para siempre.

Cubierto en `tests.md` → `TestSearchUnknownModelIsModelUnavailable` y
`TestLoadModelUnknownID`.

---

### BUG-12 — `ctx` ignorado en `Load` y `LoadModel` (LOW)

**Dónde:** `engine.go:461`, `engine.go:485`.

Ni `Load` ni `LoadModel` consultan `ctx`. No hay forma de abortar una carga: si el cliente
cancela la request o vence el timeout de 2 min del API, la carga sigue hasta el final (14,7 s +
la construcción de la sesión) y el resultado se descarta. Peor: `Load` sostiene `e.use.Lock()`
durante ese tiempo, así que el error de cancelación se convierte en el BUG-4.

**Arreglo posible.** `ctx.Err()` antes de cargar y propagar el contexto a la factory (la sesión
ONNX no se puede cancelar a mitad, pero al menos no se empieza una carga si el caller ya se fue).

---

### BUG-13 — Dos formatos de clave en la misma respuesta de `Status` (LOW)

**Dónde:** `engine.go:416-421` y `engine.go:430-448`.

`embedders_loaded` contiene las claves del mapa de embedders (`embed:<modelo>/<dims>`) mientras
`rerankers_loaded` contiene los ids pelados (`bge-reranker-v2-m3`), porque `e.rerankers` está
indexado por id y `e.embedders` por clave compuesta. Un cliente que arme un mapa por
`embedders_loaded` y lo aplique a `rerankers_loaded` no va a encontrar la clave.

La asimetría viene del diseño (un reranker no tiene dims) pero la **presentación** debería ser
uniforme: `rerank:<id>` en ambos lados, o el id pelado en ambos.

---

### BUG-14 — `Status.ready` no dice nada sobre los modelos (LOW)

**Dónde:** `engine.go:456`.

```go
st.Ready = e.store.Health(ctx) == nil
```

`ready` es exclusivamente "Qdrant responde". Un daemon con Qdrant sano y **cero** embedder
cargados reporta `ready: true`, y el primer search paga los 14,7 s de carga dentro de la request.
Un readiness check que no mira el estado del motor da un falso verde.

**Por qué importa.** Es la diferencia entre "el daemon está sano" y "el daemon puede responder
una query ahora".

**Arreglo aplicado (2026-11-26, `mod/dims-status`).** El arreglo posibles eran dos: cambiar
`ready` (`ready = store.Health == nil && len(e.embedders) > 0`) o agregar un campo aparte.
Se eligió **el campo aparte**: `Status` gana `degraded` (`json:"degraded"`) y
`degraded_reason` (`json:"degraded_reason,omitempty"`), y `degraded` es
`ready && len(embedders) == 0`.

`ready` **no** cambia de significado: sigue siendo «Qdrant responde». La razón es del
usuario: `/v1/status` es la ruta que leen `argosctl status` y el tool MCP, y cambiarle el
**código HTTP** los rompe (ver `internal/api/bugs.md`, BUG-004). El campo nuevo deja el
código HTTP intacto y le da al cliente la información que le faltaba.

Lo que queda de este bug: el `degraded` es de **todo** embedder, no del que el pedido
pide. Un daemon con el embedder de otra base cargado y no el del default reporta
`degraded: false` y aun así el primer search de esa base paga la carga. El campo dice
"no hay **ningún** embedder", no "falta el que necesito".

---

### BUG-15 — El guard de RAM falla abierto (LOW)

**Decisión del usuario (2026-11-26): se acepta por ahora.** El fail-open es explícito y sólo aplica al camino sin medición; cerrarlo dejaría sin poder cargar modelos a cualquier host sin cgroup legible. La medición por componente queda como trabajo futuro.

**Estado:** ⚠️ **arreglado a medias** — el *fail-open* ahora es **explícito** y solo aplica al
caso "no pude medir". El caso "no hay memoria" (`available = 0`) **bloquea**.

**Dónde:** `engine.go:840`.

```go
available := resources.UnknownRAMMB            // -1 = "no pude medir"
if e.ramAvailable != nil {
    available = e.ramAvailable()
}
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
```

Si `ramAvailable()` devuelve `-1` (`resources.UnknownRAMMB`: no se pudo leer la RAM del host, o
`e.ramAvailable == nil`), la condición es falsa y **el modelo se carga igual**, sin aviso. Un
host donde `/proc/meminfo` no es legible queda sin protección de memoria.

Es una decisión defendible (preferir funcionar a no funcionar), pero debería ser explícita: hoy
es indistinguible de "hay RAM de sobra".

**Lo que arregló este cambio.** Antes `0` significaba las dos cosas —"no pude leer" y "no
queda ni un byte"— y el guard resolvía la ambigüedad en la dirección que dejaba pasar la
carga: un cgroup **agotado** (`available = 0`) no bloqueaba (**BUG-11** de
`internal/resources`). Ahora los dos casos son números distintos: `-1` = desconocido (no
bloquea, política explícita) y `0` = agotado (bloquea). Cubierto por `TestCheckRAM`
(`internal/service/lifecycle_test.go`).

**Lo que queda abierto.** El `-1` sigue siendo fail-open: si la medición falla, la carga pasa
sin aviso ni log. Un host con `/proc/meminfo` ilegible queda sin protección de memoria.

---

### BUG-16 — El guard de RAM no se puede ajustar en producción (LOW)

**Dónde:** `engine.go:126` (campo), `engine.go:153` (asignación), `engine.go:802` (uso).

`ramAvailable` es un campo **no exportado** del `Engine`. En producción vale
`resources.AvailableRAMMB` y no hay forma de cambiarlo: no hay env var, no hay campo de config,
no hay parámetro de `New`. Solo los tests del mismo paquete lo tocan.

Un operador con 4 GB de RAM y un modelo que declara `ram_mb: 1856` no tiene forma de decir
"cargá igual y ajustate" ni "no cargues". Lo único que hay es reindexar con otro modelo.

**Relacionado (encargo):** el guard no distingue indexar de consultar. `RAMMB` es el pie del
modelo resident, no el costo de una query: una consulta una vez cargada la sesión consume mucho
menos que 1856 MB, así que el margen de 256 MB es holgado para consultar. Al revés, durante una
indexación por lotes el pico de memoria **por encima** del modelo resident depende del tamaño de
lote, que no está en el catálogo y no lo mira el guard. Verificación pendiente fuera de este
módulo: el tamaño de lote vive en `internal/embed` (fuera del alcance de este encargo).

**Arreglo posible.** `ARGOS_RAM_HEADROOM_MB` / `ARGOS_RAM_MIN_MB` o campos en `config.Resources`.

---

### BUG-17 — `str()`/`num()` silencian los payloads inesperados (LOW)

**Dónde:** `engine.go:812-843` (`toHits`, `str`, `num`).

`str()` hace `v.(string)` con el `ok` descartado: cualquier otro tipo → `""`. `num()` acepta
`int64`, `int` y `float64`, y cualquier otra cosa → `0`. Un payload de Qdrant con `"path"` como
`nil`, o con `"tokens"` como `string`, produce un `Hit` con `path` vacío y `tokens: 0` que se
devuelve al cliente como si fueran valores válidos. `Hit.Path` además no lleva `omitempty`
(`engine.go:82`), así que el campo vacío se serializa igual.

No hay test que cubra `toHits` con payloads raros: los hits de test siempre traen los cuatro
campos con el tipo esperado.

---

### BUG-18 — El guard de RAM comparte centinela con el resto de los fallos de carga (MEDIUM)

**Dónde:** `engine.go:797-810` (`checkRAM`) y `engine.go:714-716` (el envoltorio).

**Qué se rompe.** `embedderFor` envuelve **todos** los fallos de carga con el mismo centinela:

```go
if err != nil {
    e.metrics.Inc("argos_model_load_total", runtime.Labels{"model": t.ModelID, "state": "error"})
    return nil, fmt.Errorf("%w: %v", ErrModelUnavailable, err)
}
```

Ese `err` puede ser cualquiera de cuatro cosas: el guard de RAM, un id de modelo que no está
en el catálogo, una factory que devuelve `(nil, nil)`, o un error de ONNX al crear la sesión.
Las cuatro salen como `ErrModelUnavailable` → **503** en el API, con el mensaje en el body.

**Por qué importa.** El 503 le dice al cliente "reintentá, es transitorio". Para tres de los
cuatro casos eso es falso: reintentar va a fallar igual, y el mensaje es la única pista que
queda. El caso peor es el guard de RAM: "RAM insuficiente" es un diagnóstico de la máquina, no
del modelo, y un cliente que lo recibe como 503 no tiene forma de saber que la solución es
bajar la carga o cambiar de modelo.

El caso inverso — un modelo inexistente en el catálogo que sale como 503 — está en BUG-11.

**Arreglo posible (no aplicado).** Un centinela propio para el guard
(`ErrInsufficientRAM`), mapeado a **503** con un mensaje que diga qué hacer, o a **429** si se
prefiere "pedido demasiado grande para esta máquina". Los fallos de catálogo deberían ser 400
(BUG-11).

---

### BUG-19 — El timeout del embedder se ve distinto según dónde falle (MEDIUM)

**Dónde:** `internal/service/engine.go:305` y `engine.go:740`.
**Qué se rompe:** el camino del embed envuelve con `%w: %v`, así que descarta el error original: un
`context.DeadlineExceeded` se convierte en `ErrModelUnavailable` y el llamador ya no puede distinguir
"el modelo no está" de "tardó demasiado". El camino de la fábrica (`engine.go:740`) sí usa `%w: %w` y
conserva el sentinel. **El mismo timeout se reporta distinto según el punto de falla.**
**Cómo se reproduce:** `Factories.Embedder` que devuelve `context.DeadlineExceeded` → `errors.Is(err,
context.DeadlineExceeded)` es true; el embed de una consulta que expira → es false.
**Impacto:** la capa HTTP decide con `errors.Is`. Como chequea `ErrModelUnavailable` antes que los
sentinelas de contexto (`api/server.go:134-139`), un timeout puede responder 503 en vez de 504. Es
cosmético para el operador y relevante para un cliente que reintenta: 503 invita a reintentar ya, 504
invita a esperar.
**Fix propuesto:** usar `%w: %w` en los tres wraps del motor y ordenar el `switch` del API para mirar
los sentinelas de contexto primero. Test que lo cubre: `TestSearchEmbedErrorDoesNotCarryTheContextSentinel`
(documenta hoy el camino que sí conserva el sentinel).

### BUG-20 — La colección que no existe salía como "RAM insuficiente" (HIGH)

**Dónde:** `internal/service/engine.go:325` (el `embedderFor` antes del store).
**Qué se rompía:** `Engine.Search` construía el embedder **antes** de tocar la colección. El guard
de RAM vive en la carga del modelo: con poca RAM el guard rechazaba la carga y el error que salía
era "RAM insuficiente", cuando la causa real era que la colección no existía. El usuario pedía
memoria para un problema de índice.
**Cómo se reproduce:** un store sin la colección y un guard que rechace la carga → el error es
`ErrInsufficientRAM`, no `ErrCollectionNotFound`.
**Impacto:** es el bug que el `internal/mcp` reportaba como "el sistema miente sobre la causa": un
agente que recibe "RAM insuficiente" busca memoria y nunca descubre que falta el índice.
**Fix (aplicado, `mod/errores-default`):** el store gana `CollectionExists` y el motor lo consulta
**antes** de `embedderFor` (`Engine.checkCollection`). Si la colección no está, el error es
`ErrCollectionNotFound` con el nombre de la colección y un hint. Si el store no puede contestar,
el error es `ErrStoreUnavailable` (no "no está"): "no sé" no es "no está".
**Tests:** `TestSearchSaysTheCollectionIsMissingBeforeLoadingTheModel`,
`TestSearchWithAMissingCollectionDoesNotTouchTheModel`,
`TestSearchWithoutACollectionConfiguredIsAnInvalidRequest`,
`TestSearchTellsWhichCollectionIsMissing` (`collection_test.go`).

## Refactors propuestos (no aplicados)

Ninguno se hizo en este ciclo — el encargo es explícito: no tocar código de producción.

1. **Extraer la construcción del response** (`engine.go:343-372`): el bloque final mezcla filtrado,
   etiquetado y armado. Con estados intermedios (`pool`, `candidates`, `selected`) el flujo se
   lee solo y se puede testear por partes.
2. **Un tipo `modelKey` con su método `String()`** en vez de `fmt.Sprintf("embed:%s/%d", ...)`
   repetido en `embedderFor` (`engine.go:665`) y `UnloadModel` (`engine.go:521`). Hoy el prefijo
   `"embed:"` está escrito a mano en dos lugares y el `prefix` de `UnloadModel` depende de que
   el formato no cambie.
3. **`failures map[string]error` con TTL** para BUG-6: separa "no se pudo cargar" de "se está
   cargando" y da un estado estable en `Status`.
4. **Contador `residentMB`** en el `Engine` para BUG-3: el guard pasa a ser un presupuesto, no
   una comparación suelta.
5. **Una sola función de código HTTP:** el API tiene un `switch` de centinelas
   (`internal/api/server.go:70-81`). Si el motor crecen los centinelas, el switch crece con él
   y el 500 por default se vuelve un agujeros silencioso. Un `StatusCode() int` en el error
   (o un helper `service.HTTPStatus(err)`) deja el mapeo en un solo lugar y testeable desde el
   motor.

---

## Lo que se verificó y **no** es bug

- **El error de `embedderFor` sí se cachea en `states[key]` como `"error"`** — el encargo pedía
  verificarlo. Se cachea el *estado*; lo que **no** se cachea es el *error*, y por eso hay
  reintentos (BUG-6).
- **`states[key].Error` no bloquea nada.** No hay ninguna lectura de `states` en el camino de
  decisión de `embedderFor`; el estado es puramente informativo.
- **La segunda carga del mismo `(modelo, dims)` es O(1).** Confirmado: el primer check del mapa
  en `engine.go:667` devuelve sin volver a la factory.
- **La fusión entre bases no está rota por la fórmula.** La fórmula
  `1.0 / float64(60+rank+1)` es RRF correcto con `k=60` y rank 0-based. Lo que está roto es la
  **clave** (BUG-1), no el score.
- **`Status` no se bloquea durante una carga.** El health check corre después de liberar `e.mu`
  (`engine.go:452-456`) y la factory corre fuera del lock. Correcto, y hay test.
- **La carga de dos modelos distintos puede ir en paralelo.** `loadLocks` es por clave
  (`engine.go:786-795`), no global. Correcto.
- **`trimHeap` no hace nada en plataformas sin cgo** (`trim_other.go`). Es una limitación
  aceptada: el RSS queda alto hasta que el proceso termina. No es un bug.
