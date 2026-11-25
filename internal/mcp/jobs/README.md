# internal/mcp/jobs

Ciclo de vida de un comando en segundo plano. `index` y `eval` no pueden
bloquear una llamada MCP durante minutos u horas, así que arrancan un proceso y
devuelven el id del job de inmediato; el cliente consulta su estado y lo
cancela con las tools de job.

El índice del árbol MCP está en `internal/mcp/README.md`. Este README documenta
**el paquete**, no el árbol.

## Qué es y por qué existe

El protocolo MCP espera una respuesta por llamada. Indexar el vault o correr una
evaluación de recall puede llevar minutos u horas: si `index` fuera síncrono, el
cliente agotaría su timeout y el trabajo quedaría a medias sin que nadie pudiera
mirarlo.

Este paquete rompe el problema en dos: **lanza** el comando y se olvida, y
**guarda** el estado en memoria para que el cliente pueda consultarlo después.
El trabajo pesado lo hace el runner (`internal/mcp/runner`), con un runner
propio **sin timeout**, porque el timeout de 60 s de las tools interactivas
mataría el proceso a mitad de una indexación.

## Qué NO hace

- **No ejecuta el comando.** Lo ejecuta `internal/mcp/runner`; este paquete solo
  lo invoca y guarda el resultado.
- **No implementa las tools MCP.** Las tres tools de job (estado, lista y
  cancelación) viven en `internal/mcp/tools`, que consulta este gestor.
- **No persiste el historial.** El estado vive **en memoria** del proceso del
  servidor MCP: reiniciar `argos-mcp` pierde los jobs y su salida.
- **No aplica timeout.** El runner que usa se arma sin timeout; el límite sale
  del flag `--job-timeout` del binario.
- **No valida los argumentos del comando.** Es el CLI el que valida.
- **No reencola ni reintenta.** Un job que falla, falló.

## Features

### `Start`: lanzar y devolver el `id`

- **Entrada:** los argumentos del comando, como los que recibe el CLI.
- **Salida:** el `Job` recién creado, con su id (8 hex chars) y el instante de
  arranque. El comando **todavía no corrió** cuando `Start` devuelve.
- **Errores:** solo si falla la generación del id (fallo de `crypto/rand`). El
  fallo del comando **no** es un error de `Start`: es el `ExitCode` del job.

El `Job` devuelto es el mismo puntero que el manager guarda y que la goroutine
va a mutar cuando el comando termine (ver `bugs.md`, BUG-01).

### `GetWindow`: paginar la salida

- **Entrada:** el `id`, un `offset` en bytes y un `limit` en bytes.
- **Salida:** una **copia** del `Job` con `output` recortado al rango pedido, más
  `offset`, `limit`, `total_bytes` y `more`.
- **Errores:** `(Job{}, false)` si el id no existe. No hay error: un rango
  inválido se **acota** (offset negativo → 0; offset mayor que el total → el
  total; limit ≤ 0 → 16 KiB).

`more` dice si queda salida después del rango. Es lo que permite a un cliente
leer un log largo sin pedirlo entero.

### `Cancel`: detener un job vivo

- **Entrada:** el `id`.
- **Salida:** `true` si el job existía y seguía corriendo, `false` en cualquier
  otro caso.
- **Errores:** ninguno. Cancelar un id inexistente y cancelar un job ya
  terminado dan el mismo `false`.

Cancelar mata el proceso: el `context` del job se cancela, el runner lo usa para
arrancar el hijo y el proceso muere con una señal.

### `Get` y `List`: mirar sin paginar

- `Get(id)` devuelve una **copia** del job (o `false` si no existe).
- `List()` devuelve **todas** las entradas vivas, **de la más nueva a la más
  vieja**.

Las dos devuelven copias, no punteros: el llamador nunca ve el estado interno
mientras la goroutine lo escribe.

### La salida

`Job.Output` es la salida del comando con **stdout y stderr mezcladas**, en ese
orden, con un `\n` entre ambas si las dos hay. `Job.Error` guarda el mensaje de
error si el comando no pudo ejecutarse.

## Cómo lo consume otro módulo

```go
// Firma exacta.
func New(r *runner.Runner, max int) *Manager
func (m *Manager) Start(ctx context.Context, args ...string) (*Job, error)
func (m *Manager) Cancel(id string) bool
func (m *Manager) Get(id string) (Job, bool)
func (m *Manager) GetWindow(id string, offset, limit int) (Job, bool)
func (m *Manager) List() []Job
```

```go
type Job struct {
    ID        string    `json:"id"`
    Command   string    `json:"command"`
    Started   time.Time `json:"started"`
    Finished  time.Time `json:"finished"`
    Done      bool      `json:"done"`
    Canceled  bool      `json:"canceled,omitempty"`
    ExitCode  int       `json:"exit_code"`
    Output    string    `json:"output"`
    Error     string    `json:"error,omitempty"`
    Offset    int       `json:"offset,omitempty"`
    Limit     int       `json:"limit,omitempty"`
    TotalBytes int      `json:"total_bytes"`
    More      bool      `json:"more,omitempty"`
}
```

- **Qué recibe:** `New` recibe el runner y el número máximo de jobs a conservar
  (`max ≤ 0` → 20). Los demás reciben el `id` y, según el caso, un rango.
- **Qué devuelve:** copias del estado, salvo `Start`, que devuelve el puntero al
  job vivo (ver BUG-01).
- **Errores posibles:** `Start` falla solo si no puede generar el id. El resto
  devuelve `false` en vez de error.
- **Estado propio:** el manager guarda **en memoria** el mapa de jobs, el orden
  de inserción y el `context.CancelFunc` de cada uno. Con un `sync.Mutex` que
  protege las tres.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `jobs.go` | 201 | Ciclo de vida de un job en segundo plano: lanzar, consultar, paginar, cancelar y expulsar los viejos | `Job`, `Manager`, `New`, `Start`, `Cancel`, `Get`, `GetWindow`, `List` | `internal/mcp/runner` |

### Bloques de `jobs.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `Job` | 18–33 | El estado de una invocación: identidad, tiempos, resultado y los campos de la ventana de salida |
| `Manager` | 36–43 | El estado del gestor: mapa de jobs, orden de inserción, canceladores y el tope |
| `New` | 46–51 | El gestor con su tope (20 por defecto si `max ≤ 0`) |
| `Start` | 54–94 | Lanza el comando: arma el job, lo registra, y lanza la goroutine que espera el resultado y lo escribe |
| `Cancel` | 98–111 | Cancela el contexto del job vivo; `false` si no existe o ya terminó |
| `Get` | 114–122 | Copia del job |
| `GetWindow` | 126–154 | Recorta la salida a un rango de bytes y arma `offset`, `limit`, `total_bytes` y `more` |
| `List` | 157–167 | Todos los jobs vivos, del más nuevo al más viejo |
| `evictLocked` | 170–183 | Expulsa los jobs terminados más viejos que el tope |
| `randomID` | 185–191 | El id del job: 4 bytes de `crypto/rand` en hex |
| `join` | 193–199 | La línea de comando que se muestra en el job |

## Decisiones

### El job hereda del contexto, pero sobrevive a la llamada

`Start` arma su contexto con `context.WithoutCancel`: el job **no** muere cuando
la llamada MCP que lo arrancó termina. Sin eso, el job se cancelaría en el
momento exacto en que el handler devuelve, y `index` no se ejecutaría nunca.

- **Por qué:** el trabajo tiene que outlivar la request que lo pidió.
- **Alternativa descartada:** heredar el contexto de la llamada.
- **Costo:** un job sobrevive aunque el cliente se desconecte, y la única forma
  de detenerlo es la tool de cancelación.

### El estado vive en memoria

- **Por qué:** no hace falta persistir el historial de jobs de una sesión, y
  persistirlo agrega complexity y un estado que nadie consulta.
- **Alternativa descartada:** guardar los jobs en disco.
- **Costo:** reiniciar `argos-mcp` pierde los jobs y su salida; el cliente no
  puede distinguir "job terminado" de "job perdido porque el servidor se
  reinició". Ver `bugs.md` del árbol (BUG-04).

### `Get` y `GetWindow` devuelven copias

- **Por qué:** el llamador lee el estado sin tomar el lock: la copia es
  consistente por construcción.
- **Alternativa descartada:** devolver el `*Job` interno.
- **Costo:** copiar el `Job` (con su `Output` completo) en cada consulta. Para
  un log de indexación largo, esa copia es el tamaño del log.

### El tope de jobs expulsa por orden de llegada

`evictLocked` saca del frente de la lista, que es el orden de arranque, y **se
detiene en el primer job que sigue vivo**: nunca se expulsa un job en
ejecución. Es lo correcto para no matar un trabajo en curso, pero el tope es un
techo **suave**: con un job largo en la cabeza, el manager puede tener más jobs
vivos que el tope (ver `bugs.md`, BUG-03).

### La salida del comando sale mezclada

`stdout` y `stderr` van al mismo string, con un `\n` entre ambos.

- **Por qué:** el CLI escribe el resultado en stdout y los avisos en stderr;
  unificarlos evita que el agente pierda el contexto.
- **Alternativa descartada:** dos campos separados.
- **Costo:** el contenido del job deja de ser JSON válido si el CLI escribió un
  aviso (bug del árbol, BUG-03).

## Instalación y actualización

No hay instalación propia: el paquete va dentro del binario `argos-mcp`. El
gestor se arma en `cmd/argos-mcp/main.go` con `jobs.New(jobRunner, 20)`, y el
El runner de jobs con `runner.New(bin, *jobTimeout, 256<<10)` — el flag
`--job-timeout` en vez de `--timeout`, porque el timeout de las tools
interactivas (60 s) mataría una indexación a mitad.

Para probarlo en local: `go run ./cmd/argos-mcp --argosctl=$(which argosctl)`.
