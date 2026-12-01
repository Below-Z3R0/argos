# `internal/doctor` — tests

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/doctor
go test ./internal/doctor/ -count=1 -cover
```

```text
ok  	github.com/Below-Z3R0/argos/internal/doctor	0.019s	coverage: 73.4% of statements
```

8 tests, 0 skips, 0 flakes.

## Reglas de los tests

- **Sin red.** Ningún test abre un socket contra un servidor real: el puerto
  "cerrado" es `127.0.0.1:1`, que nadie escucha. La conexión gRPC es
  perezosa, así que el error aparece en `CollectionDim`, que es la llamada que
  hace la sonda.
- **Sin disco compartido.** `tempConfig` apunta `ARGOS_HOME` y `ARGOS_CONFIG`
  a un `t.TempDir()`, que Go borra al terminar. El catálogo que carga `Run` es
  el embebido, no el del desarrollador.
- **Sin ONNX.** `ARGOS_ORT_LIB` apunta a una biblioteca que no existe: la
  sonda de providers falla rápido en vez de cargar un runtime de 500 MB en el
  proceso de test.
- **Sin `skip` silenciosos.** Ninguno de los ocho tests se salta.

## Cobertura por función

| Función | Cobertura |
|---|---|
| `Run` | 68,1 % |
| `ensureWritable` | 87,5 % |
| `ortLib` | 75,0 % |
| `orNone` | 100 % |
| `orNoneList` | 100 % |
| `containsString` | 100 % |
| **total** | **73,4 %** |

Lo que no está cubierto es el camino feliz de las sondas que necesitan un
servidor vivo: un Qdrant que conteste (para ver los dims de una colección que
sí existe) y un `layout` que responda. Ambos caminos de error —los que
importan— están cubiertos.

## Qué cubre cada test

| Test | Qué fija |
|---|---|
| `TestRunReportsEverySection` | Las nueve secciones que el doctor tiene que reportar —config, home, vault, embedding, reranker, qdrant, runtime, gpu y docker— están, y en ese orden. Un chequeo nuevo que se cuele entre dos no rompe el informe: el orden es parte del contrato. |
| `TestRunReportsAnUnwritableHome` | Un home que no se puede escribir es un `Fail` y el error dice **qué** pasó: el mensaje nombra la ruta, no dice "home ✗" a secas. Es el borde que el CLI ya probaba (`"home     ✗"`), probado ahora sin capturar stdout. |
| `TestRunIsSilentOnAMalformedQdrantURL` | Una `qdrant.url` mal formada **no** produce línea de qdrant: el parseo de la URL vive en `internal/wiring` y su error se ignoraba antes del refactor. El doctor sigue en silencio. |
| `TestRunOnAClosedQdrantPortDoesNotPanic` | Un Qdrant que no contesta no rompe el diagnóstico: la sección qdrant aparece y dice que la colección todavía no existe. Es el estado normal antes del primer indexado. Cubre que la sonda no entre en panic con un store muerto. |
| `TestRunPrintsNothing` | El paquete no imprime. `Run` devuelve datos: si escribiera en stdout, el CLI imprimiría cada línea dos veces. Es la regla del refactor, verificada. |
| `TestRunReportsAnInvalidConfig` | Una config que `Validate` rechaza es un `Fail` y el texto dice **qué** se invalidó (`resources.mode`), no "config ✗" a secas. |
| `TestRunReportsAVaultThatIsNotADirectory` | Un vault que es un archivo es un `Fail` con el texto `no es un directorio`: el doctor distingue "no existe" de "no es un directorio". |
| `TestPresentationHelpers` | `orNone`, `orNoneList` y `containsString` son la presentación del informe: sus dos ramas se prueban, porque un texto vacío cambia lo que el operador lee. |

## Lo que no se testea (y por qué)

- **Que el CLI imprima los símbolos correctos.** Eso lo cubren los tests de
  `cmd/argosctl`, que capturan stdout y afirman subcadenas exactas
  (`"home     ✗"`, `"✓ válida"`). Duplicar esa aserción acá sería probar el
  formato dos veces.
- **Que un Qdrant vivo dé los dims correctos.** Exige un servidor gRPC con
  una colección: el fake de `internal/store/qdrant` es de otro paquete y no se
  puede importar desde acá.
- **La salida en pantalla.** `internal/doctor` no sabe cómo se ve un
  `Check`: eso es del CLI.
