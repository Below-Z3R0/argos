# Tests — `internal/mcp/runner`

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/bugs-med
go test ./internal/mcp/runner/ -v -count=1
go test ./internal/mcp/runner/ -cover -count=1
```

Sin red, sin Qdrant, sin modelo. **No hay doble**: los tests escriben un script
de shell en `t.TempDir()` y lo ejecutan de verdad. Es la consecuencia directa de
que `Runner` sea un tipo concreto y no una interfaz: el camino que se prueba es
el real, incluido el código de salida de verdad.

## Estado

```
Cobertura: 98.0% de statements del paquete
Tests:     29 test funs
```

## Casos

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestRunCapturesOutput` | Los dos streams se capturan **por separado** | script que escribe en stdout y en stderr y sale con 0 | `Stdout` con los args, `Stderr` con el aviso, `ExitCode` 0, `err` nil |
| `TestRunReportsExitCode` | Un exit code distinto de 0 **no** es un error de Go | script con `exit 3` | `ExitCode` 3 y `err` nil |
| `TestRunTimesOut` | El timeout mata el proceso y se marca | `sleep 2` con timeout de 100 ms | `TimedOut` true |
| `TestOutputIsCapped` | La salida se corta y se **avisa** | `yes x \| head -c 5000` con tope de 100 bytes | `Stdout` de menos de 200 bytes y con el marcador `truncada` |
| `TestMissingBinary` | Sin binario hay error | `New("", 0, 0)` | `err` no nil |
| `TestRunTimesOutWithoutASignal` | El deadline marca sólo `TimedOut`, sin señal externa | `exec sleep 5` con timeout de 150 ms | `TimedOut` true, `Canceled` false, `Signal` "", `ExitCode` -1 |
| `TestRunCanceledIsNotATimeout` | Cancelar el contexto marca sólo `Canceled` | `exec sleep 5`, cancel a los 100 ms | `Canceled` true, `TimedOut` false, `Signal` "", `ExitCode` -1 |
| `TestRunReportsAnExternalSignal` | Un SIGKILL que no viene del contexto deja el número de la señal | `exec sleep 5`; el test lee el PID y le manda `SIGKILL` | `Signal` "9", `Canceled` false, `TimedOut` false, `ExitCode` -1 |
| `TestTimeoutReportsMinusOneAndTimedOut` | El exit code del timeout es -1 | `sleep 1` con timeout de 150 ms | `ExitCode` -1 y `TimedOut` true |
| `TestCanceledContextIsNotATimeout` | La cancelación no se confunde con el timeout | `sleep 1`, cancel a los 100 ms | `ExitCode` -1, `TimedOut` false, `Canceled` true, `Signal` "" |
| `TestCancelBeforeTheProcessStartsReturnsAContextError` | Un contexto ya cancelado falla antes de ejecutar | `cancel()` antes de `Run` | `err` con `context canceled` |
| `TestNoTimeoutMeansNoDeadline` | `Timeout = 0` no arma deadline | `sleep 0.3; echo tardio` | `TimedOut` false y stdout con `tardio` |
| `TestTimeoutDoesNotBoundTheWallClockWhenTheChildSpawnsGrandchildren` | Documenta que el timeout no acota la pared si un nieto retiene el pipe (BUG-04, abierto) | `sleep 2 & wait` con timeout de 100 ms | `TimedOut` true y `Run` tarda más de 1 s |
| `TestTheDurationIsMeasured` | El `Duration` se mide | `sleep 0.2` | `Duration` ≥ 150 ms |
| `TestABinaryThatIsNotExecutableIsAnError` | Un archivo sin permiso de ejecución es error de exec | modo 0644 | `err` con `permission denied` |
| `TestABinaryThatDoesNotExistIsAnError` | Una ruta inexistente es error de exec | ruta que no existe | `err` con `no such file` |
| `TestABinaryThatIsADirectoryIsAnError` | Un directorio no se ejecuta | `t.TempDir()` como binario | `err` no nil |
| `TestExitCodeThreeIsNotAnError` | El 3 es un resultado, no un error de Go | `echo nope; exit 3` | `ExitCode` 3, `err` nil, stdout con `nope` |
| `TestExitCode127IsReportedAsIs` | El 127 se reporta tal cual | `exit 127` | `ExitCode` 127 |
| `TestOneMegabyteOfOutputIsCapped` | 1 MB de salida se corta al tope | `yes x \| head -c 1048576` con tope de 1 KiB | `Stdout` ≤ 1 KiB + 64 y marcador `truncada` |
| `TestStderrIsCappedSeparately` | Cada stream tiene su propio tope | 5 KB en stdout y 5 KB en stderr | Los dos ≤ 1 KiB + 64, con marcador en ambos |
| `TestTheOutputIsTrimmed` | La salida viene sin espacios en los bordes | `printf '  hola  \n'` | `Stdout` = `hola` |
| `TestTheTruncationMarkerSurvivesTheTrim` | El marcador no se pierde con el `TrimSpace` | 5 KB con tope de 100 | `Stdout` termina en `(salida truncada)` |
| `TestNewWithANonPositiveCapUsesTheDefault` | Un tope ≤ 0 usa 256 KiB | `New` con 0 y -5 | `MaxOutput` 256 KiB |
| `TestNewWithANonPositiveTimeoutHasNoDeadline` | Un timeout ≤ 0 es 0 | `New` con 0 | `Timeout` 0 |
| `TestLimitedBufferCountsTheBytesItDropped` | Documenta que el buffer no cuenta los bytes descartados (BUG-03, abierto) | 16 bytes con tope de 10 | El texto no contiene "16" |
| `TestLimitedBufferIgnoresWritesAfterTruncation` | Después del corte se acepta y se descarta | dos escrituras de 4 con tope de 4 | `n` = 4, buffer `abcd`, `truncated` true |
| `TestLimitedBufferWithAZeroLimitKeepsNothing` | Un tope de 0 no guarda nada pero avisa | tope 0 | Buffer vacío y marcador `truncada` |
| `TestTheSameRunnerCanParallelRun` | El runner se puede usar desde varias goroutines | 8 `Run` en paralelo | Los 8 con stdout correcto |

## Qué NO está cubierto

- **El marcador de truncación por stream.** Los tests miran el marcador, pero la
  cantidad de bytes descartados no se reporta en ningún caso (ver BUG-03 en
  `bugs.md`).
- **El `Error()` del binario no ejecutable.** Hay test para el binario
  inexistente y para el que no tiene permiso, pero el `exec.Error` de un
  archivo corrupto no se distingue.
- **Que el proceso hijo siga vivo después de que el runner devuelva.** El
  `exec.CommandContext` mata al hijo, pero el runner no lo verifica: el test del
  nieto (BUG-04) documenta el caso contrario.
- **La lectura de `ProcessState` en plataformas sin `WaitStatus`.** El proyecto
  corre en Linux; `signalOf` asume `syscall.WaitStatus`.
