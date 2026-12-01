# `internal/api` — la capa HTTP de Argos

## Qué es y por qué existe

Traduce requests JSON a llamadas del motor (`internal/service`) y devuelve JSON. Es la
**única** superficie por la que hablan los clientes: `argosctl` (REST) y el tool `search` del
MCP.

Un solo archivo de código: `server.go` (293 líneas). Sin estado propio, sin dependencias de
red. Todo lo que el módulo es, está en ese archivo, más un middleware de `recover()` que
rodea el `ServeMux` (ver BUG-001) y tres helpers — `requireMethod`, `decodeJSON` y
`statusForLoad`.

Cobertura: **100.0 %** de las sentencias del paquete (36 tests). Ver `tests.md`.

El módulo no implementa el motor: define la interfaz `Engine` (`server.go:20-29`) con las
ocho operaciones que la capa HTTP necesita, y la implementación real vive en
`internal/service`. La interfaz existe justamente para poder doblarla en tests: el módulo se
prueba entero con un fake, sin red y sin `argosd`.

## Qué NO hace

- **No implementa el motor.** `internal/service` es el que carga los modelos y corre la
  búsqueda: acá sólo se traduce HTTP a llamadas de `Engine`.
- **No autentica.** La frontera de seguridad está en el daemon (`argosd`), que sí autentica.
- **No hace TLS.** Idem: el daemon termina TLS si hace falta.
- **No tiene CORS.** No hay navegador en el camino; el MCP es local.
- **No limita la concurrencia.** La contención la maneja el motor (RAM, lock del modelo); ver
  BUG-008.
- **No loguea requests ni lleva request ID.** Hoy nadie lo consume; cuando se agregue, es un
  middleware del daemon.
- **No persiste nada.** Ni el estado de los modelos ni el de la indexación: eso son
  `internal/service` e `internal/manifest`.
- **No indexa.** Eso es `internal/ingest`.

La regla de diseño es: **el proceso es interno**. Si `api.Server` se expone a la red sin el
daemon delante, el problema es de despliegue, no de este módulo.

## Features

### La superficie

- **Entrada:** una petición HTTP: método, ruta y body opcional. El módulo no acepta nada más
  (ni headers, ni query string: el body es el único canal de entrada).
- **Salida:** según la ruta: JSON (`service.SearchRequest` → `service.SearchResponse`,
  `service.Status`), texto plano Prometheus en `/metrics`, o las constantes `ready`/`ok` en los
  health checks. El código de estado va en la línea de estado HTTP, no en el cuerpo.
- **Errores:** cada ruta responde 4xx/5xx según la tabla de errores; el motor nunca se ve desde
  el handler: sus errores se traducen con `errors.Is`.

| Ruta | Método | Entrada | Salida |
|---|---|---|---|
| `/v1/search` | POST | `service.SearchRequest` + `path_prefix` (JSON) | `service.SearchResponse` (JSON) |
| `/v1/status` | GET | — | `service.Status` (JSON) |
| `/v1/models/load` | POST | `{"model": "embed"\|"rerank"\|"all"\|<id>"}` | `{"model": ..., "loaded": true}` |
| `/v1/models/unload` | POST | `{"model": "embed"\|"rerank"\|"all"\|<id>"}` | `{"model": ..., "loaded": false}` |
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

- **Entrada:** el body JSON: exactamente un valor `service.SearchRequest` más `path_prefix`.
  `query` es el único campo obligatorio y no puede venir vacía ni con solo espacios.
- **Salida:** `service.SearchResponse` en JSON (`query`, `db`, `collection`, `model`, `mode`,
  elapsed_ms, `hits[]`, `warnings[]`), con 200. Los nombres JSON los define `internal/service`.
- **Errores:** **405** si el método no es POST; **400** si el body supera 1 MiB, si el JSON está
  malformado, si trae más de un valor JSON, o si `query` viene vacía; **400** si el motor devuelve
  `service.ErrInvalidRequest`; **404** si devuelve `service.ErrCollectionNotFound`; **503** si
  devuelve `service.ErrModelUnavailable`; **502** si devuelve `service.ErrStoreUnavailable`;
  **504** si el contexto se cancela o vence el timeout de 2 min; **500** para cualquier otro error
  del motor, y también para un pánico del handler (middleware de `recover()`). Todos con el mismo
  sobre JSON (`code` + `message`).

Decodifica `service.SearchRequest` más `path_prefix`. Los campos que existen:

```json
{"query":"qué buscar","db":"notas","dbs":["a","b"],"model":"...","exclude_dbs":["x"],
 "k":5,"max_per_file":2,"min_score":0.3,"rerank":"auto|on|off","mode":"dense|hybrid",
 "rerank_depth":50,"filter":{"tag":"go"},"path_prefix":"work"}
```

`query` es el único campo obligatorio: vacía o solo espacios → **400** sin llegar al motor.
El resto se reenvía al motor tal cual; la validación de dominio (`mode`, `rerank`, `k`)
es del motor, y vuelve como `ErrInvalidRequest` → 400.

`path_prefix` es la semántica de `--path-prefix` del CLI: se recorta (`strings.Trim(p, "/")`)
y se escribe en `filter["dirs"]`. `dirs` guarda todos los ancestros de cada chunk, así que
un match exacto restringe la búsqueda a ese subárbol. Si el cliente manda además
`filter.dirs`, **gana `path_prefix`**; los demás filtros se conservan. Un `path_prefix`
vacío no toca `filter.dirs`.

El body tiene que ser **exactamente un valor JSON**: si viene algo más después
(basura o un segundo objeto), la respuesta es **400**.

La respuesta es `service.SearchResponse`: `query`, `db`, `collection`, `model`, `mode`,
elapsed_ms, `hits[]`, `warnings[]`. Cada hit lleva `db`, `path`, `heading`, `text`,
`score`, `tokens` y chunk_index — los nombres JSON los define `internal/service`, no este
paquete.

### `POST /v1/models/load` y `/v1/models/unload`

- **Entrada:** el body JSON: un objeto con el campo `model`. Vacío, ausente o con solo espacios
  significa `"all"`; un id con padding se recorta antes de buscarlo en el catálogo.
- **Salida:** JSON `{"model": <modelo resuelto>, "loaded": true|false}`, con 200. `loaded` es `true`
  en `/v1/models/load` y `false` en `/v1/models/unload`.
- **Errores:** **405** si el método no es POST; **400** si el body supera 64 KiB o el JSON está
  malformado; en **load**, **400** si el motor devuelve `service.ErrInvalidRequest` (id que no
  está en el catálogo o que no es embedder ni reranker) y **503** para cualquier otro error de
  carga; en **unload**, **400** si `UnloadModel` falla. Un pánico del handler da **500**.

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
tabla de errores de abajo **no aplica acá**; `/v1/models/*` tiene su propio mapeo
(`statusForLoad`, `server.go:235-240`).

### `GET /v1/status`

- **Entrada:** nada: un GET sin body. El módulo no lee ningún parámetro.
- **Salida:** `service.Status` en JSON con 200 **siempre**: `collection`, `model`,
  `embedders_loaded[]`, `rerankers_loaded[]`, `provider`, `models[]`, `ready`, `warnings[]`, `rss_mb` y — con el
  store sano y ningún embedder cargado — `degraded` + `degraded_reason`.
- **Errores:** **405** si el método no es GET; ningún otro. `Status` es una struct, no
  `(v, error)`: si el motor está caído el status sale igual, con lo que haya podido leer, y el
  readiness viaja en el cuerpo (`ready`).

Snapshot de lo que está cargado: `collection`, `model`, `embedders_loaded[]`,
`rerankers_loaded[]`, `provider`, `models[]`, `ready`. No devuelve error: `service.Status`
es una struct, no `(v, error)`. Si el motor está caído, el status sale igual — con lo que
haya podido leer.

**El status es siempre 200**, incluso con el store caído: el readiness viaja en el
cuerpo (`ready`). Para "¿puedo consultar?" usar **`/readyz`**, que sí contesta 503.

**`degraded` dice si el motor sirve para buscar.** `ready` sigue significando «Qdrant
responde»; `degraded` significa «Qdrant responde pero no hay embedder cargado», así que
`/v1/search` no tiene con qué trabajar (si el embedder se carga bajo demanda, la
búsqueda tarda lo que tarda la carga; si no se puede cargar, da 503). El motivo viaja en
`degraded_reason` ("embedder no cargado") y **solo aparece cuando hay degradación**:
sin ella, el campo no está en el JSON.

Cambiar `/v1/status` a 503 rompería `argosctl status` y el tool MCP: es un
**PROPUESTO** en `bugs.md` (BUG-004), no aplicado. Lo que sí se aplicó es el
`degraded` del cuerpo.

### `GET /metrics`

- **Entrada:** nada: un GET sin body.
- **Salida:** el texto de `engine.Metrics()` crudo, con `Content-Type: text/plain; version=0.0.4`.
  Formato Prometheus de texto, no JSON.
- **Errores:** **405** si el método no es GET; ningún otro. No consulta el motor: no puede fallar
  por su cuenta, y un motor caído se ve en los valores de las métricas, no en el código HTTP.

`engine.Metrics()` crudo, con `Content-Type: text/plain; version=0.0.4`. Formato
Prometheus de texto. No es JSON.

### Middleware de `recover()`

- **Entrada:** el `http.Handler` que envuelve: el `ServeMux` con las siete rutas. Cada petición
  entra por él.
- **Salida:** la respuesta del handler, o **500** con `error interno del servidor` si el handler
  entra en pánico. El `writerGuard` envuelto recuerda si la respuesta ya empezó, para no mandar
  una segunda línea de estado.
- **Errores:** el middleware convierte el pánico en **500** y loguea método, ruta, valor del pánico
  y el stack; el valor del pánico nunca se manda al cliente. Sin él, `net/http` recupera por
  conexión: el proceso sobrevive pero el cliente se queda sin respuesta.

`Handler()` devuelve el `ServeMux` envuelto en `recoverMiddleware` (`server.go:67-80`). Si un
handler entra en pánico, el módulo responde **500** con `error interno del servidor` y
loguea método, ruta, valor del panic y stack. El valor del panic nunca se manda al
cliente. Sin este middleware, `net/http` recupera por conexión: el proceso
sobrevive pero el cliente se queda sin respuesta (error de transporte). Ver
`bugs.md`, BUG-001.

El middleware envuelve al `ResponseWriter` en un `writerGuard` (`server.go:84-96`) que
recuerda si ya se escribió la respuesta: sus métodos `WriteHeader` y `Write` marcan que la
respuesta ya empezó. Sin eso, la recuperación intentaría mandar una segunda línea de estado
sobre una respuesta ya empezada.

### `GET /readyz` vs `GET /healthz`

- **Entrada:** nada: un GET sin body en las dos.
- **Salida:** `/readyz` contesta `ready` (200) o `no listo: <motivo>` (503); `/healthz` contesta
  `ok` (200), constante.
- **Errores:** **405** si el método no es GET, en las dos. `/readyz` propaga el error de
  `engine.Ready` como **503** con el mensaje del motor, y su timeout es de 2 s. `/healthz` no
  puede fallar: no toca el motor.

Son distintos y la diferencia importa:

- **`/healthz`** — constante. Responde `ok` sin tocar el motor. No puede fallar.
- **`/readyz`** — consulta al motor con timeout de **2 s** (`engine.Ready`). Si el motor
  dice que no, responde **503** con `no listo: <motivo>`.

Un orquestador que use `/healthz` como readiness va a marcar el servicio healthy con
Qdrant caído. Para readiness usar `/readyz`.

### El contrato de errores (NO cambiar sin romper clientes)

- **Entrada:** el `error` que devuelve `Engine` (el motor).
- **Salida:** el código HTTP que ve el cliente: el mapeo de la tabla de abajo. El cuerpo del error
  es JSON con el sobre `{"error":{"code":"...","message":"..."}}`: el código es para las máquinas
  y el mensaje es lo que lee la persona.
- **Errores:** esta tabla **es** el contrato de errores. Un error que no encaja en ninguna fila cae
  en **500** (fallo no clasificado).

Este mapeo es lo que ve `argosctl` y el tool MCP. Si cambia una fila, cambia el
comportamiento de los clientes.

| Error del motor | HTTP | `code` JSON | Por qué |
|---|---|---|---|
| `service.ErrInvalidRequest` | **400** | `invalid_request` | el pedido está mal, reintentarlo es inútil |
| `service.ErrCollectionNotFound` | **404** | `collection_not_found` | la colección no está en el store: reintentarlo no la hace aparecer |
| `service.ErrModelUnavailable` | **503** | `model_unavailable` | el modelo no está cargado o no entra en RAM: reintentable |
| `service.ErrStoreUnavailable` | **502** | `store_unavailable` | Qdrant (upstream) no respondió: reintentable, no es culpa del cliente |
| `context.Canceled` | **504** | `timeout` | el cliente cortó o el deadline venció |
| `context.DeadlineExceeded` | **504** | `timeout` | el timeout propio de 2 min venció |
| cualquier otro | **500** | `internal_error` | fallo no clasificado |

Los errores se comparan con `errors.Is`, así que los wraps (`fmt.Errorf("%w: ...")`) siguen
funcionando. El cuerpo de la respuesta de error es siempre el mismo sobre:

```json
{"error":{"code":"collection_not_found","message":"la colección \"argos_vault\" no existe; creá una base o cambiá index.collection"}}
```

El código es estable y es lo que un cliente ramifica; el mensaje es para la persona y puede
cambiar. Antes el cuerpo era texto plano (ver BUG-009): el sobre JSON lo agregaron el
encargo de errores reales.

Tabla de errores, versión 2:

```
400  query vacía / JSON inválido / body > 1 MiB / ErrInvalidRequest  → invalid_request
404  la colección no existe                                        → collection_not_found
405  método incorrecto en /v1/search, /v1/models/load, /v1/models/unload → method_not_allowed
500  error no clasificado del motor                                → internal_error
502  ErrStoreUnavailable                                           → store_unavailable
503  ErrModelUnavailable / error de load que no sea inválido / /readyz no listo → model_unavailable / not_ready
504  context.Canceled / context.DeadlineExceeded                   → timeout
```

### Los límites

- **Entrada:** el body HTTP y el contexto de la petición: los límites se aplican al primero y los
  timeouts al segundo.
- **Salida:** un **400** con `cuerpo demasiado grande: ...` si el body pasa el límite, o un
  **504** si vence el timeout propio de la ruta.
- **Errores:** **400** por exceder el límite de bytes (el JSON era válido, era enorme);
  **504** por el timeout de la ruta; ningún otro: no hay pánico ni lectura infinita.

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

## Cómo lo consume otro módulo

```go
// La interfaz que la capa HTTP necesita del motor.
type Engine interface {
	Search(ctx context.Context, req service.SearchRequest) (service.SearchResponse, error)
	Status(ctx context.Context) service.Status
	Metrics() string
	Ready(ctx context.Context) error
	Load(ctx context.Context, kind string) error
	LoadModel(ctx context.Context, id string) error
	Unload(kind string)
	UnloadModel(id string) error
}

// Crea un servidor.
func New(e Engine) *Server

// Devuelve las rutas, envueltas en el middleware de recuperación.
func (s *Server) Handler() http.Handler
```

- **Qué recibe y qué devuelve.** `New` recibe el motor y devuelve el servidor;
  `Handler` devuelve un `http.Handler` listo para `http.ListenAndServe`. El motor entra por
  la interfaz, no por un tipo concreto: `service.Engine` lo implementa tal cual.
- **Qué errores puede devolver y cuándo.** El handler no devuelve errores: los traduce a
  códigos HTTP. El cuerpo de un error es el texto plano del mensaje del motor, más un
  salto de línea.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Ninguno: el servidor es un
  valor con una referencia al motor. El estado del motor vive en el proceso del daemon.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `cmd/argosd` | `api.New(engine).Handler()` como el handler del servidor HTTP del daemon |

La interfaz existe justamente para poder doblarla en tests: el módulo se prueba entero con un
fake, sin red y sin `argosd`.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `server.go` | 342 | La capa HTTP: expone las siete rutas, traduce los errores del motor a códigos HTTP con un sobre JSON, valida el método y el tamaño del body, y recupera los pánico de los handlers | `Engine`, `Server`, `New`, `Handler` | `internal/service` |

## Decisiones

### La capa HTTP define su propia interfaz del motor

- **Por qué:** el módulo tiene que poder probarse entero sin un motor real: sin ONNX, sin
  Qdrant y sin daemon. La interfaz `Engine` es el punto de doblado.
- **Alternativa descartada:** usar `service.Engine` como tipo concreto en los handlers. Se
  descartó porque cada test del paquete tendría que levantar el motor completo.
- **Costo:** la interfaz hay que mantenerla en sync con el motor. Una operación nueva del motor
  que la capa HTTP necesite no aparece sola: hay que agregarla a la interfaz y a un doble.

### El sobre de error es JSON con un código

- **Por qué:** el estado HTTP dice la clase del fallo y el `code` dice cuál: `collection_not_found`
  no es lo mismo que `store_unavailable`, y un cliente que ramifica necesita distinguirlos sin
  leer texto libre. El `message` sigue siendo para la persona.
- **Alternativa descartada:** texto plano (BUG-009, aceptado antes). Se descartó porque cambiaría
  el contrato con los clientes que ya leen texto plano; el encargo de errores reales lo revirtió
  porque el CLI tiene que distinguir "el daemon no contesta" de "el daemon contestó con un error"
  y eso se decide por el sobre, no por el prefijo del texto.
- **Costo:** el cliente MCP (`internal/mcp/daemon`) muestra el cuerpo crudo: el sobre JSON entero
  en el mensaje. El cambio del lado del MCP queda anotado en su `bugs.md` (no se toca acá: hay
  otra rama abierta sobre esos archivos).

### `ErrInvalidRequest` es 400 y el resto de los fallos de carga es 503

- **Por qué:** un id de modelo que no está en el catálogo no se va a cargar nunca: reintentar
  no cambia nada. Con backoff exponencial, un cliente reintentaba un id inválido para siempre.
- **Alternativa descartada:** que todo error de carga fuera 503. Se descartó por lo anterior.
- **Costo:** el mapeo de `load` es propio (`statusForLoad`) y no el de `search`: una tabla
  más que mantener.

### Cada ruta valida su método

- **Por qué:** una ruta que acepta cualquier método tiene una superficie más grande de lo que
  el cliente necesita, y un POST sobre una ruta de lectura no puede tener un efecto
  observable.
- **Alternativa descartada:** dejar que `net/http` contestara cualquier método. Se descartó
  porque un 200 sobre un método inválido le dice al cliente que la operación se hizo.
- **Costo:** el 405 tiene que mandar la cabecera `Allow` para que el cliente sepa qué método
  usar.

### El body tiene que ser un único valor JSON

- **Por qué:** `json.Decoder.Decode` lee un valor y deja el resto del stream sin tocar, así
  que un body con basura después se aceptaba con 200 y la basura se perdía en el piso
  (BUG-006).
- **Alternativa descartada:** aceptar el primer valor e ignorar el resto. Se descartó porque
  escondería un error del cliente.
- **Costo:** un segundo `Decode` en cada request. Es una lectura más de un body que ya está
  en memoria.

### El status devuelve 200 aunque el motor esté caído

- **Por qué:** el status es un snapshot, no un probe: dice qué hay cargado. Cambiarlo a 503
  rompe `argosctl status` y el tool MCP, que leen el cuerpo para saber qué está cargado.
- **Alternativa descartada:** que `/v1/status` devolviera 503 con el store caído. Se descartó
  porque rompe dos clientes que hoy funcionan.
- **Costo:** hay dos endpoints de salud con propósitos distintos: `/readyz` es el readiness
  real y `/healthz` es liveness. Confundirlos es un error de despliegue (BUG-005, aceptado).

### `/healthz` no toca el motor

- **Por qué:** es liveness: contesta "el proceso está vivo". Si tocara el motor, un Qdrant
  lento mataría el liveness probe y el orquestador reiniciaría un daemon sano.
- **Alternativa descartada:** que `/healthz` consultara el store. Se descartó por lo anterior.
- **Costo:** un orquestador que use `/healthz` como readiness marca healthy con Qdrant caído.
  Por eso existe `/readyz`.

### Los errores de body se distinguen por el mensaje, no por el status

- **Por qué:** un body demasiado grande no es JSON inválido: el JSON estaba bien, era enorme,
  y el cliente tiene que achicarlo, no arreglar la sintaxis.
- **Alternativa descartada:** un 413 para el body grande. Se descartó porque cambiaría el
  contrato con los clientes que hoy ven 400.
- **Costo:** dos mensajes distintos con el mismo status. El cliente que quiera distinguirlos
  tiene que leer el texto.

### El panic se recupera en el middleware y no en cada handler

- **Por qué:** `net/http` ya recupera por conexión, así que el proceso sobrevive, pero la
  conexión muere sin respuesta y el cliente ve un error de transporte en vez de un status.
- **Alternativa descartada:** dejar la recuperación a `net/http`. Se descartó por lo anterior.
- **Costo:** el `writerGuard` tiene que interceptar la escritura para no mandar una segunda
  línea de estado sobre una respuesta ya empezada. Y el stack del panic se loguea entero:
  en un daemon con mucho tráfico, un panic por request llena el log.
