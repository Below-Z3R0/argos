# Bugs y refactors — `internal/mcp/tools`

Inventario **de este paquete**. Los bugs del árbol MCP (los que abarcan varios
paquetes) están en `internal/mcp/bugs.md`; acá solo van los que son de `tools` o
que solo se ven desde acá.

Severidades: **HIGH** = resultado incorrecto o pérdida de work · **MEDIUM** =
comportamiento engañoso o crash · **LOW** = observabilidad o ergonomia.

Los hallazgos de acá se verificaron con sondas (`zz_probe*_test.go`) escritas
para el caso, corridas y **borradas** después: el repositorio no guarda las sondas.

---

## BUG-01 — `search` pierde `path_prefix` en el camino del daemon — CERRADO

- **Estado:** ✅ **arreglado** — la API acepta `path_prefix` y lo traduce a
  `filter["dirs"]`; el MCP lo manda en el body del daemon. Commit `<HASH_BUG01>`,
  rama `mod/mcp-p3-bug01`. Tests: `TestSearchOverTheDaemonCarriesThePathPrefix`
  (invierte el test que documentaba el bug) y los tres de `internal/api`.
- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/tools/tools.go:45-51` (cuerpo de la petición) y
  `internal/mcp/tools/tools.go:95-97` (el flag que sí se arma para el CLI)
- **Tipo:** pérdida silenciosa de un parámetro del contrato

### Qué se rompe

`SearchInput` declara `path_prefix` y el schema lo publica al cliente, pero la
petición que este paquete manda a `argosd` **no lo incluye**: el mapa del cuerpo
tiene `query`, `db`, `k`, `model`, `exclude_dbs`, `max_per_file`, `min_score`,
`rerank`, `mode`, `rerank_depth` y `filter`. `path_prefix` no está.

El flag `--path-prefix` solo se arma en la rama del CLI (línea 95), que es la que
se usa cuando `argosd` **no** responde. Con el daemon vivo —el caso normal— el
parámetro no viaja y el filtro por carpeta **no se aplica**.

Y no es un detalle del transporte: el daemon tampoco lo soporta. El tipo que
`argosd` deserializa (`internal/service.SearchRequest`) no tiene campo
`PathPrefix`, así que aunque se mandara, el servicio lo ignoraría.

### Cómo se reproduce

Sonda sobre el camino del daemon, con un `argosd` falso que registra el body:

```
daemon body: {"db":"","exclude_dbs":null,"filter":null,"k":0,"max_per_file":0,
 "min_score":0,"mode":"","model":"","query":"hola","rerank":"","rerank_depth":0}
cli calls: 0
```

`path_prefix` no está en el body y el CLI no se llamó. La tool devolvió
resultados sin error.

### Por qué importa

El agente pide "buscá en `work`" y recibe resultados de todo el corpus, **sin
error y sin aviso**: el resultado parece correcto y el filtro no se aplicó. Un
agente que construye su contexto sobre esa respuesta cree que leyó una carpeta
cuando leyó el vault entero.

Además el comportamiento **depende del camino**: con el daemon caído el filtro
funciona (va por el CLI), con el daemon vivo no. La misma tool, dos
comportamientos, según la suerte.

### Fix aplicado

1. `internal/api` decodifica `path_prefix` junto al contrato del servicio y lo
   escribe en `filter["dirs"]` (recortado de `/`), igual que `cmd/argosctl`.
2. `internal/mcp/tools` incluye `path_prefix` en el body que manda a `argosd`; la
   rama del CLI ya lo pasaba como `--path-prefix`.
3. El campo se sigue publicando en el schema porque ahora los dos caminos lo
   aplican.

---

## BUG-02 — El contador de error sube **dos veces** por llamada fallida

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/tools/tools.go:476-479` (`Deps.run`) y
  `internal/mcp/tools/tools.go:520-523` (`Deps.fail`)
- **Tipo:** métrica que miente

### Qué se rompe

`Deps.run` cuenta el error y **después** arma el resultado con `d.fail`, que
vuelve a contar el error:

```go
res, err := d.Runner.Run(ctx, args...)
if err != nil {
    d.failCount()          // cuenta 1
    return d.fail(err)     // fail() llama a failCount() otra vez → cuenta 2
}
```

El doble conteo ocurre solo en el camino **`err != nil`** del runner (binario
inexistente, exec falló). El camino `res.ExitCode != 0` cuenta una sola vez,
porque arma el resultado a mano y no pasa por `fail`.

### Cómo se reproduce

Sonda con un `argosctl` inexistente, una sola llamada a `doctor`:

```
metric line: argos_mcp_calls_total{outcome="error"} 2
```

Una llamada, dos en el contador.

### Por qué importa

`argos_mcp_calls_total` es la métrica que dice cuánto tráfico MCP hay y cuánto
falla. Con el doble conteo, **el ratio de error se duplica justo en el caso que
más se mira** (el runner falló, o sea el servidor está mal configurado) y una
alarma por umbral de error se dispara sin causa. El mismo número de
`outcome="error"` no se puede comparar con el de `outcome="ok"`.

### Fix aplicado — cerrado en la fase F5 (mcp-v2)

El conteo vive **en un solo lugar**: el wrapper que registra cada tool
(`addTool`, en `serve.go`). `Deps.run` y `Deps.fail` ya no cuentan nada: el
wrapper mira el resultado y cuenta una vez, con las labels `tool` y `status`.

El invariante quedó como "una llamada = un incremento", y el test que afirmaba
el doble conteo se invirtió y se renombró (`TestAFailedCallCountsOneError`).

---

## BUG-04 — La cancelación MCP llega al job, pero por el contexto de la llamada

- **Severidad:** LOW (observabilidad de una verificación)
- **Ubicación:** `internal/mcp/tools/progress.go` (`waitForJob`) y
  `internal/mcp/tools/progress_test.go`
- **Tipo:** lo que se pudo verificar y lo que no

### Qué se verifica

- **El progreso funciona:** con `progressToken` en el `_meta`, el cliente
  recibe `notifications/progress` mientras el job corre.
- **La cancelación para el job funciona:** el handler espera el job mirando el
  contexto de la llamada. Cuando ese contexto se cancela, la espera llama a
  `Jobs.Cancel` y el job muere antes de su timeout. El test
  `TestCancellingTheCallCancelsTheJob` lo prueba cerrando la sesión del
  cliente.

### Lo que no se pudo observar

El SDK manda `notifications/cancelled` cuando el cliente cancela el `ctx` de la
llamada (`mcp/transport.go`), y el lado del servidor lo traduce a una
cancelación del request (`internal/jsonrpc2`). En el transporte en memoria de
los tests esa notificación **no llegó al handler**: el `ctx` de la llamada
siguió vivo. Por eso el test usa el cierre de la sesión, que cancela el
contexto de la conexión, y no el `ctx` de la llamada.

### Por qué importa

No es un bug del servidor: el mapeo "el contexto de la llamada se cancela →
el job se cancela" está escrito y es el mismo para las dos caminos. Lo que
queda por verificar en un servidor real es que el `notifications/cancelled` del
SDK llegue al request. Eso necesita un cliente HTTP de verdad, no el
transporte en memoria.

### Fix propuesto

Una prueba de integración contra el servidor HTTP: un cliente cancela la
llamada y se verifica que el job muere. Queda anotado acá.

---

## BUG-03 — `Deps.Jobs == nil` hace **panic** y tumba el servidor MCP

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/tools/tools.go:236` (`job_status`), y las tools
  `job_list` (línea 248) y `job_cancel` (línea 256)

### Qué se rompe

`Deps.Jobs` es un `*jobs.Manager`. Si viene `nil`, la primera tool de jobs
desreferencia el puntero y **entra en panic dentro del handler MCP**. El SDK no
lo recupera: el proceso del servidor muere.

La sonda lo reprodujo:

```
panic: runtime error: invalid memory address or nil pointer dereference
[signal SIGSEGV: segmentation violation code=0x1 addr=0x0]
  jobs.(*Manager).GetWindow(0x0?, ...)
      internal/mcp/jobs/jobs.go:127
  tools.Register.func11(...)
      internal/mcp/tools/tools.go:236
```

### Cómo se reproduce

`tools.Register(srv, tools.Deps{Runner: r})` (sin `Jobs`) y llamar `job_status`.
En producción `cmd/argos-mcp` siempre arma `Jobs`, así que hoy no se dispara —
por eso es MEDIUM y no HIGH. Pero `Deps` es la API pública del paquete: cualquier
consumidor futuro que olvide un campo mata el servidor en la primera tool de
jobs.

### Por qué importa

Es el mismo patrón que el daemon ya resuelve bien: `Daemon == nil` se maneja con
un error explícito ("argosd no está configurado"). `Jobs` no tiene el mismo
tratamiento, y la asimetría es la que hace el crash.

### Fix propuesto

En las tres tools de jobs, devolver un error explícito si `d.Jobs == nil`, igual
que hace `service_status` con el daemon. Opcionalmente, `Register` puede
rechazar un `Deps` incompleto al arrancar, antes de registrar nada.

---

## Limitaciones documentadas (no son bugs)

- **`models_install` descarga ~600 MB dentro de la llamada.** Es el BUG-02 del
  árbol (`internal/mcp/bugs.md`): el trabajo pesado va por el canal síncrono.
  Acá solo se registra que la tool que lo dispara es esta.
- **La salida de stdout y stderr se mezclan.** Es el BUG-03 del árbol: el
  `Deps.run` de este paquete (líneas 486-491) concatena los dos streams y el
  JSON de la tool deja de parsear cuando el CLI escribe un aviso.
- **Los jobs no tienen timeout.** Decisión del árbol: indexar puede llevar horas.
- **`Runner` es un tipo concreto, no una interfaz.** Los tests usan un binario
  falso (script de shell) en lugar de un doble. Limitación de testeabilidad
  conocida.

---

## BUG-04 — Una tool colapsada no puede decir si su acción lee o escribe

- **Severidad:** MEDIUM
- **Ubicación:** `internal/mcp/tools/tools.go` (`addDB`, `addConfig`, `addModels`,
  `addSnapshot`)
- **Tipo:** pérdida de granularidad
- **Estado:** ✅ **aceptado** — `feat(mcp): la superficie se elige con --tools y
  el CRUD colapsado` (rama `mod/mcp-v2`).

### Qué se rompe

`db`, `config`, `models` y `snapshot` son una tool cada una con un `action`.
Las anotaciones MCP son **por tool**, no por acción: la tool colapsada se
declara como escritura (`readOnlyHint: false`) y, si alguna de sus acciones
borra, como destructiva.

El efecto: un cliente que auto-aprueba las lecturas tiene que pedir
confirmación también para `db` con `action=list`, que solo lee.

### Por qué se acepta

El precio de la granularidad es el contexto: 24 tools publicaban 7 KB de
schema en cada request mientras el cliente estaba conectado. 13 tools con
`action` es la mitad. El cliente ve las acciones en la descripción y en el
enum del schema, y el servidor sigue aplicando el modo solo lectura por
acción: lo que se perdió es la *pista* para el cliente, no la protección.

### Alternativa descartada

Dejar 24 tools y que el perfil remoto los recorte. Se perdió en la práctica:
la superficie por defecto es la que paga el agente local, y el recorte por
`-tools` alcanza solo cuando el cliente remoto elige el perfil chico.
