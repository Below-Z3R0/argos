# internal/mcp/runner

Ejecuta el binario `argosctl`. Es la capa más baja del árbol MCP: donde el resto
de los paquetes decide *qué* correr, este decide *cómo*.

El índice del árbol MCP está en `internal/mcp/README.md`. Este README documenta
**el paquete**, no el árbol.

## Qué es y por qué existe

El servidor MCP no reimplementa el CLI: lo llama. Es la decisión que evita que
la validación, la resolución de configuración y los formatos de error tengan dos
versiones que derivan. Pero llamar a un proceso tiene condiciones que una
llamada en Go no tiene: hay que **acotar el tiempo** (una tool no puede
colgarse para siempre) y hay que **acotar la salida** (un `index` puede escupir
megabytes de log y el contexto del agente es finito).

Este paquete es el que pone esos dos topes y devuelve el resultado de la
ejecución de forma que el llamador pueda distinguir las salidas posibles:
terminó bien, terminó mal, no arrancó, se pasó de tiempo, lo cancelaron o lo
mató una señal externa.

## Qué NO hace

- **No valida los argumentos.** Los pasa tal cual al binario; el CLI es el que
  valida.
- **No implementa las tools MCP.** Eso es `internal/mcp/tools`.
- **No sabe qué comando es.** Solo ejecuta un binario con argumentos.
- **No parsea la salida.** Devuelve `stdout` y `stderr` por separado, sin
  interpretar.
- **No reintenta ni hace backoff.**
- **No gestiona el estado.** No sabe si un job sigue vivo: eso es
  `internal/mcp/jobs`.

## Features

### `Run`: ejecutar con timeout y tope de salida

- **Entrada:** un `context.Context` y los argumentos del comando.
- **Salida:** un `Result` con `stdout`, `stderr`, `exit_code`, `duration`,
  `TimedOut`, `Canceled` y `Signal`.
- **Errores:** **solo** cuando el proceso **no llegó a ejecutarse** (el binario
  no existe, no es ejecutable, el `context` ya estaba cancelado antes de
  arrancar). Un comando que corre y sale con código 3 **no** es un error: es un
  `Result` con `exit_code: 3`.

Esa distinción es la que permite que `internal/mcp/tools` mapee el código de
salida a un error de tool con el mensaje del CLI adentro.

| Situación | `err` | `Result` |
|---|---|---|
| Sale con 0 | `nil` | `exit_code: 0` |
| Sale con 3 | `nil` | `exit_code: 3` |
| Se pasa del timeout | `nil` | `exit_code: -1`, `TimedOut` true |
| Cancelan el `context` | `nil` | `exit_code: -1`, `Canceled` true |
| Muere por una señal externa | `nil` | `exit_code: -1`, `Signal` con el número |
| El binario no existe | error | `exit_code: 0` |
| El `context` ya estaba cancelado | error | `exit_code: 0` |

### La causa: timeout, cancelación o señal

Los tres casos dejan `exit_code: -1`, porque es el código que `exec` da a
cualquier proceso terminado por señal. Lo que los separa es el `Result`:

- `TimedOut` sólo si el contexto derivado venció (`context.DeadlineExceeded`).
- `Canceled` sólo si el contexto se canceló (`context.Canceled`).
- `Signal` con el número de la señal cuando el proceso murió por una señal que
  **no** vino de este contexto (`"9"` para un SIGKILL externo). Si el kill fue
  del runner, `Signal` queda vacío: la causa ya está en `TimedOut` o
  `Canceled`. Sin `ProcessState`, también queda vacío: el runner no inventa.

La causa manda sobre la señal: un timeout y una cancelación matan con la misma
señal (SIGKILL) y aun así no se reportan como `Signal`.

### El timeout

Si `Runner.Timeout` es mayor que cero, el comando corre bajo un contexto con
deadline. Al vencer, el proceso hijo **muere** y el `Result` queda con
`TimedOut` en true y `exit_code: -1` (el código que `exec` da para un proceso
terminado por señal).

Con `Timeout = 0` no hay timeout: es lo que usan los jobs, porque indexar puede
llevar horas.

### El tope de salida

Cada stream (stdout y stderr) tiene su propio tope de bytes, `Runner.MaxOutput`
(256 KiB por defecto). Lo que excede el tope **se descarta** y la salida lleva
un marcador al final:

```
… (salida truncada)
```

El proceso hijo **no** se entera: el buffer acepta y descarta en silencio, así
que el comando sigue escribiendo hasta terminar. Es deliberado: matar al
productor por escribir de más sería otra forma de cortar el trabajo.

El buffer es `limitedBuffer`: su `Write` acepta y descarta en silencio, y su
`String` devuelve lo que quedó más el marcador.

### `New`: el runner y sus topes

```go
func New(bin string, timeout time.Duration, maxOutput int) *Runner
```

Con `maxOutput ≤ 0` el tope es 256 KiB. Los tres campos (`Bin`, `Timeout`,
`MaxOutput`) son exported: se pueden cambiar después de crear el runner.

## Cómo lo consume otro módulo

```go
// Firma exacta.
func New(bin string, timeout time.Duration, maxOutput int) *Runner
func (r *Runner) Run(ctx context.Context, args ...string) (Result, error)

type Runner struct {
    Bin       string
    Timeout   time.Duration // 0 = no timeout
    MaxOutput int           // bytes per stream
}

type Result struct {
    Stdout   string
    Stderr   string
    ExitCode int
    Duration time.Duration
    TimedOut bool
    Canceled bool
    Signal   string // número de la señal externa, "" si no hubo
}
```

- **Qué recibe:** un `context.Context` (que **no** se cancela solo: el runner
  deriva un contexto propio con el timeout) y los argumentos del comando.
- **Qué devuelve:** el `Result` con la salida y el código de salida. El `error`
  es `nil` en todos los casos en que el proceso llegó a correr.
- **Errores posibles:** un error de `exec` que no es un `*exec.ExitError` (binario
  inexistente, no ejecutable) y un contexto ya cancelado. Ambos vienen
  envueltos con el prefijo `runner:`.
- **Estado propio:** ninguno. El runner es reentrante: se puede usar desde
  varias goroutines a la vez (es lo que hace `internal/mcp/jobs`).

### Instalación y flags

No hay instalación propia: el paquete va dentro del binario `argos-mcp`. El
runner se arma en `cmd/argos-mcp/main.go` con `runner.New(bin, *timeout,
256<<10)`, y hay **dos**: uno con el timeout de las tools (`--timeout`, 60 s) y
otro sin límite para los jobs (`--job-timeout`, 0 por defecto).

Para probarlo en local: `go run ./cmd/argos-mcp --argosctl=$(which argosctl)`.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `runner.go` | 143 | Ejecuta el binario con timeout y tope de salida por stream, y devuelve stdout, stderr, código de salida, duración y la causa de la muerte | `Result`, `Runner`, `New`, `Run` | — (solo biblioteca estándar) |

## Decisiones

### El runner es un tipo concreto, no una interfaz

- **Por qué:** el paquete tiene **un** consumidor real (`internal/mcp/tools` y,
  a través de él, `internal/mcp/jobs`) y no hay una segunda implementación
  posible. Una interfaz con un solo método obligaría a escribir un doble que no
  existe.
- **Alternativa descartada:** definir `Runner` como interfaz y testear con un
  doble.
- **Costo:** los tests **no** pueden usar un doble: tienen que escribir un
  script de shell y ejecutarlo de verdad. Es un poco más lento y menos legible,
  pero prueba el camino real (incluido el `exit code` de verdad).

### stdout y stderr se devuelven **por separado**

- **Por qué:** el runner no es el que decide el formato de la tool; eso lo hace
  `internal/mcp/tools`, que es el que las mezcla (a propósito, para no perder
  los avisos del CLI).
- **Alternativa descartada:** un solo string mezclado en el runner.
- **Costo:** quien quiera los dos tiene que pegarlos; la mezcla ocurre un nivel
  más arriba y es una decisión conscious.

### El tope de salida **descarta** en vez de cortar el proceso

- **Por qué:** el buffer acepta la escritura y tira lo que sobra. Matar al
  proceso por escribir de más convertiría un tope de salida en un fallo del
  comando.
- **Alternativa descartada:** dejar que el pipe se cierre y que el hijo reciba
  un SIGPIPE.
- **Costo:** el proceso sigue gastando CPU hasta terminar, y el trabajo hecho
  para producir la salida que se descartó se pierde. El marcador al final es lo
  único que le dice al cliente que la salida está incompleta.

### El timeout mata el proceso y **no** es un error

- **Por qué:** un comando que se pasó de tiempo no es un fallo del runner: es un
  dato sobre el comando. Por eso va en `Result.TimedOut` y no en el `error`.
- **Alternativa descartada:** devolver un error de timeout, que el llamador
  tendría que distinguir de los errores de arranque.
- **Costo:** el `exit_code` queda en -1, que no significa nada por sí solo (es
  el código de "terminado por señal"). Quien reporte el fallo tiene que mirar
  `TimedOut`.

### El timeout es propio; la cancelación se hereda

`Run` deriva su contexto del que le pasan: si `Runner.Timeout` es mayor que
cero, es un `WithTimeout` **sobre** el contexto del llamador, así que hereda su
cancelación; si es cero, el contexto del llamador **es** el contexto del
proceso.

- **Por qué:** son dos políticas distintas (60 s para una tool interactiva,
  ninguno para un job) y el runner expresa la suya con el campo `Timeout`, sin
  inventar una tercera vía de cancelación.
- **Alternativa descartada:** un contexto propio, desconectado del llamador, con
  su propio `Cancel`.
- **Costo:** cancelar el contexto del llamador **sí** mata el proceso y el
  `exit_code` queda en -1 para los dos casos; a partir del `Result`, `TimedOut`
  y `Canceled` dicen cuál de los dos fue. La distinción es del `Result`, no del
  código de salida.

