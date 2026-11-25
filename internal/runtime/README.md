# internal/runtime

## Qué es y por qué existe

**Este paquete no es un dominio.** Es la instrumentación técnica del proceso:
su identidad de build (`Version`, `Commit`, `Date`), sus contadores y gauges en
formato Prometheus (`Registry`), el arranque compartido del runtime de ONNX
(`InitORT`, `DiscoverRuntime`) y el contrato de datos que comparten el
indexador y el store (`Point`, `Hit`).

Viven juntas porque el nombre de la carpeta tiene que bastar para saber qué hay
adentro. `types` no decía el dominio (un `Point` de Argos es el contrato entre
el indexador y el store, no un "type"), y `version` + `metrics` eran la misma
cosa: instrumentación del proceso.

Lo que no hace es dominio de negocio: acá no hay reglas del vault, ni
embeddings, ni consultas. Quien tiene un negocio, lo tiene en su paquete, y
este lo sirve.

## Qué NO hace

- No indexa, no busca y no persiste nada. `internal/ingest` y `internal/service` son los que lo usan.
- No depende de nada de `internal/`. Es la base de la capa de datos hacia abajo: el grafo de
  dependencias sigue acíclico.
- No es logging ni reporte de progreso: de eso se ocupan (o se ocuparán) otros paquetes.
- No es un servidor de métricas: `Render` devuelve **texto** y no expone un endpoint HTTP. El
  que expone el `/metrics` es el proceso que lo usa.
- No implementa el protocolo de Qdrant ni el de ONNX: expone los tipos y las
  funciones que esos adaptadores necesitan.
- No es el lugar donde vive la inicialización de ONNX Runtime de cada
  sesión: eso lo hacen `internal/embed` y `internal/rerank`. Acá vive
  únicamente la inicialización **del entorno**, que es por proceso y no por
  sesión.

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

### Entorno de ONNX Runtime

- **Entrada:** el path de la biblioteca compartida, o nada (se descubre).
- **Salida:** `InitORT` deja el entorno listo y devuelve el error si no pudo; `DiscoverRuntime`
  devuelve el path de la biblioteca que se va a usar.
- **Errores:** los de la biblioteca de ONNX Runtime, envueltos sin prefijo.

```go
// La biblioteca que se va a cargar.
lib := runtime.DiscoverRuntime(home)

// El entorno del proceso. Idempotente: la segunda llamada no hace nada.
if err := runtime.InitORT(lib); err != nil {
    return err
}
```

- El entorno de ONNX Runtime es un **singleton por proceso**: la biblioteca C acepta una sola
  inicialización y rechaza la siguiente con "The onnxruntime has already been initialized".
- Por eso el estado vive acá y todos los que abren sesión pasan por `InitORT`: el primer llamador
  inicializa y el resto reutiliza el entorno que ya está arriba. Dos inicializaciones
  independientes (una por módulo) dejaban que el orden de carga decidiera si la app arrancaba.
- El candado **no** es un `sync.Once` a propósito: una inicialización fallida no debe congelar el
  error para todo el proceso, porque el siguiente llamador puede conocer una biblioteca que sí
  funciona. Una inicialización exitosa sí se recuerda para siempre.
- `DiscoverRuntime` resuelve en este orden: la variable de entorno `ARGOS_ORT_LIB`, después la copia
  de `<home>/runtime`, después `/usr/lib/libonnxruntime.so`. La copia bundled gana sobre el
  paquete del sistema porque el del sistema puede ser más viejo que la API que pide el binding de Go.
  Las versiones se comparan **como números**, no como texto: con un orden de strings "1.9" le
  ganaría a "1.10" y el runtime bundled volvería para atrás.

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

// Entorno de ONNX Runtime.
func DiscoverRuntime(home string) string
func InitORT(library string) error

// Tipos compartidos.
type Point struct { ... }
type Hit struct { ... }
```

- No tiene estado propio en disco: el `Registry` vive en memoria, en el motor de búsqueda
  (`internal/service`) o en el proceso MCP.
- `Registry` es seguro para uso concurrente (mutex interno).
- `InitORT` sí tiene estado: el entorno de ONNX Runtime del proceso, que es irrecuperable
  (no se puede bajar la biblioteca y subir otra).

Los que lo usan hoy:

| Quién | Qué usa |
|---|---|
| `cmd/argosctl` | `String()` para el subcomando `version` |
| `cmd/argosd` | `String()` en el arranque y `New()` para las métricas |
| `cmd/argos-mcp` | `New()` para las métricas del proceso MCP |
| `internal/service` | `New()` para las métricas del motor de búsqueda |
| `internal/embed` | `InitORT` y `DiscoverRuntime` |
| `internal/rerank` | `InitORT` y `DiscoverRuntime` |
| `internal/store/qdrant` | `Point` y `Hit` |

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `version.go` | 21 | Las tres variables de build y la línea de identidad que devuelve `String()`. Lleva el doc comment del paquete. | `Version`, `Commit`, `Date`, `String` | — (sólo stdlib) |
| `types.go` | 17 | `Point` y `Hit`: el contrato de datos entre el indexador y el store, sin dependencia del driver. | `Point`, `Hit` | — (sólo stdlib) |
| `metrics.go` | 184 | El registro Prometheus en memoria: contadores, gauges y summaries, con las labels ordenadas y el sufijo del summary antes de las labels. | `Registry`, `Labels`, `New`, `Inc`, `Add`, `Set`, `Observe`, `Render` | — (sólo stdlib) |
| `ort.go` | 125 | El arranque del entorno de ONNX Runtime del proceso y la resolución de la biblioteca compartida. | `DiscoverRuntime`, `InitORT` | — (sólo `onnxruntime_go`) |

## Decisiones

### Un solo paquete en vez de tres

- **Por qué:** leer el nombre de la carpeta tiene que bastar para saber qué hay adentro. `types` no
  nombraba el dominio, y `version` + `metrics` son la misma cosa.
- **Alternativa descartada:** `internal/buildinfo` + `internal/instrumentation`, que separa por
  preocupación técnica en vez de por dominio; deja dos carpetas donde alcanza con una.
- **Costo:** `runtime` mezcla cosas de naturaleza distinta. Se acepta: son cuatro piezas chicas y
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

### El entorno de ONNX Runtime se inicializa con un mutex, no con un `sync.Once`

- **Por qué:** la biblioteca C de ONNX Runtime acepta una sola inicialización por proceso. Un
  `sync.Once` congelaría el error de un fallo para siempre, y el siguiente llamador puede conocer
  una biblioteca que sí funciona (por ejemplo, si `ARGOS_ORT_LIB` cambió).
- **Alternativa descartada:** un `sync.Once` por paquete, o un `sync.Once` global. La primera
  opción hacía que el orden de carga de los módulos decidiera si la app arrancaba; la segunda
  perpetuaba el error.
- **Costo:** hay una carrera resuelta por el mutex y una comprobación en cada llamada.

### El error "already initialized" se trata como éxito

- **Por qué:** si otrotra parte del proceso ya levantó el entorno, el entorno está usable y la
  inicialización no es un fallo. `InitORT` marca `ortInitialized` y devuelve `nil`.
- **Alternativa descartada:** propagar el error. Se descartó porque el síntoma sería un arranque
  que falla por un estado que en realidad funciona.
- **Costo:** el chequeo es por texto del error, con el prefijo "already" en minúsculas. No es un
  contrato de la biblioteca; si el mensaje cambia, el caso se pierde.

### Un nombre de métrica es una familia con un solo tipo

- **Por qué:** es lo que hace Prometheus. Si el mismo nombre se registrara como contador y como
  summary, la exposición tendría dos líneas `# TYPE` para el mismo nombre y Prometheus rechazaría
  el scrape entero.
- **Alternativa descartada:** permitir el cambio de tipo y dejar que el primer uso gane. Se
  descartó porque el error aparece en el scrape, lejos de la causa.
- **Costo:** el tipo se reclama en la primera llamada y las llamadas con otro tipo se ignoran en
  silencio.

### El sufijo del summary va antes de las labels

- **Por qué:** `name_sum{labels}` es lo que exige el formato de exposición. `name{labels}_sum` lo
  rechaza Prometheus y el scrape entero se pierde.
- **Alternativa descartada:** armar la línea de texto con un `fmt.Sprintf` sobre la etiqueta ya
  renderizada. Se descartó porque el sufijo tiene que ir sobre el nombre, y con el nombre
  embebido en el bloque de labels ya no se puede.
- **Costo:** la clave de la serie guarda el nombre y el bloque de labels por separado, dos campos
  en vez de una string.

### `Point` y `Hit` viven acá y no en el store

- **Por qué:** el contrato entre el indexador y el store no es de Qdrant. Si viviera en
  `internal/store/qdrant`, el indexador dependería del driver para construir un punto.
- **Alternativa descartada:** un paquete propio de "tipos compartidos". Se descartó porque el
  nombre no habría dicho nada del dominio.
- **Costo:** el store reexporta con alias, así que su API pública no cambia, pero hay un tipo
  definido en un paquete y aliasado en otro.

## Instalación y actualización

No se instala: es código del propio repo. El módulo de build (el Makefile de la raíz y
docker/app.Dockerfile) inyecta `Version`, `Commit` y `Date` por `-ldflags`. Si el path del
paquete cambia, hay que actualizar los `-ldflags` en los tres lugares, o `argosctl version`
vuelve a decir `dev (commit none, built unknown)`.
