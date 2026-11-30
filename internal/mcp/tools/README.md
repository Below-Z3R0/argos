# internal/mcp/tools

Registro de las **13 tools MCP** que exponen Argos. Cada tool traduce una llamada MCP en
una invocación de `argosctl` o en una petición HTTP a `argosd`, y devuelve la salida
cruda del CLI o el JSON del daemon.

Este paquete **no implementa** búsqueda, indexado ni evaluación: las delega. Su trabajo
es el contrato JSON (los `*Input` con su schema), el armado de argumentos, el mapeo de
errores y el interruptor de solo lectura.

El índice del árbol (las cuatro capas y cómo se encadenan) está en
`internal/mcp/README.md`. Este README documenta **el paquete**, no el árbol.

## Qué es y por qué existe

Un agente que habla MCP necesita una superficie estable: nombres de tool, esquema de
entradas y formato de salida. Implementar la lógica de negocio dentro del servidor MCP
significaría duplicar la validación, la resolución de configuración y los formatos de
error que ya viven en `argosctl`, y las dos copias divergirían.

Por eso toda tool termina en el mismo código que usa el usuario en la terminal, o en el
servicio que ya tiene los modelos cargados. El paquete existe para agregar **solo** lo
que el MCP necesita y el CLI no tiene: contrato JSON, tools, jobs en segundo plano y un
flag de solo lectura.

## Qué NO hace

- **No implementa búsqueda, indexado ni evaluación.** Las ejecuta `argosctl` (vía
  `internal/mcp/runner`) o `argosd` (vía `internal/mcp/daemon`).
- **No carga ni descarga modelos.** `models_load`, `models_unload`, `models_install` y
  `models_use`talkean con el daemon o con el CLI; la memoria del modelo es de `argosd`.
- **No valida el valor de los argumentos de negocio.** `config_set` solo restringe *qué
  claves* se pueden escribir (`allowedKey`); el valor lo valida el CLI.
- **No implementa los jobs.** Arranca el proceso y devuelve el `job_id`; el ciclo de vida
  es de `internal/mcp/jobs`.
- **No reintenta, no reordena y no transacciona.** Un error del CLI es un error de la tool.
- **No habla con Qdrant.** Del vault sólo lee el resource `vault://doc/{+path}`: no lo
  indexa, no lo escribe y no toca el índice.

## Features

### Las 13 tools

Registro en `Register` (`tools.go`). Todas reciben un `Deps` con el runner, el
gestor de jobs, el cliente de `argosd`, el registro de métricas, el flag de solo
lectura y las familias que el servidor publica.

| Tool | Qué ejecuta | Camino |
|---|---|---|
| `search` | `argosd`; si no responde, `argosctl search --json --local` | daemon primero, CLI de respaldo |
| `service_status` | `GET /v1/status` | daemon |
| `db` (`list`·`info`·`create`·`rm`) | `argosctl db list` · `info <name>` · `create <path>` · `rm <name> --force` | CLI |
| `models` (`load`·`unload`·`install`·`use`·`catalog`) | `POST /v1/models/load` · `/unload` · `argosctl models install --yes <id>` · `use <id>` · `catalog` | daemon o CLI |
| `config` (`get`·`set`) | `argosctl config get <key>` · `set <key> <value>` | CLI |
| `snapshot` (`create`·`list`·`delete`·`restore`) | `argosctl snapshot ...` | CLI |
| `index` | job, o `argosctl index --dry-run` si `dry_run` | job o CLI |
| `eval` | job | job |
| `job_status` · `job_list` · `job_cancel` | — | `internal/mcp/jobs` |
| `doctor` · `paths` | `argosctl doctor` · `paths` | CLI |

**Las familias** (`surface.go`) son lo que el flag `--tools` mueve:
`search`, `status`, `jobs`, `db`, `config`, `models`, `snapshot`, `index`,
`eval`, `doctor`, `paths`. `all` publica todas; `search,status,jobs` publica
las 5 tools del perfil remoto.

**Entrada:** los `*Input` de abajo, con el schema JSON que el SDK publica al cliente.
**Salida:** el `TextContent` con la salida cruda del CLI, o el JSON del daemon tal cual
viene. **Errores:** un `CallToolResult` con `IsError: true` y el mensaje del error; la
tool nunca devuelve `error` de Go al SDK.

### `search`: el daemon primero

- **Entrada:** `SearchInput` (12 campos).
- **Salida:** el JSON crudo de `argosd`, sin re-mapeo.
- **El body al daemon:** lleva todos los campos, incluido `path_prefix`; `argosd` lo
  traduce a `filter["dirs"]`, la misma semántica que `argosctl --path-prefix`. Sin eso
  el filtro de carpeta se perdía en silencio (BUG-01, cerrado).
- **Errores:** si `argosd` **responde con un status distinto de 200**, ese error es la
  respuesta: se propaga con su status y su cuerpo y **no** se corre el CLI. Si
  `argosd` **no responde** (error de transporte), se registra en el log y la búsqueda
  sigue por `argosctl search --json --local`, que paga una carga de modelo por llamada.

La distinción es la que sostiene el contrato: un error del daemon **es** la respuesta del
daemon; el fallback al CLI solo existe para el daemon inalcanzable.

### El resource `vault://doc/{+path}`

Una plantilla de resource **read-only** que devuelve un documento del vault sin pasar por
el índice. El `{+path}` es relativo a `paths.vault` y usa la expansión reservada de RFC
6570: acepta los `/` de una ruta anidada tal cual (`system/README.md`) y también
percent-encoded (`system%2FREADME.md`).

- **Salida:** `contents[0].text` con el archivo entero y `mimeType` `text/markdown`
  (`.md`) o `text/plain` (`.txt`).
- **Cuatro defensas, en este orden:**
  1. `filepath.Clean` + `filepath.Rel` contra la raíz: un `..` que se escapa es error.
  2. `filepath.EvalSymlinks` + `filepath.Rel` otra vez: un symlink que apunta afuera es error.
  3. Rutas absolutas rechazadas de entrada (`/etc/passwd` no se une a la raíz).
  4. Tope de **1 MiB**; el error dice el tamaño real y el máximo.
- **Sólo `.md` y `.txt`.** Cualquier otra extensión es error.
- **No escribe ni indexa.** Es un `os.Open` + lectura acotada; no hay jobs ni estado.
- **Los errores son errores JSON-RPC:** el cliente recibe un error, nunca contenido
  parcial ni el texto del archivo prohibido.

### El prompt `buscar-y-citar`

Un prompt (no una tool) que arma el mensaje de usuario para una respuesta grounded:

- **Argumentos:** `tema` (requerido; vacío o en blanco es error del servidor) y `db`
  (opcional).
- **El texto manda:** buscar con `search`, citar `path` + `heading`, no inventar citas ni
  paths, y decir explícitamente cuando no hay resultados.

### Las anotaciones de cada tool

Cada tool publica sus `annotations`: el `title` que ve el cliente y los cuatro
hints que le dicen si puede auto-aprobar la llamada.

| Hint | Qué significa |
|---|---|
| `readOnlyHint` | la tool no modifica el entorno |
| `destructiveHint` | la tool borra datos (pide confirmación) |
| `idempotentHint` | llamarla dos veces con lo mismo tiene el mismo efecto |
| `openWorldHint` | la tool toca entidades externas (red) |

- **Lecturas** (`readOnlyHint: true`): `search`, `service_status`, `db_list`,
  `db_info`, `models_catalog`, `job_status`, `job_list`, `doctor`, `paths`,
  `config_get`, `snapshot_list`, `eval`.
- **Escrituras** (`readOnlyHint: false`): las demás.
- **Destructivas** (`destructiveHint: true`): `db_rm`, `snapshot_delete`,
  `snapshot_restore`, `config_set`.
- **Idempotentes** (`idempotentHint: true`): `models_load`, `config_get`,
  `config_set`, `job_cancel`.
- **Mundo abierto** (`openWorldHint: true`): solo `models_install`, que baja
  el modelo de la red. Las demás hablan con el vault local.

Las anotaciones son **una promesa del servidor**, no un permiso: el modo solo
lectura sigue siendo lo que impide escribir (`Deps.ReadOnly`).

### La salida estructurada y el presupuesto

Cuatro lecturas devuelven **además** del texto un objeto tipado
(`structuredContent`), que es lo que un cliente puede ordenar, truncar y
renderizar sin re-parsear un string:

| Tool | `structuredContent` | De dónde sale |
|---|---|---|
| `search` | `SearchOutput` | el JSON del daemon, decodificado |
| `db_list` · `db_info` | `DBOutput` | la tabla y el detalle que imprime el CLI |
| `job_status` | `JobOutput` | el job del manager |

El texto sigue siendo lo que era: el JSON crudo del daemon o la salida del
CLI. Es la compatibilidad: un cliente viejo que solo lee texto no cambia.

**El presupuesto de la respuesta** es lo que hace que el MCP valga lo que
cuesta:

| Regla | Valor | Qué hace |
|---|---|---|
| `k` por defecto | 5 | sin `k`, el cliente recibe 5 passages, no 20 |
| `k` máximo | 20 | pedir más es un **error**, no una respuesta más chica |
| `snippet` | 400 caracteres | el texto de un passage se corta en un límite de rune |
| `truncated` | `true` + `total` | el cliente sabe que recortó y cuántos había |

- **Lo que no parsea no se inventa.** Si el daemon contesta algo que no es
  JSON, la tool devuelve el texto crudo y un `warning` en el
  `structuredContent`: nunca una estructura que la fuente no mandó. Lo mismo
  con la tabla de `db list` o el detalle de `db info`.

### El golden del catálogo

`testdata/tools_list.golden.json` es la foto del `tools/list`: los nombres,
las anotaciones de cada tool y el tamaño del schema. El test falla si una
tool entra o cambia sin que el golden se actualice, y falla también si el
schema crece más de **20%** respecto del golden: una tool nueva no entra sin
revisar cuánto contexto cuesta.

```bash
UPDATE_GOLDEN=1 go test ./internal/mcp/tools/ -run Golden   # regenerar
```

### El progreso de los jobs

`index` y `eval` aceptan `wait: true`: la llamada **se queda** hasta que el
job termina, y en el meantime manda notificaciones de progreso.

- **El token:** el cliente lo manda en el `_meta` de la llamada
  (`progressToken`). Si no lo mandó, no hay notificación: no hay a qué
  pegarla.
- **La notificación:** `req.Session.NotifyProgress` cada 10 s, con el avance
  y el mensaje del job.
- **La cancelación:** el SDK cancela el contexto de la llamada cuando el
  cliente manda `notifications/cancelled`. Ese contexto es el que mira la
  espera, así que cancelar la llamada **cancela el job**: el job está
  identificado, y eso es un `job_cancel`.

Sin `wait`, el comportamiento es el de siempre: la tool devuelve el `job_id`
y el cliente consulta `job_status`.

### El modo solo lectura

`Deps.ReadOnly` bloquea, antes de tocar el disco, las tools que escriben: `db_create`,
`db_rm`, `models_install`, `models_use`, `config_set`, `snapshot_create`,
`snapshot_delete`, `snapshot_restore`, `index` (sin `dry_run`) y `eval`.

- **Salida del bloqueo:** un error con el texto `el servidor está en modo solo lectura`.
- `index` con `dry_run` **sí** se permite: no escribe.
- `db_rm` además exige `force: true`: sin él, la tool no invoca el CLI.

### Los tokens y el acceso remoto

`Deps.Auth` es el conjunto de tokens del servidor. Sin `Auth` (nil) el servidor
no pide credenciales: escucha en loopback y cada tool anda.

- **El token:** `Authorization: Bearer <secreto>`. La comparación es en **tiempo
  constante**: un token que se parece al primero no mide cuánto tardó el
  resto.
- **El 401:** lo responde el servidor HTTP (`cmd/argos-mcp`), no este paquete:
  sin token válido, la petición no llega a la tool.
- **El solo lectura por token:** un token marcado `:ro` no escribe, aunque el
  servidor no esté en `--read-only`. El error dice qué token fue.
- **Un job pesado por token:** `index` y `eval` toman una ranura por token. Si
  el token ya tiene una, la tool devuelve **429**. La ranura se libera cuando
  el job termina, no cuando la llamada vuelve: sin `wait` la tool se va
  enseguida y el job sigue.
- **El `request_id`:** el servidor HTTP pone un id en el header
  `X-Request-Id`; la tool lo lee de los headers de la llamada y lo loguea con
  el nombre de la tool, para poder correlacionar.

### Métricas

| Métrica | Labels | Cuándo |
|---|---|---|
| `argos_mcp_calls_total` | `tool="<nombre>"`, `status="ok"` \| `"error"` | una vez por llamada de tool (el wrapper la cuenta) |
| `argos_mcp_search_total` | `source="daemon"` \| `"cli"` | una vez por búsqueda, según el camino |

El registro es opcional: si `Deps.Metrics` es `nil`, las tools funcionan igual y no
miden nada.

## Cómo lo consume otro módulo

```go
// cmd/argos-mcp/main.go
tools.Register(srv, tools.Deps{
    Runner:   runner.New(bin, timeout, 256<<10),
    Jobs:     jobs.New(jobRunner, 20),
    Daemon:   daemon.New(*argosd),
    Metrics:  reg,
    ReadOnly: *readOnly,
})
```

```go
// Firma exacta de la entrada.
func Register(s *mcp.Server, d Deps)

type Deps struct {
    Runner   *runner.Runner
    Jobs     *jobs.Manager
    Daemon   *daemon.Client
    Metrics  *runtime.Registry
    ReadOnly bool
    Groups   Groups
    Auth     *Auth
    Vault    string // raíz de vault://doc/{+path}; vacío lo deshabilita
}
```

- **Qué recibe:** el servidor MCP y las dependencias. No devuelve nada: la tool queda
  registrada en el servidor.
- **Errores:** ninguno de Go. Un `Deps` con `Jobs` nil hace **panic** en las tools de job
  (ver `bugs.md`); `Daemon` nil se maneja: las tools que lo necesitan devuelven un error
  explícito, y `search` cae al CLI.
- **Estado propio:** ninguno. Los jobs viven en `internal/mcp/jobs`; el daemon, en
  `internal/mcp/daemon`.

### Los `*Input` y su schema

Cada struct lleva el schema en el tag `jsonschema`, que es lo que el cliente MCP ve:

| Struct | Campos |
|---|---|
| `SearchInput` | `query`, `db`, `model`, `exclude_dbs`, `k`, `max_per_file`, `min_score`, `rerank`, `mode`, `rerank_depth`, `filter`, `path_prefix` |
| `DBNameInput` | `name` |
| `EvalInput` | `db`, `file`, `k`, `rerank`, `mode` |
| `DBCreateInput` | `path`, `name`, `model` |
| `IndexInput` | `db`, `path`, `full`, `dry_run`, `count_chunks` |
| `DBOptInput` | `db` |
| `SnapshotInput` | `db`, `name` |
| `DBRmInput` | `name`, `force` |
| `JobInput` | `id`, `offset`, `limit` |
| `CatalogInput` | `task` |
| `ModelKindInput` | `model` |
| `ModelInput` | `id` |
| `ConfigInput` | `key` |
| `ConfigSetInput` | `key`, `value` |

`SearchInput` es el único con 12 campos: `filter` es un `map[string]string` y se
convierte en un `--filter clave=valor` por entrada.

### Instalación y flags

Va dentro del binario `argos-mcp`, que se publica en la imagen de Docker
(`ghcr.io/below-z3r0/argos:<variante>`). No hay paso de instalación propio: el servicio
corre `argos-mcp --argosctl=/usr/local/bin/argosctl --argosd=http://argosd:7712` (ver
`compose.yaml`).

Para probarlo en local: `go run ./cmd/argos-mcp --argosctl=$(which argosctl)`.

Los flags que le importan a este paquete:

| Flag | Default | Efecto |
|---|---|---|
| `--argosctl` | `PATH` o el repo hermano | Binario que ejecuta el runner |
| `--argosd` | `http://127.0.0.1:7712` | URL del daemon; **vacío** desactiva el daemon y deja solo el CLI |
| `--read-only` | `false` | Bloquea las tools que escriben |
| `--tools` | `all` | Publica solo las familias nombradas (`search,status,jobs`) |
| `--timeout` | `60s` | Timeout por llamada al CLI |
| `--job-timeout` | `0` (sin límite) | Timeout por job de `index`/`eval` |
| `--addr` | `127.0.0.1:7711` | Dirección de escucha |

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `tools.go` | 650 | Registra las 13 tools, arma los argumentos del CLI, mapea los errores y aplica el modo solo lectura | `Register`, `Deps`, `SearchInput`, `EvalInput`, `IndexInput`, `SnapshotInput`, `JobInput`, `DBInput`, `ConfigInput`, `ModelsInput` | `internal/mcp/daemon`, `internal/mcp/jobs`, `internal/mcp/runner`, `internal/runtime` |
| `output.go` | 355 | Los tipos de salida estructurada, el presupuesto de la respuesta y los parsers del JSON del daemon y de la tabla del CLI | `SearchOutput`, `SearchHit`, `DBOutput`, `DBMeta`, `JobOutput` | `internal/mcp/jobs` |
| `progress.go` | 66 | La espera del job con notificaciones de progreso y el mapeo de la cancelación a `job_cancel` | `waitForJob` | `internal/mcp/jobs` |
| `surface.go` | 98 | Las familias de tools y el flag `-tools`: qué se publica y qué no | `Group`, `Groups`, `AllGroups`, `ParseGroups` | — |
| `auth.go` | 109 | Los tokens del servidor: la comparación en tiempo constante, el solo lectura por token y la ranura de job pesado | `Token`, `Auth`, `NewAuth`, `Identity`, `Auth.Authorize`, `Auth.Acquire` | — |
| `serve.go` | 106 | El wrapper que registra cada tool y cuenta la llamada con el nombre de la tool, y el log con el `request_id`; registra el resource del vault | `addTool`, `addVaultResource` | `internal/runtime` |
| `resources.go` | 113 | Resuelve y lee un documento del vault para `vault://doc/{+path}`: traversal, symlinks, rutas absolutas, extensión y tope de 1 MiB | `readVaultDoc`, `maxVaultDocBytes` | `path/filepath`, `net/url`, `os` |
| `prompts.go` | 58 | El prompt `buscar-y-citar`: registra los argumentos, valida `tema` y arma el texto grounded | `buscarYCitarPrompt`, `buildBuscarYCitar`, `addBuscarYCitar` | `github.com/modelcontextprotocol/go-sdk/mcp` |

### Bloques de `tools.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `Register` | 47–85 | Publica las tools de las familias que el servidor expone: una línea por familia |
| las tools | 88–483 | Una función por tool: valida lo suyo (solo lectura, `force`, clave permitida, acción), arma el argv o el body HTTP, y devuelve el resultado como `CallToolResult` |
| tipos de entrada | 485–556 | Los 8 `*Input` con su `jsonschema`; el contrato que ve el cliente |
| helpers | 558–650 | `ann` (las anotaciones MCP de cada tool), `run` (ejecuta el CLI y mapea su salida y su código de salida), `fail`, `writable` (el modo solo lectura y el token de solo lectura), `text`, `allowedKey` (prefijos de clave permitidos) y `snapshotArgs` |

Las tools viven en una función cada una: colapsar una familia en una tool con
`action` las dejó en un solo lugar, y el patrón (validar → armar args →
ejecutar → envolver) se ve de un vistazo.

## Decisiones

### El MCP llama al CLI, no lo reimplementa

- **Por qué:** el CLI ya valida, resuelve configuración y formatea errores. Duplicarlo en
  Go garantiza deriva entre las dos superficies.
- **Alternativa descartada:** implementar búsqueda e indexado dentro del servidor MCP.
- **Costo:** cada llamada paga el arranque de un proceso.

### `argosd` primero en `search`

- **Por qué:** el servicio tiene los modelos cargados; el camino CLI carga el modelo en
  cada llamada.
- **Alternativa descartada:** usar siempre el CLI (más simple, mucho más caro).
- **Regla:** si `argosd` **responde con un error**, ese error es la respuesta y se
  propaga. El fallback al CLI queda solo para el daemon **inalcanzable** (error de
  transporte), y ahí se registra en el log.
- **Costo:** un daemon inalcanzable se traduce en una caída al camino caro.

### Los errores del daemon no se reescriben

- **Por qué:** un error de `argosd` ya trae su status y su cuerpo. Prefijarlo o
  reformatearlo cambia la causa real por otra.
- **Alternativa descartada:** convertir todo error del daemon en un error genérico de la
  tool.
- **Costo:** el cliente ve el texto crudo de `argosd`; el prefijo `search: ` es lo único
  que se agrega.

### El modo solo lectura se aplica en el servidor, no en el CLI

- **Por qué:** el flag `--read-only` es del servidor MCP, no del CLI. La comprobación
  ocurre antes de construir el argv, así que un `db_rm` en modo lectura no **llama** al
  CLI: no alcanza a borrar nada.
- **Alternativa descartada:** pasar `--read-only` al CLI (no existe ese flag).
- **Costo:** dos listas de tools que se pueden escribir — la del servidor y la del CLI —
  que hay que mantener en sync.

### La salida del CLI se devuelve cruda

- **Por qué:** el CLI ya formatea su salida (`--json` donde corresponde). El servidor no
  la re-parsea ni la re-serializa.
- **Alternativa descartada:** devolver un objeto MCP estructurado con campos parseados.
- **Costo:** la salida deja de ser JSON válido cuando el CLI escribe avisos por stderr
  (ver `bugs.md`).

