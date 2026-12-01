# `internal/service` — el motor de Argos

## Qué es y por qué existe

Paquete con **una sola responsabilidad**: mantener vivos los modelos pesados (embedder y
reranker) y orquestar una búsqueda híbrida sobre ellos. Es la pieza que faltaba entre el CLI y
los módulos `store`, `embed`, `rerank`, `chunk` y `sparse`.

El CLI carga el modelo en cada comando: correcto para administrar, pésimo para buscar. El motor
resuelve eso con una sola regla:

> **Un embedder por par `(modelo, dims)`, cargado una vez y reutilizado.**

El `Engine` es un orquestador. No sabe nada de ONNX, de Qdrant ni de HTTP: recibe interfaces
(`Embedder`, `Store`, `Reranker`) y las fábricas que las construyen (`Factories`). Los tests
inyectan dobles; `main` inyecta ONNX real.

```go
e := service.New(cfg, catalog, store, service.Factories{
    Embedder: func(m registry.Model, dims int) (service.Embedder, error) { /* ORT */ },
    Reranker: func(m registry.Model) (service.Reranker, error) { /* ORT */ },
})
```

**Costo medido en esta máquina:** la primera carga tarda **≈ 14,7 s** y deja **≈ 1,66 GB** de
memoria anónima residente; la segunda llamada al mismo `(modelo, dims)` tarda **0,00 s**
(acierto de mapa). Ese es el motivo de existir del motor.

## Qué NO hace

- **No embebe por su cuenta.** `internal/embed` produce los vectores: acá sólo se le pide un
  embedder ya cargado y se le pregunta por el vector de la query.
- **No reranquea por su cuenta.** `internal/rerank` es el que puntúa los pasajes: acá se lo pide
  y se aplica el reordenamiento.
- **No habla con Qdrant.** `internal/store/qdrant` es el store: acá se le pide una búsqueda y se
  recibe la lista de hits.
- **No indexa.** Eso es `internal/ingest`: el motor no escribe puntos ni lee el vault.
- **No persiste el estado de los modelos.** El estado vive en memoria, en el proceso: si el
  daemon muere, los modelos se vuelven a cargar.
- **No es el servidor HTTP.** `internal/api` traduce requests a llamadas del motor y devuelve
  JSON; acá no hay ninguna ruta ni ningún handler.
- **No implementa los adapters de sus puertos.** `Embedder`, `Store` y `Reranker` son interfaces
  declaradas acá (`engine.go:44-62`); las implementaciones reales están en `internal/embed`,
  `internal/store/qdrant` e `internal/rerank`.

## Features

### La superficie pública

- **Entrada:** un `config.Config` (la config del daemon), un `*registry.Catalog` (el catálogo de
  modelos), un `Store` (el backend de búsqueda) y unas `Factories` (las que construyen embedder y
  reranker). De ahí en adelante, cada método recibe su propio pedido.
- **Salida:** el `*Engine` con la superficie de abajo: `Search` devuelve un `SearchResponse`,
  `Status` un `Status`, `Load`/`LoadModel`/`UnloadModel` un error o nada, `Unload` nada, `Metrics`
  el texto Prometheus, `Ready` un error y `Resolve` un `Target`.
- **Errores:** los de cada método, con los cinco centinelas de más abajo: `ErrInvalidRequest`,
  `ErrModelUnavailable`, `ErrStoreUnavailable`, `ErrCollectionNotFound` y `ErrInsufficientRAM`.

#### Interfaces (el contrato que el motor inyecta)

| Interfaz | Método | Quién lo implementa en producción |
|---|---|---|
| `Embedder` | `EmbedQuery(ctx, text) ([]float32, error)`, `Dim() int`, `Provider() string` | `internal/embed` (ORT) |
| `Store` | `Search`, `SearchHybrid`, `Health`, `CollectionExists` | `internal/store/qdrant` |
| `Reranker` | `Score(ctx, query, passages) ([]float32, error)`, `Provider() string` | `internal/rerank` (ONNX) |

`Provider()` es lo que el motor expone en `Status.provider`: `"CPU"`, `"CUDA"`, `"ROCM"`,
`"OpenVINO"` o `"mixed"` cuando hay más de un embedder residente.

#### Tipos de datos

| Tipo | Rol |
|---|---|
| `Target` | resolución de una base → `(Name, Collection, ModelID, Dims)` |
| `SearchRequest` / `SearchResponse` / `Hit` | contrato HTTP (tags JSON) |
| `ModelStatus` | ciclo de vida de **un** modelo: `not_loaded \| loading \| ready \| error` |
| `Status` | foto del motor: `collection`, `model`, `embedders_loaded`, `rerankers_loaded`, `provider`, `models`, `ready`, `degraded`, `degraded_reason`, `warnings`, `rss_mb` |
| `Engine` | el motor. `New(cfg, catalog, store, factories)` |

`SearchRequest` acepta: `query`, `db` (nombre o lista `a,b` o `"all"`), `dbs` (lista),
`model` (filtro o `"all"`), `exclude_dbs`, `k`, `max_per_file`, `min_score`, `rerank`
(`auto|on|off`), `mode` (`dense|hybrid`, vacío = config), `rerank_depth`, `filter`.

### `Target` y la clave del cache

- **Entrada:** nada: `Target` es el resultado de resolver una base, no una entrada del llamador.
- **Salida:** un `Target` con `Name`, `Collection`, `ModelID` y `Dims`, y de ahí la clave del
  embedder: `embed:<modelo>/<dims>`.
- **Errores:** ninguno aquí: los errores de la resolución salen de `Resolve` y de `targets`, y
  están en su propia sección.

```go
type Target struct {
    Name       string // base lógica ("notas")
    Collection string // colección de Qdrant
    ModelID    string // id del catálogo ("nomic-embed-text-v1.5")
    Dims       int    // tamaño del vector
}
```

`Target` es la **unión** de "dónde busco" (collection) y "con qué" (modelo + dims). Se resuelve
en dos pasos:

- `Resolve("")` → el default de la config: `cfg.Defaults.Embedding`, `cfg.Index.Collection` y
  `cfg.Index.Dims`; si `cfg.Index.Dims == 0` se usa `model.EffectiveDims()`. Si el modelo
  default **no está en el catálogo**, el error sale con `ErrInvalidRequest`: es un pedido
  inválido (400), no una indisponibilidad (503). Si la **colección está vacía** (el default:
  no hay colección hasta que se crea una base), el error también es `ErrInvalidRequest`, con
  el mensaje que dice qué configurar.
- `Resolve(nombre)` → lee `internal/db`: la base registrada trae su `Collection`, `Model` y
  `Dims` ya resueltos en el momento del indexado. Si la base **no existe**, el error también
  sale con `ErrInvalidRequest`, no con un 500.

#### La clave: `embed:<modelo>/<dims>`

```go
key := fmt.Sprintf("embed:%s/%d", t.ModelID, t.Dims)   // engine.go:680
```

El `map[string]Embedder` del motor se indexa por esa clave. **Los dims son parte de la
identidad del embedder**: el mismo modelo con `dims=512` y `dims=1024` son **dos sesiones
ONNX distintas**, porque la salida del modelo se trunca a distinto tamaño y la sesión se
construye con esa forma.

Consecuencias prácticas:

| Cambio | Efecto |
|---|---|
| Cambiar el modelo | clave nueva → carga otra sesión |
| Cambiar los dims | clave nueva → carga otra sesión (~1,66 GB) |
| Cambiar la colección | **no** cambia la clave → el embedder se reusa |
| Cambiar la query | **no** cambia la clave → el embedder se reusa |

Los rerankers usan la clave `rerank:<id>` en `states`, pero se indexan por `id` pelado en su
propio mapa (`e.rerankers[id]`) — asimetría deliberada: un reranker no tiene dims.

### Ciclo de vida del embedder

- **Entrada:** un `Target` (modelo y dims) y el `context.Context` de la llamada, que se usa para
  el contexto de la carga.
- **Salida:** el `Embedder` de esa clave, listo para `EmbedQuery`. Si ya estaba cargado, se
  devuelve el que estaba (O(1), sin volver a construir la sesión ONNX).
- **Errores:** `ErrInvalidRequest` si el modelo no está en el catálogo (sale pelado, sin
  envolver); `ErrModelUnavailable` en cualquier otro fallo de carga —el guard de RAM o la
  factory—, siempre envuelto con `fmt.Errorf("%w: %w", ...)`, así que el error original queda en
  la cadena de causas. Un fallo **no** se cachea: el estado queda en `"error"` y el próximo
  intento reintenta la carga completa.

`embedderFor(t Target)` (`engine.go:679-746`) es la única puerta de entrada:

```
embedderFor(target)
  ├─ e.mu.Lock()
  │    ├─ ¿existe embed:<modelo>/<dims>?  → devolver (O(1), sin factory)
  │    └─ no → seguir
  ├─ e.mu.Unlock()
  ├─ lk := e.loadLockFor(key)      // un mutex POR clave
  ├─ lk.Lock()                    // serializa cargas del mismo modelo
  ├─ e.mu.Lock()
  │    ├─ ¿existe ya?  → otro lo cargó mientras esperábamos → devolver
  │    └─ no → states[key] = &ModelStatus{State:"loading"};  unlock
  ├─ m, err := e.catalog.Get(t.ModelID)
  ├─ err = e.checkRAM(m)                    ← el guard
  ├─ emb, err = e.fact.Embedder(m, t.Dims)  ← la parte cara
  ├─ e.mu.Lock()
  │    ├─ ok  → e.embedders[key] = emb; state = "ready"; state.LoadMS = ...
  │    └─ err → state = "error"; state.Error = err.Error()
  └─ unlock → métricas → devolver
```

Los puntos que importan:

1. **El mutex de carga es por clave.** `loadLocks map[string]*sync.Mutex`. Dos modelos
   distintos cargan en paralelo; el mismo modelo serializa y el segundo que llega se
   encuentra el embedder ya listo (doble check bajo `lk`).
2. **La carga cara NO ocurre bajo `e.mu`.** `e.mu` protege los mapas; la sesión ONNX se
   construye fuera del lock. Por eso `Status` puede reportar `"loading"` mientras el modelo
   carga, y no se bloquea (test: `TestStatusDoesNotBlockWhileModelLoads`).
3. **`e.use` (RWMutex) serializa unload vs. search.** `Unload`, `UnloadModel` y `Load*` toman
   `e.use.Lock()`; `Search` toma `e.use.RLock()`. Un unload no puede matar una sesión en uso.
4. **El error no se cachea como bloqueo.** Un fallo deja `states[key].State = "error"` y
   `states[key].Error = <mensaje>`, pero **no** mete nada en `e.embedders`: el próximo intento
   reintenta la carga completa (re-checkea RAM y vuelve a llamar a la factory). El estado
   "error" es informativo, no un circuit breaker.
5. **Sin unload automático.** El motor no expulsa modelos por presión de memoria: los
   embedders vivos son los que se pidieron. `Unload` / `UnloadModel` son explícitos.

### `checkRAM`: el guard que dice "RAM insuficiente"

- **Entrada:** el `registry.Model` que se quiere cargar: el guard lee su coste declarado en RAM.
- **Salida:** nada: es una comprobación, no una operación. Si la memoria alcanza, devuelve `nil`
  y la carga sigue.
- **Errores:** `ErrInsufficientRAM` si el modelo necesita más RAM de la disponible contando el
  margen de 256 MB. Un modelo sin coste declarado (`RAMMB <= 0`) nunca es bloqueado, y una RAM
  que no se pudo medir (`-1`) **no** bloquea: el guard falla abierto.

```go
const ramHeadroomMB = 256   // engine.go:41

func (e *Engine) checkRAM(m registry.Model) error {
    if m.Specs.RAMMB <= 0 { return nil }               // modelo sin coste declarado
    available := resources.UnknownRAMMB                 // -1 = "no pude medir"
    if e.ramAvailable != nil { available = e.ramAvailable() }  // inyectable en tests
    if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
        return fmt.Errorf("%w: RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB",
            ErrInsufficientRAM, m.ID, m.Specs.RAMMB, ramHeadroomMB, available)
    }
    return nil
}
```

Reglas:

- El presupuesto es `Specs.RAMMB` (del catálogo) **+ 256 MB de margen**.
- El margen existe porque la sesión no es el único consumidor: hay arena de ONNX, el tensor de
  entrada, el `malloc` de Go y el proceso del daemon.
- `RAMMB <= 0` → sin guard (el catálogo no declara coste para ese modelo).
- `available >= 0` y el presupuesto no entra → **bloquea**, con el centinela
  `ErrInsufficientRAM`. Un `available` de 0 significa "no queda ni un byte" y bloquea.
- `available == -1` (`resources.UnknownRAMMB`) → **fail-open**: si no se puede leer la RAM del
  host, se carga igual. Es una política explícita, no una ambigüedad: el valor desconocido y el
  valor cero son números distintos.
- `e.ramAvailable` es un `func() int` inyectable. En producción vale
  `resources.AvailableRAMMB`; en los tests se reemplaza por un closure.

El guard tiene su **propio centinela**, `ErrInsufficientRAM` (`engine.go:38`), que además
satisface `errors.Is(err, ErrModelUnavailable)`: la capa HTTP sigue respondiendo 503 sin
tener que saber del centinela nuevo, y un llamador que sí lo conoce puede distinguir "esta
máquina no tiene RAM" de "el modelo no existe" o de "la sesión falló".

#### El guard es por modelo, no global

Cada carga evalúa la RAM **en ese momento**, contra el total disponible. El motor **no lleva
cuenta de lo que ya tiene cargado**: con dos modelos de 1,66 GB resident y `available = 1,8 GB`,
el segundo carga porque `1,66 GB + 256 MB < 1,8 GB`… y el proceso termina con 3,3 GB de
memoria anónima residente. Ver BUG-3 en `bugs.md`.

### `Search`: el pipeline

- **Entrada:** un `SearchRequest` y el `context.Context` de la llamada. `Query` es lo único
  obligatorio; el resto tiene defaults (`K` 20, `MaxPerFile` 2, `Rerank` `"auto"`) y `Mode` vacío
  se resuelve con la config.
- **Salida:** un `SearchResponse` con `query`, `db`, `collection`, `model`, `mode`, `elapsed_ms`,
  `hits[]` y `warnings[]`. Los hits vienen del store, se fusionan, se reranquean (si corresponde)
  y se filtran por `min_score` y `max_per_file`.
- **Errores:** `query vacía` si la query viene en blanco; `ErrInvalidRequest` si el `mode` no es
  `dense` ni `hybrid`, si el selector no matchea ninguna base, si la base o el modelo no
  existen o si no hay colección configurada; `ErrCollectionNotFound` si la colección resuelta no
  está en el store; `ErrModelUnavailable` si el embedder no se puede cargar o falla la
  inferencia; `ErrStoreUnavailable` si el store falla; el error del contexto si se cancela.

```
Search(ctx, req)
  ├─ e.use.RLock()                       ← bloquea unload
  ├─ ¿query vacía?  → error
  ├─ defaults: K=20, MaxPerFile=2, Rerank="auto"
  ├─ mode: "" → cfg.Search.Hybrid ? "hybrid" : "dense"; inválido → ErrInvalidRequest
  ├─ pool := K * 3                       ← candidatos por base
  ├─ targets(req)                        ← resolución del selector
  ├─ sv := sparse.Encode(query)          ← índices/valores BM25
  ├─ por cada target:
  │    ├─ checkCollection(collection)    ← preflight: ¿está la colección?
  │    ├─ emb := embedderFor(target)      ← carga perezosa
  │    ├─ vec := cache[modelo/dims] ?? emb.EmbedQuery(query)   ← 1 embed por modelo+dims
  │    └─ store.Search | store.SearchHybrid  → ErrStoreUnavailable si falla
  ├─ results := fuseHits(targets, ranked) ← fusión RRF
  ├─ rerank (si Rerank != "off")         ← reordenamiento
  ├─ filtro: MinScore, MaxPerFile, corte en K
  └─ SearchResponse{Query, Mode, ElapsedMS, Hits, Warnings, DB, Collection, Model}
```

Detalles que no son evidentes en la lectura:

- **El embed de la query se cachea por `(modelo, dims)` dentro de la request**
  (`queryVectors map[string][]float32`). Con 5 bases del mismo modelo, **una** inferencia.
  Con bases de modelos distintos, una inferencia por modelo.
- **`pool = K * 3`** = sobremuestreo para que el rerank y el `max_per_file` tengan material.
- **`MaxPerFile` agrupa por `DB + "|" + Path`** → 2 chunks por archivo por base.
- **`MinScore` se compara contra el score fusionado**, que es una escala RRF (≈ 0,016), no una
  similitud. Ver BUG-2.
- **`Warnings`** es el canal de degradación suave: si el reranker no está disponible y el
  modo es `auto`, la búsqueda **igual devuelve resultados** y lo dice en `warnings`.
- **`ElapsedMS`** se mide desde la entrada de `Search`, incluye la carga del modelo. En la
  primera query tras un arranque son ~14 s; después, milisegundos.

### Resolución de targets: `Resolve` y `targets`

- **Entrada:** el selector del `SearchRequest`: `db` (nombre, lista `a,b` o `"all"`), `dbs` (lista),
  `model` (filtro o `"all"`) y `exclude_dbs`.
- **Salida:** la lista de `Target` contra los que se busca. Con un solo target, la respuesta lleva
  su `db`, `collection` y `model`; con varios, `"all"`, `"all"` y `"mixed"`.
- **Errores:** `ErrInvalidRequest` si la base no existe, si el modelo default no está en el
  catálogo, si la colección por defecto está vacía o si ningún target coincide con el selector; `no hay bases registradas` si el
  registro de bases está vacío; y el error de `internal/db` si la lista de bases no se puede leer.

`Resolve(name)`:

- `name == ""` → default de la config. `Target{Name:"default", Collection: cfg.Index.Collection,
  ModelID: cfg.Defaults.Embedding, Dims: cfg.Index.Dims || model.EffectiveDims()}`. Si
  `cfg.Index.Collection` está vacía, falla con `ErrInvalidRequest` (no hay nada que
  resolver).
- `name != ""` → busca la base en `internal/db`. Si no existe, el error sale con
  `ErrInvalidRequest` (400 en el API), no con un 500.

`targets(req)` implementa el selector:

| Selector | Resultado |
|---|---|
| sin `db`, sin `model`, sin `exclude_dbs` | el default (`Resolve("")`) |
| `db` con un solo nombre | esa base |
| `db: "a,b"` / `dbs: [...]` | esas bases |
| `db: "all"` | todas las bases registradas |
| `model: "X"` | las bases cuyo `meta.Model == "X"` (o todas si `"all"`) |
| `exclude_dbs: [...]` | quita bases del resultado |

Si el selector no matchea nada → `ErrInvalidRequest` ("ningún target coincide"). Si no hay
ninguna base registrada → error plano "no hay bases registradas".

### Fusión RRF

- **Entrada:** los `Target` buscados y los rankings que devolvió el store para cada uno.
- **Salida:** una lista de `Hit` fusionada y reordenada por RRF: la contribución de cada
  appearance es `1/(60+rank+1)`, y un chunk que aparece en dos bases suma ambas contribuciones.
- **Errores:** ninguno: es una función pura sobre lo que el store ya devolvió.

```go
func fuseHits(targets []Target, ranked [][]runtime.Hit) []Hit {
    ...
    key := h.DB + "|" + h.Path + "|" + fmt.Sprint(h.ChunkIndex)   // engine.go:405
    contribution := 1.0 / float64(60+rank+1)                        // engine.go:406
    ...
}
```

La fórmula es la **reciprocal rank fusion** clásica:

```
score(chunk) = Σ_listas 1 / (60 + rank_lista)
```

- `60` es la constante `k` de Cormack et al. (2009): suaviza la diferencia entre rank 1 y
  rank 2 y hace que un chunk que aparece en dos listas valga más que una coincidencia aislada.
- `rank` es 0-based dentro de cada lista, así que `1/(60+rank+1)` = `1/(60+rank₁)` con rank
  1-based. La primera posición aporta `1/61 ≈ 0,01639`.
- La clave de fusión es `DB + "|" + Path + "|" + ChunkIndex`.

**Detalle importante:** el `DB` forma parte de la clave, así que el mismo chunk en **dos bases
distintas son dos resultados**, no uno con doble score. La acumulación de contribuciones
(= "la coincidencia entre índices independientes es una señal más fuerte") solo puede ocurrir
dentro de una misma base. El comentario de `fuseHits` describe la intención; el código hace
otra cosa. Ver BUG-1 en `bugs.md`.

Además, la fusión **reemplaza** el score original del vector por el score RRF (`h.Score =
merged[k].score`), incluso en modo `dense` de una sola base. Ver BUG-2.

### Rerank

- **Entrada:** el campo `Rerank` del pedido (`auto`, `on` u `off`), el `RerankDepth`, y los
  resultados ya fusionados.
- **Salida:** los mismos hits con el score del reranker y reordenados, hasta la profundidad pedida.
  Si el reranker devuelve un score por pasaje, se reordena; si devuelve otra cantidad de scores, se
  deja el orden de fusión (sin warning).
- **Errores:** con `Rerank: "on"` y sin reranker, `ErrModelUnavailable` (503). Con `Rerank:
  "auto"` y sin reranker, **no** es error: se sigue con los resultados densos y se agrega el
  warning `"reranker no disponible: ..."`. Si el reranker falla al puntuar, el error se agrega como
  warning `"reranker: ..."` y la búsqueda continúa.

- `Rerank: "off"` → no se carga ni se llama al reranker.
- `Rerank: "on"` → si no hay reranker, **error** `ErrModelUnavailable` → **503**.
- `Rerank: "auto"` (default) → si no hay reranker, se sigue con los resultados densos y se
  agrega el warning `"reranker no disponible: ..."`.

Profundidad: `rerank_depth`; si es `<= 0` o `> len(results)`, se rerankea **todo** el set
fusionado (`depth = len(results)`). El reranker devuelve un score por pasaje; solo se
reordena si `len(scores) == depth` (si no, se deja el orden de fusión, sin warning — BUG-8).

El reranker se cachea por `id` en `e.rerankers`; la carga pasa por el mismo
`loadLockFor("rerank:"+id)` que los embedders.

### Errores centinela y su mapeo HTTP

- **Entrada:** ninguna: esta sección es el contrato de errores del motor, no una operación.
- **Salida:** ninguna.
- **Errores:** los cuatro centinelas que el motor produce y el status HTTP que cada uno vale. Todo
  error que el cliente pueda provocar tiene que ser `ErrInvalidRequest` (400): un 500 por un typo
  del cliente es un bug.

```go
var (
    ErrInvalidRequest      = errors.New("invalid request")     // engine.go:30
    ErrModelUnavailable    = errors.New("model unavailable")   // engine.go:31
    ErrStoreUnavailable    = errors.New("store unavailable")   // engine.go:32
    ErrCollectionNotFound  = errors.New("collection not found")// engine.go:36
    ErrInsufficientRAM     = errors.New("insufficient ram")    // engine.go:42
)
```

`internal/api/server.go` mapea:

| Centinela | HTTP | Significado para el cliente |
|---|---|---|
| `ErrInvalidRequest` | **400 Bad Request** | el request está mal (modo inválido, selector vacío, base o modelo inexistente) |
| `ErrModelUnavailable` | **503 Service Unavailable** | el modelo no se pudo cargar: RAM, catálogo, ONNX |
| `ErrStoreUnavailable` | **502 Bad Gateway** | Qdrant no respondió o falló |
| `context.Canceled` / `context.DeadlineExceeded` | **504 Gateway Timeout** | el cliente cortó o venció el timeout de 2 min |
| cualquier otro | **500** | bug |

**Este mapeo es el contrato con el cliente.** Reglas que hay que respetar al tocar el motor:

1. Todo error que el cliente pueda provocar (selector inválido, modo inválido, base que no
   existe, modelo que no está en el catálogo) debe ser `ErrInvalidRequest` → 400. Un 500 por
   un typo del cliente es un bug.
2. Un fallo de Qdrant → **502**, nunca 500: el problema es del backend, no de Argos.
3. Un fallo al cargar un modelo → **503**: es transitorio por definición (el daemon puede
   reintentar, o el operador puede bajar la carga).
4. **El mensaje viaja con el status.** `http.Error(w, err.Error(), status)`: el texto que ve el
   usuario es el del error del motor. Por eso "RAM insuficiente" aparece en el `body` de un 503.
5. El envoltorio de la carga es `fmt.Errorf("%w: %w", ErrModelUnavailable, err)`: `errors.Is`
   funciona para los dos centinelas (el original y el de arriba), así que el mensaje original
   **sí** queda en la cadena de causas.

### Descarga y ciclo de vida de las sesiones

- **Entrada:** el `kind` o el `id` del modelo, según la operación, y el `context.Context` en las
  que lo necesitan (`Load` y `LoadModel`).
- **Salida:** nada de valor: lo que devuelven es el efecto (o el error). `Load` precarga el
  default; `LoadModel` precarga una entrada del catálogo (para embeddings, todos los dims que
  usan las bases registradas de ese modelo); `UnloadModel` cierra solo las sesiones de ese
  modelo; `Unload` cierra embedders y/o rerankers; `Close` cierra todo.
- **Errores:** `Load` con un `kind` desconocido da `modelo desconocido "x" (embed|rerank|all)`;
  `LoadModel` y `UnloadModel` con un id que no está en el catálogo dan `ErrInvalidRequest`; una
  carga fallida da `ErrModelUnavailable`. `Unload` y `UnloadModel` son idempotentes: descargar
  un modelo que no está cargado no es error.

| API | Efecto |
|---|---|
| `Load(ctx, "embed"\|"rerank"\|"all")` | precarga el default (o todos). `kind` desconocido → error |
| `LoadModel(ctx, id)` | precarga una entrada del catálogo. Para embeddings carga **todos los dims usados por las bases registradas** de ese modelo (`dimsForModel`), para que un `search --db` posterior no pague la sesión |
| `UnloadModel(id)` | cierra **solo** las sesiones de ese modelo. Idempotente |
| `Unload(kind)` | cierra embedders y/o rerankers |
| `Close()` | cierra todo y vacía los mapas (no reinicia `states`) |
| `Ready(ctx)` | `store.Health(ctx)` |
| `Status(ctx)` | foto del motor (ver abajo) |
| `Metrics()` | exposición Prometheus |

`Unload` y `UnloadModel` cierran la sesión **si el embedder implementa `Close() error`** (type
assertion opcional) y luego llaman a `trimHeap()`.

#### `trimHeap`: devolver memoria al SO

```go
//go:build linux && cgo
func trimHeap() { C.malloc_trim(0) }
```

`malloc_trim(0)` devuelve las arenas libres de glibc al kernel. Sin esto, después de descargar
un modelo el RSS sigue alto aunque la memoria sea reutilizable por el proceso (el allocator
retiene). El stub `trim_other.go` (`!linux || !cgo`) es un no-op: en macOS/Windows o con
`CGO_ENABLED=0` la llamada simplemente no existe y el RSS queda alto hasta que el proceso
termine. Es una limitación, no un bug.

#### `Status`

```json
{
  "collection": "argos",
  "model": "nomic-embed-text-v1.5",
  "embedders_loaded": ["embed:nomic-embed-text-v1.5/768"],
  "rerankers_loaded": ["bge-reranker-v2-m3"],
  "provider": "CUDA",
  "models": [{"key": "embed:.../768", "state": "ready", "provider": "CUDA", "load_ms": 14712}],
  "ready": true,
  "degraded": false,
  "warnings": ["qwen3-embed-0.6b está cargado dos veces: 512 y 1024 (dos sesiones, dos veces los pesos)"]
}
```

- `provider` es el del embedder si hay uno solo, `"mixed"` si hay varios proveedores distintos,
  vacío si no hay ninguno.
- `ready` = `store.Health(ctx) == nil` (Qdrant responde).
- `degraded` = `ready && len(embedders_loaded) == 0`: Qdrant responde pero no hay embedder
  cargado, así que una búsqueda no tiene con qué trabajar. `degraded_reason` dice por qué
  (`"embedder no cargado"`) y **solo aparece** cuando hay degradación.
- `rss_mb` = `VmRSS` del proceso en MB; `-1` si no se pudo medir. `ModelStatus.rss_mb` es el **delta**
  medido al cargar ese modelo (estimación: se mide el proceso entero, no el modelo), y esa memoria ya
  está dentro del `rss_mb` del proceso.
- `warnings` = estados no fatales que conviene decir: hoy, el mismo modelo residente a dos dims (dos
  sesiones, dos veces los pesos). Se calcula agrupando las claves `embed:<modelo>/<dims>`.
- El health check corre **después** de liberar `e.mu`: un Qdrant lento no bloquea una carga.

### Métricas

- **Entrada:** nada: las métricas se actualizan solas desde el motor.
- **Salida:** `Metrics()` devuelve la exposición Prometheus en texto plano: los contadores y
  histogramas de la tabla, con sus etiquetas.
- **Errores:** ninguno: `Metrics` no puede fallar y no toca el store ni los modelos.

| Métrica | Tipo | Etiquetas |
|---|---|---|
| `argos_search_seconds` | histograma | — |
| `argos_search_total` | contador | `db`, `model` (`all`/`mixed` si hay varias bases) |
| `argos_hits_total` | contador | — |
| `argos_rerank_seconds` | histograma | — |
| `argos_model_load_seconds` | histograma | `model` |
| `argos_model_load_total` | contador | `model`, `state=ready\|error` |
| `argos_model_rss_mb{model}` | delta de RSS al cargar el modelo (gauge) |
| `argos_models_loaded` | gauge | `kind=embed\|rerank` |
| `argos_model_unload_total` | contador | `model` |

## Cómo lo consume otro módulo

```go
// Crea un motor.
func New(cfg config.Config, catalog *registry.Catalog, store Store, fact Factories) *Engine

// Resuelve un nombre de base (o "" para el default de la config) a su target.
func (e *Engine) Resolve(name string) (Target, error)

// Corre una búsqueda.
func (e *Engine) Search(ctx context.Context, req SearchRequest) (SearchResponse, error)

// Foto del motor.
func (e *Engine) Status(ctx context.Context) Status

// Precarga modelos.
func (e *Engine) Load(ctx context.Context, kind string) error
func (e *Engine) LoadModel(ctx context.Context, id string) error

// Cierra sesiones.
func (e *Engine) Unload(kind string)
func (e *Engine) UnloadModel(id string) error

// Estado y cierre.
func (e *Engine) Ready(ctx context.Context) error
func (e *Engine) Metrics() string
func (e *Engine) Close()
```

- **Qué recibe y qué devuelve.** `Search` devuelve una `SearchResponse` con los hits, el modo
  usado, el tiempo transcurrido y los warnings de degradación. `Status` devuelve una struct,
  no un `(v, error)`: si el motor está caído, el status sale igual con lo que se haya podido
  leer.
- **Qué errores puede devolver y cuándo.** `Search` devuelve `ErrInvalidRequest` por un modo
  inválido, un selector que no matchea nada o una base que no existe; `ErrModelUnavailable`
  cuando el modelo no se pudo cargar; `ErrStoreUnavailable` cuando Qdrant falló.
  `LoadModel` y `UnloadModel` devuelven `ErrInvalidRequest` si el id no está en el catálogo o
  no es embedder ni reranker.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Sí: en memoria, en el proceso.
  Los mapas de embedders, rerankers y estados, más los mutex de carga por clave. No toca el
  disco. El estado persistente de los modelos es el catálogo de `internal/registry` y la config;
  el vector del vault es del store.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `internal/api` | La superficie completa: `Search`, `Status`, `Metrics`, `Ready`, `Load`, `LoadModel`, `Unload`, `UnloadModel`. Es el que traduce los errores del motor a códigos HTTP |
| `cmd/argosd` | El motor en el daemon: el servidor HTTP y el ciclo de vida de los modelos |
| `cmd/argosctl` | `Search` para el comando de búsqueda y `Status`/`Ready` para el de estado |

El contrato con la capa HTTP es la struct de entrada y la de salida; el contrato con el store
es la lista de hits con el payload del chunk.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `engine.go` | 999 | El motor: mantiene los modelos pesados vivos, resuelve el selector de bases, arma la búsqueda híbrida, fusiona los resultados, reranquea, expone el estado y las métricas | `Embedder`, `Store`, `Reranker`, `Factories`, `SearchRequest`, `Hit`, `SearchResponse`, `Target`, `Engine`, `ModelStatus`, `Status`, `ErrInvalidRequest`, `ErrModelUnavailable`, `ErrStoreUnavailable`, `ErrCollectionNotFound`, `CollectionNotFoundError`, `ErrInsufficientRAM`, `New`, `Resolve`, `Search`, `Status`, `Load`, `LoadModel`, `Unload`, `UnloadModel`, `Metrics`, `Ready`, `Close` | `internal/config`, `internal/db`, `internal/registry`, `internal/resources`, `internal/runtime`, `internal/sparse` |
| `trim_linux.go` | 12 | Devuelve las arenas libres de glibc al kernel con `malloc_trim`, para que descargar un modelo baje el RSS | — (privado: `trimHeap`) | — (solo cgo) |
| `trim_other.go` | 5 | El stub de `trimHeap` para los sistemas sin cgo o sin Linux: no hace nada | — (privado: `trimHeap`) | — (sin dependencias) |

### Bloques de `engine.go`

| Bloque | Qué resuelve |
|---|---|
| `ErrInvalidRequest`, `ErrModelUnavailable`, `ErrStoreUnavailable`, `ErrCollectionNotFound`, `ErrInsufficientRAM`, `ramHeadroomMB` | Los centinelas que el API traduce a códigos HTTP y el margen de RAM del guard |
| `CollectionNotFoundError` | El error con nombre y hint de la colección que falta: `la colección "X" no existe; creá una base o cambiá index.collection` |
| `Embedder`, `Store`, `Reranker` | Los tres puertos del motor: qué necesita del modelo, del store y del reranker |
| `Factories` | Las dos funciones que construyen los objetos pesados: los tests inyectan dobles, `main` inyecta ONNX |
| `SearchRequest`, `Hit`, `SearchResponse` | El contrato de datos con la capa HTTP |
| `Target`, `Engine`, `ModelStatus` | La base resuelta, el motor con sus mapas y mutex, y el ciclo de vida de un modelo |
| `New` | El ensamblado: mapas vacíos, mutex de carga, registro de métricas y el lector de RAM del host |
| `Resolve` | El nombre de base (o "") al target: default de la config o la base registrada en `internal/db` |
| `targets` | El selector: una base, una lista, todas, por modelo, menos las excluidas |
| `Search` | El pipeline completo: defaults, modo, preflight de la colección, embed cacheado por modelo, búsqueda, fusión, rerank y filtros |
| `checkCollection` | El preflight: pregunta al store si la colección está **antes** de cargar el modelo, para que un "no está" no salga como "insufficient ram" |
| `fuseHits` | La fusión por rank inverso entre las listas de cada base |
| `Status` | La foto del motor: qué está cargado, con qué proveedor y en qué estado |
| `Load`, `LoadModel`, `dimsForModel`, `UnloadModel`, `Unload` | El ciclo de vida: precargar por tipo o por id, y cerrar sesiones |
| `Metrics`, `Ready`, `Close` | La exposición de métricas, el probe del store y el cierre de todo |
| `defaultDims`, `embedderFor`, `rerankerFor`, `rerankerForID`, `loadLockFor`, `checkRAM` | La carga perezosa: la clave del cache, el mutex por clave, el guard de RAM y la fábrica |
| `toHits`, `str`, `num` | La traducción del hit del store al hit de la respuesta, tolerante a un payload inesperado |

## Decisiones

### Un embedder por `(modelo, dims)` en memoria

- **Por qué:** el CLI carga el modelo en cada comando. El motor lo carga una vez y lo reusa: la
  primera búsqueda paga ~14,7 s, las siguientes pagan milisegundos.
- **Alternativa descartada:** un embedder global, redimensionado en caliente. Se descartó porque
  la forma del tensor de salida está fijada al crear la sesión; redimensionar requiere recrear
  la sesión (14,7 s).
- **Costo:** cambiar los dims es cambiar de sesión: el motor puede tener dos sessions del mismo
  modelo vivas a la vez, y cada una paga su RAM.

### El mutex de carga es por clave, no global

- **Por qué:** con varios modelos, un mutex global serializa 14,7 s × N.
- **Alternativa descartada:** un único mutex de carga. Se descartó por lo anterior.
- **Costo:** un `map[string]*sync.Mutex` que crece con los modelos vistos, y la doble
  comprobación bajo el lock para que el segundo que llega no cargue dos veces.

### La carga cara no ocurre bajo el lock de los mapas

- **Por qué:** `e.mu` protege los mapas; la sesión ONNX se construye fuera. Así `Status` puede
  reportar `"loading"` mientras el modelo carga, sin bloquearse.
- **Alternativa descartada:** construir la sesión bajo `e.mu`. Se descartó porque congelaba el
  estado del motor durante 14,7 s.
- **Costo:** el estado "loading" es observable: hay una ventana en la que el modelo todavía no
  está listo y `Status` lo dice.

### La carga de un modelo falla con 400 si no está en el catálogo

- **Por qué:** un id que no existe no se va a cargar nunca. Reintentar no cambia nada: es un
  pedido inválido, no una indisponibilidad.
- **Alternativa descartada:** devolver 503 como cualquier otro fallo de carga. Se descartó porque
  un cliente con backoff exponencial reintentaba un id inválido para siempre.
- **Costo:** el motor tiene que distinguir el error del catálogo del error de la sesión
  (mirando `registry.ErrNotFound`) antes de envolverlo.

### El guard de RAM tiene su propio centinela

- **Por qué:** "no hay RAM" es un diagnóstico de la máquina, no del modelo. Un cliente que lo
  recibe como 503 genérico no puede saber que la solución es bajar la carga.
- **Alternativa descartada:** envolver todo con el mismo centinela de indisponibilidad. Se
  descartó porque perdía la causa.
- **Costo:** un centinela más en la API pública del motor. Como también satisface
  `errors.Is(err, ErrModelUnavailable)`, la capa HTTP no necesitó cambiar para seguir
  respondiendo 503.

### El status dice que está degradado, no contesta 503

- **Por qué:** el store puede responder y el motor no tener ningún embedder cargado: está vivo
  pero no sirve para buscar. Un cliente que solo mira el código HTTP no lo puede ver, y un
  cliente que mira `ready` tampoco (`ready` sigue significando «Qdrant responde»). Por eso el
  estado lleva su propio campo: `degraded`, con `degraded_reason` explicando el motivo.
- **Alternativa descartada:** cambiar `/v1/status` a 503 cuando el motor no sirve. Se descartó
  porque rompe los dos clientes que leen esa ruta (`argosctl status` deja de mostrar el estado
  justo cuando hay que diagnosticar; el tool MCP deja de poder leer el snapshot). Ver
  `internal/api/bugs.md`, BUG-004.
- **Costo:** un campo más en el JSON del estado y un `omitempty` para que `degraded_reason`
  no aparezca cuando no hay degradación. El código HTTP queda como estaba.

### La RAM desconocida y la RAM agotada son números distintos

- **Por qué:** antes `0` significaba las dos cosas —"no pude leer" y "no queda ni un byte"— y el
  guard resolvía la ambigüedad en la dirección que dejaba pasar la carga: un cgroup agotado no
  bloqueaba.
- **Alternativa descartada:** tratar cualquier valor no positivo como "desconocido". Se descartó
  porque dejaba pasar exactamente el caso que el guard debía bloquear.
- **Costo:** el `-1` sigue siendo fail-open: si la medición falla, la carga pasa sin aviso. Un
  host con `/proc/meminfo` ilegible queda sin protección de memoria.

### El guard es por modelo, no un presupuesto global

- **Por qué:** cada carga evalúa contra el total disponible, sin descontar lo que ya está
  cargado.
- **Alternativa descartada:** llevar la cuenta de los modelos residentes y exigir que el total
  entre. Se descartó por la complejidad de mantener esa cuenta en paralelo con las descargas.
- **Costo:** el proceso puede terminar con más RAM ocupada de la que el host tiene. Ver BUG-3.

### RRF con `k = 60`

- **Por qué:** los scores de distintos índices no son comparables; el rank sí. La constante `60`
  es la de Cormack et al. (2009) y suaviza la diferencia entre el primero y el segundo.
- **Alternativa descartada:** sumar scores normalizados. Se descartó porque las escalas de
  dense y sparse no están en la misma unidad.
- **Costo:** el score devuelto es un valor de RRF (máximo ≈ 0,0164), no una similitud. Un
  `min_score` con sentido de similitud vacía la respuesta (BUG-2).

### `MaxPerFile` agrupa por base y ruta

- **Por qué:** el mismo archivo en dos bases son dos documentos distintos, con embedding
  distinto.
- **Alternativa descartada:** agrupar por la ruta global. Se descartó porque el mismo archivo
  en dos bases es un documento distinto y puede aparecer dos veces.
- **Costo:** un archivo presente en tres bases cuenta tres veces para el tope.

### `e.use` (RWMutex) separado de `e.mu`

- **Por qué:** el lock de carga no debe bloquear a `Status`, y `Status` debe poder reportar
  `"loading"`.
- **Alternativa descartada:** un solo mutex. Se descartó porque `Status` dejaría de responder
  durante la carga.
- **Costo:** dos locks con dos propósitos distintos. `Load` y `LoadModel` toman `e.use` en
  escritura y bloquean **todas** las búsquedas durante los ~14,7 s de la carga (BUG-4).

### `trimHeap()` con `malloc_trim`

- **Por qué:** sin esto, descargar un modelo deja el RSS alto aunque la memoria sea reutilizable
  por el proceso: el allocator de glibc la retiene.
- **Alternativa descartada:** `debug.FreeOSMemory()`. Se descartó porque devuelve **toda** la
  heap al SO y es caro; `malloc_trim` devuelve solo lo que glibc ya tiene libre.
- **Costo:** sólo funciona en Linux con cgo. En macOS/Windows o con `CGO_ENABLED=0` el stub no
  hace nada y el RSS queda alto hasta que el proceso termine.
