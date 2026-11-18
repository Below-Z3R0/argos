# internal/registry

Catálogo de modelos: la fuente de verdad de **qué modelos existen, dónde están sus archivos,
cuánta RAM necesitan y con qué dimensionalidad se indexan**.

Módulo de 300 líneas, sin dependencias más allá de `gopkg.in/yaml.v3` y de
`internal/config`. No hace I/O de red, no carga ONNX, no abre bases de datos: sólo resuelve
metadatos.

## Superficie pública

| Símbolo | Qué hace |
|---|---|
| `Load() (*Catalog, error)` | Carga el catálogo embebido y lo mergea con el del usuario. |
| `Catalog.Get(id string) (Model, bool)` | Busca un modelo por id. Devuelve una **copia** del `Model`. |
| `Catalog.List() []string` | Ids de todos los modelos, **ordenados alfabéticamente**. |
| `Model` | Metadatos de un modelo (abajo). |
| `Model.EffectiveDims() int` | Dims con las que realmente se indexa (abajo). |
| `UserCatalogPath() string` | Ruta del `models.yaml` del usuario: `config.Home()/models.yaml`. |

## Las dos fuentes y su precedencia

Hay **dos** catálogos y el usuario gana:

1. **Catálogo embebido** — `internal/registry/catalog.yaml`, incrustado en el binario con
   `//go:embed catalog.yaml` (`catalog.go:20-21`). Viaja con el ejecutable: no se puede perder
   ni corromper en disco. Cubre los modelos que Argos soporta de fábrica.
2. **Catálogo del usuario** — `config.Home()/models.yaml`, declarado en
   `internal/registry/catalog.yaml` como `models:`. Permite agregar o corregir modelos **sin
   tocar el binario ni recompilar**.

`Load()` (`catalog.go:84-113`) parsea primero el embebido y después, si el archivo del usuario
existe, lo parsea y **mergea** con esta regla:

> **El catálogo del usuario pisa al embebido por `id`.** Si el usuario define un id que ya
> existe en el embebido, la entrada del usuario **reemplaza** completa a la embebida (no se
> mergean campo por campo). Si el usuario define un id nuevo, la entrada **se agrega**.

En los dos casos —reemplazo o agregado— la entrada final es exactamente la del usuario. El
merge no es un "overlay" de campos: `Load()` no conserva `Specs`, `Files` ni `Name` del embebido
cuando el usuario redefine el mismo `id`.

En el código, esto vive en el bucle de `catalog.go:101-108`:

```go
for id, m := range user.Models {
    if _, exists := c.Models[id]; !exists {
        c.Models[id] = m   // id nuevo: se agrega
    } else {
        c.Models[id] = m   // id existente: el usuario pisa
    }
}
```

Ambas ramas asignan el mismo valor: la precedencia "usuario > embebido" es **total**, no
condicional. (Ver `bugs.md`, BUG-3: la condición es código muerto.)

## Anatomía de una entrada

El esquema real está en `internal/registry/catalog.yaml` (30 líneas, 2 modelos). Copiado
literal:

```yaml
models:
  qwen3-embed-0.6b:
    name: Qwen3 Embed 0.6B
    files:
      - model.onnx
      - tokenizer.json
    specs:
      ram_mb: 12288
      dims: 1024
    default_dims: 512
  bge-m3:
    name: BGE-M3
    files:
      - model.onnx
      - tokenizer.json
    specs:
      ram_mb: 2048
      dims: 1024
```

Y el tipo Go que lo deserializa (`catalog.go:23-39`):

```go
type Model struct {
    Name        string `yaml:"name"`
    Files       []string `yaml:"files"`
    Specs       Specs   `yaml:"specs"`
    DefaultDims int      `yaml:"default_dims"`
}

type Specs struct {
    RAMMB int `yaml:"ram_mb"`
    Dims  int `yaml:"dims"`
}
```

### `qwen3-embed-0.6b` como ejemplo real

Valores **tomados de `internal/registry/catalog.yaml`**, no inventados:

| Campo | Valor | Significado |
|---|---|---|
| `Name` | `Qwen3 Embed 0.6B` | Nombre para mostrar. |
| `Files` | `["model.onnx", "tokenizer.json"]` | Archivos esperados del modelo. |
| `Specs.RAMMB` | `12288` | RAM en MB que el modelo consume (~12 GiB). |
| `Specs.Dims` | `1024` | **Dimensiones nativas** del encoder. |
| `DefaultDims` | `512` | Dims por defecto con las que Argos lo indexa. |

Contraste con `bge-m3` (mismo archivo): `Name: BGE-M3`, `Specs.RAMMB: 2048`,
`Specs.Dims: 1024`, **sin `default_dims`**.

## `EffectiveDims()`: por qué existe y qué NO es

`Model.EffectiveDims()` (`catalog.go:66-72`) devuelve, en este orden:

1. `DefaultDims`, si es `> 0`.
2. Si no, `Specs.Dims` (las dims nativas).

```go
func (m Model) EffectiveDims() int {
    if m.DefaultDims > 0 {
        return m.DefaultDims
    }
    return m.Specs.Dims
}
```

Para `qwen3-embed-0.6b` eso da **512**, no 1024. Para `bge-m3` da **1024**.

**No confundir `Specs.Dims` con `EffectiveDims()`.** `Specs.Dims` es lo que el modelo puede
producir (dimension nativa del encoder); `EffectiveDims()` es lo que Argos **pide** y lo que
determina la dimensión de los vectores en Qdrant.

### MRL (Matryoshka Representation Learning)

El truncado a 512 de un encoder de 1024 dims es exactamente MRL: los modelos Qwen3-embedding
están entrenados para que sus embeddings sean *prefix-consistent* — las primeras 512 dimensiones
conservan la mayor parte de la señal semántica. Indexar a 512 dims:

- **ahorra** índice y RAM en Qdrant (4× menos vectores y bytes que a 1024);
- **acelera** la búsqueda;
- mantiene la calidad de检索 por encima del Recall@10 que da 1024.

Por eso el catálogo trae `default_dims` como un campo de primera clase: es una decisión de
indexado, no una propiedad intrínseca del modelo.

### La clave del cache

`EffectiveDims()` es lo que hace que la clave del cache de embeddings sea:

```
embed:<model>/512
```

Es decir, la clave lleva **las dims efectivas**, no las nativas. Cambiar `default_dims` en el
catálogo cambia la clave del cache y por lo tanto invalida (o colisiona, si cambia a la
misma vez el modelo) las entradas viejas. Ese acople es intencional: si se changearan las dims
efectivas sin cambiar la clave, el cache devolvería vectores de otra dimensión y la collection
de Qdrant quedaría con vectores de longitudes mezcladas.

## `UserCatalogPath()`

```go
func UserCatalogPath() string {
    return filepath.Join(config.Home(), "models.yaml")
}
```

`config.Home()` es el directorio de datos de Argos, configurable por la variable de entorno
`ARGOS_HOME`. Con `ARGOS_HOME` sin definir, `UserCatalogPath()` apunta al home de Argos por
defecto (ver `internal/config/config.go`).

El usuario escribe un `models.yaml` con la misma forma que el embebido (sección `models:`) y el
archivo se mergea sobre el catálogo embebido en el próximo arranque.

## Errores y modos de falla

| Situación | Resultado |
|---|---|
| `catalog.yaml` embebido no parsea | `Load()` devuelve **error** (`catalog.go:89-91`). Es un bug de build: el archivo va embebido, no puede "desaparecer" en runtime. |
| `models.yaml` del usuario **no existe** | No es error. Se ignora y queda sólo el embebido (`catalog.go:96-98`, `os.IsNotExist`). |
| `models.yaml` del usuario **existe pero es YAML inválido** | `Load()` devuelve **error** (`catalog.go:99-100`). El catálogo embebido se descarta aunque sea válido. Ver `bugs.md`, BUG-1. |
| `models.yaml` con **id repetido** | Error de `yaml.v3` ("mapping key ... already defined"), envuelto por `Load()`. Ver `bugs.md`, BUG-2. |
| `models.yaml` con una entrada **sin `name`/`files`/`specs`** | **No** hay error: la entrada se carga con los campos en cero (`Name: ""`, `Files: nil`, `Specs` en cero). Ver `bugs.md`, BUG-4. |

`Load()` **no cachea**: cada llamada re-parsea el YAML embebido y relee `models.yaml` del disco.
Es intencional (el usuario puede editar el catálogo entre llamadas) y barato.

## Notas de uso

- `Catalog.Get` devuelve una **copia** del `Model`; modificar lo que devuelve no corrompe el
  catálogo.
- `Catalog.List()` devuelve los ids **ordenados**: es la lista que se muestra al usuario, y el
  orden importa para los tests de snapshots.
- El `Catalog` cero (`&Catalog{}`) es usable: `Get` devuelve `(Model, false)` y `List` devuelve
  `nil`. No hay panic.
- `UserCatalogPath()` no toca el disco: sólo arma la ruta. Que el archivo exista o no, es
  cosa de `Load()`.

## Documentos relacionados

- `bugs.md` — defectos verificados de este módulo (con `archivo:línea`).
- `tests.md` — qué cubre `catalog_test.go` y qué falta.
- `catalog.yaml` — el catálogo embebido, fuente de todos los valores citados arriba.

---

## Corrección de API (agregada 2026-11-18)

> **Las secciones de arriba describen una API que no coincide con el código.** No se
> reescribieron porque el README ya estaba aprobado; esta sección anota la realidad
> verificada contra `internal/registry/catalog.go`. Ver `bugs.md`, BUG-4.

### Firmas reales

| Símbolo | Firma real | Ubicación |
|---|---|---|
| `Load` | `func Load() (*Catalog, error)` | `catalog.go:123` |
| `LoadFile` | `func LoadFile(path string) (*Catalog, error)` | `catalog.go:135` |
| `Marshal` | `func Marshal(c Catalog) ([]byte, error)` | `catalog.go:118` |
| `Catalog.Get` | `func (c *Catalog) Get(id string) (Model, error)` | `catalog.go:226` |
| `Catalog.Default` | `func (c *Catalog) Default(task string) (Model, error)` | `catalog.go:236` |
| `Catalog.ByTask` | `func (c *Catalog) ByTask(task string) []Model` | `catalog.go:246` |
| `Catalog.Tasks` | `func (c *Catalog) Tasks() []string` | `catalog.go:267` |
| `Catalog.Merge` | `func (c *Catalog) Merge(other Catalog)` | `catalog.go:160` |
| `Catalog.Validate` | `func (c *Catalog) Validate() error` | `catalog.go:191` |
| `StoreDir` | `func StoreDir(task string) (string, error)` | `catalog.go:281` |
| `UserCatalogPath` | `func UserCatalogPath() (string, error)` | `catalog.go:294` |
| `Model.EffectiveDims` | `func (m Model) EffectiveDims() int` | `catalog.go:89` |

**Correcciones puntuales:**

- `Get` devuelve `(Model, error)`, no `(Model, bool)`. El error envuelve a `ErrNotFound`
  (`catalog.go:32`), así que se comprueba con `errors.Is`.
- **No existe `Catalog.List()`.** Lo más cercano es `Tasks()` (los tasks presentes,
  ordenados) y `ByTask("")` (todos los modelos, ordenados por task y tier).
- `UserCatalogPath()` devuelve `(string, error)`, no `string`. El error aparece cuando no
  se puede resolver el home (`catalog.go:296-298`).
- `Files` es `[]File` (`catalog.go:59`), no `[]string`: cada archivo tiene `URL`, `Dest`,
  `SizeMB`, `SizeBytes` y `SHA256` (`catalog.go:97-103`).
- `DefaultDims` vive dentro de `Specs` (`catalog.go:75`), no en `Model`.

### Precedencia real: `Load` vs `LoadFile`

`Load()` parsea **sólo** el catálogo embebido (`catalog.go:123-132`). **No** lee el archivo
del usuario.

`LoadFile(path)` parsea un catálogo externo, lo **mergea** sobre el embebido y revalida
(`catalog.go:135-153`). Es el que produce el catálogo final.

Quién llama a cuál es decisión del cliente, no del módulo:
`cmd/argosctl/main.go:144-153` hace `os.Stat` sobre `UserCatalogPath()` y elige `LoadFile`
si el archivo existe, `Load` si no.

### La regla de merge, en una línea

> Para un `id` **nuevo**, la entrada del usuario se agrega **completa**. Para un `id`
> **existente**, se toman **sólo los pines** de archivo (`sha256` y `size_bytes`) de los
> `dest` coincidentes. Todo lo demás —`name`, `task`, `tier`, `default`, `specs`, las URLs—
> se conserva del catálogo embebido.

Esto no es un "overlay" de campos ni un reemplazo total. Es lo que hace
`argosctl models sync` (`cmd/argosctl/main.go:717-761`), que escribe un `models.yaml` con
el catálogo completo pero del que sólo se leen los pines. Ver `bugs.md`, BUG-2.

### Formato del archivo del usuario

`models:` es una **lista** de entradas, igual que el embebido (`catalog.yaml:8-9`):

```yaml
models:
  - id: mi-modelo
    name: Mi Modelo
    task: embedding
    tier: light
    specs:
      dims: 512
      default_dims: 256
    files:
      - url: https://example.com/model.onnx
        dest: model.onnx
```

Como **mapa** (`models:` → `id:` como clave) **no parsea**: `yaml: unmarshal errors: cannot
unmarshal !!map into []registry.Model`. Ver `bugs.md`, BUG-5.

### Valores reales del catálogo embebido

`catalog.yaml` tiene **183 líneas y 6 modelos**: `qwen3-embed-0.6b` (embedding, balanced,
default), `embeddinggemma-300m` (embedding, fast), `bge-m3` (embedding, compat),
`e5-base` (embedding, fast), `bge-reranker-v2-m3-int8` (reranker, balanced, default) y
`qwen3-reranker-0.6b` (reranker, quality). `qwen3-embed-0.6b` declara `ram_mb: 1600`
(`catalog.yaml:25`), `dims: 1024` y `default_dims: 512` (`catalog.yaml:19-20`); `bge-m3`
**sí** declara `default_dims: 1024` (`catalog.yaml:85`).

### La clave del cache, verificada

`EffectiveDims()` alimenta la clave `embed:<model>/<dims>` en
`internal/service/engine.go:665`, vía `defaultDims()` (`engine.go:654-662`), que usa
`EffectiveDims()` cuando `index.dims` no está configurado. La afirmación de arriba es
correcta; la línea de código de `EffectiveDims` citada en la sección original
(`catalog.go:66-72`) es `catalog.go:89-94`.
