# Tests — `internal/mcp/runner`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/docs-readmes-6
go test ./internal/mcp/runner/ -v -count=1
go test ./internal/mcp/runner/ -cover -count=1
```

Sin red, sin Qdrant, sin modelo. **No hay doble**: los tests escriben un script
de shell en `t.TempDir()` y lo ejecutan de verdad. Es la consecuencia directa de
que `Runner` sea un tipo concreto y no una interfaz: el camino que se prueba es
el real, incluido el código de salida de verdad.

## Estado

```
Cobertura: 90.2% de statements del paquete
Tests:     5 test funs
```

## Casos

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestRunCapturesOutput` | Los dos streams se capturan **por separado** | script que escribe en stdout y en stderr y sale con 0 | `Stdout` con los args, `Stderr` con el aviso, `ExitCode` 0, `err` nil |
| `TestRunReportsExitCode` | Un exit code distinto de 0 **no** es un error de Go | script con `exit 3` | `ExitCode` 3 y `err` nil |
| `TestRunTimesOut` | El timeout mata el proceso y se marca | `sleep 2` con timeout de 100 ms | `TimedOut` true |
| `TestOutputIsCapped` | La salida se corta y se **avisa** | `yes x \| head -c 5000` con tope de 100 bytes | `Stdout` de menos de 200 bytes y con el marcador `truncada` |
| `TestMissingBinary` | Sin binario hay error | `New("", 0, 0)` | `err` no nil |

## Qué NO está cubierto

- **El código de salida -1.** Ningún test verifica el `ExitCode` del proceso
  terminado por señal: el timeout y la cancelación se reportan como -1, y el
  test del timeout solo mira `TimedOut`. El motivo por el que murió el proceso
  no se distingue (ver BUG-02 en `bugs.md`).
- **La cancelación del contexto del llamador.** Ningún test cancela el `ctx` que
  pasa a `Run`: el camino de la cancelación **sí** mata el proceso (el contexto
  derivado hereda la del padre), pero eso no está verificado en este paquete.
- **El marcador de truncación por stream.** `TestOutputIsCapped` mira solo
  stdout. Que stderr también lleve su propio marcador no lo verifica nadie, y la
  cantidad de bytes descartados no se reporta en ningún caso (ver BUG-03 en
  `bugs.md`).
- **El `Duration`.** Se calcula en cada `Run` y ningún test lo mira.
- **El `Error()` del binario no ejecutable.** Hay test para el binario
  inexistente, pero no para un archivo que existe y no tiene permiso de
  ejecución: es un error distinto (`exec.Error`) y el mensaje del runner sería
  otro.
- **El `MaxOutput` por defecto.** `New` con `maxOutput ≤ 0` usa 256 KiB; ningún
  test lo verifica (los tests siempre pasan un tope explícito).
- **Que el proceso hijo siga vivo después de que el runner devuelva.** El
  `exec.CommandContext` mata al hijo, pero el runner no lo verifica.
