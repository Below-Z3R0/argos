# internal/registry

## Qué es y por qué existe

El catálogo de modelos: la fuente de verdad de **qué modelos existen, qué archivos los componen,
cuánta RAM necesitan y con qué dimensionalidad se indexan**.

Es un módulo de datos, no de código. El catálogo viaja **embebido en el binario**
(`catalog.yaml`, con `//go:embed`) para que una instalación nueva funcione sin red, y un archivo
del usuario puede overridear entradas sin recompilar. Sus únicas dependencias son
`gopkg.in/yaml.v3` (parsear) e `internal/config` (resolver el home del estado, sólo en `path.go`).

**No hace I/O de red, no carga ONNX, no abre bases de datos y no valida contra el disco**: sólo
resuelve metadatos y los valida contra las reglas del propio catálogo.

### Las dos fuentes y quién las lee

Hay dos catálogos y son cosas distintas:

1. **Catálogo embebido** — `internal/registry/catalog.yaml`, incrustado con `//go:embed`
   (`catalog.go:19`). Viaja con el ejecutable: no se puede perder ni corromper en disco.
2. **Catálogo del usuario** — `models.yaml` en la raíz de estado, el override opcional.

Hay tres funciones de carga:

| Función | Qué carga | Mergea el del usuario |
|---|---|---|
| `Load()` | Sólo el embebido | No |
| `LoadFile(path)` | El embebido **más** el archivo de `path` | Sí |
| `LoadEffective()` | El embebido **más** el archivo del usuario, si existe | Sí |

`LoadFile` lee el archivo, parsea el embebido, aplica el merge sobre el resultado y **revalida**
el catálogo entero. `Load()` no toca el disco: re-parsea el YAML embebido en cada llamada.

`LoadEffective()` compone las dos: hace `os.Stat` sobre `UserCatalogPath()`, y si el archivo
existe va por `LoadFile`; si no existe —el caso normal— devuelve `Load()`.

**Las dos entradas usan `LoadEffective()`**: `cmd/argosd/main.go:46` y las 14 llamadas de
`cmd/argosctl/main.go`. Antes el daemon llamaba `Load()` y el CLI elegía por su cuenta:
indexabas con un catálogo y servías búsquedas con otro, y los overrides del usuario los ignoraba
en silencio el servicio que contestaba.

### La regla de merge, exacta

El archivo del usuario tiene **dos secciones** con trabajos distintos:

```yaml
models:      # entradas nuevas y pines — lo que escribe `argosctl models sync`
  - id: qwen3-embed-0.6b
    files:
      - dest: model.onnx
        sha256: "…"
overrides:   # metadata de modelos que ya existen — lo que escribe el usuario
  - id: qwen3-embed-0.6b
    tier: quality
    specs:
      default_dims: 256
```

El merge **no** es un overlay de campos ni un reemplazo total:

> Para un `id` **nuevo**, la entrada del usuario se agrega **completa**.
> Para un `id` **existente**, se toman **sólo los pines** de archivo (`sha256` y `size_bytes`)
> de los `dest` coincidentes. Todo lo demás —`name`, `task`, `tier`, `default`, `specs`,
> `prefixes`, las URLs— se conserva del catálogo embebido.

Los pines se matchean por `dest`. Un `dest` del archivo del usuario que no existe en la entrada
base se descarta, y un pin vacío (`sha256: ""` o `size_bytes: 0`) **no** pisa el valor que ya
tenía. La razón está en el propio código: una copia obsoleta del catálogo no debe resucitar
tiers viejos, presupuestos de RAM ni defaults.

La sección `overrides:` **sí** cambia la metadata de un modelo existente. Cada campo es un
puntero, así que "no lo escribí" (nil) deja el valor del catálogo y "lo escribí en cero" lo pisa.
Los `files` de un override siguen siendo sólo pines: las URLs las decide el catálogo. Un `id`
que el catálogo no tiene es un error: el archivo se ignora con un aviso y el catálogo embebido
sigue sirviendo.

Si `models:` define metadata de un modelo que ya existe, el cambio se descarta **con aviso**:
el archivo dice qué campo se descartó y que la sección para eso es `overrides:`.

### Anatomía de una entrada

El tipo Go que deserializa el YAML (`catalog.go:33-103`):

```go
type Catalog struct {
	Version int     `yaml:"version"`
	Updated string  `yaml:"updated"`
	Models  []Model `yaml:"models"`
}

type Model struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	Task     string `yaml:"task"`
	Tier     string `yaml:"tier"`
	Default  bool   `yaml:"default"`
	Family   string `yaml:"family"`
	License  string `yaml:"license"`
	Homepage string `yaml:"homepage"`
	Notes    string `yaml:"notes"`

	QueryInstruction string `yaml:"query_instruction"`
	RerankFormat     string `yaml:"rerank_format"`
	Prefixes         Prefixes `yaml:"prefixes"`
	Specs            Specs    `yaml:"specs"`
	Files            []File   `yaml:"files"`
}
```

`Files` es una lista de `File` (`catalog.go:139-145`), no de strings: cada artefacto tiene `url`,
`dest`, `size_mb`, `size_bytes` y `sha256`. `DefaultDims` vive **dentro** de `Specs`, no en
`Model`.

`models:` es una **lista** de entradas, igual que en el embebido. Escrito como **mapa**
(`models:` → `id:` como clave) no parsea: `cannot unmarshal !!map into []registry.Model`.

### El catálogo embebido

`catalog.yaml` tiene 185 líneas y **6 modelos**. Fragmento real:

```yaml
models:
  - id: qwen3-embed-0.6b
    name: Qwen3-Embedding 0.6B
    task: embedding
    tier: balanced
    default: true
    specs:
      dims: 1024
      default_dims: 512
      mrl: true
      ram_mb: 1600
    files:
      - url: https://huggingface.co/onnx-community/Qwen3-Embedding-0.6B-ONNX/resolve/main/onnx/model_int8.onnx
        dest: model.onnx
        size_mb: 585
        sha256: "6d0ea863f78b4a84afa3c7fcba1ec341572b5e28121aef77b7092b1dfdf679c7"
```

Los seis, con los valores tal como están en el archivo:

| `id` | `task` | `tier` | `default` | `dims` | `default_dims` | `ram_mb` | `max_tokens` |
|---|---|---|---|---|---|---|---|
| `qwen3-embed-0.6b` | embedding | balanced | sí | 1024 | 512 | 1600 | 4096 |
| `embeddinggemma-300m` | embedding | fast | no | 768 | 768 | 380 | 2048 |
| `bge-m3` | embedding | compat | no | 1024 | 1024 | 750 | 8192 |
| `e5-base` | embedding | fast | no | 768 | 768 | 800 | 512 |
| `bge-reranker-v2-m3-int8` | reranker | balanced | sí | — | — | 800 | 8192 |
| `qwen3-reranker-0.6b` | reranker | quality | no | — | — | 1600 | 8192 |

Los dos rerankers **no declaran `dims`**: `EffectiveDims()` les devuelve 0, y eso es la verdad
(un reranker puntúa pares, no vectores). `qwen3-reranker-0.6b` usa `rerank_format: qwen3` (el
prompt ChatML de la exportación sequence-classification); el resto, el par BGE vacío.

`max_tokens` es lo que **el export de ONNX aguanta**, no el máximo del paper. Para
`qwen3-embed-0.6b` son 4096: medido el 2026-11-19, 4099 tokens entran, 5120 no termina y 8195
falla con `Tile > 4 GiB` (ver `internal/embed/bugs.md`). `config.Validate` rechaza un
`chunking.max_tokens` mayor que ese número.

### `EffectiveDims()`

```go
func (m Model) EffectiveDims() int {
	if m.Specs.DefaultDims > 0 {
		return m.Specs.DefaultDims
	}
	return m.Specs.Dims
}
```

Es la dimensión que Argos pide cuando `index.dims` no está configurado. Para
`qwen3-embed-0.6b` da **512**, no 1024; para `bge-m3` da 1024.

**No confundir `Specs.Dims` con `EffectiveDims()`.** `Specs.Dims` es lo que el encoder puede
producir (dimensión nativa); `EffectiveDims()` es lo que Argos pide.

**El `0` de un reranker no es un dato que falta.** Como todo modelo de embedding declara sus dims
(`Validate` lo rechaza si no), en un catálogo validado el `0` significa **una sola cosa**: este
modelo no produce vectores. Para preguntar eso sin interpretar un número hay
`Model.ProducesVectors()`:

```go
func (m Model) ProducesVectors() bool { return m.Task == TaskEmbedding }
```

Un consumidor que tiene que decidir una dimensión de colección pregunta eso, en vez de adivinar
qué significa un `0`.

El truncado es MRL (Matryoshka Representation Learning): los modelos entrenados con MRL son
*prefix-consistent*, así que las primeras 512 dimensiones conservan la mayor parte de la señal.
Por eso `default_dims` es un campo de primera clase: es una decisión de indexado, no una
propiedad del modelo. El flag `mrl` existe justamente para distinguir el truncado legítimo del
peligroso: `cmd/argosctl/main.go` avisa cuando se trunca un modelo que **no** es MRL.

Dónde se usa `EffectiveDims()`:

- `internal/service/engine.go:177` y `internal/service/engine.go:674`: si `index.dims` es 0, usa
  `EffectiveDims()`.
- `internal/service/engine.go:584` y `internal/service/engine.go:589`: las dims candidatas del
  modelo cuando el target no las trae.

Y de ahí sale la clave del cache de embedders del engine: `embed:<model>/<dims>`. La clave lleva
**las dims efectivas**, no las nativas: cambiar `default_dims` en el catálogo cambia la clave y
obliga a cargar otra sesión. Es acople intencional — si las dims efectivas cambiaran sin cambiar
la clave, el cache devolvería vectores de otra dimensión y la colección quedaría con longitudes
mezcladas.

### Qué valida `Validate()` y qué no

`Validate` (`catalog.go:284-325`) chequea, en este orden: `id` no vacío, `id` sin duplicados,
`task` conocido (`embedding` o `reranker`), `name` no vacío, al menos un archivo, `tier` dentro
de `tierOrder`, URL de archivo `https://` y `dest` no vacío. Después, las dims: un modelo de
`task: embedding` **tiene que declarar `specs.dims`**, y `default_dims` no puede ser negativo ni
mayor que las dims nativas (`defaultDimsReason`). Al final, **exactamente un default por tarea**:
cero es un error (`task %q has no default model`) y dos también (`task %q has %d default models`).
`Default(task)` tiene que tener una respuesta y tiene que ser inequívoca.

Un `default_dims` **menor** que las dims nativas es legal: es el truncado MRL, un subespacio que
el modelo fue entrenado a soportar. Por eso la comparación es `>` y no `!=`.

### El default de una tarea

El catálogo tiene **exactamente un default por tarea** y ese default lo puede mover el archivo
del usuario:

| Quién pide el default | Alcance |
|---|---|
| Sección `models:` | Sólo un `id` que el catálogo **no** tiene. Es el modelo del usuario, no una copia del catálogo. |
| Sección `overrides:` | Cualquier modelo del catálogo, existente o no. |

La sección `models:` **no** puede mover el default de un `id` que el catálogo ya tiene: esa
sección es lo que escribe `argosctl models sync`, una copia del catálogo, y una copia que quedó
de una versión vieja no debe resucitar un default que el catálogo ya no tiene.

Reglas de arbitraje (`defaults.go`):

1. **`overrides:` gana sobre `models:`.** `models:` es lo que escribe la herramienta;
   `overrides:` es lo que escribe el usuario.
2. **Dentro de una sección gana la primera reclamación.** La segunda se avisa nombrando los
   dos modelos.
3. **Una reclamación mueve el default del task**: el que lo tenía deja de serlo, así que no
   pueden quedar dos.
4. **Una demotion sin sustituto se rechaza.** Poner `default: false` al único default de una
   tarea deja a la tarea sin default, y el catálogo garantiza uno: se avisa y el default no
   cambia. Para moverlo hay que reclamar el nuevo.

Un `id` agregado por el usuario con `default: true` **sí** cambia el default: el merge lo
arbitra con el resto del archivo y el que lo tenía lo pierde.

Ver también: `bugs.md` — los defectos verificados de este módulo y su estado final; `tests.md` — qué cubre cada test y qué falta; `catalog.yaml` — el catálogo embebido, fuente de todos los valores citados arriba.

## Qué NO hace

- **No descarga ni instala los pesos.** Eso es `internal/models`: `Store.Install` baja los
  archivos, verifica el `sha256` y escribe el directorio del modelo.
- **No decide qué modelo usa la aplicación.** Eso son los `defaults` de `internal/config`
  (`Defaults.Embedding`, `Defaults.Reranker`) y el subcomando `argosctl models use`.
- **No carga ONNX ni crea la sesión de inferencia.** Eso es `internal/embed` e `internal/rerank`.
- **No indexa ni escribe vectores.** Eso es `internal/ingest` sobre `internal/store/qdrant`.
- **No valida contra el disco.** Verificar que los bytes del modelo estén son los hashes es
  `models.Store.Verify`; el catálogo sólo valida sus propias reglas (ids, task, tier, URLs,
  dims, defaults).
- **No decide cuál de los dos catálogos usa el proceso.** `Load()` sólo sirve el embebido y
  `LoadFile` exige una ruta: elige el que arma el proceso. `LoadEffective()` es la que compone
  los dos, y es la que tienen que llamar las dos entradas.

## Features

### Catálogo embebido

- **Entrada:** nada — el YAML va incrustado en el binario.
- **Salida:** un `*Catalog` con las 6 entradas de `catalog.yaml`.
- **Errores:** `parse embedded catalogue: …` si el YAML no parsea (es un bug de build) y el
  error de `Validate` si el catálogo no cumple sus reglas.

### Catálogo del usuario (merge)

- **Entrada:** la ruta de `models.yaml`.
- **Salida:** el catálogo embebido con el archivo mergeado encima; los avisos salen por stderr
  (`aviso: <ruta>: <motivo>`).
- **Errores:** si el archivo **no existe**, `LoadFile` devuelve el error de lectura (quien pidió
  esa ruta tiene derecho a saberlo). Si existe pero está roto, **no es fatal**: se avisa, se
  ignora el archivo y se sirve el catálogo embebido.

### Catálogo efectivo

- **Entrada:** nada — la ruta del archivo del usuario sale de `UserCatalogPath()`.
- **Salida:** el catálogo embebido con el overlay del usuario aplicado; si no hay archivo, el
  embebido y nada más.
- **Errores:** los de `UserCatalogPath()` (no hay home resoluble) y los de `Load()`. Un archivo
  roto **no** es fatal: sale el aviso por stderr y se sirve el catálogo embebido.

### Consulta por id, por task y por default

- **Entrada:** un `id`, un `task` o nada.
- **Salida:** `Get` y `Default` devuelven una **copia** del `Model` (modificarla no corrompe el
  catálogo); `ByTask` devuelve la lista ordenada para mostrar; `Tasks` devuelve los tasks sin
  repetir y ordenados alfabéticamente.
- **Errores:** `Get` y `Default` envuelven `ErrNotFound` cuando no hay respuesta. El `Catalog`
  cero es usable y no hace panic: `Get` da el error, `ByTask` y `Tasks` dan `nil`.

### Dimensiones efectivas

- **Entrada:** un `Model` del catálogo.
- **Salida:** `EffectiveDims()` (la dimensión con la que se indexa) y `ProducesVectors()` (si el
  modelo emite vectores).
- **Errores:** ninguno. `EffectiveDims()` devuelve 0 para un modelo que no produce vectores.

### Rutas

- **Entrada:** el task (para el store) o la raíz de estado (para el catálogo del usuario).
- **Salida:** `StoreDir` devuelve `embeddings` o `rerankers`; `UserCatalogPath` y
  `UserCatalogPathIn` devuelven la ruta de `models.yaml`.
- **Errores:** `StoreDir` con un task desconocido da `unknown task %q`; `UserCatalogPath` sin
  home resoluble da error.

## Cómo lo consume otro módulo

```go
func Load() (*Catalog, error)
func LoadFile(path string) (*Catalog, error)
func LoadEffective() (*Catalog, error)
func Marshal(c Catalog) ([]byte, error)
func (c *Catalog) Get(id string) (Model, error)
func (c *Catalog) Default(task string) (Model, error)
func (c *Catalog) ByTask(task string) []Model
func (c *Catalog) Tasks() []string
func (c *Catalog) Merge(other Catalog)
func (c *Catalog) Validate() error
func (m Model) EffectiveDims() int
func (m Model) ProducesVectors() bool
func StoreDir(task string) (string, error)
func UserCatalogPath() (string, error)
func UserCatalogPathIn(root string) (string, error)
```

Tipos: `Catalog`, `Model`, `Specs`, `Prefixes`, `File`. Constantes: `TaskEmbedding`,
`TaskReranker`. Variable: `ErrNotFound`.

- **Qué recibe y qué devuelve:** `Load` no recibe nada y devuelve el catálogo embebido validado.
  `LoadFile` recibe una ruta y devuelve el catálogo mergeado (o el embebido con un aviso si el
  archivo está roto). `LoadEffective` no recibe nada y devuelve el catálogo que el proceso tiene
  que usar: el embebido con el overlay aplicado, o el embebido solo si no hay archivo. `Get` y
  `Default` devuelven una copia del `Model` encontrado.
- **Qué errores puede devolver y cuándo:** `ErrNotFound` envuelto cuando el `id` no existe o la
  tarea no tiene default; errores de validación del catálogo; error de lectura si la ruta del
  archivo del usuario no existe.
- **Estado propio:** ninguno. No hay cache: `Load()` re-parsea el YAML embebido en cada llamada
  (es barato y deliberado). El único estado en disco es el `models.yaml` del usuario.

Quién lo consume:

| Consumidor | Qué pide |
|---|---|
| `cmd/argosctl` | `LoadEffective`, `UserCatalogPath`, `Marshal` (escribe el override en `models sync`), `Get`, `ByTask` |
| `cmd/argosd` | `LoadEffective` (el daemon ve el catálogo del usuario) y `Model` para construir embedders y rerankers |
| `internal/service` | `Get`, `Default`, `EffectiveDims`, `Model`, `ErrNotFound` |
| `internal/models` | `StoreDir` (dónde va cada modelo), `Model`, `File` (qué descargar y con qué pin) |
| `internal/embed` | `Prefixes` (los prefijos asimétricos de E5 y Gemma) |
| `cmd/embedspike` | `Prefixes` |

## Archivos

Una fila por archivo `.go` de producción, con las líneas medidas.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `catalog.go` | 420 | Tipos del catálogo, carga y validación del YAML embebido, merge, el catálogo efectivo, consultas por id y por task | `Catalog`, `Model`, `Specs`, `Prefixes`, `File`, `Load`, `LoadFile`, `LoadEffective`, `Marshal`, `StoreDir`, `TaskEmbedding`, `TaskReranker`, `ErrNotFound` | — |
| `user.go` | 282 | Parsea el archivo del usuario (`models:` y `overrides:`), descarta las entradas inservibles y avisa de lo que no se aplicó | — (todo privado) | — |
| `override.go` | 207 | Aplica la sección `overrides:` sobre modelos que ya existen, con campos puntero para distinguir "no lo escribí" de "lo escribí en cero" | — (todo privado) | — |
| `defaults.go` | 203 | Arbitra quién queda como default de cada tarea entre las dos secciones del archivo del usuario | — (todo privado) | — |
| `path.go` | 83 | Resuelve la ruta del catálogo del usuario: raíz de estado de la config cargada y, si no hay, el home del entorno | `UserCatalogPath`, `UserCatalogPathIn` | `internal/config` |

Además del código: `catalog.yaml` (185 líneas) es el catálogo embebido, la fuente de todos los
valores citados arriba. `yaml.v3` es la única dependencia externa, y sólo para parsear.

### Bloques de `catalog.go`

| Bloque | Qué resuelve |
|---|---|
| `Load` | Parsea el YAML embebido y lo valida. No toca el disco. |
| `LoadFile` | Parsea el archivo del usuario, lo mergea sobre el embebido y revalida el catálogo entero. |
| `LoadEffective` | El catálogo que el proceso tiene que usar: el embebido con el overlay del usuario aplicado, si el archivo existe. |
| `Marshal` | Renderiza un catálogo a YAML: es lo que usa `argosctl models sync` para escribir el override. |
| `Catalog.Merge` | Aplica el archivo del usuario: sólo pines para ids existentes, entrada completa para ids nuevos. |
| `Catalog.Validate` | Las reglas del catálogo: ids, task, tier, archivos, dims y un único default por task. |
| `Catalog.Get` / `Catalog.Default` | Consultas por id y por default del task; envuelven `ErrNotFound`. |
| `Catalog.ByTask` / `Catalog.Tasks` | Listados ordenados para mostrar. |
| `StoreDir` | Mapea un task al subdirectorio del store: `embeddings` o `rerankers`. |

### Archivos de prueba

No son filas de código de producción, pero son parte del paquete:

| Archivo | Líneas | Qué prueba |
|---|---|---|
| `bugfix_test.go` | 154 | Regresiones de los bugs ya cerrados del módulo |
| `catalog_extra_test.go` | 824 | Merge, overrides, entradas inválidas y defaults por task |
| `catalog_test.go` | 160 | `Load`, `Validate`, `Get`, `Default`, `ByTask`, `Tasks` |
| `default_dims_test.go` | 130 | `default_dims` negativo, mayor que las dims nativas, y su relación con `EffectiveDims` |
| `defaults_test.go` | 170 | Arbitraje del default entre las dos secciones del archivo |
| `dims_test.go` | 189 | Un modelo de embedding tiene que declarar dims; un reranker no |
| `effective_dims_test.go` | 122 | `EffectiveDims` y `ProducesVectors` |
| `effective_test.go` | 158 | `LoadEffective`: sin overlay, con overlay, con archivo roto y sin home |
| `override_test.go` | 211 | La sección `overrides:` y sus campos puntero |
| `path_test.go` | 114 | `UserCatalogPath` y `UserCatalogPathIn` |

## Decisiones

### El catálogo es dato, no código

- **Por qué:** el binario tiene que funcionar sin red el primer día. Un YAML embebido no puede
  faltar ni corromperse en disco, y cambiar el catálogo no requiere recompilar.
- **Alternativa descartada:** un catálogo en el home del usuario como fuente de verdad. El
  primer arranque no tendría catálogo y el error aparecería lejos de la causa.
- **Costo:** cambiar el catálogo exige una versión nueva del binario.

### Un id existente toma sólo pines

- **Por qué:** la sección `models:` es lo que escribe `argosctl models sync`, o sea una **copia**
  del catálogo. Si el merge tomara su metadata, una copia que quedó de una versión vieja
  resucitaría tiers, presupuestos de RAM y defaults que el catálogo ya no tiene.
- **Alternativa descartada:** tomar la metadata completa de la entrada del usuario y avisar.
  Es exactamente lo que hace la sección `overrides:`, que es donde el usuario escribe a mano.
- **Costo:** dos secciones con trabajos distintos, y el usuario tiene que saber cuál usar.

### Los overrides son punteros

- **Por qué:** "no lo escribí" y "lo escribí en cero" tienen que ser distinguibles. Con punteros,
  nil significa "dejá el valor del catálogo" y un puntero a cero significa "esto vale cero".
- **Alternativa descartada:** un valor plano con un sentinel. Un sentinel choca con los valores
  legítimos que el usuario pueda querer poner.
- **Costo:** el tipo de override no se parece al `Model` y hay que mantener las dos listas de
  campos en sincronía.

### Un default por task, garantizado

- **Por qué:** `Default(task)` tiene que tener una respuesta y tiene que ser inequívoca. Dos
  defaults la responderían por orden de slice, que es un accidente y no una decisión; cero
  defaults la harían fallar con `ErrNotFound`, que parece un bug del catálogo cuando es un bug
  del archivo.
- **Alternativa descartada:** dejar que el archivo del usuario pueda dejar una tarea sin default.
- **Costo:** una demotion sin sustituto se rechaza, y el usuario tiene que reclamar el nuevo
  default para poder moverlo.

### `Load()` no cachea y no mergea el archivo del usuario

- **Por qué:** el catálogo embebido no puede fallar y `Load()` es la función que lo sirve. Cachear
  ahorraría unos microsegundos y complicaría el caso de un catálogo editado entre llamadas.
- **Alternativa descartada:** una función única que cargara ambos y un cache. Ocultaría el
  archivo del usuario detrás de un nombre que no lo dice.
- **Costo:** el que carga tiene que elegir; `LoadEffective()` es la que compone los dos y la
  que usan las dos entradas.

### Las dos entradas cargan el mismo catálogo

- **Por qué:** el daemon que responde las búsquedas y el CLI que indexa tienen que ver el mismo
  catálogo. Con dos funciones distintas, indexabas con uno y servías con otro.
- **Alternativa descartada:** que cada entrada elija por su cuenta (`Load` en el daemon,
  `LoadFile` en el CLI).
- **Costo:** `LoadEffective()` es la que decide, y un overlay roto se avisa en vez de cortar el
  servicio.

### El directorio del store lo decide el task

- **Por qué:** el store es el único que sabe dónde vive cada modelo, y el task es la única
  propiedad que separa un embedder de un reranker.
- **Alternativa descartada:** el `id` como directorio único, mezclando los dos tipos.
- **Costo:** el store tiene que conocer la convención de nombres del catálogo (`StoreDir`).
