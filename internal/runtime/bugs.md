# BUGS — `internal/runtime`

**Veredicto: hay 2 bugs reales.** El módulo son 184 líneas en 3 archivos sin dominio propio
(identidad de build, contrato de datos, instrumentación). Dos de los defectos encontrados son de
producción y Affectan a `/metrics`, que es un endpoint que Prometheus consume.

Severidad: **CRITICAL** (rompe el uso normal) · **HIGH** (puede fallar en producción) ·
**MEDIUM** (degradación o trampa futura) · **LOW** (higiene).

Los dos bugs verificados:

| # | Severidad | Dónde | Qué pasa |
|---|---|---|---|
| **B-1** | **HIGH** | `metrics.go:134` | El summary con labels emite una línea **inválida** para Prometheus: `name{labels}_sum` en vez de `name_sum{labels}`. Un parser real rechaza el scrape. |
| **B-2** | **MEDIUM** | `metrics.go:133` | Un `nil` panic cuando el mismo nombre de métrica se usa como contador y como summary: `o := r.obs[key]` y `r.obs[key]` es `nil` para la clave que solo vive en `r.values`. |

Los dos son **pre-existentes al módulo** (venían de `internal/metrics`), no los introdujo la fusión
de `version` + `types` + `metrics`. Lo que sí hizo la fusión: `types.go` no tenía defaults
documentados y `version.go` no tenía test.

---

## B-1 — HIGH — El summary con labels produce una línea que Prometheus rechaza

**Archivo:** `metrics.go:130-135` (`Render`, rama `case "summary"`)

```go
case "summary":
    fmt.Fprintf(&b, "# TYPE %s summary\n", name)
    keys := byName[name]
    sort.Strings(keys)
    for _, key := range keys {
        o := r.obs[key]
        fmt.Fprintf(&b, "%s_sum %g\n%s_count %d\n", key, o.sum, key, o.count)
    }
```

La clave (`key`) es el nombre **más** el bloque de labels: `argos_model_load_seconds{model="qwen3"}`.
El sufijo se pega **después** del bloque de labels:

```text
argos_model_load_seconds{model="qwen3"}_sum 4
argos_model_load_seconds{model="qwen3"}_count 2
```

Prometheus espera el sufijo **antes** de las labels:

```text
argos_model_load_seconds_sum{model="qwen3"} 4
argos_model_load_seconds_count{model="qwen3"} 2
```

**Verificado con un parser real**, no a ojo. Instalado `prometheus_client` en un venv aparte y
parseada la salida exacta que produce el módulo:

| Texto | Resultado del parser |
|---|---|
| `argos_search_seconds_sum 0.2` (sin labels) | **OK** — `argos_search_seconds`, tipo `summary` |
| `argos_model_load_seconds{model="qwen3"}_sum 4` (lo que emite hoy) | **`ValueError: Invalid value: '_sum'`** |
| `argos_model_load_seconds_sum{model="qwen3"} 4` (formato canónico) | **OK** — `argos_model_load_seconds_sum`, labels `{model: qwen3}` |

**Por qué importa:** no es cosmético. `/metrics` (`internal/api/server.go:97`) sirve esta salida con
`Content-Type: text/plain; version=0.0.4`, que es exactamente el formato que Prometheus scrappea.
Con un parser estricto, **una sola línea inválida tira el scrape entero**, no solo esa métrica: se
pierden `argos_search_total`, `argos_hits_total`, `argos_models_loaded`, etc.

Y no es hipotético: **Argos ya emite summary con labels en producción**:

- `internal/service/engine.go:718` → `e.metrics.Observe("argos_model_load_seconds", ..., runtime.Labels{"model": t.ModelID})`
- `internal/service/engine.go:780` → lo mismo, en el path de rerank
- `internal/service/engine.go:245` y `:313` → `argos_search_seconds` / `argos_rerank_seconds`, **sin** labels → estos dos están bien

O sea: `argos_search_seconds` y `argos_rerank_seconds` son válidos, y **`argos_model_load_seconds`
—la métrica que `docs/DEPLOY.md:41` documenta como `argos_model_load_seconds{model}`— no lo es**.
El bug se activa la primera vez que se carga un modelo, o sea en cada arranque que carga embeddings.

**Cómo corregirlo:** partir la clave en nombre y labels, y pegar el sufijo al nombre:

```go
// key = "argos_model_load_seconds{model=\"qwen3\"}"
name, labels := splitKey(key)
fmt.Fprintf(&b, "%s_sum%s %g\n%s_count%s %d\n", name, labels, o.sum, name, labels, o.count)
```

El arreglo toca `metrics.go`, que está **fuera del alcance** de este encargo. Se documenta acá.

**Test que falta:** el que cierra el hueco está en `tests.md`. El test actual
(`TestRenderCounterGaugeSummary`) solo usa `Observe` **sin** labels, que es justo el caso que sí
funciona — por eso la suite está verde con el bug vivo.

---

## B-2 — MEDIUM — Panic por `nil` cuando un nombre se usa como contador y como summary

**Archivo:** `metrics.go:133` (`o := r.obs[key]`),、文明 `metrics.go:110-116` (armado de `byName`)

`Registry` guarda el tipo de cada métrica en `kinds map[string]string`, **indexado por nombre**, no
por la clave completa (nombre + labels). `Render` agrupa por nombre otra vez y, en la rama `summary`,
busca la serie en `r.obs`:

```go
for key := range r.obs {           // metrics.go:110
    name := key
    if i := strings.IndexByte(key, '{'); i >= 0 {
        name = key[:i]
    }
    byName[name] = append(byName[name], key)
}
...
case "summary":                     // metrics.go:128
    for _, key := range keys {
        o := r.obs[key]             // metrics.go:133  ← puede ser nil
        fmt.Fprintf(&b, "%s_sum %g\n", key, o.sum, ...)   // ← dereferencia de nil
```

Si el mismo nombre se registró como contador (`r.values`) y como summary (`r.obs`), `kinds[name]`
queda con el **último** tipo que se escribió. Si ese último fue `summary`, la rama `summary` corre
sobre una clave que solo existe en `r.values`, y `r.obs[key]` devuelve `nil` → panic.

**Verificado** (test temporal, ya eliminado):

```go
r := New()
r.Inc("m", Labels{"a": "1"})   // contador, key = m{a="1"}
r.Observe("m", 7, nil)        // summary,  key = m
r.Render()
// PANIC: runtime error: invalid memory address or nil pointer dereference
```

Lo mismo pasa al revés, con la diferencia de que no hay panic pero **se duplica la serie**:

```go
r := New()
r.Observe("m", 7, Labels{"a": "1"})
r.Inc("m", Labels{"a": "1"})
r.Render()
// # TYPE m counter
// m{a="1"} 1
// m{a="1"} 1        ← la serie del summary se emite como counter, duplicada
```

**Por qué importa (y por qué no es CRITICAL):** hoy **ningún nombre de métrica se usa con dos tipos**.
Verificado: los 22 call sites de `Inc`/`Add`/`Set`/`Observe` en el repo usan nombres disjuntos
(`argos_model_load_total`, `argos_models_loaded`, `argos_search_total`, `argos_hits_total`,
`argos_search_seconds`, `argos_rerank_seconds`, `argos_model_load_seconds`,
`argos_model_unload_total`, `argos_mcp_calls_total`, `argos_mcp_search_total`). Es una **trampa
futura**: el día que alguien agregue un contador y un summary con el mismo nombre (p. ej.
`argos_request_seconds` como summary y `argos_request_total` — que es el nombre natural de un
contador), el daemon entra en panic en el handler de `/metrics`.

**Cómo corregirlo:** indexar `kinds` por clave completa en vez de por nombre, o guardar el tipo
dentro de la propia serie. Toca `metrics.go` → fuera del alcance de este encargo.

---

## Limitaciones conocidas

No son bugs: son propiedades del diseño que conviene saber antes de usar el módulo.

### L-1 — MEDIUM — La cardinalidad de las labels no está acotada por el módulo

**Archivo:** `metrics.go:75-95` (`keyOf`), `metrics.go:20-25` (`Registry`)

El `Registry` es un mapa plano: cada combinación distinta de (nombre, labels) crea una entrada
nueva, y **no hay tope, ni expulsión, ni reset**. La cardinalidad la define el que llama, no el
módulo.

**El caso que hay que mirar** es el de una label por `file_path`. El vault tiene **6.989 documentos
indexables** (6.717 `.md` + 272 `.pdf`; 14.591 archivos en total). Con una label `file_path`, un
contador por archivo produce 6.989 series por métrica — el doble de lo que el cliente Go de
Prometheus soporta bien en un solo `Registry` sin muestreo, y el `Render()` construye un string con
todo eso en memoria en cada scrape.

**Hoy no es un problema**, y conviene dejarlo escrito porque el riesgo está en el *consumidor*, no
en el módulo: las labels que Argos emite hoy son de cardinalidad **1 a 2** —
`{model, state}`, `{kind}`, `{db, model}`, `{outcome}`, `{source}` (verificado en los 22 call
sites). `model` es el ID del modelo (unos pocos), `state` es `ready`/`error`, `kind` es
`embed`/`rerank`, `db` es el nombre de la colección, `outcome` es `ok`/`error`. Ninguna label
depende del archivo.

**La regla que hay que dejar escrita:** el payload del `Point` **sí** lleva `path`, `dirs`,
`file_hash`, `chunk_index` — pero eso viaja en `Point.Payload`, que va a Qdrant, **no** en las
labels de métricas. Las dos cosas están separadas a propósito y no deben mezclarse: si alguna vez
un `file_path` aparece como label de métrica, es una bomba de cardinalidad.

### L-2 — LOW — `Registry` no es usable como valor cero

**Archivo:** `metrics.go:20-34`

`var r Registry` (sin `New()`) entra en panic en el primer `Inc`: `assignment to entry in nil map`.
Los tres mapas internos son `nil` hasta que los inicializa `New()`.

No es bug: `New()` es la única forma documentada de obtener un `Registry` y todo el repo la usa
(`internal/service/engine.go:152`, `internal/mcp/tools`). Pero el tipo es exportado y no está
documentado que el valor cero sea inválido. Costó un `probe` para confirmarlo.

### L-3 — LOW — `Add` acepta valores negativos en un contador

**Archivo:** `metrics.go:40-46`

`Add("c", -5, nil)` emite `c -5`. Prometheus no acepta contadores que bajan: el `TYPE` correcto
sería `gauge`, y un contador negativo rompe las funciones de tasa (`rate()`) que calculan
crecimiento por segundo.

Hoy no se dispara: los dos call sites de `Add` usan `float64(len(out))` y `float64(loaded)`, ambos
`≥ 0`. Es una puerta abierta, no un defecto activo.

### L-4 — LOW — Los valores de las labels se escapan con `%q` de Go, no con el de Prometheus

**Archivo:** `metrics.go:91` (`fmt.Fprintf(&b, `%s=%q`, k, labels[k])`)

`%q` es el escapado de Go: escapa `\`, `"` y los caracteres de control como `\t`, `\n`. Prometheus
define su propio conjunto de escapes en el valor de la label. En los casos que importan (comillas
y barra invertida) coinciden, y el parser real acepta los dos. Solo difieren en caracteres de
control poco comunes.

**Verificado:** `p="a\"b"` y `p="a\tb"` los acepta el parser; el valor que llega es `a"b` y `a\tb`
(la tab **literal**, porque Go emite `\t` y Prometheus lo lee como la letra `t` precedida de barra
— confirmado: el parser devolvió `'a\\tb'`, o sea barra invertida + `t`, no una tab). Es una
diferencia real pero menor, y solo con labels que contengan controles, que hoy no hay.

### L-5 — LOW — El nombre de la métrica se extrae buscando `{`, con un caso degenerado

**Archivo:** `metrics.go:105-107` y `:112-114`

`Render` separa nombre y labels buscando el primer `{` de la clave. Si el **nombre** de la métrica
contiene `{` — que Prometheus no permite en un nombre de métrica, pero el módulo no lo valida — el
parseo se rompe: la entrada `weird{name` se emite como `# TYPE weird ` (tipo vacío) y `weird{name 1`.

Verificado. No hay ningún nombre así en el repo (los 10 nombres de métrica de Argos son válidos) y
un nombre de métrica con `{` es inválido para Prometheus de todos modos, así que el arreglo correcto
es no permitirlo, no Handlebarlo.

### L-6 — LOW — `Point` no valida que `SparseIndices` y `SparseValues` tengan el mismo largo

**Archivo:** `types.go:7-8`

`Point` transporta los dos slices sparse en paralelo, sin invariante declarado. El consumidor
(`internal/store/qdrant/store.go:174-176`) solo mira `len(p.SparseIndices) > 0` y pasa ambos a
Qdrant.

Hoy el invariante vale por construcción: el único que arma `Point` es
`internal/ingest/ingest.go:237-241`, y los dos slices salen del mismo `sparse.Encode`
(`internal/sparse/sparse.go:41`), que los arma en el mismo bucle. Pero el contrato no lo dice, y
`Point` es la API pública que el store consume: un `Point` armado a mano en un test o en un
importador externo podría desalinearlos y Qdrant recibiría un vector sparse inválido.

Es el mismo patrón que `internal/sparse/bugs.md` marca como L-4 (invariante que vale por
construcción y no está documentado). Acá es más barato de arreglar: un comentario en `types.go`
basta, no hace falta tocar código.

---

## Lo que se revisó y está bien

| Verificación | Resultado |
|---|---|
| **Defaults sin `-ldflags`** | `Version="dev"`, `Commit="none"`, `Date="unknown"` y `String()` da `"dev (commit none, built unknown)"`. **Confirmado**, y es exactamente lo que hacía que la imagen se construyera sin trazabilidad antes de `1215574`. Hoy el fix está en `Makefile:9-12` y `docker/app.Dockerfile:38-41`, y el CI lo verifica: `.github/workflows/app.yml:67-70` falla el build si la imagen dice `commit none`. |
| **El nombre del paquete en los `-ldflags`** | `github.com/Below-Z3R0/argos/internal/runtime.{Version,Commit,Date}` es correcto y coincide con `go.mod`. **Verificado** en los 2 sitios de inyección (`Makefile`, `docker/app.Dockerfile`). El `Dockerfile` de la raíz (legacy) no inyecta nada — es el que `docs/IMAGES.md:44-45` marca como legacy y sin uso. |
| **El `README.md` no dice nada falso** | Las 141 líneas son correctas: los defaults `dev`/`none`/`unknown`, el alias `type Point = runtime.Point` en `internal/store/qdrant/store.go:27`, el mutex interno, el orden alfabético de las labels. **Una sola línea desactualizada**: `README.md:140` dice que hay que actualizar los `-ldflags` "en los tres lugares" — hay **dos** con `-X` (`Makefile` y `docker/app.Dockerfile`); el tercero (`Dockerfile` de la raíz) no inyecta. Se anota acá, no se reescribe el README. |
| **Thread safety** | `Registry` serializa todo con un `sync.Mutex` (`metrics.go:21`), tomado en las 4 operaciones de escritura y en `Render`. Correcto. |
| **`Render` es determinista** | Las labels se ordenan con `sort.Strings` (`metrics.go:83`) y las series también (`metrics.go:131`, `:139`), y los nombres de métrica se ordenan (`metrics.go:122`). Dos corridas con las mismas entradas dan el mismo string byte a byte. **Verificado** con el test de orden de labels. |
| **`keyOf` con labels vacías** | Devuelve el nombre pelado, sin `{}`. Es el caso de `argos_search_seconds` y `argos_rerank_seconds`, y produce `argos_search_seconds_sum 0.2` — **válido** para el parser real. |
| **El contador con labels es válido** | `argos_model_load_total{model="qwen3",state="ready"} 3` — el parser real lo acepta sin problema. **B-1 no afecta a contadores ni gauges**, solo a summaries con labels. |
| **El gauge es válido** | `argos_models_loaded{kind="embed"} 1` — aceptado por el parser real. |
| **`Point` ↔ store: los aliases** | `internal/store/qdrant/store.go:27,30` reexporta `Point` y `Hit` como alias (`=`), no como copias. La API pública del store no cambia al mover los tipos a `internal/runtime`. |
| **`Point` es el contrato indexador↔store** | Confirmado: `internal/ingest/ingest.go:237` arma `runtime.Point`, `internal/store/qdrant/store.go:158,165` consume `[]Point`. `Point` y `Hit` son el único punto de contacto entre los dos. Cambiar la forma de `Point` cambia los dos lados a la vez — por eso vive en un paquete sin dominio propio y sin imports de `internal/`. |
| **Acilicidad** | `internal/runtime` solo importa stdlib (`fmt`, `sort`, `strings`, `sync`). Confirmado leyendo los 3 archivos: no hay ningún import de `internal/`. |
| **El nombre `runtime` no choca** | Hoy ningún archivo del repo importa el `runtime` de la stdlib (`grep` sobre los 22 call sites: todos usan el qualified `runtime.` del paquete propio). El README ya advierte el riesgo. |
| **El `Registry` no depende de un Prometheus externo** | `go.sum` tiene **0** entradas de `prometheus`: la exposición en texto se arma a mano. Es la decisión de diseño que evita una dependencia por 4 contadores. |

## Resumen

| Severidad | Cantidad | ¿Bloquea? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 1 | **B-1 sí**: `/metrics` es un endpoint de producción y la línea inválida tira el scrape de Prometheus entero. El arreglo está en `metrics.go`, fuera del alcance de este encargo |
| MEDIUM | 1 | B-2 no: no hay ningún nombre de métrica con dos tipos hoy. Es una trampa futura |
| LOW | 6 | No |

**Prioridad sugerida:** arreglar **B-1** antes de que se despliegue la imagen. Es un cambio de 3
líneas en `Render` y el único que afecta a producción hoy. **B-2** puede esperar a que alguien
agregue un contador y un summary con el mismo nombre.
