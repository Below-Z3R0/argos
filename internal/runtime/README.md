# runtime

## Qué es y por qué existe

Agrupa las tres primitivas que describen el proceso que está corriendo: su identidad de build
(`Version`, `Commit`, `Date`), su instrumentación (`Registry`, contadores y gauges en formato
Prometheus) y el contrato de datos que comparten el indexador y el store (`Point`, `Hit`).

Vivan juntas porque el nombre de la carpeta tiene que bastar para saber qué hay adentro. `types` no
decía el dominio (un `Point` de Argos es el contrato entre el indexador y el store, no un "type"), y
`version` + `metrics` eran la misma cosa: instrumentación del proceso.

## Qué NO hace

- No indexa, no busca y no persiste nada. `internal/ingest` y `internal/service` son los que lo usan.
- No depende de nada de `internal/`. Es la base de la capa de datos hacia abajo: el grafo de
  dependencias sigue acíclico.
- No es logging ni reporte de progreso: de eso se ocupan (o se ocuparán) otros paquetes.

## Features

### Identidad de build

- **Entrada:** las tres variables de paquete, seteadas en tiempo de build con `-ldflags`.
- **Salida:** `String()` devuelve una línea con versión, commit y fecha.
- **Errores:** ninguno. Sin `-ldflags` los valores por defecto son `dev`, `none` y `unknown`.

```go
// -X github.com/Below-Z3R0/argos/internal/runtime.Version=...
// -X github.com/Below-Z3R0/argos/internal/runtime.Commit=...
// -X github.com/Below-Z3R0/argos/internal/runtime.Date=...
fmt.Println(runtime.String())
// 1215574 (commit 1215574b160550488d14531fb81347cd0bbce9c4, built 2026-11-17T21:21:23Z)
```

### Métricas

- **Entrada:** `Registry` con `Inc`, `Add`, `Set` y `Observe`, cada una con `Labels` opcionales.
- **Salida:** `Render()` devuelve la exposición de texto Prometheus.
- **Errores:** ninguno. Es un registro en memoria; si el nombre no existe, se crea al primer uso.

```go
reg := runtime.New()
reg.Inc("argos_model_load_total", runtime.Labels{"model": "qwen3", "state": "ready"})
reg.Observe("argos_search_seconds", 0.05, nil)
fmt.Print(reg.Render())
```

- `Inc`/`Add` son contadores; `Set` es gauge; `Observe` es summary y emite `name_sum` y `name_count`.
- Las labels se ordenan alfabéticamente, así que la salida es estable entre corridas.
- **Un nombre es una familia con un solo tipo**, como en Prometheus: la primera llamada que usa un
  nombre reclama su tipo (`counter`, `gauge` o `summary`) y una llamada posterior con otro tipo se
  ignora. Mezclar dos tipos bajo un nombre no es exponible — Prometheus rechaza la segunda línea
  `# TYPE` para el mismo nombre.
- El sufijo del summary va **antes** de las labels, que es lo que exige el formato de exposición:
  `name_sum{labels}`, nunca `name{labels}_sum`.

### Contrato de datos

- **Entrada:** `Point` (id, vector denso, índices y valores sparse, payload) y `Hit` (id, score,
  payload).
- **Salida:** estructuras puras, sin dependencia del driver de store.
- **Errores:** ninguno.

```go
type Point struct {
	ID            string
	Vector        []float32 // dense
	SparseIndices []uint32
	SparseValues  []float32
	Payload       map[string]any
}
```

`internal/store/qdrant` los reexporta con alias (`type Point = runtime.Point`), así que la API
pública del store no cambia.

## Cómo lo consume otro módulo

```go
// Identidad de build.
func String() string

// Métricas.
func New() *Registry
func (r *Registry) Inc(name string, labels Labels)
func (r *Registry) Add(name string, v float64, labels Labels)
func (r *Registry) Set(name string, v float64, labels Labels)
func (r *Registry) Observe(name string, v float64, labels Labels)
func (r *Registry) Render() string

// Tipos compartidos.
type Point struct { ... }
type Hit struct { ... }
```

- No tiene estado propio: el `Registry` vive en memoria y en el `Engine` o en el proceso MCP.
- `Registry` es seguro para uso concurrente (mutex interno).

## Archivos

| Archivo | Qué hace |
|---|---|
| `version.go` | Variables de build y `String()`. Lleva el doc comment del paquete. |
| `types.go` | `Point` y `Hit`, el contrato entre indexador y store. |
| `metrics.go` | `Registry`, `Labels` y la exposición Prometheus. |
| `metrics_test.go` | Tests del render y del orden de labels. |

## Decisiones

### Un solo paquete en vez de tres

- **Por qué:** leer el nombre de la carpeta tiene que bastar para saber qué hay adentro. `types` no
  nombraba el dominio, y `version` + `metrics` son la misma cosa.
- **Alternativa descartada:** `internal/buildinfo` + `internal/instrumentation`, que separa por
  preocupación técnica en vez de por dominio; deja dos carpetas donde alcanza con una.
- **Costo:** `runtime` mezcla cosas de naturaleza distinta. Se acepta: son tres piezas chicas y
  juntas describen el proceso, no el dominio de negocio.

### El paquete se llama `runtime`

- **Por qué:** el nombre describe el dominio agrupado (el proceso que corre), y es corto.
- **Alternativa descartada:** `internal/process`, que era más preciso pero más largo.
- **Costo:** `runtime` choca con el paquete `runtime` de la stdlib. Hoy ningún archivo del repo
  importa el de la stdlib, así que no hay conflicto; si algún día hace falta, hay que aliasear el
  import con un nombre explícito.

### Sin dependencias de `internal/`

- **Por qué:** mantiene el grafo acíclico. `runtime` es una hoja: solo stdlib.
- **Alternativa descartada:** que `version` importara config para leer el commit del disco; acopla
  la identidad de build al entorno y la hace dependiente de la configuración.
- **Costo:** la identidad de build solo se conoce por `-ldflags`, no por introspección.

### Las labels se ordenan al renderizar

- **Por qué:** la exposición Prometheus es texto que se compara y se cachea; sin orden, dos corridas
  idénticas producen salida distinta.
- **Alternativa descartada:** iterar el map directamente, que en Go tiene orden aleatorio.
- **Costo:** un `sort` por llamada a `Render`. Irrelevante a esta escala.

## Instalación y actualización

No se instala: es código del propio repo. El módulo de build (`Makefile`, `docker/app.Dockerfile`)
inyecta `Version`, `Commit` y `Date` por `-ldflags`. Si el path del paquete cambia, hay que
actualizar los `-ldflags` en los tres lugares, o `argosctl version` vuelve a decir
`dev (commit none, built unknown)`.
