# internal/mcp — Argos sobre MCP

## Qué es y por qué existe

Expone Argos como un servidor MCP (Model Context Protocol) para que un agente
pueda buscar en el vault, indexar,managear modelos y correr evaluaciones sin
inventar su propia integración. El módulo existe para evitar duplicar la lógica
de negocio en un segundo binario: **toda tool termina en el mismo código que
usa el usuario en la terminal** (`argosctl`) o en el servicio que ya tiene los
modelos cargados (`argosd`).

La frontera es deliberada:

- El **CLI** (`argosctl`) es la fuente de verdad de validación, configuración y
  formatos de salida.
- El **servicio** (`argosd`) es la fuente de verdad de los modelos residentes.
- Este módulo solo agrega: contrato JSON, tools MCP, jobs en segundo plano y un
  interruptor de solo lectura.

## Qué NO hace

- **No implementa búsqueda, indexado ni evaluación.** Llama al CLI o al
  servicio y devuelve su salida.
- **No carga modelos.** `models_load` y `models_unload` hablan con `argosd` por
  HTTP; el servicio es el dueño de la memoria del modelo.
- **No valida argumentos de negocio.** `config_set` solo restringe *qué claves*
  se pueden escribir; el valor lo valida el CLI.
- **No reintenta ni reordena.** Un error del CLI es un error del tool.
- **No es transaccional.** Una tool que escribe (install, create, rm, set)
  deja el estado como lo dejó el CLI.

## Features

### 13 tools MCP

Registro en `internal/mcp/tools/tools.go` (`Register`). Todas reciben un
`Deps` con el runner, el gestor de jobs, el cliente de `argosd`, el registro de
métricas y el flag de solo lectura.

Además de las tools, el servidor publica un resource **read-only**
`vault://doc/{+path}` (un `.md`/`.txt` del vault, con tope de 1 MiB) y el prompt
`buscar-y-citar`. No dependen de la superficie `-tools`; el detalle está en
`tools/README.md`.

| Tool | Input | Qué ejecuta | Notas |
|---|---|---|---|
| `search` | `query`, `db`, `model`, `exclude_dbs`, `k`, `max_per_file`, `min_score`, `rerank`, `mode`, `rerank_depth`, `filter`, `path_prefix` | `argosd`; si no responde, `argosctl search --json --local` | Si el daemon **responde con un error**, ese error se propaga (no hay fallback). El fallback es solo para el daemon caído y paga una carga de modelo por llamada |
| `service_status` | — | `GET /v1/status` | Colección, modelo y modelos residentes |
| `db_list` | — | `argosctl db list` | |
| `db_info` | `name` | `argosctl db info <name>` | |
| `db_create` | `path`, `name`, `model` | `argosctl db create <path> [--name] [--model]` | Escribe en disco y en Qdrant |
| `db_rm` | `name`, `force` | `argosctl db rm <name> --force` | `force=true` obligatorio |
| `models_load` | `model` | `POST /v1/models/load` | `embed`/`rerank`/`all` o id |
| `models_unload` | `model` | `POST /v1/models/unload` | |
| `models_install` | `id` | `argosctl models install --yes <id>` | **Descarga dentro de la llamada** (ver `bugs.md`) |
| `index` | `db`, `path`, `full`, `dry_run`, `count_chunks` | Job (o `argosctl index --dry-run` si `dry_run`) | Sin `dry_run` devuelve `job_id` |
| `job_status` | `id`, `offset`, `limit` | — | Ventana de 16 KiB por defecto |
| `job_list` | — | — | Jobs de esta sesión del servidor |
| `job_cancel` | `id` | — | Cancela un job vivo |
| `eval` | `db`, `file`, `k`, `rerank`, `mode` | Job | Recall@k y MRR |
| `models_catalog` | `task` | `argosctl models catalog [--task]` | |
| `models_use` | `id` | `argosctl models use <id>` | Instala si falta y fija el default |
| `config_get` | `key` | `argosctl config get <key>` | |
| `config_set` | `key`, `value` | `argosctl config set <key> <value>` | Solo prefijos permitidos |
| `snapshot_create` | `db` | `argosctl snapshot create [--db]` | |
| `snapshot_list` | `db` | `argosctl snapshot list [--db]` | |
| `snapshot_delete` | `db`, `name` | `argosctl snapshot delete <name> [--db]` | |
| `snapshot_restore` | `db`, `name` | `argosctl snapshot restore <name> [--db]` | Sobrescribe la colección |
| `doctor` | — | `argosctl doctor` | |
| `paths` | — | `argosctl paths` | |

### Jobs en segundo plano

`index` y `eval` no bloquean: arrancan un proceso y devuelven `job_id`. El
cliente consulta `job_status` (con paginación por bytes) o cancela con
`job_cancel`. Los jobs viven **en memoria del proceso del servidor MCP**: si
`argos-mcp` se reinicia, se pierden.

### Transporte

`internal/mcp/daemon` habla HTTP con `argosd`:

- `POST /v1/search`, `POST /v1/models/load`, `POST /v1/models/unload`
- `GET /v1/status`

Un status distinto de 200 se convierte en error con el status y el cuerpo de
`argosd`. Ese error es un `*daemon.StatusError`: el daemon **respondió**, y su
respuesta —buena o mala— es la respuesta. Un error de transporte (el daemon no
responde) es de otro tipo, y es el único caso en que `search` cae al CLI local.

### Solo lectura

`Deps.ReadOnly` bloquea las tools que escriben: `db_create`, `db_rm`,
`models_install`, `models_use`, `config_set`, `snapshot_create`,
`snapshot_delete`, `snapshot_restore`, `index` (sin `dry_run`) y `eval`.

## Cómo lo consume otro módulo

```go
// cmd/argos-mcp/main.go
tools.Register(srv, tools.Deps{
    Runner:   runner.New(bin, timeout, 256<<10),   // binario de argosctl
    Jobs:     jobs.New(jobRunner, 20),              // runner sin timeout
    Daemon:   daemon.New(*argosd),                  // "" = sin daemon
    Metrics:  reg,
    ReadOnly: *readOnly,
})
```

- `Runner` es un `*runner.Runner` concreto: no hay interfaz que mockear, los
  tests usan un binario falso (script) en lugar de un doble.
- `Daemon` es un `*daemon.Client`; `daemon.New("")` devuelve `nil` y las tools
  que lo necesitan devuelven error explícito.
- `Jobs` es un `*jobs.Manager`; `jobs.New(runner, max)` conserva los últimos
  `max` jobs.

Flags del binario (`cmd/argos-mcp/main.go`): `--addr` (127.0.0.1:7711),
`--argosctl`, `--timeout` (60 s por llamada), `--job-timeout` (0 = sin límite
para jobs), `--read-only`, `--argosd` (http://127.0.0.1:7712).

## Archivos

| Archivo | Qué hace |
|---|---|
| `tools/tools.go` | Registro de las 13 tools, armado de argumentos y mapeo de errores |
| `tools/surface.go` | Las familias de tools: qué publica el servidor según el flag `-tools` |
| `tools/inputs.go` *(en tools.go)* | Estructuras de entrada con su schema JSON |
| `runner/runner.go` | Ejecuta `argosctl` con timeout y tope de salida por stream |
| `jobs/jobs.go` | Ciclo de vida de un job en segundo plano |
| `daemon/client.go` | Cliente HTTP de `argosd` |

## Decisiones

### El MCP llama al CLI, no lo reimplementa

- **Por qué:** el CLI ya valida, resuelve configuración y formatea errores.
  Duplicarlo en Go garantiza deriva entre las dos superficies.
- **Alternativa descartada:** implementar búsqueda e indexado dentro del
  servidor MCP.
- **Costo:** cada llamada paga el arranque de un proceso.

### `argosd` primero en `search`

- **Por qué:** el servicio tiene los modelos cargados; el camino CLI carga el
  modelo en cada llamada.
- **Alternativa descartada:** usar siempre el CLI (más simple, mucho más caro).
- **Regla:** si `argosd` **responde con un error**, ese error es la respuesta y
  se propaga: caer al CLI cambiaría la causa real por el coste de una carga de
  modelo. El fallback al CLI queda solo para el daemon **inalcanzable**
  (error de transporte), y ahí se registra en el log.
- **Costo:** un daemon inalcanzable se traduce en una caída al camino caro
  (ver `bugs.md`, BUG-01).

### Los jobs corren con un runner sin timeout

- **Por qué:** indexar o evaluar lleva minutos u horas; heredar el timeout de
  60 s de las tools interactivas mataría el proceso a mitad.
- **Alternativa descartada:** un timeout largo para todo.
- **Costo:** un job puede quedar colgado indefinidamente; no hay timeout por
  defecto que lo corte.

### La salida de un comando sale por stdout y stderr mezcladas

- **Por qué:** el CLI escribe avisos en stderr y el resultado en stdout;
  unificarlos evita que el agente pierda el contexto.
- **Alternativa descartada:** devolver streams separados (más fiel, más
  trabajo para el cliente).
- **Costo:** en las tools JSON, la salida deja de ser JSON válido cuando el
  CLI escribe avisos (ver `bugs.md`).

### El estado de los jobs vive en memoria

- **Por qué:** no hace falta persistir el historial de jobs de una sesión.
- **Alternativa descartada:** guardar en disco (sobrevive reinicios, complejidad y
  estado que nadie consulta).
- **Costo:** reiniciar `argos-mcp` pierde los jobs y su salida.

## Instalación y actualización

El módulo va dentro del binario `argos-mcp`, que se publica en la imagen de
Docker (`ghcr.io/below-z3r0/argos:<variante>`). No hay paso de instalación
propio: el servicio corre `argos-mcp --argosctl=/usr/local/bin/argosctl
--argosd=http://argosd:7712` (ver `compose.yaml`).

Para probarlo en local: `go run ./cmd/argos-mcp --argosctl=$(which argosctl)`.
