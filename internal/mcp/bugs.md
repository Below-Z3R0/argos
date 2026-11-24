# Bugs y refactors — `internal/mcp`

Auditoría del módulo sobre el stack vivo (`argosd` + `argos-mcp` + `argosctl`),
verificada en la rama `mod/mcp`. Cada bug lleva severidad, ubicación, qué se
rompe, por qué importa y cómo se reproduce.

Severidades:

- **HIGH** — el síntoma engaña al usuario/agent sobre la causa real, o pierde
  trabajo.
- **MEDIUM** — la tool hace algo distinto de lo que promete, o el resultado no
  es consumible por el cliente.
- **LOW** — limitación con impacto acotado o coste conocido y aceptado.

## BUG-01 — `search` descarta el error del daemon y cae al CLI local

- **Severidad:** HIGH
- **Ubicación:** `internal/mcp/tools/tools.go:38-54`
- **Tipo:** pérdida de diagnóstico / degradación silenciosa de rendimiento
- **Estado:** ✅ **arreglado** — `fix(mcp): search propaga el error de argosd
  en vez de caer al CLI local` (rama `mod/mcp-bug01`). El diagnóstico original
  quedó en `9ab7f0b`.

### Qué se rompe

`search` llama primero a `argosd` (`POST /v1/search`). Si la llamada devuelve
error —cualquiera, incluido un 502— el código entra en el `if err == nil`
falso y **no propaga el error**: sigue por el camino del CLI local
(`argosctl search --json --local`). El error original del daemon se pierde
completo.

Consecuencias:

1. **El mensaje al cliente es del camino equivocado.** El agente recibe
   "argosctl: model unavailable: RAM insuficiente ... hay 962 MB" cuando la
   causa real era "la colección no existe". El agente diagnostica RAM, pide
   más memoria, y nunca descubre que falta el índice.
2. **El fallback es carísimo.** `argosctl search --local` carga una *segunda*
   copia del modelo de embeddings (~1,66 GB) en un proceso nuevo y tarda
   ~15 s por llamada. Un daemon caído se convierte en un_search lento en vez
   de un error rápido y accionable.
3. **El fallo es indistinguible del éxito.** El cliente no puede saber si el
   resultado vino del daemon (rápido, modelo ya resident) o del CLI (lento,
   modelo recargado).

### Cadena medida

```
daemon → HTTP 502 "store unavailable: Collection `argos_knowledge` doesn't exist!"
MCP    → "argosctl: model unavailable: RAM insuficiente ... hay 962 MB"
```

### Por qué importa

Es el peor caso de la lista: **el sistema miente sobre la causa**. Un agente
autónomo que recibe "RAM insuficiente" va a pedir memoria, cuando el arreglo
es indexar. Además convierte un error determinista (colección ausente) en un
trabajo de minutos por llamada.

### Cómo se verifica

1. Con `argosd` vivo pero sin la colección `argos_knowledge` creada:
   `POST /v1/search` → 502 con `Collection ... doesn't exist!`.
2. Invocar la tool `search` por MCP: la respuesta NO contiene el texto de
   Qdrant, sino el del CLI.
3. Con `argosd` apagado: mismo comportamiento — el error de conexión
   (`connection refused`) también se descarta.

### Arreglo propuesto

Propagar el error del daemon cuando la causa es terminal (4xx/5xx de
`argosd`, error de conexión) y reservar el fallback al CLI para el caso
explícito en que el usuario pidió `mode: "local"`. Si se quiere mantener el
fallback automático, la respuesta debe incluir **ambos**: el error del daemon
y el resultado del CLI, y el log del servidor debe registrar el 502.

### Arreglo aplicado

El cliente de `argosd` ahora **distingue las dos causas** que antes se
mezclaban en el mismo `fmt.Errorf`:

- `daemon.StatusError{Status, Body}` — el daemon **respondió** con un status
  distinto de 200. Es su respuesta, y es la respuesta de la tool.
- Error de transporte — el daemon **no respondió**. El fallback al CLI sigue
  siendo legítimo: es el único camino que queda.

En `tools.go`, `search` hace `errors.As(err, &statusErr)`:

- **Con `StatusError`:** `d.fail(fmt.Errorf("search: %w", err))`. El cliente
  recibe el status y el cuerpo del daemon ("502 Bad Gateway: Collection
  `argos_knowledge` doesn't exist!") y **no** se corre `argosctl`: no se paga
  la carga de 1,66 GB y no se cambia la causa por otra.
- **Sin `StatusError` (transporte):** se loguea el motivo y la búsqueda sigue
  por el CLI local, como antes.

La métrica `argos_mcp_search_total` distingue los dos caminos por `source`:
`source="daemon"` y `source="cli"`. La señal va al log y a la métrica, **no**
al texto del resultado: la tool promete JSON con `path/heading/text/score` y
prefijar un aviso rompe a los clientes que parsean.

### Cómo se verifica

1. `TestSearchPropagatesDaemonErrorWhenDaemonAnswers` (`tools_test.go`): un
   daemon que responde 502 → la tool devuelve error con el texto del daemon y
   `recordingArgosctl` **no** registra ninguna llamada.
2. `TestSearchFallsBackToCLIWhenDaemonIsUnreachable` (`tools_test.go`): un
   daemon con el puerto cerrado → la tool cae al CLI y la llamada funciona.
3. `TestNonOKStatusIsAStatusError` y
   `TestTransportErrorIsNotAStatusError` (`daemon/client_test.go`): la
   distinción del cliente es explícita en los dos sentidos.

---

## BUG-02 — `models_install` descarga ~600 MB dentro de la llamada

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/tools/tools.go:178-185`
- **Tipo:** operación larga en un canal síncrono

### Qué se rompe

`models_install` ejecuta `argosctl models install --yes <id>` de forma
síncrona dentro del handler. La descarga son ~600 MB (modelo de embeddings +
reranker). El cliente MCP espera con un timeout por defecto de 60 s, así que:

1. La llamada MCP **expira** antes de que termine la descarga.
2. La descarga **sigue viva** en el servidor (el proceso hijo no se cancela),
   consumiendo disco y ancho de banda sin que el agente pueda observarla.
3. El agente ve un error de timeout y no sabe si la instalación siguió o no;
   reintentar puede descargar dos veces.

`index` y `eval` ya son jobs en segundo plano (`job_id` + `job_status`).
`models_install` es la excepción: hace lo mismo tipo de trabajo pesado de forma
bloqueante.

### Por qué importa

El patrón asíncrono ya existe en el módulo y no se usa acá. La consecuencia
operativa es doble: timeout del cliente y descarga huérfana. Además el
`--timeout` de `argos-mcp` (60 s) mata el proceso del CLI a mitad de
descarga si el runner lo aplica.

### Cómo se verifica

1. Invocar `models_install` con un id válido y medir la duración: minutos.
2. Con el timeout por defecto, la respuesta MCP es un error de timeout.
3. `ps` / `du -sh` sobre la caché de modelos muestra la descarga continuando
   después del error.

### Arreglo propuesto

Convertirla en job (como `index`/`eval`), o al menos streaming del progreso
con un `job_id` y descarga en segundo plano. Si se mantiene síncrona, el
timeout por defecto de esta tool tiene que ser mucho mayor que 60 s.

---

## BUG-03 — stdout y stderr mezclados rompen el JSON de la tool

- **Severidad:** MEDIUM
- **Ubicación:** la mezcla ocurre en los que concatenan los dos streams:
  `internal/mcp/tools/tools.go:474-480` (`Deps.run`) y
  `internal/mcp/jobs/jobs.go:78-84`. El runner **sí** los mantiene separados
  (`runner/runner.go:62-66`): el bug no es del runner, es de quien los junta.
  La decisión está documentada en `README.md` ("La salida de un comando sale
  por stdout y stderr mezcladas").
- **Tipo:** contrato de salida roto

### Qué se rompe

`Deps.run` concatena la salida de **stdout** y **stderr** en un solo string.
`argosctl` escribe el resultado en stdout y los avisos (progreso de indexado,
advertencias de modelo, mensajes de "colección vacía") en stderr. Las tools
que devuelven la salida cruda del CLI (`db_list`, `db_info`, `config_get`,
`snapshot_list`, `doctor`, `paths`, `models_catalog`) **dejan de ser JSON
válido** en cuanto el CLI emite un aviso:

```
{...json...}
aviso del CLI en stderr
```

El cliente MCP recibe texto que no parsea, o parsea y descarta campos.

### Por qué importa

El servidor MCP promete salida estructurada. Un cliente que hace
`json.Unmarshal` sobre el resultado de una tool falla, y el agente interpreta
el error como "la tool está rota" en vez de "el CLI escribió un aviso". El
README ya declara este coste como decisión consciente ("unificarlos evita que
el agente pierda el contexto"), pero el resultado es que **el JSON se pierde**
— el contexto no se pierde, la estructura sí.

### Cómo se verifica

1. Ejecutar una tool que devuelva JSON y que provoque un aviso en stderr
   (por ejemplo una búsqueda con la colección vacía, o `doctor` con
   advertencias).
2. El contenido de la tool no parsea con `json.Unmarshal`.
3. Con `argosctl` aislado: `argosctl db list 2>err.txt` → `err.txt` no vacío
   y `stdout` sí parseable; el runner no puede distinguirlos.

### Arreglo propuesto

Devolver **stdout y stderr por separado** en el resultado de la tool (dos
campos, o el stderr en el `content` de texto y el stdout en el bloque
estructurado). Alternativa mínima: parsear stdout como JSON y adjuntar
stderr como campo `warnings`, sin concatenar.

---

## BUG-04 — El estado de los jobs vive solo en memoria

- **Severidad:** LOW
- **Ubicación:** `internal/mcp/jobs/jobs.go`
- **Tipo:** estado efímero

### Qué se rompe

`jobs.Manager` guarda los jobs en un mapa en memoria del proceso
`argos-mcp`. Un reinicio del servidor MCP (deploy, OOM, crash) **borra todos
los jobs y su salida**: un `index` de largo tiempo en curso se pierde sin
dejar rastro, y el `job_id` que tenía el cliente devuelve "not found".

Además, el `README` documenta que un job puede quedar colgado
indefinidamente (el runner de jobs no tiene timeout), así que tampoco hay
reconciliación posterior: el estado se pierde sin que nada lo detecte.

### Por qué importa

Es LOW y es una decisión consciente ("no hace falta persistir el historial
de jobs de una sesión"), pero tiene un punto ciego: el cliente no puede
distinguir **"job terminado"** de **"job perdido porque el servidor se
reinició"**. Un agente que retoma después de un reinicio queda esperando un
`job_id` que jamás va a resolver.

### Cómo se verifica

1. Arrancar un `index` largo, anotar el `job_id`.
2. Matar y reiniciar `argos-mcp`.
3. `job_status <id>` → "not found"; `job_list` → vacío.

### Arreglo propuesto

Al menos un marcador de generación: `job_status` debería poder responder
"el servidor se reinició, este job no existe" en vez de "not found"
indistinguible de un id inventado. Persistir el historial en disco solo se
justifica si hay usuarios que consulten jobs antiguos.

---

## Descartado: `models_load` no es un bug

Se evaluó y se **descartó** como falso positivo:

- Carga en **14,66 s** la primera vez.
- Consume **1,66 GB** de memoria anónima.
- La **segunda** llamada tarda **0,00 s** porque el modelo ya quedó en el mapa
  de modelos residentes de `argosd`.

Es el comportamiento esperado: `argosd` es el dueño de la memoria del modelo
y el cacheo es el punto del diseño. Se documenta acá para que no se vuelva a
reportar como bug.

---

## Limitaciones documentadas (no son bugs)

- **El fallback de `search` al CLI local existe por diseño** (README, sección
  "argosd primero en search"), pero **solo cuando `argosd` no responde**
  (error de transporte). Cuando el daemon **responde con un error**, su error
  es la respuesta y se propaga (BUG-01, arreglado).
- **Los jobs no tienen timeout.** Decisión documentada: indexar puede llevar
  horas. El riesgo asociado (job colgado) es de BUG-04.
- **`Runner` es un tipo concreto**, no una interfaz. Los tests usan un
  binario falso (script) en vez de un doble. Limitación de testeabilidad
  conocida, no un defecto de producción.

## Resumen

| # | Bug | Ubicación | Severidad | Estado |
|---|---|---|---|---|
| 01 | `search` descarta el error del daemon y cae al CLI local | `tools/tools.go:38-54` | HIGH | ✅ arreglado (`mod/mcp-bug01`) |
| 02 | `models_install` descarga ~600 MB dentro de la llamada | `tools/tools.go:178-185` | MEDIUM | abierto |
| 03 | stdout+stderr mezclados rompen el JSON de la tool | `tools/tools.go:474-480`, `jobs/jobs.go:78-84` | MEDIUM | abierto |
| 04 | El estado de los jobs vive solo en memoria | `jobs/jobs.go` | LOW | abierto |

BUG-01 está cerrado. Los otros tres quedan pendientes de autorización
(regla 5 del `.hermes.md`: no se refactoriza ni se borra código que funciona
sin consultar).
