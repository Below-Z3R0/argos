# Tests — `internal/api`

## Estado

```
Cobertura:  41.3%  →  100.0%   de statements del paquete
Tests:      5 test funs (antes) → 36 (ahora)  = 57 casos, con subtests
Comando:    go test ./internal/api/... -cover -count=1
```

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/api
go test ./internal/api/... -cover -count=1   # ok  coverage: 100.0% of statements
go vet ./internal/api/...                    # limpio
gofmt -l internal/api/                        # vacío
```

Todos los tests son **deterministas**: `httptest`, un `Engine` falso, sin red, sin
`argosd`, sin Qdrant, sin modelo ONNX. No hay `t.Skip()` y no hay test que dependa
del orden.

## Tanda MED/LOW — 2026-11-24 (`mod/api-med2`)

Se agregaron 5 test funs y se **invirtieron** 4 que afirmaban un bug. Ningún test
se borró y no se agregó ningún `t.Skip`.

| Test | Qué cierra |
|---|---|
| `TestPanicInHandlerReturns500` | **BUG-001** (invierte `TestPanicInHandlerDoesNotKillTheServer`): un panic → 500 con mensaje neutro, sin el valor del panic en el cuerpo, con la ruta en el log, y el servidor sigue sirviendo |
| `TestModelLoadInvalidRequestIs400` | **BUG-002**: `ErrInvalidRequest` en load → 400. 6 casos, incluida la precedencia sobre `ErrModelUnavailable` |
| `TestModelUnloadInvalidRequestIs400` | **BUG-002**: el caso simétrico de unload |
| `TestSearchDistinguishesTooLargeFromInvalidJSON` | **BUG-003**: cuerpo grande y JSON inválido tienen mensajes distintos |
| `TestStatusStays200WhenEngineIsNotReady` | **BUG-004**: fija el contrato actual de `/v1/status` (200 + `ready:false`) mientras la corrección queda propuesta |
| `TestSearchRejectsTrailingGarbage` | **BUG-006** (invierte `TestSearchIgnoresTrailingGarbage`): el body tiene que ser un valor JSON |
| `TestReadOnlyEndpointsRejectWriteMethods` | **BUG-007** (invierte `TestReadOnlyEndpointsAcceptAnyMethod`): las rutas de lectura rechazan los métodos de escritura con 405 |
| `TestModelLoadDefaultsToAll` | **BUG-010** (invierte la aserción): un modelo de solo espacios → `all` |
| `TestModelLoadTrimsTheModelID` | **BUG-010**: un id con padding llega al catálogo recortado |

## `path_prefix` — BUG-01 del MCP (`mod/mcp-p3-bug01`)

El CLI ya traducía `--path-prefix` a `filters["dirs"]`; la API no aceptaba el campo y el
MCP no lo mandaba. Ahora el handler lo recibe y aplica la misma regla.

| Test | Qué prueba |
|---|---|
| `TestSearchPathPrefixBecomesTheDirsFilter` | `"path_prefix":"/work/"` llega al motor como `filter["dirs"]="work"` |
| `TestSearchPathPrefixWinsOverTheDirsFilter` | si el cliente manda `filter.dirs`, gana `path_prefix`; los otros filtros sobreviven |
| `TestSearchWithoutPathPrefixKeepsTheDirsFilter` | sin `path_prefix`, un `filter.dirs` explícito queda intacto |

## `status_degraded_test.go` — los 2 tests del `degraded` (`mod/dims-status`)

| Test | Qué prueba |
|---|---|
| `TestStatusCarriesTheDegradedFlag` | **BUG-004**: `/v1/status` sigue en **200** y el cuerpo trae `degraded: true` y `degraded_reason: "embedder no cargado"` |
| `TestStatusSaysWhenItIsNotDegraded` | Sin degradación: `degraded: false` y `degraded_reason` **no** está en el JSON (`omitempty`) |

El código HTTP no se toca: el 200 sigue siendo el de `TestStatusStays200WhenEngineIsNotReady`.
Lo que se agrega es el par de campos del cuerpo, y la lectura cruda del JSON (a un
`map[string]any`) es la que verifica que `degraded_reason` **no** aparece cuando no
hay degradación.

## El doble de test

`Engine` (`server.go:16-26`) existe para esto. El doble es `stubEngine`
(`server_contract_test.go:22`): registra **cada llamada** (contadores, último request,
deadline observado) y devuelve lo que se le programe. Los contadores permiten
afirmar lo que **no** pasó: "con query vacía, el motor no se tocó" (0 llamadas).

Es el **único** doble del paquete: el `fakeEngine` que traía `server_test.go`
duplicaba la interfaz entera con los mismos defaults, así que se eliminó y los
5 tests originales ahora usan `stubEngine`. Un solo doble, una sola fuente de verdad.

## `server_test.go` — los 5 tests originales

| Test | Qué prueba |
|---|---|
| `TestSearchOK` | POST `/v1/search` con query válida → 200, 1 hit, y el request reenviado al motor (`db`, `k` intactos) |
| `TestSearchRejectsEmptyQuery` | query de solo espacios → 400 |
| `TestSearchRejectsBadJSON` | body `{` (JSON truncado) → 400 |
| `TestSearchRejectsGET` | GET en `/v1/search` → 405 |
| `TestStatusAndHealth` | `/v1/status` devuelve el status del motor; `/healthz` → 200 |

Cobertura que dejaban: 41.3%. Los caminos de error del motor, las rutas de modelos,
`/metrics`, `/readyz` y los límites de tamaño no estaban cubiertos.

## `server_contract_test.go` — los 24 tests nuevos (13 tablas, 11 subtests)

### La tabla de errores (el contrato)

| Test | Qué prueba |
|---|---|
| `TestSearchErrorTable` | **14 casos en tabla**: cada centinela del motor → su código HTTP **y** su `code` JSON. `ErrInvalidRequest`→400/`invalid_request`, `ErrCollectionNotFound`→404/`collection_not_found`, `ErrModelUnavailable`→503/`model_unavailable`, `ErrStoreUnavailable`→502/`store_unavailable`, `context.Canceled`→504/`timeout`, `context.DeadlineExceeded`→504/`timeout`, error desconocido→500/`internal_error`. Incluye las variantes **envueltas** (`fmt.Errorf("%w")`), que prueban que el `errors.Is` funciona. Verifica además que el cuerpo mentione el error y que el `Content-Type` sea `application/json` |
| `TestSearchErrorTablePrecedence` | Un error que envuelve `ErrModelUnavailable` **y** `ErrStoreUnavailable` da 503: el switch evalúa en orden y el modelo gana |
| `TestSearchWithAMissingCollectionIsA404` | La colección que no existe es un **404** con `code: collection_not_found` y un mensaje que dice qué falta. No es un 503 (reintentar no la hace aparecer) ni un 500 |

Esta es la parte que no se debe tocar sin revisar `argosctl` y el tool MCP.

### `/v1/search`

| Test | Qué prueba |
|---|---|
| `TestSearchForwardsWholeRequest` | Los 13 campos de `service.SearchRequest` llegan intactos al motor (`query`, `db`, `dbs`, `model`, `exclude_dbs`, `k`, `max_per_file`, `min_score`, `rerank`, `mode`, `rerank_depth`, `filter`). Respuesta 200 con `Content-Type: application/json` |
| `TestSearchSetsTwoMinuteTimeout` | El handler pone un deadline de ~2 min en el contexto (`server.go:67`) |
| `TestSearchRejectsBodyOverOneMiB` | Body > 1 MiB → 400, **sin** llamar al motor, y el mensaje menciona `too large`. Cubre el `MaxBytesReader` de `server.go:58` |
| `TestSearchDistinguishesTooLargeFromInvalidJSON` | **BUG-003**: los dos casos que comparten el 400 tienen mensajes distintos. 4 casos (search/load × cuerpo grande/JSON inválido): el cuerpo grande **no** dice "JSON inválido", el JSON inválido **no** dice "too large", y en los dos el motor no se toca |
| `TestSearchEmptyQueryNeverReachesEngine` | `""`, `"   "` y `"\t\n "` → 400 y **0 llamadas al motor**. Distingue el guard de `server.go:63` del error del motor |
| `TestSearchRejectsNonPostMethods` | GET/PUT/DELETE/PATCH/HEAD en `/v1/search` → 405, motor sin tocar |
| `TestSearchRejectsTrailingGarbage` | **BUG-006**: el body tiene que ser **un** valor JSON. 4 casos: basura, un segundo objeto JSON y un número → 400 y **0 llamadas al motor**; espacios al final → 200, el body sigue siendo válido |

### Las otras rutas

| Test | Qué prueba |
|---|---|
| `TestStatusReturnsJSON` | `/v1/status` → 200, `application/json`, y **todos** los campos de `service.Status` (`collection`, `model`, `provider`, `ready`, listas) |
| `TestMetricsReturnsPlainText` | `/metrics` → 200 con `Content-Type: text/plain; version=0.0.4` y el texto del motor **sin modificar** (ni siquiera un newline) |
| `TestReadyOKAndNotReady` | `/readyz` sano → 200 `ready\n` con deadline de ~2 s; con error → 503 `no listo: <motivo>` |
| `TestHealthzNeverTouchesEngine` | `/healthz` → 200 `ok\n` y **cero** llamadas a cualquier método del motor (contadores en 0) |
| `TestUnknownRouteIs404` | Ruta inexistente → 404 |
| `TestReadOnlyEndpointsRejectWriteMethods` | **BUG-007**: las cuatro rutas de lectura rechazan POST/PUT/DELETE/PATCH con **405**. El GET de cada una sigue en 200, y el motor no se toca (salvo `/readyz`, que por diseño consulta `Ready`) |

### `/v1/models/load` y `/v1/models/unload`

| Test | Qué prueba |
|---|---|
| `TestModelLoadRoutesToTheRightEngineCall` | `embed`/`rerank`/`all` → `engine.Load(ctx, kind)`; cualquier otro id → `engine.LoadModel(ctx, id)`. Respuesta JSON `{"model":..., "loaded":true}` |
| `TestModelLoadDefaultsToAll` | **BUG-010**: `{}`, `{"model":""}`, `{"model":"  "}` y un modelo de tab+newline+espacio → `Load(ctx, "all")`, nunca `LoadModel`, y la respuesta devuelve `"model":"all"` |
| `TestModelLoadTrimsTheModelID` | **BUG-010**: `{"model":"  nomic-embed-text  "}` → `LoadModel(ctx, "nomic-embed-text")` (el id llega al catálogo sin el padding) y la respuesta devuelve el id recortado |
| `TestModelLoadSetsFiveMinuteTimeout` | Deadline de ~5 min en el contexto de load (`server.go:139`) |
| `TestModelLoadErrorIs503` | Error de load → 503 con el mensaje del motor |
| `TestModelLoadInvalidRequestIs400` | **BUG-002**: `ErrInvalidRequest` en load → **400**, no 503. 6 casos: por kind y por id, el centinela puro y envuelto, la precedencia `ErrInvalidRequest` sobre `ErrModelUnavailable`, y `ErrModelUnavailable` puro → 503 |
| `TestModelUnloadInvalidRequestIs400` | El caso simétrico: unload ya respondía 400 por el mismo centinela, y sigue así |
| `TestModelUnloadRoutesToTheRightEngineCall` | `embed`/`rerank`/`all` → `engine.Unload(kind)`; otro id → `engine.UnloadModel(id)`. Respuesta JSON `{"model":..., "loaded":false}` |
| `TestModelUnloadModelErrorIs400` | Error de `UnloadModel` → 400 con el mensaje |
| `TestModelRoutesRejectNonPost` | GET en ambas rutas → 405, motor sin tocar |
| `TestModelRoutesRejectBadJSON` | Body inválido → 400, motor sin tocar |
| `TestModelRoutesRejectBodyOver64KiB` | Body > 64 KiB → 400, motor sin tocar. Cubre el `MaxBytesReader` de `server.go:131` |

### Comportamiento de `net/http`

| Test | Qué prueba |
|---|---|
| `TestPanicInHandlerDoesNotKillTheServer` | Un panic en el motor: el cliente recibe un **error de transporte** (no un 500) y **el server sigue sirviendo** (`/healthz` → 200 después). Documenta el comportamiento real de `net/http` (BUG-001) |

## Qué falta

Nada para el contrato. Quedan huecos que son de **integración**, no de este módulo:

| Hueco | Por qué no está cubierto acá |
|---|---|
| `service.Engine` real como `Engine` | Requiere el motor completo (Qdrant + modelo ONNX). El doble cubre el contrato HTTP; que `service.Engine` cumpla `api.Engine` lo garantiza el compilador en `cmd/argosd/main.go:139` |
| Comportamiento bajo carga | Requiere el stack. Los timeouts sí están cubiertos (deadline observado en el contexto) |
| `argosctl` y el tool MCP contra un daemon real | Fuera del módulo: son los clientes, no la API |
| TLS / auth | No existen en este módulo (ver README, "Qué NO hace") |

Si mañana se agregan rutas, el patrón es: un test por ruta en la tabla de arriba, y
**una fila más en `TestSearchErrorTable`** por cada error centinela nuevo.

## Cobertura por función

`go tool cover -func` da 100.0% de statements en las **10** funciones del paquete
(`New`, `Handler`, `search`, `status`, `writeJSON`, `metrics`, `readyz`, `load`,
`unload`, `modelAction`). El handler inline de `/healthz` (`server.go:45-47`) no
aparece en el reporte por ser un closure, pero su rama está cubierta por
`TestHealthzNeverTouchesEngine`.

Lo que no se puede cubrir por statements y sí está verificado por tests: el
comportamiento de `net/http` ante un panic (no es código del paquete).
