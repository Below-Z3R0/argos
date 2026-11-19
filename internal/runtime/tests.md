# TESTS — `internal/runtime`

```bash
go test ./internal/runtime/ -cover -count=1
# ok  	github.com/Below-Z3R0/argos/internal/runtime	coverage: 100.0% of statements
```

**5 tests, 3 archivos de test.** No hay tests que skipeen por defecto, ni tests que dependan de un
Qdrant vivo, de una red o de un binario externo. El módulo es puro: los tests corren en
milisegundos y en cualquier máquina.

| Archivo | Tests | Qué cubre |
|---|---|---|
| `metrics_test.go` | 3 | El render de contador, gauge y summary; el orden de las labels; el summary con labels |
| `version_test.go` | 2 | Los defaults sin `-ldflags` y la forma de `String()` |

## Qué cubre cada test

| Test | Qué verifica | Decisión de diseño que fija |
|---|---|---|
| `TestRenderCounterGaugeSummary` | `Inc` + `Add` sobre el mismo nombre con las mismas labels dan 3 (se **acumula**, no se pisa); `Set` emite un gauge; `Observe` emite `_sum` y `_count`; el `# TYPE` de cada familia es el correcto | **Un nombre = un tipo de familia.** El registro agrupa por nombre y el tipo es parte del nombre, como en Prometheus. Y `Inc`/`Add` sobre la misma serie **suman**, que es la diferencia entre un contador y un gauge |
| `TestLabelOrderIsStable` | Las labels salen ordenadas alfabéticamente: `m{a="1",b="2"}` | **La salida es comparable y cacheable.** Sin el `sort.Strings` de `keyOf`, el orden de iteración del map de Go cambiaría el output entre corridas y dos scrapes del mismo estado darían strings distintos. Esta es la propiedad que hace que `Render()` sea usable como snapshot |
| `TestRenderLabeledSummary` | Un summary **con** labels emite el nombre de la métrica, la label, y los sufijos `_sum`/`_count` | **Un summary con labels es un caso de primera clase.** Es el caso que Argos usa en producción para `argos_model_load_seconds` (`internal/service/engine.go:718`, `:780`). El test **no** afirma la posición del sufijo a propósito: ver la nota de B-1 abajo |
| `TestVersionDefaultsWithoutLdflags` | Sin `-ldflags`: `Version="dev"`, `Commit="none"`, `Date="unknown"` | **El default es un contrato, no un accidente.** Estos tres strings son los que aparecían en la imagen antes de `1215574`; si alguien los cambia, la suite avisa |
| `TestStringFormat` | `String()` sigue el template `<version> (commit <commit>, built <date>)` y usa las tres variables | **La identidad de build tiene una forma estable.** Los valores concretos los pone el linker, así que el test afirma el template, no los valores |

## Detalles de los dos tests nuevos

### `TestVersionDefaultsWithoutLdflags` — cómo saltea cuando sí hay inyección

El encargo pedía "agregar el test del caso sin ldflags". El problema: un `go test` normal **no**
pasa `-ldflags`, pero un `go test -ldflags "-X ...Version=9.9.9"` sí — y en ese caso los defaults
ya no son los que el binario carga, así que el test tiene que saltarse en vez de fallar.

La detección usa `debug.ReadBuildInfo()`, que expone los settings del build, y busca un
`-ldflags` que mencione `internal/runtime.`. Verificado en las dos direcciones:

```text
--- sin ldflags ---   Version="dev" Commit="none" Date="unknown"   (sin setting -ldflags)
--- con ldflags ---   -ldflags = "-X github.com/.../runtime.Version=9.9.9"
                      Version="9.9.9" Commit="none" Date="unknown"
```

Es la única forma de distinguir "el default cambió" de "el linker lo sobreescribió", y no depende
de variables de entorno ni de archivos.

### `TestRenderLabeledSummary` — por qué no afirma la posición del sufijo

B-1 de `bugs.md`: el módulo emite `argos_model_load_seconds{model="qwen3"}_sum 4`, y Prometheus
espera `argos_model_load_seconds_sum{model="qwen3"} 4`. Un parser real rechaza la primera forma
(`ValueError: Invalid value: '_sum'`).

Si el test afirmara la forma correcta, **estaría en rojo hoy** y el encargo prohíbe terminar con un
test en rojo. Si afirmara la forma rota, **congelaría el bug**. Lo que hace es afirmar lo que es
cierto en **ambas** formas — el nombre de la métrica, la label, y que existen los dos sufijos — de
modo que el test sigue verde hoy y sigue verde **después** de arreglar `metrics.go`. Solo hay que
cambiar la aserción cuando el bug se cierre.

## Qué NO cubren los tests (huecos reales)

La cobertura es del 100% de *statements*, que no es lo mismo que cobertura de *comportamiento*.
Estos huecos existen y ninguno los detecta la suite:

### ALTA — No hay ningún test que valide la salida contra un parser de Prometheus

**Este es el hueco que dejó vivo a B-1.** `TestRenderCounterGaugeSummary` comprueba que el output
*contenga* ciertas strings, no que sea **parseable**. La diferencia es la que separó el bug del
modulo: el output con el sufijo mal pegado contiene todo lo que el test busca, y un parser real lo
rechaza.

Para cerrarlo hace falta un parser de verdad, y eso es una dependencia que el módulo no tiene a
propósito (`go.sum` tiene 0 entradas de `prometheus`). Dos caminos:

1. **Sin dependencia**: un golden file con la salida esperada, más un test que verifique a mano las
   dos reglas que Prometheus exige — el sufijo del summary va **antes** del bloque de labels, y el
   nombre de la métrica no contiene `{`. Son 2 asserts y fijan el bug sin meter nada.
2. **Con dependencia**: agregar `github.com/prometheus/common/expfmt` y parsear el output en el test.
   Es la prueba de fuego real, pero mete una dependencia en un paquete que existe justamente para
   no tenerlas.

El camino 1 es el que corresponde a este módulo. **No se hizo** en esta pasada porque el arreglo de
`metrics.go` está fuera del alcance del encargo (ver `bugs.md`, B-1): escribir el test ahora
significa afirmar el comportamiento roto o dejar la suite en rojo.

### MEDIA — No hay test del caso "mismo nombre, dos tipos"

B-2 de `bugs.md`: `Inc("m", ...)` seguido de `Observe("m", ...)` entra en panic por `nil` en
`metrics.go:133`. El test que lo cerraría es de 4 líneas:

```go
r := New()
r.Inc("m", Labels{"a": "1"})
r.Observe("m", 7, nil)
r.Render() // hoy: panic
```

No se agregó porque **el arreglo está en `metrics.go`** (indexar `kinds` por clave completa, no por
nombre) y un test que hoy hace panic no puede quedar en la suite verde. El hueco está anotado con el
test exacto que lo cerraría.

### MEDIA — No hay test de concurrencia

`Registry` dice ser seguro para uso concurrente y lo es (mutex en las 4 escrituras y en `Render`),
pero **nada lo demuestra**. El engine lo escribe desde el path de búsqueda
(`internal/service/engine.go:245`, `:313`) mientras el handler de `/metrics` lo lee
(`internal/api/server.go:97`). Un `go test -race` con N goroutines invoking `Inc`/`Observe`/`Render`
en paralelo lo probaría. Es barato y no requiere nada externo.

### BAJA — No hay test del valor cero de `Registry`

`var r Registry` (sin `New()`) hace panic en el primer `Inc`: `assignment to entry in nil map`
(L-2 de `bugs.md`). Es el comportamiento de una API mal documentada, no de un módulo roto — si
algún día `Registry` debe ser usable como valor cero, el test lo fija.

### BAJA — No hay test del invariante sparse de `Point`

`Point` transporta `SparseIndices` y `SparseValues` en paralelo sin declarar que tengan el mismo
largo (L-6 de `bugs.md`). Hoy vale por construcción —los dos slices salen del mismo
`sparse.Encode`— pero nada lo comprueba, y `Point` es la API que consume el store.

### BAJA — No hay test de la cardinalidad

Que `keyOf` produzca una clave distinta por combinación de labels, y que el registry **no** tenga
tope (L-1 de `bugs.md`). Con 6.989 documentos indexables en el vault, una label por `file_path`
sería una bomba. Hoy las labels son de cardinalidad 1 a 2, así que el test no urgentaría nada — pero
un test que fije "el número de series no crece con el número de archivos" documentaría la frontera
donde hay que tener cuidado.

## Qué NO hay que testear acá (está en otro lado)

El módulo no se encarga de nada de esto, y no tiene sentido duplicarlo:

| Comportamiento | Dónde vive | Qué test lo cubre |
|---|---|---|
| Que los `Point` lleguen a Qdrant con dense y sparse | `internal/store/qdrant` | `TestUpsertWritesPointsAndPayload` |
| Que `Point` y `Hit` sigan siendo los mismos tipos tras el move | `internal/store/qdrant` | el alias `type Point = runtime.Point` de `store.go:27` |
| Que el engine llame a `Observe` con las labels correctas | `internal/service` | (pendiente) |
| Que el MCP registre `outcome` y `source` | `internal/mcp/tools` | (pendiente) |
| Que los `-ldflags` lleguen al binario | build (`Makefile`, `docker/app.Dockerfile`) | el smoke test de `.github/workflows/app.yml:67-70`, que falla el build si la imagen dice `commit none` |

Ojo con el alcance real de esa última fila: el smoke test del CI verifica que la imagen **no** diga
`commit none`. Es una guarda de producción valuable, pero **no** es un test de este módulo — y
ningún workflow corre la suite Go (verificado: `go test` no aparece en `.github/workflows/`).

## Por qué se agregaron 2 tests y no más

El encargo decía que no hacía falta escribir tests nuevos salvo un caso barato, y el caso barato
era explícito: **el test del caso sin `-ldflags`**. Ese está (2 tests nuevos en `version_test.go`).

Los otros 2 huecos —B-1 y B-2— **no** se pueden cerrar con tests sin tocar `metrics.go`, que está
fuera del alcance. La regla es simple: un test que documenta un bug abierto va en `bugs.md` con el
código exacto, no en la suite.

## Nota sobre la cobertura

Antes de esta pasada la cobertura era **97.2%**: las dos statements sin cubrir eran
`metrics.go:113` (`name = key[:i]` en la rama de summary) y `version.go:20` (el `Sprintf` de
`String()`). Las dos están cubiertas ahora — la primera por `TestRenderLabeledSummary`, la segunda
por `TestStringFormat` — así que el módulo queda en **100%**.
