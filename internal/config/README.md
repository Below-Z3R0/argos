# `internal/config`

## Qué es y por qué existe

Resuelve **dónde vive cada cosa** —el home de estado, el archivo de configuración, el vault, el
checkout del compose— y **valida** que los valores que llegan sean usables antes de que fallen
más tarde, con un error peor.

Es un módulo sin dependencias internas: sólo `gopkg.in/yaml.v3` para leer y escribir el archivo.
No hay flags globales ni subcomando `config`: `argosctl` y `argosd` resuelven la configuración al
arrancar y de ahí en adelante trabajan con el struct en memoria.

```go
path, err := config.FilePath()   // dónde está el config.yaml
cfg, err := config.Load(path)    // defaults + archivo, ya validado
```

El archivo es YAML. Un valor ausente cae al default, un valor inválido es un error de carga, y
guardar es atómico: un crash a mitad de escritura nunca deja un config truncado.

### Las tres capas y cuál gana

| Capa | Qué es | Dónde vive |
|---|---|---|
| **Default** | El valor de fábrica de cada campo | `Default()` |
| **Archivo** | `config.yaml` sobre el disco | `Load(path)` |
| **Env** | Override de despliegue de siete claves | `applyEnv()`, después del archivo |

La precedencia real es:

> **env > archivo > default**, con dos excepciones: la *ruta del archivo* y la
> *ruta por defecto* las manda el env, y eso ocurre **antes** de leer.

Es mecánica: `Load()` construye el struct con `Default()` (que **no** consulta el
env), decodifica el documento sobre ese struct y recién ahí aplica el entorno
con `applyEnv()`. El decoder sólo escribe las claves presentes en el documento;
las ausentes conservan el default. Por lo tanto, una clave del archivo le gana
al default, y una variable del entorno le gana al archivo.

Consecuencias medibles:

- `ARGOS_QDRANT_URL=http://qdrant:6334` + `qdrant.url: 127.0.0.1:6334` en el archivo → gana
  **el env** (`qdrant:6334`).
- `ARGOS_HOME=/mnt/datos/argos` + `paths.home: /srv/argos` en el archivo → `cfg.Paths.Home` es
  `/mnt/datos/argos`, aunque el archivo se haya leído desde `/mnt/datos/argos/config.yaml`.

Es la convención de cualquier despliegue: el entorno sobrescribe lo persistido
sin editar el disco. Es lo que `compose.yaml` espera (`ARGOS_HOME` y
`ARGOS_VAULT` están puestos esperando que ganen).

**Una excepción: `paths.compose`.** Su default es un valor *detectado* (el checkout que exista), no
una constante. Un compose vacío en el archivo lo congelaría en "no hay checkout" para siempre,
porque el archivo gana sobre el default. Por eso el compose vacío **no se escribe** en el archivo
y, si aparece, se interpreta como "no está puesto": manda el default detectado.

Lo único donde el env gana al archivo sin ser un override es **qué archivo se lee**:
`ARGOS_CONFIG` sobre `Home()/config.yaml`, y `ARGOS_HOME` sobre `$HOME/Services/argos` para
decidir dónde vive el archivo por defecto.

### El árbol de resolución de rutas

```
FilePath()  ──ARGOS_CONFIG────────────────────────────► /ruta/explícita/config.yaml
            └─ARGOS_HOME──────────────────────────────► $ARGOS_HOME/config.yaml
            └─$HOME/Services/argos───────────────────► ~/Services/argos/config.yaml
                                                     (si no hay $HOME ⇒ error)

Home()      ──ARGOS_HOME──────────────────────────────► $ARGOS_HOME
            └─$HOME/Services/argos───────────────────► ~/Services/argos
            └─sin $HOME──────────────────────────────► "" (string vacío, no error)
            └─$ARGOS_HOME relativo───────────────────► "" (no es una raíz usable)

Paths.Vault  ──ARGOS_VAULT────────────────────────────► $ARGOS_VAULT
              └─$HOME/Documents/Knowledge─────────────► ~/Documents/Knowledge

Paths.Compose ─ARGOS_COMPOSE_DIR──────────────────────► $ARGOS_COMPOSE_DIR
              ├─$HOME/Documents/Github/Argos/argos────► si tiene compose.yaml
              ├─$HOME/Documents/Github/argos──────────► si tiene compose.yaml
              └─(ninguno existe)─────────────────────► "" (init salta el compose)
```

Un `~` inicial se expande al home del usuario, en el archivo y en el env (`~/Knowledge` →
`$HOME/Knowledge`). Sólo `~` y `~/...`: `~user/x` no se toca.

`Home()` **no** devuelve error: devuelve `""` si no se puede resolver el home. Eso obliga a los
callers a chequearlo (`FilePath()` sí devuelve error cuando `Home()` es `""`).

### Expansión de `~`

**Sí hay, y se aplica al leer el archivo y al leer el env.** La expansión ocurre **antes** de
`Validate()`, así que la ruta que se valida y la que se usa son la misma.

`Validate()` por sí solo **no** expande: recibe un `Config` ya construido, y una ruta con `~` en
ella sigue siendo relativa. Por eso el test de `Validate()` sigue exigiendo que `~/Services/argos`
no valide — la expansión es de `Load()` y de los helpers de path.

### Variables de entorno

| Variable | Efecto | Default |
|---|---|---|
| `ARGOS_HOME` | Raíz de estado: `config.yaml`, `models/`, `data/`, `dbs/`, `runtime/`. Un valor **relativo** se rechaza: `FilePath()` falla y `Home()` devuelve `""`. **Pisa** `paths.home` del archivo. | `~/Services/argos` |
| `ARGOS_CONFIG` | Ruta **completa** del `config.yaml`. Gana sobre `ARGOS_HOME`. Elige el archivo, no pisa ninguna clave. | `Home()/config.yaml` |
| `ARGOS_COMPOSE_DIR` | Checkout donde `argosctl init` escribe el `.env` del stack. **Pisa** `paths.compose` del archivo. | el checkout con `compose.yaml` que exista bajo `~/Documents/Github` |
| `ARGOS_VAULT` | Corpus por defecto (lo que se indexa). **Pisa** `paths.vault` del archivo. | `~/Documents/Knowledge` |
| `ARGOS_QDRANT_URL` | Endpoint gRPC de Qdrant (`host:port`). Se le quita el esquema `http://`/`https://`. **Pisa** `qdrant.url` del archivo. | `127.0.0.1:6334` |
| `ARGOS_SERVICE_URL` | URL de `argosd` para el fast path del CLI. **Pisa** `service.url` del archivo. | `http://127.0.0.1:7712` |
| `ARGOS_LAYOUT_URL` | URL de docling-serve (OCR y PDFs complejos). **Pisa** `layout.url` del archivo. | `http://127.0.0.1:5001` |
| `ARGOS_LAYOUT` | Modo de layout: `auto`, `always` o `never`. **Pisa** `layout.mode` del archivo. | `auto` |

Las siete variables de la tabla (todas menos `ARGOS_CONFIG`) son **overrides de
despliegue**: ganan sobre lo que dice el archivo. Una variable en blanco no
está puesta: no pisa nada.

`ARGOS_CONFIG` es la excepción: **elige el archivo**, no pisa ninguna clave. Se
resuelve antes de leer, y por eso `Load()` no la aplica sobre el struct.

Variables que **no** lee este módulo (pero se usan en el stack): `ARGOS_ORT_LIB` (runtime ONNX — la
lee `internal/embed`), `ARGOS_MODEL_DIR` / `ARGOS_TEST_MODEL_DIR` (catálogo de modelos),
`ARGOS_LOG_LEVEL`, `ARGOS_MCP_URL`, `ARGOS_IMAGE`, `ARGOS_CPUS`, `ARGOS_MEMORY`.

La normalización del endpoint de Qdrant hace `TrimSpace` y quita `http://` y `https://`: de ahí que
`ARGOS_QDRANT_URL=http://qdrant:6334` sea válido aunque el config espere `host:port`. La URL del
servicio **no** pasa por esa normalización: conserva el esquema a propósito.

### Secciones del archivo

`config.yaml` es YAML plano (una clave por sección).

#### `paths` — dónde vive cada cosa

```yaml
paths:
  home: /home/user/Services/argos   # raíz de estado
  vault: /home/user/Documents/Knowledge
  compose: /home/user/Documents/Github/argos
```

- `home`: **obligatoria y absoluta** (`Validate()` la rechaza si no). Bajo ella viven
  `config.yaml`, `models/`, `data/`, `dbs/`, `runtime/`.
- `vault`: el corpus de solo lectura. **Obligatoria y absoluta**, igual que la home: una ruta
  relativa se resolvería contra el directorio desde el que se corra el binario.
- `compose`: el checkout del repo donde `init` escribe el `.env` del stack. El default se
  **detecta**: es el primer checkout que exista y tenga un `compose.yaml`. Si no hay ninguno,
  queda vacío y `init` salta el compose. Un valor **no vacío** tiene que ser absoluto; vacío
  significa "no hay checkout" y es legal. El compose vacío **no se escribe** en el archivo.

#### `defaults` — un modelo por tarea

```yaml
defaults:
  embedding: qwen3-embed-0.6b
  reranker: bge-reranker-v2-m3-int8
```

Fija el modelo que se usa **por defecto** en cada tarea. `argosctl models use` los reescribe. No
se validan contra el catálogo: un id inventado pasa `Validate()` y falla después, al cargar el
modelo.

#### `filters` — qué entra al índice

```yaml
filters:
  include: [".md"]
  exclude: []
  exclude_dirs: [".git", ".obsidian", ".rag", ".trash", "node_modules", "venv", ".venv"]
```

El default es Markdown solamente: un vault lleno de binarios y adjuntos no debe indexarse por
accidente. `include` y `exclude` son **extensiones** de archivo y `exclude_dirs` son nombres de
directorio: se comparan por nombre base a cualquier profundidad, no son rutas. La normalización de
las extensiones la hace `internal/vault`.

#### `chunking` — tamaño del pasaje

```yaml
chunking:
  max_tokens: 800
  min_tokens: 500
  overlap: 120
```

El default sigue el consenso 400–512 tokens: NVIDIA encontró 128 como peor caso y 512–1024 como
mejor, FloTorch encontró 512 como óptimo end-to-end, y los números de Anthropic asumen 800.

Reglas de `Validate()`: sólo se chequean si `max_tokens > 0`. `min_tokens` debe estar en
`0..max_tokens`; `overlap` en `0..max_tokens` (excluido); y `max_tokens` no puede superar el
contexto del modelo default del catálogo (**4096** para `qwen3-embed-0.6b`). Un chunk más grande
que el modelo no se puede embeber nunca, así que se rechaza al cargar la config y no en el
indexado.

#### `qdrant` — el vector store

```yaml
qdrant:
  url: 127.0.0.1:6334
  rest_url: ""
  snapshots_path: /qdrant/snapshots
```

- `url`: gRPC, `host:port`. **Obligatoria** (`Validate()`).
- `rest_url`: REST (snapshot/restore). Vacía por defecto: se deriva del host de `url`.
- `snapshots_path`: la ruta **dentro** del contenedor de Qdrant, no el bind mount del host.
  Restaurar por `file://` necesita la ruta que ve Qdrant.

#### `service` — `argosd`

```yaml
service:
  url: http://127.0.0.1:7712
```

Cuando el daemon responde, el CLI lo usa en vez de cargar el modelo en memoria. Vacía = no usar el
fast path.

#### `layout` — docling-serve

```yaml
layout:
  url: http://127.0.0.1:5001
  mode: auto   # auto | always | never
```

Sidecar opcional para OCR y PDFs con layout complejo. `mode: auto` decide por documento.

#### `index` — la colección

```yaml
index:
  collection: ""
  dims: 0
  quantization: int8
  upsert_batch: 64
```

- `collection`: la colección del indexado y de la búsqueda **sin** una base. El default es **vacío**:
  el sistema no tiene ninguna colección hasta que se crea una base, y `db create` deja la suya
  como configuración inicial (sólo si el valor está vacío; una colección ya configurada es la
  elección del usuario y no se toca). Se cambia con `argosctl config set index.collection <nombre>`.
  No es el nombre de una base: la colección de una base se deriva en `internal/db` como el prefijo
  `argos_` más el nombre de la base. Con la colección vacía, la búsqueda sin `--db` falla con un
  error que dice qué configurar.
- `dims`: 0 = la dimensión por defecto del modelo (ver el catálogo). Cambiarla cambia el espacio
  vectorial y **exige una colección nueva**. Rango válido `0..1024`: 1024 es la dimensión más
  grande que produce cualquier modelo del catálogo, así que un valor mayor sólo puede fallar
  después, al crear la colección en Qdrant.
- `quantization`: `none` o `int8`. Comprime los vectores almacenados.
- `upsert_batch`: cuántos puntos van en cada llamada al upsert. Default **64**. `0` significa "el
  default". Es el lote del **upsert**, no el del embedder: los puntos ya están en memoria, así que
  el lote sólo decide el tamaño de cada escritura a Qdrant y, con él, el pico de RAM. El lote del
  embedder es `resources.batch` y es otro número.

#### `search` — recuperación

```yaml
search:
  hybrid: true
```

Dense-only se conserva como modo de comparación y debug. Híbrido es el default porque el sparse
resuelve los términos exactos que el embedding difumina.

#### `resources` — tuning de la aplicación

```yaml
resources:
  mode: auto              # auto | cpu | gpu | mixed
  devices:
    embed: auto           # auto | cpu | gpu
    rerank: auto
  threads: 0
  batch: 1
  pause_at_pct: 90
```

Los límites de contenedor **no** viven acá: son de Docker y se ajustan con `argosctl resources`.
`devices` elige el proveedor de ejecución por modelo (`auto` = GPU discreta, luego integrada, luego
CPU).

`pause_at_pct` **tiene efecto**: es el umbral del guardián de RSS que `argosctl index` aplica
mientras indexa. El guardián mide la memoria del proceso antes de cada archivo y deja de admitir
archivos cuando pasa ese porcentaje de la RAM total; si la memoria no baja en 5 minutos, la
corrida aborta diciendo cuántos archivos quedaron sin procesar. Vive en `internal/ingest`
(`guardian.go`) y el flag `--pause-at-pct` de `argosctl index` lo sobreescribe en la propia
corrida (`-1` usa la config, `0` desactiva, `1..100` fija el umbral).

`resources.mode` tiene el mismo problema, más leve: sólo lo leen `argosctl config get/set`. Ningún
consumidor usa `Mode` para decidir el dispositivo de ejecución — para eso están `devices.embed` y
`devices.rerank`. `mode` y `devices` se solapan y sólo uno manda.

Ver también: `bugs.md` — los defectos verificados de este módulo y su estado final; `tests.md` — qué cubre cada test y qué falta.

## Qué NO hace

- **No sabe qué modelos existen.** Eso es `internal/registry`: el catálogo es la fuente de verdad
  y los ids de `defaults` no se validan contra él acá.
- **No crea ni borra bases.** Eso es `internal/db`; el archivo sólo le dice dónde está la raíz.
- **No instala ni carga modelos.** Eso es `internal/models` e `internal/embed`.
- **No indexa ni busca.** Eso es `internal/ingest` e `internal/service`.
- **No mide la máquina.** Eso es `internal/resources`: `resources.mode` y `devices` son la
  *intención* del usuario, la medición vive en otro paquete.
- **No aplica límites de contenedor.** Son de Docker; acá sólo se guarda el ajuste de la
  aplicación.
- **No implementa el guardián de RSS.** `pause_at_pct` se guarda y se valida acá; el guard que lo
  consume es de otro paquete (`internal/ingest`, `guardian.go`) y el CLI decide el valor de la
  corrida (`--pause-at-pct`).

## Features

### Leer la configuración

- **Entrada:** la ruta del archivo.
- **Salida:** un `Config` con los defaults ya puestos, el archivo aplicado encima, el entorno
  aplicado al final y las rutas con `~` expandidas.
- **Errores:** `read config: …` si el archivo existe pero no se puede leer; `parse config <ruta>: …`
  si el YAML no parsea o tiene claves desconocidas; `the config file must contain a single document`
  si hay dos documentos; el error de `Validate()` si los valores no son usables.

### Cargar los defaults

- **Entrada:** nada.
- **Salida:** un `Config` con los valores de fábrica del binario. **No lee el entorno**: el env lo
  aplica `Load()`, después del archivo.
- **Errores:** ninguno. Es una función pura.

### Leer el archivo como está guardado

- **Entrada:** la ruta del archivo.
- **Salida:** un `Config` con los defaults y el archivo, **sin** el entorno. Es lo que `config set`
  escribe: una variable no queda congelada en el archivo.
- **Errores:** los mismos que `Load`.

### Guardar la configuración

- **Entrada:** el `Config` a guardar y la ruta.
- **Salida:** nada. El archivo queda escrito, con su directorio creado.
- **Errores:** primero el de `Validate()` (no se escribe un config inválido), después los del
  filesystem.

### Validar

- **Entrada:** un `Config` ya construido.
- **Salida:** nada. `nil` significa que todo lo que hay adentro es usable.
- **Errores:** el primer problema encontrado, con el nombre del campo: `paths.home is required`,
  `paths.home must be absolute, got %q`, `paths.vault is required`, `resources.mode %q is not
  auto|cpu|gpu|mixed`, `qdrant.url is required`,
  `index.quantization %q is not none|int8`, `index.dims must be >= 0, got %d`,
  `index.dims is larger than any catalog model (%d), got %d`, `index.upsert_batch must be >= 0,
  got %d`, `resources.devices.%s %q is not auto|cpu|gpu`, `chunking.min_tokens must be 0..max_tokens, got
  %d`, `chunking.overlap must be 0..max_tokens, got %d`, `chunking.max_tokens is %d but the
  default embedding model accepts at most %d`,
  `resources.pause_at_pct must be 0-100, got %d`.

### Resolver el home

- **Entrada:** nada.
- **Salida:** la raíz de estado como string, o `""` si no se puede resolver (o si `ARGOS_HOME` es
  relativo).
- **Errores:** ninguno: devuelve `""` en vez de error. `FilePath()` sí devuelve error cuando no
  hay home.

## Cómo lo consume otro módulo

```go
func Default() Config
func FilePath() (string, error)
func Load(path string) (Config, error)
func LoadStored(path string) (Config, error)
func (c Config) Save(path string) error
func (c Config) Validate() error
func Home() string
func EnvOverrideFor(key string) string
```

Tipos: `Config`, `Paths`, `Defaults`, `Filters`, `Chunking`, `Qdrant`, `Service`, `Layout`,
`Index`, `Search`, `Resources`, `Devices`.

- **Qué recibe y qué devuelve:** `Load` devuelve el `Config` listo para usar — ya validado, ya con
  los `~` expandidos y con el entorno aplicado. `LoadStored` devuelve lo mismo **sin** el entorno:
  es la vista de lo que está en el disco. `Save` escribe el `Config` en la ruta que le pasen, no en
  la ruta por defecto.
- **Qué errores puede devolver y cuándo:** `Load` falla si el archivo está roto o si los valores
  no validan; un archivo **inexistente** no es un error: devuelve los defaults, igualmente
  validados.
  `FilePath` falla si no hay home resoluble.
- **Estado propio:** ninguno en memoria. El estado en disco es el `config.yaml`, y el módulo no
  cachea: `Load` lo relee en cada llamada.

Quién lo consume:

| Consumidor | Qué pide |
|---|---|
| `cmd/argosctl` | `FilePath`, `Load`, `LoadStored`, `Save`, `Default`, `Home`, `EnvOverrideFor`, y los campos para cada subcomando |
| `cmd/argosd` | `FilePath`, `Load` y los defaults de modelo y recursos |
| `internal/service` | `Load` y `Config` completo: rutas, dims, modelo por defecto, recursos |
| `internal/registry` | `FilePath`, `Load` y `Home` para resolver la raíz del catálogo del usuario |
| `internal/rerank` | `Home` para localizar el runtime de ONNX |

### Semántica de `Load`

- **Archivo inexistente**: no es un error. Devuelve los defaults, **validados**: un `ARGOS_HOME`
  relativo falla acá y no tres capas más abajo.
- **YAML inválido**: error `parse config <ruta>: …`. Se descarta el struct entero: no hay config a
  medias.
- **YAML válido pero inválido semánticamente**: error de `Validate()`.
- **Claves desconocidas**: **error de parseo**. La decodificación estricta hace que una errata
  (`chuncking:`) falle en vez de dejar la sección con su default.
- **Archivo vacío**: no es un error — quedan los defaults.
- **Dos documentos YAML**: error. El segundo no se ignora en silencio.
- **Rutas con `~`**: se expanden antes de validar.
- **Entorno**: se aplica al final, sobre el struct ya decodificado. Una variable en blanco no está
  puesta y no pisa nada.

### Semántica de `Save`

Atómico de verdad: se escribe en un temporal `.config-*.yaml` en el mismo directorio y se hace
`os.Rename` al destino. Un crash a mitad de escritura deja el config viejo intacto; nunca un
archivo truncado. El temporal se borra con `defer`.

## Archivos

Una fila por archivo `.go` de producción, con las líneas medidas.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `config.go` | 618 | Define el modelo del config, arma los defaults, carga y guarda el archivo, aplica el entorno, valida los valores y resuelve el home, el vault y el checkout del compose | `Config`, `Paths`, `Defaults`, `Filters`, `Chunking`, `Qdrant`, `Service`, `Layout`, `Index`, `Search`, `Resources`, `Devices`, `Default`, `FilePath`, `Load`, `LoadStored`, `Save`, `Validate`, `Home`, `EnvOverrideFor`, `DefaultUpsertBatch` | — |

### Bloques de `config.go`

| Bloque | Qué resuelve |
|---|---|
| `Config` y sus secciones | El modelo: qué clave existe, de qué tipo y con qué default. |
| `Default` | Los valores de fábrica del binario. **No lee el entorno.** |
| `envOverrides` / `applyEnv` / `EnvOverrideFor` | La tabla env → campo y su aplicación, después del archivo. |
| `FilePath` / `Home` / `defaultHome` | Dónde vive el config y dónde la raíz de estado. |
| `Load` / `LoadStored` / `loadFile` | Defaults + archivo + expansión de `~` + validación; el entorno se aplica al final, y `LoadStored` no lo aplica. |
| `decodeStrict` | La decodificación estricta: claves desconocidas y segundo documento son errores. |
| `Save` | La escritura atómica: temporal en el mismo directorio y rename. |
| `Validate` | Las reglas de cada campo, con el nombre del campo en el mensaje. |
| `expandTilde` / `envOr` / `envText` / `envPath` | Los normalizadores: el `~` inicial, el esquema de la URL de Qdrant y la lectura de overrides. |
| `homeDefault` / `vaultDefault` / `composeDefault` / `isComposeCheckout` | Los defaults **detectados**: el home, el corpus y el checkout. |

### Archivos de prueba

No son filas de código de producción, pero son parte del paquete:

| Archivo | Líneas | Qué prueba |
|---|---|---|
| `catalog_bounds_test.go` | 80 | Que el techo de `index.dims` coincida con el catálogo real |
| `config_paths_test.go` | 930 | La resolución de rutas, la precedencia env/archivo y los bordes de la validación |
| `config_test.go` | 126 | La carga, el guardado atómico, el decode estricto y el lote del upsert (`index.upsert_batch`) |

## Decisiones

### La precedencia es env > archivo > default

- **Por qué:** es la convención de despliegue: el entorno sobrescribe lo persistido sin editar el
  disco. `compose.yaml` ya ponía `ARGOS_HOME` y `ARGOS_VAULT` esperando que ganen; no ganaban.
  Con `applyEnv()` después del unmarshal, la variable manda y el archivo sigue ganándole al default.
- **Alternativa descartada:** el orden anterior (archivo > env > default). Es lo que estaba
  documentado como BUG-5: una variable exportada no tenía efecto si el `config.yaml` montado la
  mencionaba.
- **Costo:** `config set` sobre una clave que una variable pisa escribe el archivo sin efecto. Por
  eso el comando avisa a stderr y existe `LoadStored`, que escribe el archivo sin congelar el
  entorno.
- **Excepción:** `ARGOS_CONFIG` elige el archivo y `ARGOS_HOME` decide dónde vive por defecto: eso
  ocurre **antes** de leer, no es un override de campo.

### La colección por defecto está vacía

- **Por qué:** el default anterior (`argos_vault`) no correspondía a ninguna base: el sistema deriva
  las colecciones como `argos_` más el nombre de la base, así que ese nombre apuntaba a una
  colección que el sistema nunca producía. Una búsqueda sin `--db` pegaba ahi y el error de Qdrant
  ("collection not found") llegaba al usuario como si el store estuviera vacío (y en el camino del
  MCP como "RAM insuficiente"). El default vacío dice la verdad: no hay colección hasta que se crea
  una base.
- **Alternativa descartada:** dejar `argos_vault` y avisar por stderr. El aviso se pierde en el logs
  y el error sigue siendo el equivocado.
- **Costo:** una config con la colección vacía es legal pero incompleta: la búsqueda sin `--db` y el
  indexado sin base fallan con un mensaje que dice qué configurar. `db create` la deja puesta, así
  que el hueco dura lo que dura no crear una base.

### Las claves desconocidas son un error

- **Por qué:** una errata (`chuncking:`) que se ignora en silencio deja al usuario creyendo que
  configuró algo que no configuró, y el default siguemandose en pie.
- **Alternativa descartada:** ignorar lo desconocido y avisar por stderr. Un config compartido
  entre máquinas fallaría de forma distinta en cada una.
- **Costo:** un `config.yaml` de una versión más nueva no carga en una más vieja.

### El compose vacío no se escribe

- **Por qué:** el default del compose es un valor *detectado*. Si el archivo guardara el vacío, el
  archivo —que gana sobre el default— congelaría "no hay checkout" para siempre.
- **Alternativa descartada:** escribir siempre el compose detectado, aunque el usuario lo mueva.
  Un default móvil escrito a disco deja de ser móvil.
- **Costo:** el campo es opcional en el archivo y hay que tratarlo como tal al leerlo.

### La expansión de `~` vive en `Load()`, no en `Validate()`

- **Por qué:** `Validate()` recibe un struct ya construido; si expandiera, el valor que valida y
  el que se usa podrían diferir.
- **Alternativa descartada:** expandir dentro de `Validate()` y devolver el struct mutado.
  `Validate()` no puede devolver nada, así que el valor expandido se perdería.
- **Costo:** un `Config` construido a mano (no por `Load()`) con un `~` no valida. Es el
  comportamiento que el test documenta.

### Guardar es atómico

- **Por qué:** un config truncado deja el sistema sin configuración y sin forma de recuperarlo
  desde la CLI.
- **Alternativa descartada:** escribir encima del archivo directamente. Un corte de energía a
  mitad de la escritura deja un YAML inválido.
- **Costo:** un temporal por guardado, y el `rename` no es atómico entre sistemas de archivos
  distintos.

### `Home()` devuelve `""` en vez de un error

- **Por qué:** es el helper de ruta más usado; propagar un error obligaría a cada caller a
  chequearlo dos veces. La raíz relativa o irresoluble es un caso degenerado, no un flujo normal.
- **Alternativa descartada:** `Home() (string, error)`.
- **Costo:** los callers tienen que chequear la string vacía. `FilePath()` sí devuelve error, y es
  el punto donde el problema se vuelve irrecuperable.

### `resources.cpu_arena`

`false` por defecto. El arena de CPU de ONNX Runtime **no devuelve memoria al sistema**: una vez que
crece, el RSS queda alto aunque se descargue el modelo. Apagarlo hace que el RSS siga el uso real y que
`unload` devuelva la memoria; se paga un `malloc`/`free` por tensor en cada corrida, marginal frente al
costo del forward pass en un uso interactivo con `batch: 1`.

Se aplica **en caliente**: `wiring` resuelve el valor al crear cada sesión (relee este archivo y, si
está roto, conserva el último valor bueno), así que cambiarlo no requiere reiniciar `argosd`.
