# `internal/service` — el motor de Argos

> Paquete con **una sola responsabilidad**: mantener vivos los modelos pesados (embedder y
> reranker) y orquestar una búsqueda híbrida sobre ellos. Es la pieza que faltaba entre el CLI y
> los módulos `store`, `embed`, `rerank`, `chunk` y `sparse`.

- **Código:** `engine.go` (843 líneas), `trim_linux.go` (12), `trim_other.go` (5)
- **Tests:** `engine_test.go` (387), `fuse_test.go` (50) + los de este ciclo
- **Paquete:** `github.com/Below-Z3R0/argos/internal/service`
- **Importa:** `config`, `db`, `registry`, `resources`, `runtime`, `sparse`
- **No importa:** nada de `internal/` hacia atrás. Es una hoja del DAG: nadie de arriba depende
  de él salvo `internal/api` y el daemon.

---

## 1. Por qué existe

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

---

## 2. La superficie pública

### 2.1 Interfaces (el contrato de injected)

| Interfaz | Método | Quién lo implementa en producción |
|---|---|---|
| `Embedder` | `EmbedQuery(ctx, text) ([]float32, error)`, `Dim() int`, `Provider() string` | `internal/embed` (ORT) |
| `Store` | `Search`, `SearchHybrid`, `Health` | `internal/store/qdrant` |
| `Reranker` | `Score(ctx, query, passages) ([]float32, error)`, `Provider() string` | `internal/rerank` (ONNX) |

`Provider()` es lo que el motor expone en `Status.provider`: `"CPU"`, `"CUDA"`, `"ROCM"`,
`"OpenVINO"` o `"mixed"` cuando hay más de un embedder residente.

### 2.2 Tipos de datos

| Tipo | Rol |
|---|---|
| `Target` | resolución de una base → `(Name, Collection, ModelID, Dims)` |
| `SearchRequest` / `SearchResponse` / `Hit` | contrato HTTP (tags JSON) |
| `ModelStatus` | ciclo de vida de **un** modelo: `not_loaded \| loading \| ready \| error` |
| `Status` | foto del motor: `collection`, `model`, `embedders_loaded`, `rerankers_loaded`, `provider`, `models`, `ready` |
| `Engine` | el motor. `New(cfg, catalog, store, factories)` |

`SearchRequest` acepta: `query`, `db` (nombre o lista `a,b` o `"all"`), `dbs` (lista),
`model` (filtro o `"all"`), `exclude_dbs`, `k`, `max_per_file`, `min_score`, `rerank`
(`auto|on|off`), `mode` (`dense|hybrid`, vacío = config), `rerank_depth`, `filter`.

---

## 3. `Target` y la clave del cache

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
  `cfg.Index.Dims`; si `cfg.Index.Dims == 0` se usa `model.EffectiveDims()`.
- `Resolve(nombre)` → lee `internal/db`: la base registrada trae su `Collection`, `Model` y
  `Dims` ya resueltos en el momento del indexado.

### 3.1 La clave: `embed:<modelo>/<dims>`

```go
key := fmt.Sprintf("embed:%s/%d", t.ModelID, t.Dims)   // engine.go:665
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

---

## 4. Ciclo de vida del embedder

`embedderFor(t Target)` (`engine.go:664`) es la única puerta de entrada:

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

**Costo medido en esta máquina:** la primera carga tarda **≈ 14,7 s** y deja **≈ 1,66 GB** de
memoria anónima residente; la segunda llamada al mismo `(modelo, dims)` tarda **0,00 s**
(acierto de mapa). Ese es el motivo de existir del motor.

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

---

## 5. `checkRAM`: el guard que dice "RAM insuficiente"

```go
const ramHeadroomMB = 256   // engine.go:34

func (e *Engine) checkRAM(m registry.Model) error {
    if m.Specs.RAMMB <= 0 { return nil }               // modelo sin coste declarado
    available := resources.UnknownRAMMB                 // -1 = "no pude medir"
    if e.ramAvailable != nil { available = e.ramAvailable() }  // inyectable en tests
    if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
        return fmt.Errorf("RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB", ...)
    }
    return nil
}
```

Reglas:

- El presupuesto es `Specs.RAMMB` (del catálogo) **+ 256 MB de margen**.
- El margen existe porque la sesión no es el único consumidor: hay arena de ONNX, el tensor de
  entrada, el `malloc` de Go y el proceso del daemon.
- `RAMMB <= 0` → sin guard (el catálogo no declara coste para ese modelo).
- `available <= 0` → **fail-open**: si no se puede leer la RAM del host, se carga igual.
- `e.ramAvailable` es un `func() int` inyectable. En producción vale
  `resources.AvailableRAMMB`; en los tests se reemplaza por un closure.

El error se envuelve en el centinela y sube así:

```
embedderFor → fmt.Errorf("%w: %v", ErrModelUnavailable, err)
             → "model unavailable: RAM insuficiente para X: necesita 1856 MB + 256 MB de margen y hay 1200 MB"
```

### 5.1 Por qué "RAM insuficiente" es un mensaje engañoso

`ErrModelUnavailable` → **503** en `internal/api`. El 503 dice "el servidor no puede con esto
ahora, reintentá". Pero el mensaje "RAM insuficiente" en realidad significa **una de dos
cosas**:

1. La RAM no alcanza → el mensaje es correcto y el 503 es correcto.
2. La RAM alcanzaba, pero **el catálogo declara un `ram_mb` que no corresponde al modelo que
   se está usando** (o el host reporta menos `MemAvailable` del que el proceso ya tiene
   committed) → el mensaje miente y el cliente recibe 503 por un problema de configuración.

Como los dos casos comparten el mismo centinela, el cliente no puede distinguirlos. La
separación correcta sería un centinela propio para el guard de RAM (ver `bugs.md`, BUG-18).

### 5.2 El guard es por modelo, no global

Cada carga evalúa la RAM **en ese momento**, contra el total disponible. El motor **no lleva
cuenta de lo que ya tiene cargado**: con dos modelos de 1,66 GB resident y `available = 1,8 GB`,
el segundo carga porque `1,66 GB + 256 MB < 1,8 GB`… y el proceso termina con 3,3 GB de
memoria anónima residente. Ver BUG-2 en `bugs.md`.

---

## 6. `Search`: el pipeline

```
Search(ctx, req)
  ├─ e.use.RLock()                       ← bloquea unload
  ├─ ¿query vacía?  → error
  ├─ defaults: K=20, MaxPerFile=2, Rerank="auto"
  ├─ mode: "" → cfg.Search.Hybrid ? "hybrid" : "dense"; inválido → ErrInvalidRequest
  ├─ pool := K * 3                       ← candidatos por base
  ├─ targets(req)                        ← §7
  ├─ sv := sparse.Encode(query)          ← índices/valores BM25
  ├─ por cada target:
  │    ├─ emb := embedderFor(target)      ← carga perezosa
  │    ├─ vec := cache[modelo/dims] ?? emb.EmbedQuery(query)   ← 1 embed por modelo+dims
  │    └─ store.Search | store.SearchHybrid  → ErrStoreUnavailable si falla
  ├─ results := fuseHits(targets, ranked) ← §8
  ├─ rerank (si Rerank != "off")         ← §9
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
  similitud. Ver BUG-3.
- **`Warnings`** es el canal de degradación suave: si el reranker no está disponible y el
  modo es `auto`, la búsqueda **igual devuelve resultados** y lo dice en `warnings`.
- **`ElapsedMS`** se mide desde la entrada de `Search`, incluye la carga del modelo. En la
  primera query tras un arranque son ~14 s; después, milisegundos.

---

## 7. Resolución de targets: `Resolve` y `targets`

`Resolve(name)`:

- `name == ""` → default de la config. `Target{Name:"default", Collection: cfg.Index.Collection,
  ModelID: cfg.Defaults.Embedding, Dims: cfg.Index.Dims || model.EffectiveDims()}`.
- `name != ""` → busca la base en `internal/db`. Si no existe, el error se propaga **sin
  centinela** (ver BUG-6).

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

---

## 8. Fusión RRF

```go
func fuseHits(targets []Target, ranked [][]runtime.Hit) []Hit {
    ...
    contribution := 1.0 / float64(60+rank+1)   // engine.go:391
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
- La clave de fusión es `DB + "|" + Path + "|" + ChunkIndex` (`engine.go:390`).

**Detalle importante:** el `DB` forma parte de la clave, así que el mismo chunk en **dos bases
distintas son dos resultados**, no uno con doble score. La acumulación de contribuciones
(= "la coincidencia entre índices independientes es una señal más fuerte") solo puede ocurrir
dentro de una misma base. El comentario de `fuseHits` describe la intención; el código hace
otra cosa. Ver BUG-4 en `bugs.md`.

Además, la fusión **reemplaza** el score original del vector por el score RRF (`h.Score =
merged[k].score`), incluso en modo `dense` de una sola base. Ver BUG-3.

---

## 9. Rerank

- `Rerank: "off"` → no se carga ni se llama al reranker.
- `Rerank: "on"` → si no hay reranker, **error** `ErrModelUnavailable` → **503**.
- `Rerank: "auto"` (default) → si no hay reranker, se sigue con los resultados densos y se
  agrega el warning `"reranker no disponible: ..."`.

Profundidad: `rerank_depth`; si es `<= 0` o `> len(results)`, se rerankea **todo** el set
fusionado (`depth = len(results)`). El reranker devuelve un score por pasaje; solo se
reordena si `len(scores) == depth` (si no, se deja el orden de fusión, sin warning — BUG-8).

El reranker se cachea por `id` en `e.rerankers`; la carga pasa por el mismo
`loadLockFor("rerank:"+id)` que los embedders.

---

## 10. Errores centinela y su mapeo HTTP

```go
var (
    ErrInvalidRequest   = errors.New("invalid request")    // engine.go:29
    ErrModelUnavailable = errors.New("model unavailable")  // engine.go:30
    ErrStoreUnavailable = errors.New("store unavailable")  // engine.go:31
)
```

`internal/api/server.go:70-81` los mapea:

| Centinela | HTTP | Significado para el cliente |
|---|---|---|
| `ErrInvalidRequest` | **400 Bad Request** | el request está mal (modo inválido, selector vacío) |
| `ErrModelUnavailable` | **503 Service Unavailable** | el modelo no se pudo cargar: RAM, catálogo, ONNX |
| `ErrStoreUnavailable` | **502 Bad Gateway** | Qdrant no respondió o falló |
| `context.Canceled` / `DeadlineExceeded` | **504 Gateway Timeout** | el cliente cortó o venció el timeout de 2 min |
| cualquier otro | **500** | bug |

**Este mapeo es el contrato con el cliente.** Reglas que hay que respetar al tocar el motor:

1. Todo error que el cliente pueda provocar (selector inválido, modo inválido) debe ser
   `ErrInvalidRequest` → 400. Un 500 por un typo del cliente es un bug.
2. Un fallo de Qdrant → **502**, nunca 500: el problema es del backend, no de Argos.
3. Un fallo al cargar un modelo → **503**: es transitorio por definición (el daemon puede
   reintentar, o el operador puede bajar la carga).
4. **El mensaje viaja con el status.** `http.Error(w, err.Error(), status)`: el texto que ve el
   usuario es el del error del motor. Por eso "RAM insuficiente" aparece en el `body` de un 503.
5. El envoltorio es `fmt.Errorf("%w: %v", centinela, causa)`: `errors.Is` funciona (el API lo
   usa), pero **el mensaje original se pierde como causa encadenada** (`%v`, no `%w`) — no se
   puede hacer `errors.Is(err, causaOriginal)` desde afuera.

---

## 11. Descarga y ciclo de vida de las sesiones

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

### 11.1 `trimHeap`: devolver memoria al SO

```go
//go:build linux && cgo
func trimHeap() { C.malloc_trim(0) }
```

`malloc_trim(0)` devuelve las arenas libres de glibc al kernel. Sin esto, después de descargar
un modelo el RSS sigue alto aunque la memoria sea reutilizable por el proceso (el allocator
retiene). El stub `trim_other.go` (`!linux || !cgo`) es un no-op: en macOS/Windows o con
`CGO_ENABLED=0` la llamada simplemente no existe y el RSS queda alto hasta que el proceso
termine. Es una limitación, no un bug.

### 11.2 `Status`

```json
{
  "collection": "argos",
  "model": "nomic-embed-text-v1.5",
  "embedders_loaded": ["embed:nomic-embed-text-v1.5/768"],
  "rerankers_loaded": ["bge-reranker-v2-m3"],
  "provider": "CUDA",
  "models": [{"key": "embed:.../768", "state": "ready", "provider": "CUDA", "load_ms": 14712}],
  "ready": true
}
```

- `provider` es el del embedder si hay uno solo, `"mixed"` si hay varios proveedores distintos,
  vacío si no hay ninguno.
- `ready` = `store.Health(ctx) == nil` (Qdrant responde).
- El health check corre **después** de liberar `e.mu`: un Qdrant lento no bloquea una carga.

---

## 12. Métricas

| Métrica | Tipo | Etiquetas |
|---|---|---|
| `argos_search_seconds` | histograma | — |
| `argos_search_total` | contador | `db`, `model` (`all`/`mixed` si hay varias bases) |
| `argos_hits_total` | contador | — |
| `argos_rerank_seconds` | histograma | — |
| `argos_model_load_seconds` | histograma | `model` |
| `argos_model_load_total` | contador | `model`, `state=ready\|error` |
| `argos_models_loaded` | gauge | `kind=embed\|rerank` |
| `argos_model_unload_total` | contador | `model` |

---

## 13. Decisiones y alternativas descartadas

| Decisión | Alternativa descartada | Por qué |
|---|---|---|
| Un embedder por `(modelo, dims)` en memoria | Un embedder global, redimensionado en caliente | La forma del tensor de salida está fijada al crear la sesión; redimensionar requiere recrear la sesión (14,7 s) |
| Caché de embedder **dentro** del proceso del daemon | Cachear vectores en disco | Un índice de Qdrant con 100 k chunks no cabe en disco como cache; el modelo es lo caro |
| Mutex de carga **por clave** | Un mutex global de carga | Con varios modelos, el global serializa 14,7 s × N |
| RRF con `k = 60` | Sumar scores normalizados | Los scores de distintos índices no son comparables; el rank sí lo es |
| `MaxPerFile` sobre `DB + Path` | Sobre el path global | El mismo archivo en dos bases son dos documentos distintos |
| `ErrModelUnavailable` / `ErrStoreUnavailable` | Errores tipados por causa | El API solo necesita 503 vs 502; más granularidad se traduce en más switch |
| `trimHeap()` con `malloc_trim` | `debug.FreeOSMemory()` | `FreeOSMemory` devuelve **toda** la heap al SO y es caro; `malloc_trim` devuelve solo lo que glibc ya tiene libre |
| `e.use` (RWMutex) separado de `e.mu` | Un solo mutex | El lock de carga no debe bloquear a `Status`; `Status` debe poder reportar `"loading"` |

---

## 14. Límites conocidos

1. **Sin override del guard de RAM.** `ramAvailable` no es exportado ni configurable: solo
   ajustable desde dentro del paquete (tests). No hay env var ni campo de config. (BUG-16)
2. **Guard por modelo, no global** (BUG-3).
3. **El guard comparte centinela con el resto de los fallos de carga** (BUG-18).
4. **`Load`/`LoadModel` toman `e.use.Lock()`**: una carga de 14,7 s **bloquea todas las
   búsquedas** (toman `RLock`) durante ese tiempo. (BUG-4)
5. **El score devuelto es RRF, no similitud** (BUG-2): `min_score` no es usable tal cual.
6. **`Resolve` de una base inexistente devuelve un error sin centinela** → 500 en vez de 400
   (BUG-5).
7. **La fusión no cruza bases** (BUG-1).
8. **Sin eviction**: los embedders cargados quedan vivos hasta que alguien llame a `Unload`.
