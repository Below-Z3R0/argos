# internal/mcp/daemon

Cliente HTTP de `argosd`, el servicio que tiene los modelos cargados en memoria.
Es el paquete que decide **qué es un error del daemon** y qué es un error de
transporte: de esa distinción depende que `search` pueda caer al CLI local sin
cambiar la causa real por el coste de una carga de modelo.

El índice del árbol MCP está en `internal/mcp/README.md`. Este README documenta
**el paquete**, no el árbol.

## Qué es y por qué existe

`argosd` expone por HTTP lo que el MCP necesita de un servicio con modelos
residentes: buscar, cargar y descargar modelos, y decir qué está cargado. El
cliente existe para que el servidor MCP pueda hablar con ese servicio **sin
reimplementar el protocolo** y, sobre todo, **sin perder el motivo del fallo**.

Un `502` de `argosd` con el texto `Collection 'argos_knowledge' doesn't exist!`
y un `connection refused` son dos causas distintas: la primera se arregla
indexando, la segunda arrancando el servicio. Si el cliente las funde en un
error genérico, el agente diagnostica mal. Por eso el error del daemon lleva su
status y su cuerpo, y el error de transporte lleva su propia etiqueta.

## Qué NO hace

- **No implementa el servicio.** `argosd` y su capa HTTP están en
  `internal/service` e `internal/api`; este paquete solo es el cliente.
- **No implementa las tools MCP.** Eso es `internal/mcp/tools`, que decide qué
  hacer con lo que este paquete devuelve.
- **No reintenta, no hace backoff ni pool de conexiones.** Un error es un error.
- **No valida el JSON de la respuesta.** Devuelve los bytes crudos: quien llama
  decide qué hacer con ellos.
- **No carga modelos.** Solo le pide al servicio que lo haga.
- **No conoce Qdrant ni el vault.**

## Features

### El cliente

- **Entrada:** una URL base y el cuerpo JSON de la petición.
- **Salida:** los **bytes crudos** de la respuesta, sin parsear.
- **Errores:** dos tipos, y la distinction es el contrato:
  - **`*StatusError`** — el daemon **respondió** con un status distinto de 200.
    Lleva el status (`"502 Bad Gateway"`) y el cuerpo. El daemon está vivo y su
    respuesta, buena o mala, es la respuesta.
  - **Error de transporte** — el daemon **no respondió**: no está, el puerto
    está cerrado, venció el timeout. Viene envuelto con el prefijo `argosd:`.

### `New`: una URL vacía desactiva el cliente

```go
func New(baseURL string) *Client
```

Con una base URL vacía (o solo espacios) devuelve **`nil`**: el cliente queda
deshabilitado a propósito, no roto. `internal/mcp/tools` lo comprueba y las
tools que lo necesitan devuelven un error explícito ("argosd no está
configurado"), y `search` cae al CLI local.

Con una base URL real devuelve un cliente con `BaseURL` sin la barra final y un
`http.Client` con **timeout de 2 minutos**.

### Los cuatro métodos

| Método | Petición | Devuelve |
|---|---|---|
| `Search` | `POST /v1/search` con el cuerpo que le pase el llamador | Los bytes del JSON |
| `Load` | `POST /v1/models/load` con `{"model": "<modelo>"}` | Los bytes del JSON |
| `Unload` | `POST /v1/models/unload` con `{"model": "<modelo>"}` | Los bytes del JSON |
| `Status` | `GET /v1/status` | Los bytes del JSON |

`Load` y `Unload` comparten el helper privado `post`, que arma el body y la
petición. `Search` es aparte porque su cuerpo lo arma el llamador (el mapa de
`internal/mcp/tools`), no una clave y un valor.

- **Entrada de `Load`/`Unload`:** `embed`, `rerank`, `all` o el id de un modelo.
- **Errores:** los dos tipos de arriba, en los cuatro métodos. Un status distinto
  de 200 es un `*StatusError` **con el cuerpo completo** (recortado a 8 MiB).

## Cómo lo consume otro módulo

```go
// Firma exacta.
func New(baseURL string) *Client
func (c *Client) Search(ctx context.Context, body any) ([]byte, error)
func (c *Client) Load(ctx context.Context, model string) ([]byte, error)
func (c *Client) Unload(ctx context.Context, model string) ([]byte, error)
func (c *Client) Status(ctx context.Context) ([]byte, error)

type Client struct {
    BaseURL string
    HTTP    *http.Client
}

type StatusError struct {
    Status string
    Body   string
}
```

- **Qué recibe:** un `context.Context` y, según el método, un id de modelo o un
  cuerpo `any` (se serializa con `json.Marshal`).
- **Qué devuelve:** los bytes de la respuesta, o un error. **Nunca devuelve
  ambos**: si hay error, los bytes son `nil`.
- **Errores posibles:**
  - `*StatusError` — el daemon respondió con un status distinto de 200.
  - Error de transporte, con el prefijo `argosd:` — no hubo respuesta.
  - Error de serialización o de construcción de la petición (base URL inválida).
- **Estado propio:** ninguno. `BaseURL` y `HTTP` son exported, así que un
  llamador puede cambiar el timeout o apuntar a otro host.

### Cómo lo distingue el llamador

```go
raw, err := client.Search(ctx, body)
if err == nil {
    return raw, nil
}
var statusErr *daemon.StatusError
if errors.As(err, &statusErr) {
    // El daemon respondió: su error es la respuesta. No hay fallback.
}
```

El `errors.As` es la única forma de separarlos, y por eso el tipo es exported y
el error de transporte **no** es un `*StatusError`.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `client.go` | 102 | Cliente HTTP de `argosd`: arma las cuatro peticiones, decide qué es un error del daemon y qué es un error de transporte | `Client`, `StatusError`, `New`, `Search`, `Load`, `Unload`, `Status` | — (solo biblioteca estándar) |

### Bloques de `client.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `StatusError` y su `Error()` | 21–29 | El tipo de error del daemon: status + cuerpo, y el texto que lo formatea (`argosd: <status>: <cuerpo>`) |
| `New` | 32–40 | El cliente: URL base normalizada, `http.Client` con timeout de 2 minutos, y el `nil` que desactiva todo |
| `Search` | 43–54 | `POST /v1/search` con el cuerpo del llamador |
| `Load` / `Unload` | 57–64 | `POST /v1/models/load` y `/unload` con `{"model": ...}` |
| `post` | 66–77 | El helper que arma body, petición y cabeceras para los dos anteriores |
| `Status` | 80–86 | `GET /v1/status` |
| `do` | 88–101 | La petición común: ejecuta, lee el cuerpo (tope de 8 MiB) y **convierte un status distinto de 200 en `*StatusError`** |

## Decisiones

### El daemon devuelve los bytes crudos, no un struct

- **Por qué:** el JSON de `argosd` es su contrato con el cliente (y con
  `argosctl`). Parsearlo en el cliente duplicaría ese contrato y agregaría una
  segunda versión que puede divergir.
- **Alternativa descartada:** definir una struct de respuesta en el cliente y
  deserializar.
- **Costo:** el llamador que quiera los campos los tiene que parsear, y un JSON
  inválido del daemon se ve tarde.

### Un status distinto de 200 es un `*StatusError`, no un error genérico

- **Por qué:** el daemon **respondió**. Su respuesta —buena o mala— es la
  respuesta, y con ella viene el motivo real (`la colección no existe`, `el
  modelo no entra en RAM`). Un error genérico tiraría ese motivo.
- **Alternativa descartada:** `fmt.Errorf("argosd: %s", resp.Status)` sin el
  cuerpo, o un solo error para todo.
- **Costo:** el llamador tiene que conocer el tipo para decidir si hay fallback
  o no. Es lo correcto: el fallback solo tiene sentido cuando no hubo respuesta.

### El error de transporte lleva el prefijo `argosd:`

- **Por qué:** un `connection refused` crudo no dice de qué servicio viene. El
  prefijo lo hace identificable en un log que mezcla varios clientes HTTP.
- **Alternativa descartada:** devolver el error de `net/http` tal cual.
- **Costo:** el mensaje tiene que parsearse si se quiere el error original; el
  `errors.Is`/`errors.As` sobre la cadena underlying sigue funcionando porque
  se envuelve con `%w`.

### La base URL vacía devuelve `nil` en lugar de un cliente inerte

- **Por qué:** "sin daemon" es una configuración válida (`--argosd=""`), no un
  error de arranque. Un `nil` obliga al llamador a decidir qué hacer y no deja
  un cliente que falla en cada llamada.
- **Alternativa descartada:** un cliente que devuelve un error fijo en cada
  llamada.
- **Costo:** cualquier llamador que olvide comprobar el `nil` entra en panic. La
  asimetría con el gestor de jobs (que sí hace panic, porque su campo en Deps
  no se comprueba) está anotada en `internal/mcp/tools/bugs.md` (BUG-03).

### El timeout del cliente son 2 minutos

- **Por qué:** una carga de modelo puede tardar (~15 s medidos) y una búsqueda
  con rerank, más. 2 minutos es holgado para el caso normal y evita el
  "model unavailable" que devuelve el servicio cuando agota la RAM.
- **Alternativa descartada:** sin timeout (un daemon colgado cuelga el server) o
  un timeout corto (corta búsquedas legítimas).
- **Costo:** una búsqueda que tarde más de 2 minutos se corta con un error de
  transporte, que en `search` **es** el caso que habilita el fallback al CLI.

## Instalación y actualización

No hay instalación propia: el paquete va dentro del binario `argos-mcp`. El
cliente se arma en `cmd/argos-mcp/main.go` con `daemon.New(*argosd)`, y la URL
sale del flag `--argosd` (default `http://127.0.0.1:7712`).

Para probarlo en local: levantá `argosd` y apuntá el flag; sin daemon, usá
`--argosd=""` y las tools que lo necesitan responden con error.
