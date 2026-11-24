# internal/api

Capa HTTP de Argos. Traduce requests JSON a llamadas del motor (`internal/service`) y
vuelve JSON. Es la **única** superficie por la que hablan los clientes: `argosctl`
(REST) y el tool `search` del MCP.

Un archivo de código: `server.go` (293 líneas). Sin estado propio, sin dependencias
de red. Todo lo que el módulo es, está en ese archivo, más un middleware de
`recover()` que rodea el `ServeMux` (ver BUG-001) y tres helpers —
`requireMethod`, `decodeJSON` y `statusForLoad`.

## Superficie

| Ruta | Método | Entrada | Salida |
|---|---|---|---|
| `/v1/search` | POST | `service.SearchRequest` (JSON) | `service.SearchResponse` (JSON) |
| `/v1/status` | GET | — | `service.Status` (JSON) |
| `/v1/models/load` | POST | `{"model": "embed"\|"rerank"\|"all"\|<id>}` | `{"model": ..., "loaded": true}` |
| `/v1/models/unload` | POST | `{"model": "embed"\|"rerank"\|"all"\|<id>}` | `{"model": ..., "loaded": false}` |
| `/metrics` | GET | — | texto plano Prometheus (`engine.Metrics()`) |
| `/readyz` | GET | — | `ready` o 503 |
| `/healthz` | GET | — | `ok` (constante) |

Todas las rutas cuelgan de un `http.ServeMux` con paths exactos: `/v1/search/` (con
slash final) da 404, no redirige.

Cada ruta acepta **un** método: POST en `/v1/search` y `/v1/models/*`, GET en
`/v1/status`, `/metrics`, `/readyz` y `/healthz`. Cualquier otro método da **405**
con la cabecera `Allow`. No hay excepción: ni HEAD ni POST sobre una ruta de
lectura.

### `POST /v1/search`

Decodifica `service.SearchRequest`. Los campos que existen:

```json
{"query":"qué buscar","db":"notas","dbs":["a","b"],"model":"...","exclude_dbs":["x"],
 "k":5,"max_per_file":2,"min_score":0.3,"rerank":"auto|on|off","mode":"dense|hybrid",
 "rerank_depth":50,"filter":{"tag":"go"}}
```

`query` es el único campo obligatorio: vacía o solo espacios → **400** sin llegar al motor.
El resto se reenvía al motor tal cual; la validación de dominio (`mode`, `rerank`, `k`)
es del motor, y vuelve como `ErrInvalidRequest` → 400.

El body tiene que ser **exactamente un valor JSON**: si viene algo más después
(basura o un segundo objeto), la respuesta es **400**.

La respuesta es `service.SearchResponse`: `query`, `db`, `collection`, `model`, `mode`,
`elapsed_ms`, `hits[]`, `warnings[]`. Cada hit lleva `db`, `path`, `heading`, `text`,
`score`, `tokens`, `chunk_index`.

### `POST /v1/models/load` y `/v1/models/unload`

`model` decide la ruta del motor:

| `model` | load | unload |
|---|---|---|
| `"embed"` | `engine.Load(ctx, "embed")` | `engine.Unload("embed")` |
| `"rerank"` | `engine.Load(ctx, "rerank")` | `engine.Unload("rerank")` |
| `"all"` | `engine.Load(ctx, "all")` | `engine.Unload("all")` |
| otra cosa | `engine.LoadModel(ctx, id)` | `engine.UnloadModel(id)` |

`model` ausente, vacío **o solo espacios** → `"all"`. Un id con padding alrededor
(`" nomic-embed-text "`) se recorta antes de buscarlo en el catálogo, y la
respuesta devuelve el modelo **resuelto** (el que se pidió, ya recortado).

Los errores de `load` → **503**, **excepto** `ErrInvalidRequest` (un id que no está
en el catálogo, o que no es embedder ni reranker) → **400**: es error del cliente y
reintentar es inútil. Los errores de `UnloadModel` → **400**. Ojo: el resto de la
tabla de errores de abajo **no aplica acá**; `/v1/models/*` tiene su propio mapeo.

### `GET /v1/status`

Snapshot de lo que está cargado: `collection`, `model`, `embedders_loaded[]`,
`rerankers_loaded[]`, `provider`, `models[]`, `ready`. No devuelve error: `service.Status`
es una struct, no `(v, error)`. Si el motor está caído, el status sale igual — con lo que
haya podido leer.

**El status es siempre 200**, incluso con el store caído: el readiness viaja en el
cuerpo (`ready`). Para "¿puedo consultar?" usar **`/readyz`**, que sí contesta 503.
Cambiar `/v1/status` a 503 rompería `argosctl status` y el tool MCP: es un
**PROPUESTO** en `bugs.md` (BUG-004), no aplicado.

### `GET /metrics`

`engine.Metrics()` crudo, con `Content-Type: text/plain; version=0.0.4`. Formato
Prometheus de texto. No es JSON.

### Middleware de `recover()`

`Handler()` devuelve el `ServeMux` envuelto en `recoverMiddleware`. Si un handler
entra en pánico, el módulo responde **500** con `error interno del servidor` y
loguea método, ruta, valor del panic y stack. El valor del panic nunca se manda al
cliente. Sin este middleware, `net/http` recupera por conexión: el proceso
sobrevive pero el cliente se queda sin respuesta (error de transporte). Ver
`bugs.md`, BUG-001.

### `GET /readyz` vs `GET /healthz`

Son distintos y la diferencia importa:

- **`/healthz`** — constante. Responde `ok` sin tocar el motor. No puede fallar.
- **`/readyz`** — consulta al motor con timeout de **2 s** (`engine.Ready`). Si el motor
  dice que no, responde **503** con `no listo: <motivo>`.

Un orquestador que use `/healthz` como readiness va a marcar el servicio healthy con
Qdrant caído. Para readiness usar `/readyz`.

## Contrato de errores (NO cambiar sin romper clientes)

Este mapeo es lo que ve `argosctl` y el tool MCP. Si cambia una fila, cambia el
comportamiento de los clientes.

| Error del motor | HTTP | Por qué |
|---|---|---|
| `service.ErrInvalidRequest` | **400** | el pedido está mal, reintentarlo es inútil |
| `service.ErrModelUnavailable` | **503** | el modelo no está cargado o no entra en RAM: reintentable |
| `service.ErrStoreUnavailable` | **502** | Qdrant (upstream) no respondió: reintentable, no es culpa del cliente |
| `context.Canceled` | **504** | el cliente cortó o el deadline venció |
| `context.DeadlineExceeded` | **504** | el timeout propio de 2 min venció |
| cualquier otro | **500** | fallo no clasificado |

Los errores se comparan con `errors.Is`, así que los wraps (`fmt.Errorf("%w: ...)`) siguen
funcionando. El cuerpo de la respuesta de error es el texto plano del error +
`\n` (lo que escribe `http.Error`), **no** JSON. El código HTTP es lo que los clientes
usan; no parsear el cuerpo.

Tabla de errores, versión 1:

```
400  query vacía / JSON inválido / body > 1 MiB / ErrInvalidRequest
405  método incorrecto en /v1/search, /v1/models/load, /v1/models/unload
500  error no clasificado del motor
502  ErrStoreUnavailable
503  ErrModelUnavailable / error de load que no sea inválido / /readyz no listo
504  context.Canceled / context.DeadlineExceeded
```

## Límites

| Dónde | Límite | Código |
|---|---|---|
| body de `/v1/search` | **1 MiB** (`http.MaxBytesReader`, `1<<20`) | `decodeJSON` |
| body de `/v1/models/*` | **64 KiB** (`http.MaxBytesReader`, `1<<16`) | `decodeJSON` |
| timeout de `/v1/search` | **2 min** (`context.WithTimeout`) | `search` |
| timeout de `/v1/models/load` | **5 min** | `modelAction` |
| timeout de `/readyz` | **2 s** | `readyz` |

El body de `/v1/models/*` es mucho más chico a propósito: el payload es un solo string.
El de `/v1/search` es 1 MiB porque puede traer `filter` y listas de DBs.

Exceder el límite de bytes produce un error de lectura → **400** con
`cuerpo demasiado grande: ...`. Un JSON malformado → **400** con `JSON inválido: ...`.
Los dos mensajes son distintos, pero el status es el mismo (400): un 413 sería más
honesto y sería un cambio de contrato. No hay pánico ni lectura infinita.

## Qué NO hace, y por qué

El módulo **no** implementa:

| Falta | Razón |
|---|---|
| autenticación | vive en loopback; lo expone el daemon (`argosd`), que sí autentica |
| TLS | idem: el daemon termina TLS si hace falta |
| CORS | no hay navegador en el camino; el MCP es local |
| rate limiting | la contención la maneja el motor (RAM, lock del modelo) |
| logging de requests / request ID | hoy nadie lo consume; cuando se agregue, es un middleware del daemon |
| rate limiting | la contención la maneja el motor (RAM, lock del modelo) |

La regla de diseño es: **el proceso es interno**. La frontera de seguridad y de TLS está
en el daemon que sirve este handler. Si `api.Server` se expone a la red sin el daemon
delante, el problema es de despliegue, no de este módulo.

## Cómo se usa

```go
srv := api.New(engine)          // engine cumple api.Engine
http.ListenAndServe(":8080", srv.Handler())
```

`Engine` (el `Engine` de `server.go`) es el subconjunto de `internal/service` que usa la capa HTTP:
`Search`, `Status`, `Metrics`, `Ready`, `Load`, `LoadModel`, `Unload`, `UnloadModel`.
`service.Engine` lo implementa tal cual. La interfaz existe justamente para poder doblarla
en tests: el módulo se prueba entero con un fake, sin red y sin `argosd`.

## Tests

Ver `tests.md`. Cobertura actual: **100%** de statements del paquete
(`go test ./internal/api/... -cover`).

## Bugs conocidos

Ver `bugs.md`.
