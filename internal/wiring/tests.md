# `internal/wiring` — tests

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/wiring
go test ./internal/wiring/ -count=1 -cover
```

```text
ok  	github.com/Below-Z3R0/argos/internal/wiring	0.015s	coverage: 73.5% of statements
```

7 tests, 0 skips, 0 flakes.

## Reglas de los tests

- **Sin red.** Ningún test abre un socket contra un servidor real: el puerto
  "cerrado" es `127.0.0.1:1`, que nadie escucha. La conexión gRPC es perezosa,
  así que `OpenStore` contra ese puerto **no** falla: el error aparece en
  `Health`, que es la llamada que se hace en el test.
- **Sin disco compartido.** `isolateHome` apunta `ARGOS_HOME` y `ARGOS_CONFIG`
  a un `t.TempDir()`, que Go borra al terminar. El catálogo que carga `Open` es
  el embebido, no el del desarrollador.
- **Sin ONNX.** Ningún test abre un modelo: la fábrica falla antes, en
  `modelStore.Status`, así que no se toca ni el runtime ni la biblioteca.
- **Sin `skip` silenciosos.** El único `t.Skip` posible es
  `TestTheMissingModelMessageNamesTheCommand`, que necesita que la máquina
  tenga RAM libre para que el guard del motor no corte antes de la fábrica.
  En el host donde se corrió la suite la prueba **no** se salta.

## Cobertura por función

| Función | Cobertura |
|---|---|
| `OpenStore` | 100 % |
| `OpenModels` | 100 % |
| `Open` | 59,1 % |
| `Close` | 100 % |
| **total** | **73,5 %** |

Lo que no está cubierto de `Open` son las dos fábricas de embedder y reranker
cuando el modelo **sí** está instalado: eso exige un modelo ONNX en disco
(600 MB) y una sesión viva. El camino de error —el que importa y el que
cambió— está cubierto por `TestTheMissingModelMessageNamesTheCommand`.

## Qué cubre cada test

| Test | Qué fija |
|---|---|
| `TestOpenStoreRejectsAMalformedURL` | Una `qdrant.url` que no es `host:puerto` falla **antes** de abrir ningún socket, no devuelve store, y el error es `ErrInvalidURL`. Cubre las dos formas: sin puerto y con puerto no numérico. |
| `TestOpenStoreOnAClosedPortOpensLazily` | La conexión gRPC es perezosa: abrir el store contra un puerto cerrado no falla, y el error real sale de `Health`. Un puerto cerrado no es un URL inválido. |
| `TestOpenModelsPointsAtTheHomeModels` | El store de modelos cuelga de `<paths.home>/models`, el mismo lugar donde el CLI instala. |
| `TestOpenFailsOnAMalformedURL` | `Open` con una URL inválida devuelve error y **nada**: no hay app, y por lo tanto no hay store abierto que cerrar. |
| `TestOpenBuildsAnAppThatCloses` | El camino feliz: `Open` devuelve motor y store, `Close` los suelta y después `Health` ya no contesta (el store quedó cerrado, no huérfano). |
| `TestCloseOnANilApp` | `Close` sobre una `App` nil no hace nada: un `defer app.Close()` antes de chequear el error es seguro. |
| `TestTheMissingModelMessageNamesTheCommand` | El mensaje unificado: un modelo no instalado dice `no está instalado (argosctl models install <id>)`, el del CLI. Es el único cambio de comportamiento del refactor. |

## Lo que no se testea (y por qué)

- **Que el daemon y el CLI armen el mismo motor.** Eso se verifica por
  inspección: las dos entradas llaman a `wiring.Open`, y ya no hay dos copias
  del bloque de fábricas. Un test de equivalencia entre procesos no
  distinguiría nada que la estructura no garantiza.
- **Que la tienda de modelos y el store se cierren.** `Close` está probado
  contra el store (`Health` deja de contestar); el motor no carga ningún modelo
  en los tests, así que `Engine.Close` no tiene nada que soltar.

## `arena_test.go` (2026-11-26)

| Test | Qué fija |
|---|---|
| `TestCpuArenaProviderFollowsTheFile` | el valor de `resources.cpu_arena` se relee en cada llamada: cambiarlo aplica sin reiniciar |
| `TestCpuArenaProviderKeepsTheLastGoodValue` | un YAML roto no cambia el valor: se conserva el último bueno |
