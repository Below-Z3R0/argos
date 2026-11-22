# TESTS — `internal/runtime`

```bash
go test ./internal/runtime/ -cover -count=1
# ok  	github.com/Below-Z3R0/argos/internal/runtime	coverage: 85.3% of statements
```

**10 tests, 3 archivos de test.** No hay tests que skipeen por defecto, ni tests que dependan de un
Qdrant vivo, de una red o de un binario externo. El módulo es puro: los tests corren en
milisegundos y en cualquier máquina.

| Archivo | Tests | Qué cubre |
|---|---|---|
| `metrics_test.go` | 6 | El render de contador, gauge y summary; el orden de las labels; el summary con labels; **la posición del sufijo** (B-1); **el mismo nombre con dos tipos** (B-2); el orden de las series de una familia |
| `ort_version_test.go` | 2 | El descubrimiento del runtime de ONNX y el orden de versiones |
| `version_test.go` | 2 | Los defaults sin `-ldflags` y la forma de `String()` |

## Qué cubre cada test

| Test | Qué verifica | Decisión de diseño que fija |
|---|---|---|
| `TestRenderCounterGaugeSummary` | `Inc` + `Add` sobre el mismo nombre con las mismas labels dan 3 (se **acumula**, no se pisa); `Set` emite un gauge; `Observe` emite `_sum` y `_count`; el `# TYPE` de cada familia es el correcto | **Un nombre = un tipo de familia.** El registro agrupa por nombre y el tipo es parte del nombre, como en Prometheus. Y `Inc`/`Add` sobre la misma serie **suman**, que es la diferencia entre un contador y un gauge |
| `TestLabelOrderIsStable` | Las labels salen ordenadas alfabéticamente: `m{a="1",b="2"}` | **La salida es comparable y cacheable.** Sin el `sort.Strings` de `renderLabels`, el orden de iteración del map de Go cambiaría el output entre corridas y dos scrapes del mismo estado darían strings distintos. Esta es la propiedad que hace que `Render()` sea usable como snapshot |
| `TestRenderLabeledSummary` | Un summary **con** labels emite el nombre de la métrica, la label, y los sufijos `_sum`/`_count` | **Un summary con labels es un caso de primera clase.** Es el caso que Argos usa en producción para `argos_model_load_seconds` (`internal/service/engine.go:718`, `:780`). Afirma lo que es cierto en cualquier forma del sufijo; la forma canónica la afirma `TestRenderLabeledSummarySuffixBeforeLabels` |
| `TestRenderLabeledSummarySuffixBeforeLabels` | La salida contiene `argos_model_load_seconds_sum{model="qwen3"}` y **no** contiene `argos_model_load_seconds{model="qwen3"}_sum` | **El sufijo va en el nombre, antes de las labels.** Es el formato de exposición de Prometheus. Con el código anterior este test falla: el módulo emitía `name{labels}_sum`, que Prometheus rechaza y tumba el scrape entero (B-1) |
| `TestRenderSameNameTwoKindsDoesNotPanic` | El mismo nombre como contador y como summary no hace panic; hay **una sola** línea `# TYPE m`; la serie del tipo perdedor no aparece | **Un nombre es una familia con un solo tipo.** El primer registro reclama el tipo y el segundo se ignora. Con el código anterior este test hace `panic: invalid memory address or nil pointer dereference` (B-2) |
| `TestRenderSortsSeriesOfTheSameFamily` | Las series de una misma familia salen ordenadas por su bloque de labels | **La salida es estable.** `Render()` se llama en cada scrape y dos scrapes del mismo estado tienen que dar el mismo string, byte a byte |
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

B-1 de `bugs.md`: el módulo emitía `argos_model_load_seconds{model="qwen3"}_sum 4`, y Prometheus
espera `argos_model_load_seconds_sum{model="qwen3"} 4`. Un parser real rechaza la primera forma
(`ValueError: Invalid value: '_sum'`).

Mientras el bug estaba vivo, este test afirmaba solo lo que es cierto en **ambas** formas — el
nombre de la métrica, la label, y que existen los dos sufijos — para no dejar la suite en rojo ni
congelar el bug. **Ahora el bug está cerrado**, así que la aserción fuerte vive en
`TestRenderLabeledSummarySuffixBeforeLabels`, y este test sigue affirmando lo que es cierto en
cualquier forma: que el summary con labels emite nombre, label y los dos sufijos. Los dos tests
conviven porque el primero documenta el caso de primera clase y el segundo fija el formato exacto.

## Qué NO cubren los tests (huecos reales)

`metrics.go` está en **100% de statements**. Eso no es lo mismo que cobertura de *comportamiento*.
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

El camino 1 es el que corresponde a este módulo, y **es el que se tomó**:
`TestRenderLabeledSummarySuffixBeforeLabels` afirma exactamente las dos reglas — el sufijo antes
del bloque de labels, y la ausencia de la forma `name{labels}_sum`.

**Lo que el camino 1 no reemplaza:** la verificación con parser real **sí se hizo**, pero fuera de
la suite — se parseó el output exacto del módulo contra los tres parsers de verdad
(`prometheus_client`, `expfmt.TextParser` y `textparse` de `prometheus/prometheus`, que es el que
usa el scrape real). Los resultados están en `bugs.md`. El motivo de no meterlo en la suite: los tres
son dependencias externas y el módulo existe justamente para no tenerlas. Es una verificación
**de release**, no un test unitario: si el formato se rompe, lo detecta el parser, no la suite.

### ~~MEDIA — No hay test del caso "mismo nombre, dos tipos"~~ — **cerrado**

B-2 de `bugs.md`: `Inc("m", ...)` seguido de `Observe("m", ...)` entraba en panic por `nil` en
`metrics.go:133`. **Cerrado** por `TestRenderSameNameTwoKindsDoesNotPanic`, que cubre las dos
direcciones (contador primero y summary primero) y afirma que hay **una sola** línea `# TYPE m` y
que la serie del tipo perdedor no aparece. Con el código anterior el test hace panic.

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

*(Sección de la pasada anterior, cuando el arreglo de `metrics.go` estaba fuera de alcance.)*

El encargo de esa pasada decía que no hacía falta escribir tests nuevos salvo un caso barato, y el
caso barato era explícito: **el test del caso sin `-ldflags`**. Ese está (2 tests en
`version_test.go`).

Los otros 2 huecos —B-1 y B-2— **no** se podían cerrar con tests sin tocar `metrics.go`. La regla
era simple: un test que documenta un bug abierto va en `bugs.md` con el código exacto, no en la
suite.

**En esta pasada los dos huecos están cerrados**, así que la regla cambió: los bugs ya no están
abiertos, y sus tests (**4** en `metrics_test.go`) están en la suite. Un bug cerrado con un test
que falla sin el arreglo es exactamente lo que la suite debe tener.

## Nota sobre la cobertura

**`metrics.go` está en 100% de statements.** El total del paquete es **85.3%**, y la diferencia es
`ort.go`: `InitORT` (0%) carga la biblioteca de ONNX, que necesita el runtime instalado y no se
puede testear en una máquina limpia; `DiscoverRuntime` (77.8%) y `versionOf` (90.9%) tienen ramas
que dependen de qué versiones estén en el disco.

**Ojo con el número de antes:** este documento decía "100% de statements" del módulo. Eso era
**incorrecto** — el 100% era solo de `metrics.go`; el total nunca pasó de 85.1%. Se corrigió al
número real.

Sobre el arreglo de B-1: el código nuevo (`seriesKey`, `claim`, `renderLabels`, `sortSeries`) tiene
cuatro caminos que el código viejo no tenía, y los cuatro están cubiertos por tests nuevos —
`TestRenderLabeledSummarySuffixBeforeLabels` (la rama de summary con labels),
`TestRenderSameNameTwoKindsDoesNotPanic` (las dos ramas de `claim`), y
`TestRenderSortsSeriesOfTheSameFamily` (el comparador de `sortSeries`, que el código viejo no
necesitaba porque ordenaba strings). `metrics.go` sigue en **100%**.
