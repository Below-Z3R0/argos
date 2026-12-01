# Tests — `internal/mcp/daemon`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/docs-readmes-6
go test ./internal/mcp/daemon/ -v -count=1
go test ./internal/mcp/daemon/ -cover -count=1
```

Sin red, sin `argosd` real: el daemon es un `httptest.NewServer` en proceso. El
doble es `fakeDaemon`, que levanta un servidor que **registra** la última
petición recibida (path, método y body) y responde con un status y un body
fijados por el test.

## Estado

```
Cobertura: 83.3% de statements del paquete
Tests:     8 test funs
```

## Casos

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestNewEmptyBaseURLDisablesClient` | Una base URL vacía **deshabilita** el cliente | `""`, `"   "` | `New` devuelve `nil` en los dos casos; con una URL real devuelve un cliente |
| `TestSearchPostsToDaemon` | `Search` pega a `/v1/search` con POST y reenvía el cuerpo | `{"query":"hola","k":3}` | Path `/v1/search`, método `POST`, body con `"query":"hola"`, y los bytes crudos devueltos |
| `TestLoadAndUnloadPostTheModel` | `Load` y `Unload` van a sus rutas con `{"model": ...}` | `model=embed`, `model=all` | `POST /v1/models/load` con `"model":"embed"`; `POST /v1/models/unload` con `"model":"all"` |
| `TestStatusGetsStatus` | `Status` va a `/v1/status` con GET | sin argumentos | Path `/v1/status`, método `GET`, y los bytes del JSON devueltos |
| `TestNonOKStatusBecomesError` | Un status distinto de 200 **es** un error | 502 con `store unavailable: collection doesn't exist` | Error que contiene `502` **y** el cuerpo del daemon |
| `TestUnreachableDaemonBecomesError` | Un daemon que no responde es un error | servidor cerrado | Error con el prefijo `argosd:` |
| `TestNonOKStatusIsAStatusError` | **El contrato**: un 200 distinto es un `*StatusError` con status y cuerpo | 502 | `errors.As` da `true`; `Status` = `"502 Bad Gateway"`, `Body` = el texto del daemon; el texto del error lleva el `502` |
| `TestTransportErrorIsNotAStatusError` | **El otro lado del contrato**: un daemon inalcanzable **no** es un `*StatusError` | servidor cerrado | `errors.As` da `false`: el fallback del CLI no se dispara por error |
| `TestNonOKStatusIsAStatusError` (contrapartida) | El caso de `Search` con error también se propaga como `*StatusError` | — | Cubierto por el mismo mecanismo de `do` |

Los dos últimos tests son los que **fijan el contrato** que `internal/mcp/tools`
apoya: un daemon que responde con error y un daemon que no responde tienen que
ser distinguibles, o el fallback al CLI se dispararía en el caso equivocado.

## Qué NO está cubierto

- **El error de `json.Marshal` y el de `http.NewRequestWithContext`.** Los dos
  caminos que fallan **antes** de la petición no tienen test, y son justamente
  los que devuelven el error sin el prefijo `argosd:` (ver BUG-02 en `bugs.md`).
- **El truncado a 8 MiB.** Ningún test manda una respuesta de más de 8 MiB, así
  que el corte silencioso no lo detecta nadie (ver BUG-01 en `bugs.md`).
- **El timeout del cliente (2 minutos).** Ningún test lo espera: el
  `http.Client` real, con su timeout, contra un daemon lento.
- **Los headers.** El doble registra path, método y body, pero ningún test
  comprueba `Content-Type: application/json` en lo que sale.
- **El código de salida distinto de 0 con un 200.** El daemon que responde 200
  con un body que no es JSON: el cliente lo devuelve tal cual, y nadie verifica
  que eso sea lo que pasa.
- **`Client.HTTP` y `Client.BaseURL` mutables.** No hay test de que cambiarlos
  después de crear el cliente tenga el efecto que uno esperaría.
