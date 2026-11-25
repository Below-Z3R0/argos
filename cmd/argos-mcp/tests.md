# Tests — cmd/argos-mcp

> **Sin tests: es un binario de arranque.** El paquete tiene un solo archivo
> (`main.go`, 120 líneas) y ninguna suite propia. Verificarse es correr el
> comando.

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
