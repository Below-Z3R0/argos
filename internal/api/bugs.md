# Bugs y refactors — `internal/api`

Módulo de 293 líneas. Los hallazgos están verificados contra el código y, cuando
importa, contra el comportamiento real de `net/http` (hay tests que los fijan).

Severidades: **HIGH** = rompe el contrato con los clientes o tumba el servicio ·
**MED** = comportamiento incorrecto que un cliente puede sufrir · **LOW** = ergonomicidad
o robustez · **LIMITACIÓN** = decisión documentada, no un bug.

---

# Tanda MED/LOW — 2026-11-24 (`mod/api-med2`)

Las 10 entradas abiertas de este módulo quedaron con estado final. Ninguna quedó
abierta: cada una es **arreglada** (con su test y su commit), **aceptada** (con el
motivo y lo que se pierde) o **propuesta** (con la opción y su tabla de
antes/después, sin aplicar).

| Entrada | Sev | Estado | Commit | Qué quedó |
|---|---|---|---|---|
| BUG-001 | MED | ✅ arreglado | `d8b6954` | Un panic en un handler responde **500** con mensaje neutro (antes: sin respuesta, error de transporte). El panic se loguea con método, ruta y stack |
| BUG-002 | MED | ✅ arreglado | `6a752f4` | `ErrInvalidRequest` en `/v1/models/load` → **400** (antes: 503). El resto de los errores de load siguen en 503 |
| BUG-003 | LOW | ✅ arreglado | `03df01b` | Un body demasiado grande dice `cuerpo demasiado grande: ...`, no `JSON inválido: ...`. El status sigue siendo 400 |
| BUG-004 | MED | ✅ arreglado | `e606549` | `/v1/status` sigue en 200 pero el cuerpo dice si el motor está **degradado** (`degraded` + `degraded_reason`): Qdrant responde y no hay embedder cargado |
| BUG-005 | LOW | ✅ aceptado | `c815e44` | `/healthz` es liveness y `/readyz` es readiness: es la convención, no un bug. Lo que se pierde está escrito |
| BUG-006 | LOW | ✅ arreglado | `fd58616` | El body tiene que ser **un** valor JSON: la basura o un segundo objeto ahora son 400 (antes: 200 y se perdían) |
| BUG-007 | LOW | arreglado | `d14110b` | Las cuatro rutas de lectura validan el método: POST/PUT/DELETE → **405** (antes: 200). El 405 ahora manda `Allow` |
| BUG-008 | LIMITACIÓN | ✅ aceptado | `068b0c4` | Sin límite de concurrencia: es política de despliegue, no del módulo. Lo que se pierde está escrito |
| BUG-009 | LIMITACIÓN | ✅ aceptado | `b9097bf` | Los errores usan `http.Error` (`text/plain`), la convención de `net/http`. Cambiarlo a JSON cambia el contrato: queda anotado, no aplicado |
| BUG-010 | LOW | ✅ arreglado | `8d8f3ab` | Un `model` de solo espacios → `"all"`; un id con padding llega al catálogo recortado (antes: "modelo desconocido") |

**Los cuatro cambios de contrato, declarados.** Ninguno se aplicó en silencio:

| Cambio | Dónde | Antes | Después | Decidido |
|---|---|---|---|---|
| Panic en un handler | `d8b6954` | sin respuesta (EOF / connection reset) | **500** `error interno del servidor` | aplicado — no había contrato que romper: el cliente no recibía nada |
| `ErrInvalidRequest` en load | `6a752f4` | 503 | **400** | aplicado — el error es del cliente; reintentar un id inválido es inútil |
| Body con basura | `fd58616` | 200 (basura ignorada) | **400** | aplicado — el body tiene que ser un valor JSON |
| Método inválido en lectura | `d14110b` | 200 | **405** | aplicado — una ruta acepta un método, el del README |
| `/v1/status` con el motor caído | `e606549` | 200 | 200 + `degraded` | **aplicado** — opción B del usuario: no rompe a los dos clientes |
| Errores en JSON | `b9097bf` | `text/plain` | `application/json` | **no aplicado** — cambia el cuerpo de todos los errores |

**Verificación.** `go test ./internal/api/ -count=1` en verde, **100.0%** de
cobertura de statements. `go build ./...`, `go vet ./internal/api/` y
`gofmt -l internal/api/` limpios. Los 6 tests que **afirmaban** un bug
(`TestPanicInHandlerDoesNotKillTheServer`, `TestSearchIgnoresTrailingGarbage`,
`TestReadOnlyEndpointsAcceptAnyMethod`, `TestModelLoadDefaultsToAll`) se
**invirtieron**; no se borró ninguno ni se agregó ningún `t.Skip`.

---

## BUG-001 — Un panic en un handler no tumba el proceso, pero deja al cliente sin respuesta

**Severidad:** MED
**Archivo:** `server.go` — middleware `recoverMiddleware` + `writerGuard`
**Estado:** ✅ **arreglado** — el módulo responde **500** ante un panic y lo loguea
con método, ruta y stack. Test: `TestPanicInHandlerReturns500` (el test anterior
`TestPanicInHandlerDoesNotKillTheServer` **afirmaba el bug**: se invirtió la
aserción, no se borró).

**Qué se rompía.** No había `recover()` en ningún handler. Cuando un handler entra en
pánico, `net/http` lo recupera **por conexión** (`conn.serve` tiene un `defer` con
`recover()`): el proceso sobrevive, pero el stack trace va al `ErrorLog` del server y
la conexión se cierra sin respuesta. El cliente ve un error de transporte
(`EOF`/`connection reset`), **no** un 500.

**Por qué importaba.** Un cliente que solo mira el status code (como `argosctl` en
`main.go:2155`, que chequea `resp.StatusCode != http.StatusOK`) no puede distinguir
"el daemon se cayó" de "una petición puntual falló". Además el stack trace sale por
stderr, que el daemon no loguea con contexto: queda enterrado.

**Arreglo (aplicado).** `recoverMiddleware` envuelve el `ServeMux` que devuelve
`Handler()`: captura el panic, lo loguea con método, ruta, valor y stack
(`logger.Printf`), y responde `500 error interno del servidor`. El mensaje es
neutro a propósito: el valor del panic **no** viaja al cliente (un `panic("boom")` no
puede filtrar detalle interno). `writerGuard` recuerda si el handler ya escribió algo,
para no mandar una segunda línea de estado sobre una respuesta empezada.

**Contrato: antes / después.**

| | antes | después |
|---|---|---|
| respuesta al cliente | ninguna (`EOF` / `connection reset`) | `500` + `error interno del servidor` (`text/plain`) |
| proceso | sobrevive | sobrevive |
| log | stack crudo por stderr | método + ruta + panic + stack |
| detalle del panic | — | nunca sale al cliente |

---

## BUG-002 — `ErrInvalidRequest` en `/v1/models/load` se traduce a 503 en vez de 400

**Severidad:** MED
**Archivo:** `server.go` — `modelAction` + helper `statusForLoad`
**Estado:** ✅ **arreglado** — `statusForLoad` (`server.go`): un `ErrInvalidRequest`
puro es **400**; el resto sigue siendo **503**. Test:
`TestModelLoadInvalidRequestIs400` y `TestModelUnloadInvalidRequestIs400`.

**Qué se rompía.** El handler de `load` no consultaba la tabla de errores: cualquier
error del motor salía como 503. Pero `engine.LoadModel` devuelve
`fmt.Errorf("%w: %v", ErrInvalidRequest, err)` cuando el id no está en el catálogo
(`internal/service/engine.go:505`) o cuando la tarea no es embedding ni reranker
(`engine.go:520`).

O sea: pedir `/v1/models/load` con `{"model":"no-existe"}` es **error del cliente**,
y sin embargo salía **503 Service Unavailable**, que dice "reintentá".

**Por qué importaba.** La tabla de errores es un contrato. La fila `ErrInvalidRequest →
400` es la que le dice al cliente "tu pedido está mal, no reintentes". Acá esa fila se
perdía: un cliente con retry exponencial ante 503 reintenta un id inválido para
siempre. `UnloadModel` sí usaba 400, así que **load y unload no eran simétricos**
para el mismo error.

**Arreglo (aplicado).** `statusForLoad` mira el centinela del motor, del lado de
`api` — no se tocó `internal/service`:

```go
func statusForLoad(err error) int {
	if errors.Is(err, service.ErrInvalidRequest) {
		return http.StatusBadRequest
	}
	return http.StatusServiceUnavailable
}
```

La precedencia es la misma que la tabla de `search` (`ErrInvalidRequest` primero) y la
misma que usa el motor: un id que no está en el catálogo vuelve como `ErrInvalidRequest`
**puro**, sin envolver (`internal/service/engine.go:737` devuelve el error tal cual
en vez de envolverlo con `ErrModelUnavailable`). Un `ErrModelUnavailable` puro —el
modelo no está cargado o no entra en RAM— sigue siendo 503.

**Contrato: antes / después.**

| `POST /v1/models/load` | antes | después |
|---|---|---|
| `ErrInvalidRequest` (id inexistente, id que no es embedder ni reranker) | **503** | **400** |
| `ErrModelUnavailable` (no cargado, sin RAM) | 503 | 503 |
| cualquier otro error | 503 | 503 |
| `POST /v1/models/unload`, `ErrInvalidRequest` | 400 | 400 (sin cambio) |

**Quién lo ve.** El único cliente de esta ruta es el tool MCP
(`internal/mcp/daemon/client.go:58`), que devuelve el status y el cuerpo del error
tal cual (`StatusError`); `argosctl` no la llama. Ningún cliente **ramifica** entre
400 y 503 acá: los dos son "error", y el texto del error viaja en el cuerpo. El
cambio real es que el 400 le dice al cliente que reintentar es inútil.

---

## BUG-003 — `search` no distingue "cuerpo muy grande" de "JSON inválido"

**Severidad:** LOW
**Archivo:** `server.go` — helper `decodeError`
**Estado:** ✅ **arreglado** — `decodeError` detecta `*http.MaxBytesError` y escribe
`cuerpo demasiado grande: ...` en vez de `JSON inválido: ...`. El **status sigue
siendo 400** en los dos casos. Test:
`TestSearchDistinguishesTooLargeFromInvalidJSON` (4 casos: search y load, cuerpo
grande y JSON inválido).

**Qué se rompía.** `http.MaxBytesReader` corta la lectura y el `Decode` falla con
`http: request body too large`. El handler respondía `400` con el texto
`JSON inválido: http: request body too large`. El mensaje mencionaba el límite (el
test lo comprobaba), pero el prefijo "JSON inválido" mentía: el JSON era válido,
lo que pasó es que era enorme.

**Por qué importaba.** Un cliente que parsea el mensaje para decidir qué hacer
("JSON inválido" → corregir el payload; "too large" → achicar) tenía que hacer
sub-string matching sobre texto en castellano. Frágil, pero no rompía nada: el 400
era correcto y el límite se anunciaba.

**Arreglo (aplicado).** `decodeError` mira si el error es un `*http.MaxBytesError`
(`errors.As`) y, si lo es, dice `cuerpo demasiado grande: ...`; si no, sigue
diciendo `JSON inválido: ...`. Los dos mensajes ahora dicen la verdad y un cliente
puede distinguirlos sin adivinar. Aplica igual a `/v1/search` (1 MiB) y a
`/v1/models/*` (64 KiB), que compartían el mismo texto.

**Contrato: antes / después.**

| caso | antes | después |
|---|---|---|
| body > límite, status | 400 | 400 (sin cambio) |
| body > límite, mensaje | `JSON inválido: http: request body too large` | `cuerpo demasiado grande: http: request body too large` |
| JSON inválido, status | 400 | 400 (sin cambio) |
| JSON inválido, mensaje | `JSON inválido: <err>` | `JSON inválido: <err>` (sin cambio) |

**Lo que NO se hizo, a propósito.** Responder **413** en vez de 400 sería más
honesto, pero **cambia el código de estado** y con él el contrato con `argosctl` y
el tool MCP, que hoy ven 400 para cualquier body que no entra. Eso es una decisión
de producto, no un fix silencioso: queda como **PROPUESTO**, no aplicado. La
diferencia de mensaje (que es lo que este bug pedía) se resolvió sin tocar el
código.

---

## BUG-004 — `/v1/status` devuelve 200 aunque el motor esté caído

**Severidad:** MED
**Archivo:** `server.go` — handler `status`; `internal/service/engine.go` — `Status`
**Estado:** ✅ **ARREGLADO** — el **código HTTP no cambia** (200) y el cuerpo gana
`degraded` + `degraded_reason`. Es la opción que el encargo llama **opción B**; la
503 (la "opción B" del bug original) queda **descartada**: rompe `argosctl status` y
el tool MCP.

**Qué se rompía.** `service.Status` no es `(v, error)`: es una struct. El handler la
serializa tal cual. Cuando Qdrant está caído, `engine.Status` igual devuelve
`Collection`, `Model`, etc., y pone `Ready: false` (`internal/service/engine.go:471`,
`st.Ready = e.store.Health(ctx) == nil`) — pero el **código HTTP sigue siendo 200**.

**Por qué importa.** Un cliente que decide "¿puedo consultar?" mirando el status code
de `/v1/status` cree que puede, y después cada búsqueda le da 502. La información
correcta (`ready: false`) está en el JSON, pero hay que saber que está ahí.
`/readyz` sí devuelve 503 — es el endpoint correcto para readiness, y está
documentado como tal en el README. El `healthcheck` de Docker del daemon ya apunta
a `/readyz` (`compose.yaml:70`), no a `/v1/status`.

**Lo que se aplicó.** `service.Status` gana dos campos:

| campo | qué dice |
|---|---|
| `degraded` | `true` cuando Qdrant responde **y** no hay ningún embedder cargado: el motor está vivo pero no tiene con qué buscar |
| `degraded_reason` | el motivo en palabras (`"embedder no cargado"`); **solo aparece** cuando hay degradación (`omitempty`) |

`ready` **no** cambia de significado: sigue siendo «Qdrant responde». La degradación
es de otro eje: el store está sano pero falta el embedder. Por eso `degraded` es
`ready && len(embedders) == 0`: con el store caído el motor no está degradado, está
**caído**, y `/readyz` es el que contesta 503.

**Por qué no se cambió el código HTTP.** Las dos opciones de siempre y la elegida:

| | opción A: `?strict=1` | opción B: siempre 503 si no está listo | **la elegida: 200 + `degraded`** |
|---|---|---|---|
| `GET /v1/status` con el store caído | **200** (como hoy) + `ready:false` | **503** + `ready:false` en el cuerpo | **200** + `ready:false` + `degraded:false` |
| `GET /v1/status?strict=1` con el store caído | **503** + `ready:false` | **503** + `ready:false` | **200** (la query no cambia el contrato) |
| `GET /v1/status` con el store sano | 200 | 200 | 200 |
| `argosctl status` (`cmd_misc.go:129`) | sigue funcionando: usa la ruta sin `strict` | **se rompe**: `StatusCode != 200` → error, y el JSON del estado no se imprime | **sigue funcionando**: el JSON ahora trae `degraded` |
| tool MCP `Status` (`internal/mcp/daemon/client.go:88`) | sigue funcionando | **se rompe**: `do()` devuelve `StatusError` en cualquier != 200 | **sigue funcionando** |
| `argosctl` memory states (`cmd_misc.go:262`) | sigue funcionando | **se rompe**: no decodifica el cuerpo de un 503 | **sigue funcionando** |

La opción B (503 siempre) rompe los dos clientes que leen esta ruta: `argosctl status`
deja de mostrar el estado justo cuando hay que diagnosticar; el tool MCP deja de poder
leer el snapshot. La opción A no rompe nada, pero cambia la forma de la URL y un cliente
que no la conoce sigue con el 200: deja el problema abierto para el cliente que importa.
Ninguna de las dos era "el arreglo": eran dos decisiones de producto con distinto costo.

**La opción elegida.** El código HTTP no se toca (el usuario lo decidió así) y en su
lugar el cuerpo dice si el motor sirve para buscar. `/v1/status` sigue siendo 200
siempre; lo que cambia es que ahora el cliente **puede saber** que el motor está
degradado sin tener que adivinarlo por la lista de embedders.

**Qué queda.** Un cliente que quiere "¿puedo consultar?" sigue teniendo `/readyz` (503)
para el store y ahora `degraded` para el embedder. Un cliente que solo mira el
código HTTP sigue sin ver la diferencia: es el costo asumido de no romper los dos
clientes que leen esta ruta.

---

## BUG-005 — `healthz` no valida nada; un orquestador puede marcar healthy con el store caído

**Severidad:** LOW (documentado como intentional)
**Archivo:** `server.go` — handler `healthz`
**Estado:** ✅ **aceptado** — es la convención **liveness ≠ readiness**, no un bug.
Sin cambios de código. Fijado por `TestHealthzNeverTouchesEngine` (el motor con
todos sus métodos en error y `/healthz` igual responde 200 `ok`, con **cero** llamadas
registradas).

**Qué se rompía.** `/healthz` es una constante. Responde `ok` sin tocar el motor, y
`/readyz` es el que consulta. Es la convención correcta (liveness ≠ readiness) y está
documentada en el README.

**Por qué importaba.** Solo importa si alguien apunta el readiness probe a `/healthz`
en vez de a `/readyz`. Es un error de configuración del despliegue, no del código.

**Por qué se acepta (y qué se pierde).** Liveness y readiness son preguntas
distintas: `/healthz` pregunta *"¿el proceso está vivo?"* y `/readyz` pregunta *"¿el
motor puede atender una búsqueda?"*. Si `/healthz` consultara el store, un Qdrant
caído haría que Docker **matara y reiniciara** el daemon (`compose.yaml:69-72`), y
un store caído no es un proceso muerto: reiniciar no lo arregla y cada reinicio
cuesta el tiempo de carga del modelo.

**Qué se pierde.** Un orquestador que use `/healthz` como readiness marca el servicio
healthy con el store caído. La mitigación es de despliegue: apuntar el probe a
`/readyz`. Y ya está: el `healthcheck` del daemon en `compose.yaml:70` usa
`/readyz`, no `/healthz`. (El `/healthz` de `compose.yaml:104` es el del servidor
MCP, `cmd/argos-mcp/main.go:70`, que es otro módulo.)

**Nota (actualizada tras BUG-001).** Con Qdrant caído, `readyz` da 503 (correcto). Con
un panic en un handler, el módulo ahora responde **500** en vez de cortar la
conexión (BUG-001), y `/healthz` sigue dando 200 porque nunca consultó el motor: por
eso es liveness y no readiness.

---

## BUG-006 — El decoder acepta basura después del primer valor JSON

**Severidad:** LOW
**Archivo:** `server.go` — helper `decodeJSON`
**Estado:** ✅ **arreglado** — `decodeJSON` exige que el body sea **exactamente un
valor JSON**: después del primer `Decode` hace un segundo y tiene que dar `io.EOF`.
Si no, es 400. Test: `TestSearchRejectsTrailingGarbage` (4 casos) — el test viejo
`TestSearchIgnoresTrailingGarbage` **afirmaba el bug**: se invirtió la aserción, no
se borró.

**Qué se rompía.** `json.Decoder.Decode` leía **un** valor JSON y dejaba el resto del
stream sin mirar. `{"query":"hola"} esto no es json` se procesaba con 200 y la basura
se ignoraba silenciosamente.

**Por qué importaba.** Bajo, pero es la clase de cosa que después se convierte en
"aceptamos requests duplicados" o "el body tenía dos objetos y el segundo se
perdió".

**Arreglo (aplicado).** `decodeJSON(w, r, limit, v)` encapsula el patrón:

```go
dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
if err := dec.Decode(v); err != nil {
    return err
}
var extra json.RawMessage
err := dec.Decode(&extra)
switch {
case errors.Is(err, io.EOF):
    return nil        // un valor y nada más: es el caso normal
case err != nil:
    return err        // la basura no es JSON
default:
    return errTrailingJSON  // hay un segundo valor JSON
}
```

Aplica a `/v1/search` (1 MiB) y a `/v1/models/*` (64 KiB), que compartían el mismo
patrón. **El espacio en blanco al final sí se acepta**: el segundo `Decode` se come
los espacios y recién ahí da `io.EOF`.

**Contrato: antes / después.**

| body | antes | después |
|---|---|---|
| `{"query":"hola"}` | 200 | 200 (sin cambio) |
| `{"query":"hola"}` + espacios | 200 | 200 (sin cambio) |
| `{"query":"hola"} basura` | **200** (basura ignorada) | **400** `JSON inválido: ...` |
| `{"query":"hola"} {"query":"otro"}` | **200** (el segundo se perdía) | **400** `JSON inválido: el cuerpo tiene más de un valor JSON` |
| `{"query":"hola"} 42` | **200** | **400** |

**Quién lo ve.** `argosctl` y el tool MCP mandan **un** objeto JSON construido con
`json.Marshal` (`cmd/argosctl/main.go:2206`, `internal/mcp/daemon/client.go:48`):
no hay trailing data, así que no cambian. El que podría mandarla es un cliente a
mano con `curl -d '...'`; para ese, un 400 honesto es mejor que un 200 que se
come la mitad del body.

---

## BUG-007 — Solo `/v1/search` y `/v1/models/*` validan el método HTTP

**Severidad:** LOW
**Archivo:** `server.go` — helper `requireMethod`
**Estado:** ✅ **arreglado** — `requireMethod(w, r, want)` valida el método en las
**siete** rutas: POST en `/v1/search` y `/v1/models/*`, GET en `/v1/status`,
`/metrics`, `/readyz` y `/healthz`. Test: `TestReadOnlyEndpointsRejectWriteMethods`
— el test viejo `TestReadOnlyEndpointsAcceptAnyMethod` **afirmaba el bug**: se
invirtió la aserción, no se borró.

**Qué se rompía.** `status`, `metrics`, `readyz` y `healthz` respondían 200 a `POST`,
`PUT` y `DELETE`. No era un problema funcional (son idempotentes), pero era una
inconsistencia: la API es "POST donde hay escritura, GET donde no" y las rutas de
escritura sí lo chequeaban.

**Por qué importaba.** Bajo. Un `POST /v1/status` desde un cliente mal escrito no
fallaba, lo que escondía el error del cliente.

**Arreglo (aplicado).** Un helper `requireMethod` reemplaza los tres chequeos
inlined:

```go
func requireMethod(w http.ResponseWriter, r *http.Request, want string) bool {
	if r.Method == want {
		return true
	}
	w.Header().Set("Allow", want)
	http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
	return false
}
```

De paso el 405 ahora manda la cabecera `Allow` con el método que la ruta acepta: es
lo que pide RFC 9110 para un 405 y es lo que un cliente necesita para saber qué
usar.

**Contrato: antes / después.**

| ruta | método | antes | después |
|---|---|---|---|
| `/v1/status`, `/metrics`, `/readyz`, `/healthz` | GET | 200 | 200 (sin cambio) |
| `/v1/status`, `/metrics`, `/readyz`, `/healthz` | POST/PUT/DELETE/PATCH | **200** | **405** `método no permitido` |
| `/v1/search`, `/v1/models/*` | POST | 200 | 200 (sin cambio) |
| `/v1/search`, `/v1/models/*` | otro | 405 | 405 (sin cambio) + cabecera `Allow` |
| `/v1/status`, `/metrics`, `/readyz`, `/healthz` | HEAD | **200** | **405** |

**Nota sobre HEAD.** El módulo es estricto: una ruta accepts **un** método, el
declarado en el README. `/v1/search` ya rechazaba HEAD con 405 antes de este arreglo
(`TestSearchRejectsNonPostMethods`); ahora las de lectura hacen lo mismo. Es
consistente, y ningún cliente del repo usa HEAD: Prometheus scrapea `/metrics` con
GET y los healthchecks de `compose.yaml` usan `curl -fsS` (GET).

**Quién lo ve.** `argosctl` lee `/v1/status` con GET (`main.go:2309`, `main.go:2454`),
el tool MCP también (`internal/mcp/daemon/client.go:81`), Prometheus scrapea
`/metrics` con GET y los healthchecks de Docker usan GET. Ninguno cambia.

---

## BUG-008 — Sin límite de concurrencia: N búsquedas compiten por el mismo modelo

**Severidad:** LIMITACIÓN
**Archivo:** `server.go` (no hay middleware), `cmd/argosd/main.go:139`
**Estado:** ✅ **aceptado** — es una **decisión de diseño**, no un bug. Sin cambios
de código.

**Qué se rompía.** No hay semáforo ni `MaxConns`. N búsquedas simultáneas llegan al
motor. El motor serializa con `e.use.RLock()` (`internal/service/engine.go:241`), así
que **no hay data race**, pero todas compiten por la misma sesión ONNX: la cola crece
y el time to first result se dispara. El timeout de 2 min (`server.go`) se come las
peticiones de la cola.

**Por qué importaba.** Con 10 búsquedas concurrentes sobre la misma colección, la
última espera ~10× el tiempo de una. El cliente ve 504 y no un 429.

**Por qué se acepta (y qué se pierde).** El módulo vive en loopback y lo expone el
daemon. La convención de RAM la maneja el motor (`ramHeadroomMB`,
`internal/service/engine.go:34`) y la serialización la hace su lock: **no hay
corrida de datos**, y el `RWLock` es precisamente el mecanismo que evita que dos
búsquedas toquen la misma sesión a la vez. Un rate limit en este módulo sería una
decisión de despliegue, no del módulo: el lugar natural es el `http.Transport` del
cliente (`MaxConnsPerHost`) o un middleware con semáforo en el daemon, que es donde
se puede ver quién pidió qué.

**Qué se pierde.** Sin un límite, el cliente que manda 10 búsquedas a la vez ve la
última tardar ~10× y recibe 504 en vez de un 429 que le dijera "esperá". Se pierde la
**señal de cola**: el 504 dice "timeout", no "estás saturado". El costo es que el
cliente que puede reintentar no sabe si reintentar sirve.

**Por qué no se arregla acá.** Poner el semáforo en `api` cambiaría el contrato HTTP
(aparecería un 429 nuevo) y mezclaría dos políticas de despliegue —cuántas
búsquedas concurrentes y con qué timeout— en el módulo que sólo traduce HTTP. La
decisión de cuánto es "mucho" es del que despliega, no del módulo.

---

## BUG-009 — `Content-Type` de las respuestas de error no es JSON

**Severidad:** LIMITACIÓN
**Archivo:** `server.go` — los cinco `http.Error` del módulo
**Estado:** ✅ **aceptado** — es la convención de `net/http` y el contrato ya está
escrito. Sin cambios de código.

**Qué se rompía.** Las respuestas de **éxito** JSON usan `application/json`
(`writeJSON` — verificado). Las de **error** usan `http.Error`, que pone
`text/plain; charset=utf-8` con el texto del error como cuerpo.

**Por qué importaba.** Un cliente tiene que parsear dos formatos distintos según el
status. Es la convención de `net/http` y los clientes actuales (`argosctl`,
`internal/mcp/daemon/client.go:88-90`) la manejan bien: leen el cuerpo crudo y lo
meten en el mensaje de error.

**Por qué se acepta (y qué se pierde).** `http.Error` **es** la manera canónica de
`net/http` de responder un error: no inventó un formato, usa el que la biblioteca
reserva para eso. Los dos clientes del repo leen el cuerpo crudo y lo muestran como
mensaje, así que un JSON los obligaría a deserializar para mostrar la misma frase.
El README ya dice que "el código HTTP es lo que los clientes usan; no parsear el
cuerpo": con `text/plain` esa instrucción es literal.

**Qué se pierde.** Un cliente genérico que quiera el error **estructurado** (un
`code` de máquina, no una frase) tiene que parsear texto en castellano o inferir el
código desde el status. Con JSON sería `{"error": "..."}` y listo. Hoy el status ya
le da esa información: 400 es del cliente, 503 es reintentable, 504 es timeout.

**Nota (sigue valiendo).** `/metrics` es `text/plain; version=0.0.4` a propósito
(Prometheus), y `/readyz` y `/healthz` son texto plano a propósito. Todo correcto.

**Lo que NO se va a hacer.** Cambiar el `Content-Type` de las respuestas de error a
`application/json` **cambia el contrato**: el cuerpo de todos los errores cambia de
`texto plano` a `{"error": "..."}`, y los clientes que lo muestran crudo empiezan a
mostrar JSON con comillas y llaves. Es un cambio de contrato, no un fix: si algún
día se quiere, va con su tabla antes/después y el cambio simultáneo de los dos
clientes. Queda anotado acá, no aplicado.

---

## BUG-010 — `model` con espacios va a `LoadModel` en vez de a `Load`

**Severidad:** LOW
**Archivo:** `server.go` — `modelAction`
**Estado:** ✅ **arreglado** — `req.Model = strings.TrimSpace(req.Model)` antes del
chequeo de `"all"`. Tests: `TestModelLoadDefaultsToAll` (el viejo **afirmaba el
bug**: se invirtió la aserción) y `TestModelLoadTrimsTheModelID` (nuevo).

**Qué se rompía.** Solo el string **exactamente vacío** se convertía en `"all"`.
`{"model":"  "}` (dos espacios) pasaba el chequeo de `== ""` y caía en el `default`
del switch: se buscaba un modelo llamado `"  "` en el catálogo y fallaba con
`ErrInvalidRequest` → 503 (hoy 400, ver BUG-002).

**Por qué importaba.** Un cliente que arma el JSON con espacios en blanco accidental
recibía un error confuso ("modelo desconocido") en lugar de la intención evidente
("cargá todo").

**Arreglo (aplicado).** Una línea, igual que hace `search` con `req.Query`:

```go
req.Model = strings.TrimSpace(req.Model)
if req.Model == "" {
    req.Model = "all"
}
```

Aplica igual a `load` y a `unload`: los dos comparten `modelAction`, y un `unload`
con espacios también buscaba un modelo inexistente.

**Contrato: antes / después.**

| body | antes | después |
|---|---|---|
| `{"model":"  "}` | **400/503** "modelo desconocido" | **200** `{"model":"all","loaded":true}` |
| `{"model":"\t\n "}` | 400/503 | **200** `{"model":"all","loaded":true}` |
| `{"model":" nomic-embed-text "}` | 400/503 "modelo desconocido" | **200** `{"model":"nomic-embed-text",...}` — el id llega al catálogo sin el padding |
| `{"model":""}` | 200 `{"model":"all",...}` | 200 (sin cambio) |
| `{}` | 200 `{"model":"all",...}` | 200 (sin cambio) |
| `{"model":"embed"}` | 200 | 200 (sin cambio) |

**El cuerpo de la respuesta también cambia**: `model` ahora devuelve el modelo
**resuelto** (el que se pidió, ya recortado), no el string crudo que vino. Para
`{"model":"  "}` eso es `"all"`; para `{"model":" nomic-embed-text "}` es
`"nomic-embed-text"`. Es lo mismo que ya hacía `search` con `query`.

**Quién lo ve.** El tool MCP manda el modelo que le pasó el usuario
(`internal/mcp/daemon/client.go:58`); antes de este arreglo, un modelo con espacios
alrededor fallaba con "modelo desconocido".

---

## Refactors pendientes (no bugs)

- **Extraer la tabla de errores a una función** (`statusFor(err) int`) y usarla en
  `search` **y** en `modelAction`. Parcialmente hecho: `modelAction` ya consulta el
  centinela con `statusForLoad` (BUG-002), pero `search` todavía tiene el switch
  inline y los dos no comparten tabla. Una sola tabla = un solo lugar donde el
  contrato vive. **Pendiente**: unificar, con el cuidado de que `load` y `search`
  tienen precedencias distintas (ver las tablas de BUG-002).
- **Logging de requests** con duración. El middleware de `recover()` ya existe
  (BUG-001) y es el lugar natural para colgarlo: el `ServeMux` que devuelve
  `Handler()` ya está envuelto.
- **`Content-Type` de request no se valida**: un POST con `text/plain` y un JSON
  válido se acepta. Trivialmente agregable, pero también trivialmente evitable.

## Lo que NO es bug

- **No hay auth, TLS, CORS ni rate limit.** Decisión documentada: el módulo vive en
  loopback y lo expone el daemon, que es quien autentica y termina TLS. Ver README.
- **`/healthz` fijo.** Convención liveness/readiness estándar. Ver BUG-005.
- **No hay `Content-Type: application/json` en las rutas de texto.** Intencional.
