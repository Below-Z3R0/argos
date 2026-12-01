# Tests — cmd/argos-mcp

> El arranque (resolver el CLI, registrar el servidor) sigue sin suite propia:
> se verifica corriendo el comando. Lo que sí tiene suite es la parte que
> decide quién entra: los tokens y el `request_id`.

Tests:     6 test funs (`auth_test.go`)

## Los tokens y el `request_id` (`auth_test.go`)

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestLoadTokensReadsTheFile` | el archivo se lee: un token por línea y el `:ro` marca el de solo lectura | un archivo con dos tokens | dos tokens, el segundo de solo lectura |
| `TestLoadTokensFailsWithAnEmptyFile` | un archivo sin tokens o que no existe es un error | un archivo vacío | error |
| `TestTheMiddlewareRejectsTheBadTokens` | sin token o con un token que no existe la respuesta es 401 | tres requests | 401, 401 y 200 |
| `TestTheMiddlewareLetsEverythingPassWithoutTokens` | sin tokens el servidor no pide nada | un request | 200 |
| `TestEveryRequestGetsAnID` | cada request lleva un id, y el header lo devuelve | un request | el mismo id en el request y en la respuesta |
| `TestTheIDOfTheClientIsKept` | si el cliente manda un id, ese se usa | un request con `X-Request-Id` | el id del cliente |

## Cómo verificarlo

```bash
# el servidor levanta y responde
argos-mcp --addr 127.0.0.1:7711 --argosctl ./argosctl &
curl -s http://127.0.0.1:7711/healthz
curl -s http://127.0.0.1:7711/metrics

# el protocolo MCP responde (initialize + tools/list)
curl -s -X POST http://127.0.0.1:7711/mcp \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}'
```

## Qué NO está cubierto

- **El arranque**: que se resuelva el binario del CLI y se registre el
  servidor. Si `argosctl` no aparece, el proceso muere con el error de
  `resolveBinary`.
- **El apagado limpio**: que `SIGTERM` cierre con los 15 s de gracia.
- **La versión**: que `--version` imprima la versión y salga.

## Dónde están los tests de lo que este binario usa

| Pieza | Suite |
|---|---|
| El registro de tools | `internal/mcp/tools` (incluye una prueba en vivo contra el daemon) |
| El runner del CLI | `internal/mcp/runner` (usa un binario falso, un script) |
| El gestor de jobs | `internal/mcp/jobs` |
| El cliente del daemon | `internal/mcp/daemon` (servidor HTTP de prueba) |

Ninguna de esas suites arranca el servidor MCP: testean las piezas, no el
proceso.
