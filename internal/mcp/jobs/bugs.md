# Bugs y refactors — `internal/mcp/jobs`

Inventario **de este paquete**. Los bugs del árbol MCP están en
`internal/mcp/bugs.md`; el que toca a este paquete es el BUG-04 de allá (el
estado de los jobs vive solo en memoria).

Severidades: **HIGH** = resultado incorrecto o pérdida de trabajo · **MEDIUM** =
comportamiento engañoso · **LOW** = ergonomía u observabilidad.

Los tres hallazgos de acá se verificaron con sondas (`zz_probe*_test.go`)
escritas para el caso, corridas —la de la carrera con `-race`— y **borradas**
después: el repositorio no guarda las sondas.

---

## BUG-01 — `Start` devuelve un puntero que la goroutine sigue mutando

- **Severidad:** HIGH
- **Ubicación:** `internal/mcp/jobs/jobs.go:54-94` (`Start` devuelve `*Job`) y
  `internal/mcp/jobs/jobs.go:75-78` (la goroutine escribe el mismo struct)
- **Tipo:** carrera de datos
- **Estado:** ✅ **arreglado** — `fix(mcp): Start devuelve una foto del job y no
  el struct vivo` (rama `mod/mcp-v2`). La foto se toma bajo el lock, antes de
  lanzar la goroutine.

### Qué se rompe

`Start` devuelve el **mismo puntero** que guarda en el mapa y que la goroutine
va a mutar cuando el comando termine:

```go
job := &Job{ID: id, Command: join(args), Started: time.Now().UTC()}
...
go func() {
    res, err := m.runner.Run(runCtx, args...)
    m.mu.Lock()
    defer m.mu.Unlock()
    ...
    job.Done = true          // ← línea 75: escritura
    job.Finished = ...       // ← 76
    job.ExitCode = res.ExitCode  // ← 77
    job.Output = res.Stdout  // ← 78
```

El lock protege el **mapa**, no el struct que el llamador ya tiene en la mano.
`Get`, `GetWindow` y `List` devuelven **copias** (por eso están a salvo), pero
`Start` devuelve el puntero, y ese puntero lo serializa el consumidor.

En `internal/mcp/tools` el consumidor es la tool `index`: serializa el `*Job`
devuelto (`tools.go:228`) mientras la goroutine puede estar escribiendo el mismo
struct.

### Cómo se reproduce

Sonda con el detector de carreras, sobre el paquete real:

```
WARNING: DATA RACE
Write at 0x00c000125db0 by goroutine 70:
  jobs.(*Manager).Start.func1()
      internal/mcp/jobs/jobs.go:75
Previous read at 0x00c000125db0 by goroutine 8:
  encoding/json/v2.makeStructArshaler.func2()
  github.com/Below-Z3R0/argos/internal/mcp/tools/tools.go:228
```

Y con la tool real: la misma carrera, con la escritura en `jobs.go:75-78` y la
lectura en `tools.go:228`.

### Por qué importa

Una carrera de datos no es un detalle teórico: el modelo de memoria de Go no
garantiza nada sobre esas dos lecturas simultáneas. En la práctica, el JSON que
el agente recibe puede tener `done: true` con `output` todavía vacío, o
`exit_code: 0` con `done: false`: **campos que se contradicen entre sí** en el
mismo objeto.

El daño es acotado (los campos son primitivos, no hay punteros que se liberen),
pero es exactamente el tipo de bug que aparece "a veces" y nadie puede
reproducir.

### Fix propuesto

Que `Start` devuelva una **copia** del job recién creado, como ya hacen `Get` y
`GetWindow`. La goroutine sigue escribiendo en el struct del mapa; el llamador
recibe una foto consistente.

Alternativa: que `Start` devuelva solo el `id` (un string) y que el llamador
use `Get` para el estado. Es más limpio, pero cambia la firma.

---

## BUG-02 — Un job cancelado **no** queda marcado como cancelado

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/jobs/jobs.go:80-105` (la copia del `Result`) y
  `internal/mcp/jobs/jobs.go:101-114` (`Cancel`)
- **Tipo:** estado engañoso
- **Estado:** ✅ **arreglado** en `608744d` — el job copia `Canceled` y
  `TimedOut` del `Result`, y una cancelación no deja `Error`.

### Qué se rompe

`Cancel` cancela el contexto del job, y el runner pasa ese contexto a
`exec.CommandContext`: el proceso hijo muere por SIGKILL. Lo que vuelve del
runner **no** es un `context.Canceled`, sino un `*exec.ExitError` con el mensaje
`signal: killed` — el `err` que ve la goroutine del job **no** matchea
`errors.Is(err, context.Canceled)`.

El resultado: `job.Canceled` queda en `false` y `job.Error` queda vacío. El job
aparece como **terminado con código -1**, indistinguible de un crash.

Solo hay una ventana donde sí funciona: si el proceso **todavía no arrancó**
cuando se cancela, `exec.CommandContext` falla al arrancar y devuelve el error
del contexto, que sí es `context.Canceled`.

### Cómo se reproduce

Sonda sobre el paquete real, cancelando el job a distintos delays después de
`Start`:

```
delay=0s    cancel=true canceled=true  exit=0  error="runner: exec ...: context canceled"
delay=100ms cancel=true canceled=false exit=-1 error=""
delay=500ms cancel=true canceled=false exit=-1 error=""
delay=1s    cancel=true canceled=false exit=-1 error=""
```

Es una **carrera** entre el cancel y el arranque del proceso: el resultado
depende del timing.

### Por qué importa

El cliente pidió cancelar y el job se paró, pero el estado dice otra cosa: no
fue cancelado, y el código de salida -1 parece un crash. Un agente que
distingue "cancelado por el usuario" de "falló" decide distinto: ante un
fallo reintenta, ante una cancelación no.

El `ExitCode` de -1 tampoco significa nada: es el código que `exec` devuelve
para un proceso terminado por señal.

### Fix aplicado

El runner expone `Canceled` y `TimedOut` en su `Result` (ver
`internal/mcp/runner/bugs.md`, BUG-02), y el job los copia tal cual en vez de
deducirlos del tipo del error:

```go
job.Canceled = res.Canceled
job.TimedOut = res.TimedOut
```

El `errors.Is(err, context.Canceled)` queda sólo para el caso en que el
contexto ya estaba cancelado antes de arrancar (ahí `exec` devuelve un error,
no un `Result`). Cuando `job.Canceled` es true, `job.Error` se limpia: la
cancelación la pidió el cliente y no es un fallo. El `ExitCode` sigue en -1.

El test que fijaba el comportamiento viejo
(`TestCanceledJobIsNotMarkedAsCanceled`) se invirtió y se renombró a
`TestCanceledJobIsMarkedAsCanceled`; `TestJobTimesOutWithoutBeingCanceled`
cubre que el timeout también se propague y no se confunda con la cancelación.

---

## BUG-03 — El tope de jobs es un techo suave: un job largo lo rompe

- **Severidad:** LOW
- **Ubicación:** `internal/mcp/jobs/jobs.go:170-183` (`evictLocked`)
- **Tipo:** límite que no se sostiene

### Qué se rompe

`evictLocked` expulsa del frente de la lista (el orden de arranque) mientras
haya más de `max` entradas, pero **se detiene en el primer job que sigue
vivo**: nunca expulsa un job en ejecución. Es la decisión correcta (no matar
trabajo en curso), pero el efecto es que la expulsión **se detiene entera**, no
que salte ese job y siga con los de atrás.

Con un job largo en la cabeza de la lista, el manager puede tener muchos más
jobs de los que el tope permite, y cada uno con su `Output` completo en
memoria.

### Cómo se reproduce

Sonda sobre el paquete real, con `max = 2`, un job largo (`sleep 3`) y tres
jobs cortos:

```
max=2 -> 4 jobs alive, 3 of them finished
```

Tres jobs ya terminados y sin expelled, porque la cabeza sigue corriendo.

### Por qué importa

La memoria es el recurso que el tope protege: cada job guarda su `Output`
completa. Con un `index` de horas en curso, el manager puede acumular docenas
de jobs terminados que nadie pidió conservar. Es la misma clase de problema que
el BUG-04 del árbol (el estado vive solo en memoria), pero **agravado** por
este tope que no se sostiene.

### Fix propuesto

Que `evictLocked` **salte** los jobs vivos y expulse los terminados que están
detrás, en vez de detenerse al primer job en ejecución. La lista de ids puede
mantenerse como está si al expulsar se revisa la lista completa. Alternativa
simple: contar solo los jobs terminados contra el tope.

---

## Limitaciones documentadas (no son bugs)

- **El estado vive en memoria.** Es el BUG-04 del árbol: reiniciar el servidor
  MCP pierde los jobs y su salida, y el cliente no puede distinguir "job
  terminado" de "job perdido".
- **La salida de stdout y stderr se mezclan.** El `Job.Output` las concatena
  (`jobs.go:79-83`): el contenido deja de ser JSON válido si el CLI escribió un
  aviso. Es el BUG-03 del árbol.
- **`Start` ignora el contexto del llamador** (`context.WithoutCancel`): el job
  sobrevive a la request que lo arrancó. Decisión documentada en el README del
  paquete.
- **Los ids son 4 bytes de `crypto/rand`.** La probabilidad de colisión entre
  jobs vivos es despreciable, pero un id repetido **sobrescribe** el job
  anterior en el mapa sin avisar.
- **`GetWindow` copia el `Job` completo** y recién sobre eso recorta la salida:
  la copia es del tamaño del log, aunque el rango pedido sea de 16 KiB.
