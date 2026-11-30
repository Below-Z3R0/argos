# Bugs y refactors — `internal/mcp/runner`

Inventario **de este paquete**. Los bugs del árbol MCP están en
`internal/mcp/bugs.md`; los que tocan a este paquete son el BUG-02 de allá
(`models_install` descarga dentro de la llamada) y el BUG-03 (la mezcla de
stdout y stderr, que ocurre un nivel más arriba).

Severidades: **HIGH** = resultado incorrecto o pérdida de trabajo · **MEDIUM** =
comportamiento engañoso · **LOW** = ergonomía u observabilidad.

---

## BUG-01 — El timeout se pierde: el exit code -1 no dice qué pasó

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/runner/runner.go:67-79` (el mapeo del error de
  `exec` y la marca de timeout)
- **Tipo:** estado engañoso

### Qué se rompe

Cuando vence el timeout, `exec` mata al proceso y devuelve un
`*exec.ExitError` con el mensaje `signal: killed`. El runner lo mapea a
`exit_code = -1` y, como `runCtx.Err()` es `context.DeadlineExceeded`, marca
`timed_out = true`.

El problema es que **el -1 no distingue nada**: es el código que `exec` da para
cualquier proceso terminado por señal, y el runner **no** distingue "lo maté yo
por timeout" de "lo mató una señal externa". El campo `TimedOut` sí lo
distingue, pero **nadie lo lee**: el único consumidor (`internal/mcp/tools`)
mira `res.ExitCode != 0` y arma el mensaje con el código.

### Cómo se reproduce

Sonda sobre el paquete real, con un binario que duerme 5 s y un timeout de
300 ms:

```
isError=true text="argosctl salió con código -1"
runner result={Stdout: Stderr: ExitCode:-1 Duration:5.003653346s TimedOut:true} err=<nil>
```

La tool le dice al cliente "salió con código -1". El timeout **ocurre** (el
`Duration` lo delata) pero el mensaje no lo dice.

### Por qué importa

El cliente MCP ve un código de salida negativo y sin explicación: parece un
fallo del comando, no un timeout del servidor. Y el agente tiene una decisión
distinta según cuál de los dos sea: un comando que falló se reintenta o se
investiga; un comando que se pasó de tiempo hay que Ask de nuevo con más
tiempo o sin timeout.

### Fix propuesto

En `internal/mcp/tools`, cuando `res.TimedOut` sea `true`, el mensaje del error
debe decir que el comando **se pasó del timeout**, en vez de repetir el código
-1. La información ya está en el `Result`: lo que falta es el que la use.

---

## BUG-02 — El runner no distingue "lo maté por timeout" de "lo mataron"

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/runner/runner.go:67-99` (el mapeo del error de
  `exec` y la causa) y `internal/mcp/runner/runner.go:47-52` (el contexto derivado)
- **Tipo:** dos causas, un solo síntoma
- **Estado:** ✅ **arreglado** en `2b1f4a1` — el `Result` lleva `Canceled` y
  `Signal`, y los tres casos se distinguen.

### Qué se rompe

El proceso puede morir por **dos** razones y el runner las colapsa en la misma
forma:

| Causa | Qué devuelve `exec` | Qué veía el llamador (antes) |
|---|---|---|
| Venció el timeout | `*exec.ExitError` (`signal: killed`) | `exit_code: -1`, `timed_out: true` |
| Cancelaron el contexto | `*exec.ExitError` (`signal: killed`) | `exit_code: -1`, `timed_out: false` |
| Otra señal | `*exec.ExitError` (`signal: killed`) | `exit_code: -1`, `timed_out: false` |

Las tres producen el mismo `exit_code`. La única que las separa es `TimedOut`,
que solo marca el deadline — y **nadie lo lee** (ver BUG-01).

El caso de la cancelación es el que duele: el proceso muere por señal, `exec`
devuelve un `*exec.ExitError` y **no** un `context.Canceled`. Quien dependa de
`errors.Is(err, context.Canceled)` para saber que hubo cancelación **no lo
detecta**. Es exactamente lo que pasa en `internal/mcp/jobs` (su BUG-02): un job
cancelado con el proceso ya en marcha queda con `Canceled = false`.

### Cómo se reproduce

Sonda sobre el runner real, con un binario que duerme 5 s:

- con `Timeout = 300ms`: `code = -1`, `err = nil`, `TimedOut = true`.
- con cancelación del contexto a los 100 ms: `code = -1`, `err = nil`,
  `TimedOut = false`.

Mismo `exit_code`, mismo `err` (nil), distinto motivo.

### Por qué importa

El runner es la capa que traduce el mundo de los procesos al mundo de Go, y en
esa traducción **se pierde la causa**. Quien consume el `Result` no puede
responder "¿este comando se colgó o lo cancelamos?" salvo que mire un campo que
nadie mira. Consecuencia concreta: un job cancelado se reporta como fallido.

### Fix aplicado

El `Result` dice **por qué** murió el proceso, no solo cómo:

- `TimedOut` cuando `runCtx.Err() == context.DeadlineExceeded`.
- `Canceled` cuando `runCtx.Err() == context.Canceled`.
- `Signal` con el número de la señal (`"9"` para SIGKILL) cuando la muerte no
  vino de ese contexto. Si el kill fue del runner, `Signal` queda vacío; sin
  `ProcessState`, también.

La causa manda sobre la señal: timeout y cancelación matan con SIGKILL y aun
así no se reportan como `Signal`. Los tres casos se prueban de verdad en
`TestRunTimesOutWithoutASignal`, `TestRunCanceledIsNotATimeout` y
`TestRunReportsAnExternalSignal` (el último manda el SIGKILL desde el test al
PID del hijo).

---

## BUG-03 — La salida truncada no dice **cuánto** se perdió

- **Severidad:** LOW
- **Ubicación:** `internal/mcp/runner/runner.go:106-112` (`String`) y
  `internal/mcp/runner/runner.go:98-102` (el descarte)
- **Tipo:** información incompleta

### Qué se rompe

Cuando el buffer descarta bytes, `String()` agrega el marcador
`… (salida truncada)` al final. Dice **que** hubo truncación, pero no **cuánto**
se perdió: el cliente no sabe si le faltan 10 bytes o 200 KiB.

Tampoco dice **qué** se truncó: el marcador va al final del stream, así que en
una salida con stdout y stderr mezclados (que es lo que hace `internal/mcp/tools`)
no se sabe a cuál de los dos streams pertenece el corte.

### Por qué importa

Es la misma clase de límite que el tope de la salida del daemon (8 MiB), que
tampoco marca el corte. Un log truncado sin más detalle obliga al cliente a
adivinar si lo que falta es una línea o medio resultado.

### Fix propuesto

Que el marcador lleve la cantidad de bytes descartados, y que cada stream lo
lleve en su propio marcador (antes de mezclarlos).

---

## Limitaciones documentadas (no son bugs)

- **El runner es un tipo concreto, no una interfaz.** Los tests tienen que
  escribir un script de shell y ejecutarlo de verdad, en vez de usar un doble.
  Limitación de testeabilidad conocida y aceptada: el camino que se prueba es
  el real.
- **El proceso hijo sobrevive a la cancelación en algunos caminos.** `Run` mata
  al hijo directo; un nieto que herede el pipe puede seguir vivo y retener la
  salida (BUG-04). El motivo de la muerte del hijo **sí** se distingue desde
  `2b1f4a1` (BUG-02).
- **El tope de salida descarta en vez de cortar el proceso.** Decisión del
  README del paquete: el trabajo hecho para producir la salida descartada se
  pierde, pero el comando no muere por escribir de más.
- **La cancelación del `ctx` del llamador sí llega al proceso.** El runner
  deriva su contexto del que le pasan, así que un `WithTimeout` sobre él hereda
  la cancelación. Lo que no se distingue es *por qué* murió el proceso.
