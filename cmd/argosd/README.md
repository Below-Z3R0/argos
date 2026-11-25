# cmd/argosd — el servicio de búsqueda

> 174 líneas en un solo archivo (`main.go`). Es el proceso de larga vida de
> Argos: mantiene los modelos cargados y sirve búsquedas por HTTP.

## Qué es y por qué existe

`argosd` es el daemon: se queda corriendo con el modelo de embedding (y
opcionalmente el reranker) **cargados en memoria**, y responde búsquedas por
HTTP. Existe por una razón concreta: el CLI (`cmd/argosctl`) carga el modelo
en cada comando —del orden de los segundos—, mientras que el servicio lo carga
una vez y después responde en milisegundos.

La frontera es deliberada:

- El **CLI** es la fuente de verdad de validación, configuración y formatos de
  salida.
- El **servicio** es la fuente de verdad de los modelos residentes.
- Este binario solo arma el motor (`internal/service`) y le pone un servidor
  HTTP encima (`internal/api`).

El daemon carga el catálogo con `registry.LoadEffective()`, o sea el embebido con el overlay del
usuario aplicado: el servicio y el CLI tienen que ver el mismo catálogo, o indexás con uno y
servís búsquedas con otro.

## Qué NO hace

- **No indexa.** `argosctl index` escribe en Qdrant; el servicio solo lee.
- **No administra bases.** Crear o borrar una base es del CLI.
- **No instala modelos.** El daemon carga lo que ya está instalado en disco.
- **No es la capa MCP.** `cmd/argos-mcp` habla con este servicio por HTTP.
- **No sale a internet.** No descarga nada: el runtime de ONNX y los modelos
  tienen que estar ya en el host.

## Features

### Modelo cargado al arrancar

El flag `--preload` decide qué se carga antes de escuchar:

| Valor | Qué carga |
|---|---|
| `none` (default) | nada: el modelo se carga en la primera búsqueda |
| `embed` | el embedder por defecto |
| `rerank` | el reranker por defecto |
| `all` | los dos |
| un id del catálogo | ese modelo concreto (`engine.LoadModel`) |

La carga se hace con `context.Background()` (sin deadline: cargar puede tardar
minutos) y, si falla, el daemon **arranca igual** y lo avisa por log. El
arranque no se aborta por un modelo que no entra en la RAM.

- **Entrada:** `--preload`.
- **Salida:** una línea de log con los milisegundos de la carga.
- **Errores:** los de la carga (modelo no instalado, RAM insuficiente) salen
  en el log, no cortan el proceso.

### API HTTP

Las rutas las define `internal/api`; este binario solo le pasa el motor:

| Ruta | Método | Qué hace |
|---|---|---|
| `/v1/search` | POST | busca en una base o en todas |
| `/v1/status` | GET | colección, modelo y modelos residentes |
| `/v1/models/load` | POST | carga un modelo |
| `/v1/models/unload` | POST | descarga un modelo |
| `/metrics` | GET | métricas en texto Prometheus |
| `/readyz` | GET | 200 si el motor puede consultar, 503 si no |
| `/healthz` | GET | constante `ok` |

- **Entrada:** JSON en `/v1/search` y en `/v1/models/*`.
- **Salida:** JSON en las rutas de búsqueda y estado; texto plano en
  `/metrics`.
- **Errores:** el mapeo está en `internal/api` (400 pedido inválido, 502 store
  caído, 503 modelo no disponible, 504 timeout, 500 el resto).

### Apagado limpio

`SIGINT` y `SIGTERM` cortan el contexto; el servidor HTTP cierra con un
timeout de 30 s y después se cierran el motor y el store.

### Timeouts

| Timeout | Valor | Por qué |
|---|---|---|
| `ReadHeaderTimeout` | 10 s | Cabeceras lentas no ocupan el servidor |
| `ReadTimeout` | 30 s | La lectura del pedido |
| `WriteTimeout` | 10 min | Cargar un modelo puede tardar 5 min y una búsqueda 2 |
| `IdleTimeout` | 2 min | Conexiones ociosas |

## Cómo lo consume otro módulo

Nadie lo importa: es la entrada. El servicio se levanta desde la terminal, así
que en vez de la firma de una API esta sección dice de qué depende y con qué
flags se corre.

### Depende de

| Dependencia | Para qué |
|---|---|
| `internal/config` | `config.FilePath` y `config.Load`: el home, Qdrant y los recursos |
| `internal/registry` | `registry.LoadEffective`: el catálogo de modelos (el embebido con el overlay del usuario) |
| `internal/models` | `models.New`: dónde están los modelos instalados |
| `internal/embed` | `embed.NewORT` y `embed.DiscoverRuntime`: el embedder y la biblioteca de ONNX |
| `internal/rerank` | `rerank.New`: el reranker |
| `internal/service` | `service.New` y `service.Factories`: el motor y las fábricas de embedder/reranker |
| `internal/api` | `api.New(engine).Handler()`: el servidor HTTP |
| `internal/store/qdrant` | `qstore.NewWithREST`: el acceso a Qdrant |
| `internal/runtime` | `runtime.String`: la versión en el log de arranque |

### Con qué flags se corre

```bash
argosd [--addr host:puerto] [--preload none|embed|rerank|all|<modelo>]
```

| Flag | Default | Qué hace |
|---|---|---|
| `--addr` | `127.0.0.1:7712` | Dirección de escucha |
| `--preload` | `none` | Qué modelo cargar al arrancar |

El parseo de los flags es propio (`flagValue`): acepta `--flag valor` y
`--help`, y no acepta `--flag=valor`.

```bash
# servicio en el puerto por defecto, con el embedder ya cargado
argosd --preload embed

# en un contenedor, escuchando en todas las interfaces
argosd --addr 0.0.0.0:7712 --preload all
```

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `main.go` | 174 | Arranca el daemon: carga config y catálogo, abre Qdrant, arma las fábricas de embedder/reranker, precarga si se pide y sirve la API HTTP hasta que llegue una señal | El binario `argosd`; nada importable (`package main`) | `internal/api`, `internal/config`, `internal/embed`, `internal/models`, `internal/registry`, `internal/rerank`, `internal/runtime`, `internal/service`, `internal/store/qdrant` |

## Decisiones

### El daemon no aborta si la precarga falla

- **Por qué:** un modelo que no entra en la RAM es un problema de
  configuración, no del servicio: el daemon todavía puede atender consultas
  con lo que ya tiene cargado, y el log dice qué pasó.
- **Alternativa descartada:** `log.Fatalf` en la precarga.
- **Costo:** el proceso queda vivo con un modelo que el operador no pidió; el
  error se ve en el log y en `/v1/status`, no en el arranque.

### Las fábricas se construyen en el binario, no en el motor

- **Por qué:** `internal/service` define las interfaces `Embedder` y
  `Reranker` para no depender de ONNX. Quien arma el motor es el binario, que
  sí conoce `internal/embed` y `internal/rerank`.
- **Alternativa descartada:** que el motor construyera los adaptadores.
- **Costo:** el mismo cableado existe en `cmd/argosctl` (el camino local de
  `search`). Las dos copias pueden divergir.

### `WriteTimeout` de 10 minutos

- **Por qué:** la carga de un modelo puede tardar 5 minutos y una búsqueda 2;
  un timeout corto cortaría la carga por la mitad y dejaría la sesión
  incompleta.
- **Alternativa descartada:** el default de `net/http` (sin timeout).
- **Costo:** una conexión abierta puede quedar colgada hasta 10 minutos
  consumiendo un slot del servidor.

### El runtime embebido le gana al del sistema

- **Por qué:** `embed.DiscoverRuntime` prefiere la copia que está bajo
  `<home>/runtime`, porque el paquete del sistema puede ser más viejo que la
  API que pide el binding de Go.
- **Alternativa descartada:** usar siempre `/usr/lib/libonnxruntime.so`.
- **Costo:** el daemon tiene que encontrar esa copia en el host; si no está,
  cae al del sistema y puede fallar al inicializar.
