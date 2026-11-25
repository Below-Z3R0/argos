# internal/registry

Catálogo de modelos: la fuente de verdad de **qué modelos existen, qué archivos los componen,
cuánta RAM necesitan y con qué dimensionalidad se indexan**.

Es un módulo de datos, 300 líneas, con dos únicas dependencias: `gopkg.in/yaml.v3` para parsear
y `internal/config` para resolver el home. **No hace I/O de red, no carga ONNX, no abre bases de
datos y no valida contra el disco**: sólo resuelve metadatos y los valida contra las reglas del
propio catálogo.

## Las dos fuentes y quién las lee

Hay dos catálogos y son cosas distintas:

1. **Catálogo embebido** — `internal/registry/catalog.yaml`, incrustado en el binario con
   `//go:embed catalog.yaml` (`catalog.go:21-22`). Viaja con el ejecutable: no se puede perder
   ni corromper en disco.
2. **Catálogo del usuario** — `config.Home()/models.yaml`, el override opcional.

Lo que **no** existe es una función que cargue ambos a la vez. Hay dos:

| Función | Qué carga | Mergea el del usuario |
|---|---|---|
| `Load()` | Sólo el embebido (`catalog.go:123-132`) | No |
| `LoadFile(path)` | El embebido **más** el archivo de `path` (`catalog.go:135-153`) | Sí |

`LoadFile` lee el archivo, parsea el embebido, aplica `Merge` sobre el resultado y **revalida**
el catálogo entero. `Load()` no toca el disco: re-parsea el YAML embebido en cada llamada.

Quién usa cuál es decisión del cliente, no del módulo. `cmd/argosctl/main.go:144-153` hace
`os.Stat` sobre `UserCatalogPath()` y elige `LoadFile` si el archivo existe, `Load` si no.
`cmd/argosd/main.go:46` llama `Load()` y por lo tanto **el daemon nunca ve el catálogo del
usuario** (ver `bugs.md`, BUG-9).

## La regla de merge, exacta

El archivo del usuario (`config.Home()/models.yaml`) tiene **dos secciones** con trabajos
distintos:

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

`Merge` (`catalog.go:160-205`) no es un overlay de campos ni un reemplazo total:

> Para un `id` **nuevo**, la entrada del usuario se agrega **completa**.
> Para un `id` **existente**, se toman **sólo los pines** de archivo (`sha256` y `size_bytes`)
> de los `dest` coincidentes. Todo lo demás —`name`, `task`, `tier`, `default`, `specs`,
> `prefixes`, las URLs— se conserva del catálogo embebido.

Los pines se matchean por `dest`. Un `dest` del archivo del usuario que no existe en la entrada
base se descarta, y un pin vacío (`sha256: ""` o `size_bytes: 0`) **no** pisa el valor que ya
tenía. La intención está en el comentario del código (`catalog.go:155-159`): una copia obsoleta
del catálogo no debe resucitar tiers viejos, presupuestos de RAM ni defaults.

`mergeOverrides` (`override.go`) es el otro camino: la sección `overrides:` **sí** cambia la
metadata de un modelo existente. Cada campo es un puntero, así que "no lo escribí" (nil) deja
el valor del catálogo y "lo escribí en cero" lo pisa. Los `files` de un override siguen siendo
sólo pines: las URLs las decide el catálogo. Un `id` que el catálogo no tiene es un error: el
archivo se ignora con un aviso y el catálogo embebido sigue sirviendo.

Si un `models:` define metadata de un modelo que ya existe, el cambio se descarta (una copia
obsoleta no puede resucitar tiers viejos) **pero con aviso**: el archivo dice qué campo se
descartó y que la sección para eso es `overrides:`.

## Anatomía de una entrada

El tipo Go que deserializa el YAML (`catalog.go:35-103`):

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

`Files` es una lista de `File` (`catalog.go:97-103`), no de strings: cada artefacto tiene `url`,
`dest`, `size_mb`, `size_bytes` y `sha256`. `DefaultDims` vive **dentro** de `Specs`, no en
`Model`.

`models:` es una **lista** de entradas, igual que en el embebido (`catalog.go:38`,
`catalog.yaml:8-9`). Escrito como **mapa** (`models:` → `id:` como clave) no parsea:
`cannot unmarshal !!map into []registry.Model` (ver `bugs.md`, BUG-5).

## El catálogo embebido

`catalog.yaml` tiene 183 líneas y **6 modelos**. Fragmento real:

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
| `qwen3-embed-0.6b` | embedding | balanced | sí | 1024 | 512 | 1600 | 32768 |
| `embeddinggemma-300m` | embedding | fast | no | 768 | 768 | 380 | 2048 |
| `bge-m3` | embedding | compat | no | 1024 | 1024 | 750 | 8192 |
| `e5-base` | embedding | fast | no | 768 | 768 | 800 | 512 |
| `bge-reranker-v2-m3-int8` | reranker | balanced | sí | — | — | 800 | 8192 |
| `qwen3-reranker-0.6b` | reranker | quality | no | — | — | 1600 | 8192 |

Los dos rerankers **no declaran `dims`**: `EffectiveDims()` les devuelve 0 (ver `bugs.md`,
BUG-11). `qwen3-reranker-0.6b` usa `rerank_format: qwen3` (el prompt ChatML de la exportación
sequence-classification); el resto, el par BGE vacío.

## La API

Todas las firmas, copiadas de `catalog.go`:

| Símbolo | Qué hace |
|---|---|
| `Load() (*Catalog, error)` | Parsea el catálogo **embebido** y lo valida. No lee el archivo del usuario. |
| `LoadFile(path string) (*Catalog, error)` | Parsea el embebido, le mergea el de `path` y revalida todo. |
| `Marshal(c Catalog) ([]byte, error)` | Renderiza un catálogo a YAML. Es lo que usa `argosctl models sync` para escribir el override. |
| `func (c *Catalog) Get(id string) (Model, error)` | Devuelve la entrada con ese `id`. Si no está, error que envuelve `ErrNotFound`. |
| `func (c *Catalog) Default(task string) (Model, error)` | Devuelve la entrada con `default: true` de esa tarea. Error si no hay ninguna. |
| `func (c *Catalog) ByTask(task string) []Model` | Los modelos de una tarea, ordenados para mostrar. `task` vacío devuelve todos. |
| `func (c *Catalog) Tasks() []string` | Los tasks presentes en el catálogo, sin repetir y ordenados alfabéticamente. |
| `func (c *Catalog) Merge(other Catalog)` | Aplica los overrides del usuario. Sólo pines para ids existentes; entrada completa para ids nuevos. |
| `func (c *Catalog) Validate() error` | Chequea el catálogo: id, duplicados, task, name, files, tier, URL https, `dest`, dims, `default_dims` contra las dims nativas y un default por tarea. |
| `func (m Model) EffectiveDims() int` | Las dims con las que se indexa ese modelo si el usuario no configuró otras. `0` si el modelo no produce vectores. |
| `func (m Model) ProducesVectors() bool` | Si el modelo emite vectores. La forma explícita de preguntar lo que un `0` de `EffectiveDims()` significa. |
| `StoreDir(task string) (string, error)` | Mapea un task al subdirectorio del store: `embeddings` o `rerankers`. |
| `UserCatalogPath() (string, error)` | La ruta del override: `config.Home()/models.yaml`. |

Tipos: `Catalog`, `Model`, `Specs`, `Prefixes`, `File`. Constantes: `TaskEmbedding`,
`TaskReranker`. Variable: `ErrNotFound`.

`Get` y `Default` devuelven una **copia** del `Model`: modificarla no corrompe el catálogo.
El `Catalog` cero es usable y no hace panic: `Get` devuelve el error de `ErrNotFound`,
`ByTask` devuelve `nil` y `Tasks` devuelve `nil`.

## `EffectiveDims()`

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

**El `0` de un reranker no es un dato que falta.** Un reranker puntúa pares y no produce
vectores, así que `EffectiveDims()` devuelve `0` y eso es la verdad. Como todo modelo de
embedding declara sus dims (`Validate` lo rechaza si no), en un catálogo validado el `0`
significa **una sola cosa**: este modelo no produce vectores. Para preguntar eso sin
interpretar un número hay `Model.ProducesVectors()`:

```go
func (m Model) ProducesVectors() bool { return m.Task == TaskEmbedding }
```

Un consumidor que tiene que decidir una dimensión de colección pregunta eso, en vez de
adivinar qué significa un `0`.

El truncado es MRL (Matryoshka Representation Learning): los modelos entrenados con MRL son
*prefix-consistent*, así que las primeras 512 dimensiones conservan la mayor parte de la señal.
Por eso `default_dims` es un campo de primera clase: es una decisión de indexado, no una
propiedad del modelo. El flag `mrl` existe justamente para distinguir el truncado legítimo del
peligroso: `cmd/argosctl/main.go:1534-1537` avisa cuando se trunca un modelo que **no** es MRL.

Dónde se usa `EffectiveDims()`:

- `internal/service/engine.go:654-662` (`defaultDims`): si `index.dims` es 0, usa
  `EffectiveDims()`.
- `internal/service/engine.go:165-169` (`Resolve`): el target por defecto toma las mismas dims.
- `cmd/argosctl/main.go:1574-1579` (`effectiveDims`): el override explícito gana.

Y de ahí sale la clave del cache de embedders del engine:
`embed:<model>/<dims>` (`internal/service/engine.go:665`). La clave lleva **las dims efectivas**,
no las nativas: cambiar `default_dims` en el catálogo cambia la clave y obliga a cargar otra
sesión. Es acople intencional — si las dims efectivas cambiaran sin cambiar la clave, el cache
devolvería vectores de otra dimensión y la colección quedaría con longitudes mezcladas.

## Errores y modos de falla

| Situación | Resultado |
|---|---|
| El YAML embebido no parsea | `Load()` devuelve error (`catalog.go:126-127`). Es un bug de build: el archivo va embebido. |
| El YAML embebido no valida | `Load()` devuelve el error de `Validate` (`catalog.go:128-130`). |
| `models.yaml` **no existe** | `LoadFile` devuelve el error de `os.ReadFile` — un `*PathError` crudo, no un mensaje amigable. Quien debe decidir es el cliente (`os.Stat` primero). |
| `models.yaml` existe pero es YAML inválido | `LoadFile` devuelve error (`catalog.go:141-143`), envuelto con la ruta. El catálogo embebido se descarta aunque sea válido (ver `bugs.md`, BUG-1). |
| `models.yaml` con un `id` repetido | No da error: `Merge` colapsa los duplicados antes de que `Validate` los vea. Gana la primera entrada, con los pines de la última (ver `bugs.md`, BUG-3). |
| `models.yaml` con una entrada sin `name` o sin `files` | Error de `Validate` y **falla la carga entera**: no se sirve ni el catálogo embebido. |
| `models.yaml` con campos mal escritos | Se ignoran en silencio: el parser no usa `KnownFields` (ver `bugs.md`, BUG-6). |
| `Get` con un `id` inexistente | Error que envuelve `ErrNotFound`; se comprueba con `errors.Is`. |
| `Default` sin default para el task | Error que envuelve `ErrNotFound`. |
| `StoreDir` con un task desconocido | Error `unknown task`. |
| `UserCatalogPath` sin home resoluble | Error: no se puede determinar `config.Home()`. |

`Load()` **no cachea**: cada llamada re-parsea el YAML embebido. Es barato y deliberado.

## Qué valida `Validate()` y qué no

`Validate` (`catalog.go:219-266`) chequea, en este orden: `id` no vacío, `id` sin duplicados,
`task` conocido (`embedding` o `reranker`), `name` no vacío, al menos un archivo, `tier` dentro
de `tierOrder`, URL de archivo `https://` y `dest` no vacío. Y al final, **exactamente un
default por tarea**: cero es un error (`task %q has no default model`) y dos también
(`task %q has %d default models`). `Default(task)` tiene que tener una respuesta y tiene que
ser inequívoca.

Lo que **no** chequea, y es una limitación conocida:

- Que `default_dims` no supere las dims nativas (BUG-7). El síntoma aparece en el embedder,
  no en la validación.

Un modelo de `task: embedding` **tiene que declarar `specs.dims`**: sin dims no produce
vectores. `Validate` lo rechaza (`model %q has no dims`). Un reranker no necesita dims:
no produce vectores.

En el archivo del usuario, una entrada nueva sin dims **no invalida el archivo entero**:
se descarta con un aviso que nombra el modelo y el campo, y el resto del archivo sigue
sirviendo (los pines de los otros modelos no se pierden). Un `override:` que dejaría al
modelo sin dims también se descarta con un aviso, y el catálogo conserva sus dims.

## El default de una tarea

El catálogo tiene **exactamente un default por tarea** y ese default lo puede mover el
archivo del usuario:

| Quién pide el default | Alcance |
|---|---|
| Sección `models:` | Sólo un `id` que el catálogo **no** tiene. Es el modelo del usuario, no una copia del catálogo. |
| Sección `overrides:` | Cualquier modelo del catálogo, existente o no. |

La sección `models:` **no** puede mover el default de un `id` que el catálogo ya tiene: esa
sección es lo que escribe `argosctl models sync`, una copia del catálogo, y una copia que
quedó de una versión vieja no debe resucitar un default que el catálogo ya no tiene. Por eso
`default: true` en `models:` sobre un `id` existente se avisa como campo descartado (ver
`overrides:` más arriba).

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

## Documentos relacionados

- `bugs.md` — 12 defectos verificados de este módulo, con `archivo:línea`.
- `tests.md` — qué cubre `catalog_test.go` y `catalog_extra_test.go`, y qué falta.
- `catalog.yaml` — el catálogo embebido, fuente de todos los valores citados arriba.
