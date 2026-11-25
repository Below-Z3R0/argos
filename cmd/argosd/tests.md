# Tests — cmd/argosd

> **Sin tests: es un binario de arranque.** El paquete tiene un solo archivo
> (`main.go`, 174 líneas) y ninguna suite propia. Verificarse es correr el
> comando.

## Cómo verificarlo

```bash
# el daemon levanta y responde
argosd --addr 127.0.0.1:7712 &
curl -s http://127.0.0.1:7712/healthz
curl -s http://127.0.0.1:7712/readyz

# el estado del motor
curl -s http://127.0.0.1:7712/v1/status

# una búsqueda (necesita el modelo instalado y Qdrant arriba)
curl -s -X POST http://127.0.0.1:7712/v1/search \
  -H 'Content-Type: application/json' \
  -d '{"query":"prueba","db":"notas","k":3}'

# el apagado limpio
kill -TERM <pid>
```

## Qué NO está cubierto

- **El arranque**: que la config, el catálogo y Qdrant se abran sin error.
  Cualquier fallo aparece como un `log.Fatalf` en el log del proceso.
- **La precarga**: que `--preload` cargue lo pedido. Solo se ve en el log
  (`argosd: preload embed en N ms`) y en `/v1/status`.
- **El apagado limpio**: que `SIGTERM` cierre con los 30 s de gracia. Se
  comprueba con `kill -TERM` y mirando que el proceso termina.
- **Los timeouts**: `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout` e
  `IdleTimeout` no tienen test.

## Dónde están los tests de lo que este binario usa

| Pieza | Suite |
|---|---|
| El motor (`internal/service`) | `internal/service/tests.md` |
| El servidor HTTP (`internal/api`) | `internal/api/tests.md` |
| El embedder (`internal/embed`) | `internal/embed/tests.md` |
| El reranker (`internal/rerank`) | `internal/rerank/tests.md` |

Ninguna de esas suites arranca el daemon: testean las piezas, no el proceso.
