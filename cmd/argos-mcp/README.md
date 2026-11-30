# cmd/argos-mcp — el servidor MCP

> 120 líneas en un solo archivo (`main.go`). Es el que conecta a Argos con un
> agente: expone el CLI y el servicio como tools del Model Context Protocol.

## Qué es y por qué existe

`argos-mcp` es un servidor MCP (Streamable HTTP) que publica Argos como
**tools** para que un agente pueda buscar, indexar, administrar modelos y
correr evaluaciones sin inventar su propia integración.

Existe para no duplicar la lógica de negocio en un segundo binario: **toda
tool termina en el mismo código que usa el usuario en la terminal**
(`argosctl`) o en el servicio que ya tiene los modelos cargados (`argosd`).
Este binario solo arma el servidor y le pasa las dependencias.

La frontera es deliberada:

- El **CLI** (`argosctl`) es la fuente de verdad de validación, configuración y
  formatos de salida.
- El **servicio** (`argosd`) es la fuente de verdad de los modelos residentes.
- Este módulo solo agrega: contrato JSON, tools MCP, jobs en segundo plano y un
  interruptor de solo lectura.

## Qué NO hace

- **No implementa búsqueda, indexado ni evaluación.** Llama al CLI o al
  servicio y devuelve su salida.
- **No carga modelos.** Las tools de carga y descarga de modelos hablan con
  `argosd` por HTTP; el servicio es el dueño de la memoria del modelo.
- **No valida argumentos de negocio.** La tool de configuración solo restringe
  *qué claves* se pueden escribir; el valor lo valida el CLI.
- **No reintenta ni reordena.** Un error del CLI es un error del tool.
- **No es transaccional.** Una tool que escribe (install, create, rm, set)
  deja el estado como lo dejó el CLI.
- **No guarda los jobs en disco.** Viven en la memoria del proceso: si el
  servidor se reinicia, se pierden.

## Features

### Transporte Streamable HTTP

El handler de MCP cuelga de `/mcp` con la opción `JSONResponse`, así que el
agente se conecta por URL en vez de lanzar un proceso por stdio. Al lado
viven dos rutas propias:

| Ruta | Qué responde |
|---|---|
| `/mcp` | el protocolo MCP |
| `/healthz` | `ok` |
| `/metrics` | las métricas del registro, en texto Prometheus |

- **Entrada:** JSON-RPC de MCP sobre HTTP.
- **Salida:** JSON-RPC de MCP.
- **Errores:** los del protocolo los maneja el SDK; los de negocio son los del
  CLI o del servicio, y vuelven como error de tool.

### La superficie: 13 tools, o las 5 del perfil remoto

Las registra `internal/mcp/tools` (`tools.Register`) con un `Deps` que lleva el
runner, el gestor de jobs, el cliente de `argosd`, el registro de métricas, el
flag de solo lectura y las **familias** que el servidor publica.

El flag `--tools` mueve esa superficie:

| Valor | Tools | Para qué |
|---|---|---|
| `all` (defecto) | 13 | el agente local, con todo a mano |
| `search,status,jobs` | 5 | el acceso remoto: buscar, ver el estado y los jobs |

Cada tool publica el `tools/list` completo en cada request mientras el cliente
está conectado: 13 tools es la mitad de contexto que 24. El perfil remoto son
5.

#### La medición (por HTTP, con el binario)

`initialize` + `tools/list` contra el binario, en `127.0.0.1:7799`:

| Superficie | Tools | Bytes del `tools/list` | Tokens (≈) |
|---|---|---|---|
| antes (24 tools, sin anotaciones) | 24 | 8.227 | 2.057 |
| `-tools all` (hoy) | 13 | 7.738 | 1.934 |
| `-tools search,status,jobs` | 5 | 3.168 | 792 |

Los bytes bajan **489** contra la versión de antes, y las tools **11** menos.
El schema pesa un poco más por tool porque cada una declara sus anotaciones
(`title`, `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`):
eso es lo que permite que el cliente sepa qué tool es de escritura sin
preguntar. El perfil remoto es el que de verdad recorta: **-59%** de los bytes.

### 13 tools

| Tool | Qué hace |
|---|---|
| `search` | busca pasajes |
| `service_status` | estado de `argosd` |
| `job_status` · `job_list` · `job_cancel` | los jobs de indexado y eval |
| `db` | `action=list\|info\|create\|rm` |
| `config` | `action=get\|set` |
| `models` | `action=load\|unload\|install\|use\|catalog` |
| `snapshot` | `action=create\|list\|delete\|restore` |
| `index` · `eval` | indexar y evaluar (jobs) |
| `doctor` · `paths` | diagnóstico y rutas |

Las familias de `db`, `config`, `models` y `snapshot` están **colapsadas**: una
tool con un `action` en vez de cuatro o cinco tools con el mismo nombre de
familia. Lo que se pierde es el hint por tool (una tool con acciones de
lectura y de escritura se declara como escritura); lo que se gana es el
contexto que el agente no gasta en nombres y schemas repetidos.

### Dos runners, dos timeouts

El runner de las tools interactivas usa `--timeout` (60 s por defecto). Los
jobs de indexado y evaluación usan un runner aparte, sin ese timeout: son
largos por definición y no pueden heredar el corte que protege a las tools
rápidas.

- **Entrada:** `--timeout` y `--job-timeout`.
- **Salida:** el mismo formato de salida que el CLI.
- **Errores:** un timeout de tool es un error de tool con el mensaje del
  runner.

### Los tokens: `--token-file`

El servidor acepta un archivo de tokens, uno por línea:

```
# el token de escritura
secreto-de-escritura
# el token de solo lectura
secreto-de-lectura:ro
```

- **Entrada:** `Authorization: Bearer <token>`.
- **Salida:** sin token válido, la respuesta es **401** con
  `WWW-Authenticate: Bearer`.
- **Errores:** un archivo que no existe o que no tiene tokens deja al servidor
  sin arrancar: es un error de configuración, no un servidor abierto.
- **El `:ro`:** ese token puede buscar y leer, pero no escribe.
- **El rate limit:** un `index` o un `eval` por token a la vez; el segundo
  recibe **429**.
- **Sin `--token-file`** el servidor no pide credenciales: escucha en loopback.
- **Solo `/mcp` pide token.** `/healthz` y `/metrics` quedan abiertas: el
  liveness del contenedor y el scrape no llevan credenciales.

Cada request lleva un `X-Request-Id`: si el cliente no manda uno, el servidor
lo genera, lo devuelve en el header y lo loguea. Las tools lo loguean con el
nombre de la tool, para poder correlacionar.

### Solo lectura

`--read-only` bloquea las tools que escriben: las de base (alta y borrado), las
de modelo (instalación y elección del default), las de configuración, las de
snapshot (alta y borrado), y las de indexado y evaluación sin la marca de solo
ensayo. La lista exacta de nombres está en `internal/mcp/README.md`.

### Búsqueda: daemon primero, CLI local de respaldo

La tool `search` va por `argosd` (modelos residentes). Si el daemon **no
responde** —error de transporte—, cae al CLI local, que carga el modelo en el
proceso. Si el daemon **responde con un error**, ese error se propaga: el
fallback es solo para el daemon caído.

## Cómo lo consume otro módulo

Nadie lo importa: es la entrada. El servidor se levanta desde la terminal, así
que en vez de la firma de una API esta sección dice de qué depende y con qué
flags se corre.

### Depende de

| Dependencia | Para qué |
|---|---|
| `internal/mcp/tools` | `tools.Register` y `tools.Deps`: las 13 tools y las familias que publica |
| `internal/mcp/runner` | `runner.New`: invocar el binario de `argosctl` y capturar su salida |
| `internal/mcp/jobs` | `jobs.New`: los jobs en segundo plano (índice y eval) |
| `internal/mcp/daemon` | `daemon.New`: el cliente HTTP de `argosd` |
| `internal/runtime` | `runtime.New`: el registro de métricas |
| `go-sdk/mcp` | el servidor MCP y el handler de Streamable HTTP |

### Con qué flags se corre

```bash
argos-mcp [--addr host:puerto] [--argosctl /ruta/al/binario] \
          [--timeout 60s] [--job-timeout 0] [--read-only] [--tools all] \
          [--argosd http://127.0.0.1:7712] [--version]
```

| Flag | Default | Qué hace |
|---|---|---|
| `--addr` | `127.0.0.1:7711` | Dirección de escucha |
| `--argosctl` | (busca en el PATH) | Ruta al binario `argosctl` |
| `--timeout` | `60s` | Timeout por invocación del CLI |
| `--job-timeout` | `0` (sin límite) | Timeout por job de index o eval |
| `--read-only` | `false` | Deshabilita las tools que escriben |
| `--tools` | `all` | Superficie de tools: `all` o una lista de familias (`search,status,jobs`) |
| `--argosd` | `http://127.0.0.1:7712` | URL de `argosd` para las búsquedas; vacío usa el CLI |
| `--version` | — | Muestra la versión y sale |

El binario de `argosctl` se resuelve en este orden: el flag `--argosctl`, el
`PATH`, y por último `~/Documents/Github/argos/argosctl`. Si no aparece en
ninguno, el servidor no arranca.

```bash
# el caso normal: CLI y daemon en el host
argos-mcp --argosctl ./argosctl --argosd http://127.0.0.1:7712

# solo lectura, para un agente que no debe tocar nada
argos-mcp --read-only
```

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `main.go` | 138 | Arranca el servidor MCP: resuelve el binario del CLI, arma los dos runners, el gestor de jobs y el cliente del daemon, publica las familias que pide `--tools` y sirve `/mcp`, `/healthz` y `/metrics` hasta que llegue una señal | El binario `argos-mcp`; nada importable (`package main`) | `internal/mcp/tools`, `internal/mcp/runner`, `internal/mcp/jobs`, `internal/mcp/daemon`, `internal/runtime` |
| `auth.go` | 95 | El archivo de tokens, el middleware que responde 401 y el que pone el `X-Request-Id` en cada request | `loadTokens`, `authMiddleware`, `requestIDMiddleware` | `internal/mcp/tools` |

## Decisiones

### El agente se conecta por URL, no por stdio

- **Por qué:** un servidor MCP por Streamable HTTP permite que el agente se
  conecte a un servicio ya vivo, con sus jobs y sus métricas, sin relanzar un
  proceso por sesión.
- **Alternativa descartada:** el transporte por stdio, que obliga a que el
  cliente lance el binario y muere con él.
- **Costo:** el servidor escucha en un puerto y hay que protegerlo; por
  eso `--read-only` existe.

### El token se compara en tiempo constante

- **Por qué:** un token válido que se parece a otro no puede medir cuánto
  tardó la comparación: si el servidor salta al primer token que coincide, el
  tiempo de respuesta dice cuál es.
- **Alternativa descartada:** comparar con `==` y salir en el primer match.
- **Costo:** se comparan todos los tokens de la lista, siempre.

### Dos runners con timeouts distintos

- **Por qué:** un indexado puede tardar minutos; heredar el timeout de 60 s de
  las tools interactivas cortaría el trabajo a la mitad y dejaría la base a
  medias.
- **Alternativa descartada:** un solo runner con el timeout más grande, o
  ningun timeout.
- **Costo:** dos objetos `runner.Runner` vivos, y un job que se cuelga no tiene
  límite si `--job-timeout` queda en 0 (el default).

### El fallback al CLI local es solo para el daemon caído

- **Por qué:** si el daemon **respondió**, su respuesta —buena o mala— es la
  respuesta: un error del daemon puede ser "la colección no existe", y caer al
  CLI lo camufla como un problema de RAM (el CLI carga otra copia del modelo).
- **Alternativa descartada:** caer al CLI ante cualquier error del daemon.
- **Costo:** cuando el daemon está caído, cada búsqueda paga una carga de
  modelo en el proceso.

### Las tools se registran en bloque, con un `Deps`

- **Por qué:** un solo struct de dependencias deja explícito qué necesita cada
  tool y permite activar el modo de solo lectura sin cambiar el registro.
- **Alternativa descartada:** registrar cada tool por separado con sus propias
  dependencias.
- **Costo:** `Deps` crece con cada pieza nueva y todas las tools lo reciben.
