# `internal/config` — dónde vive todo

318 líneas de Go. Una sola responsabilidad: **resolver dónde está cada cosa** (el home de
estado, el archivo de configuración, el vault, el checkout del compose) y **validar** que
los valores que llegan sean usables antes de que fallen más tarde, con un error peor.

No hay flags globales ni subcomando `config`. `argosctl` y `argosd` resuelven la config al
arrancar y de ahí en adelante trabajan con el struct en memoria.

```go
path, err := config.FilePath()   // dónde está el config.yaml
cfg, err := config.Load(path)    // defaults + archivo, ya validado
```

---

## 1. El modelo

Tres capas se mezclan y es importante saber cuál gana en cada campo:

| Capa | Qué es | Dónde vive |
|---|---|---|
| **Default** | El valor de fábrica de cada campo | `Default()` — `config.go:120` |
| **Env** | Override puntual de algunos defaults | `os.Getenv` dentro de `Default()` y de los helpers de path |
| **Archivo** | `config.yaml` sobre el disco | `Load(path)` — `config.go:160` |

### La precedencia real (no la que se suele suponer)

> **archivo > env > default**, con una excepción: la *ruta del archivo* la manda el env.

La razón es mecánica: `Load()` construye el struct con `Default()` (que ya consultó el env)
y después hace `yaml.Unmarshal(data, &cfg)` sobre ese mismo struct. `yaml.Unmarshal` sólo
escribe las claves **presentes** en el documento; las ausentes conservan lo que ya había.
Por lo tanto, una clave del archivo **pisa** el valor que vino del env.

Consecuencias medibles:

- `ARGOS_QDRANT_URL=http://qdrant:6334` + `qdrant.url: 127.0.0.1:6334` en el archivo →
  gana **el archivo** (`127.0.0.1:6334`).
- `ARGOS_HOME=/mnt/datos/argos` + `paths.home: /srv/argos` en el archivo → `cfg.Paths.Home`
  es `/srv/argos`, aunque el archivo se haya leído desde `/mnt/datos/argos/config.yaml`.

Lo único donde el env gana al archivo es **qué archivo se lee**:
`ARGOS_CONFIG` > `Home()/config.yaml` (`FilePath()`, `config.go:148`).

Esto está documentado en `docs/cli.md` pero no en el paquete, y contradice la convención
"env > archivo" que se suele suponer para el resto del stack. Está reportado como **BUG-5**
en `bugs.md`.

### El árbol de resolución de rutas

```
FilePath()  ──ARGOS_CONFIG────────────────────────────► /ruta/explícita/config.yaml
            └─ARGOS_HOME──────────────────────────────► $ARGOS_HOME/config.yaml
            └─$HOME/Services/argos───────────────────► ~/Services/argos/config.yaml
                                                     (si no hay $HOME ⇒ error)

Home()      ──ARGOS_HOME──────────────────────────────► $ARGOS_HOME
            └─$HOME/Services/argos───────────────────► ~/Services/argos
            └─sin $HOME──────────────────────────────► "" (string vacío, no error)

Paths.Vault  ──ARGOS_VAULT────────────────────────────► $ARGOS_VAULT
              └─$HOME/Documents/Knowledge─────────────► ~/Documents/Knowledge

Paths.Compose ─ARGOS_COMPOSE_DIR──────────────────────► $ARGOS_COMPOSE_DIR
              ├─$HOME/Documents/Github/Argos/argos────► si tiene compose.yaml
              ├─$HOME/Documents/Github/argos──────────► si tiene compose.yaml
              └─(ninguno existe)─────────────────────► "" (init salta el compose)
```

`Home()` **no** devuelve error: devuelve `""` si no se puede resolver el home. Eso obliga a
los callers a chequearlo (`FilePath()` sí devuelve error cuando `Home()` es `""`,
`config.go:153`).

### Expansión de `~`

**Sí hay, y se aplica al leer el archivo y al leer el env.** `expandTilde()`
(`config.go`) convierte un `~` inicial en el home del usuario:

- `paths.home: ~/Services/argos` en el archivo → `$HOME/Services/argos`.
- `ARGOS_HOME=~/Services/argos` → lo mismo.

La expansión ocurre **antes** de `Validate()`, así que la ruta que se valida y la que se
usa son la misma. Sólo se expande un `~` inicial (`~` o `~/...`): `~user/x` no se toca y
`Validate()` lo rechaza como relativa.

`Validate()` por sí solo **no** expande: recibe un `Config` ya construido, y una ruta con
`~` en ella sigue siendo relativa. Por eso el test de `Validate()` sigue exigiendo que
`~/Services/argos` no valide — la expansión es de `Load()` y de los helpers de path.

---

## 2. Variables de entorno

| Variable | Efecto | Default | Se lee en |
|---|---|---|---|
| `ARGOS_HOME` | Raíz de estado: `config.yaml`, `models/`, `data/`, `dbs/`, `runtime/`. | `~/Services/argos` | `defaultHome()` — `config.go:269` |
| | Un `ARGOS_HOME` **relativo** se rechaza: `FilePath()` falla y `Home()` devuelve `""` (una raíz relativa hace depender cada ruta del directorio de trabajo). | | `FilePath()`, `Home()` |
| `ARGOS_CONFIG` | Ruta **completa** del `config.yaml`. Gana sobre `ARGOS_HOME`. | — (`Home()/config.yaml`) | `FilePath()` — `config.go:149` |
| `ARGOS_COMPOSE_DIR` | Checkout donde `argosctl init` escribe el `.env` del stack. | el checkout con `compose.yaml` que exista bajo `~/Documents/Github` | `defaultCompose()` — `config.go:310` |
| `ARGOS_VAULT` | Corpus por defecto (lo que se indexa). | `~/Documents/Knowledge` | `defaultVault()` — `config.go:288` |
| `ARGOS_QDRANT_URL` | Endpoint gRPC de Qdrant (`host:port`). Se le quita el esquema `http://`/`https://`. | `127.0.0.1:6334` | `Default()` — `config.go:136` |
| `ARGOS_SERVICE_URL` | URL de `argosd` para el fast path del CLI. | `http://127.0.0.1:7712` | `Default()` — `config.go:137` |
| `ARGOS_LAYOUT_URL` | URL de docling-serve (OCR y PDFs complejos). | `http://127.0.0.1:5001` | `Default()` — `config.go:138` |
| `ARGOS_LAYOUT` | Modo de layout: `auto\|always\|never`. | `auto` | `Default()` — `config.go:138` |

Variables que **no** lee este módulo (pero se usan en el stack):
`ARGOS_ORT_LIB` (runtime ONNX — la lee `internal/embed`), `ARGOS_MODEL_DIR` /
`ARGOS_TEST_MODEL_DIR` (catálogo de modelos), `ARGOS_LOG_LEVEL`, `ARGOS_MCP_URL`,
`ARGOS_IMAGE`, `ARGOS_CPUS`, `ARGOS_MEMORY`.

Normalización: `envOr()` (`config.go:280`) hace `TrimSpace` y quita `http://` y `https://`
del valor — de ahí que `ARGOS_QDRANT_URL=http://qdrant:6334` sea válido aunque el config
espera `host:port`. `ARGOS_SERVICE_URL` **no** pasa por `envOr()`: conserva el esquema a
propósito.

---

## 3. Secciones del archivo

`config.yaml` es YAML plano (una clave por sección, `yaml.v3`). Sección por sección:

### `paths` — dónde vive cada cosa

```yaml
paths:
  home: /home/user/Services/argos   # raíz de estado
  vault: /home/user/Documents/Knowledge
  compose: /home/user/Documents/Github/argos
```

- `home`: **obligatoria y absoluta** (`Validate()` la rechaza si no). Bajo ella viven
  `config.yaml`, `models/`, `data/`, `dbs/`, `runtime/`.
- `vault`: el corpus de solo lectura. **Obligatoria y absoluta**, igual que la home: una
  ruta relativa se resolvería contra el directorio desde el que se corra el binario
  (BUG-6, cerrado).
- `compose`: el checkout del repo donde `init` escribe el `.env` del stack. El default
  se **detecta**: es el primer checkout que exista y tenga un `compose.yaml`. Si no hay
  ninguno, queda vacío y `init` salta el compose (BUG-3, cerrado). Un valor **no vacío**
  tiene que ser absoluto; vacío significa "no hay checkout" y es legal.

### `defaults` — un modelo por tarea

```yaml
defaults:
  embedding: qwen3-embed-0.6b
  reranker: bge-reranker-v2-m3-int8
```

Fija el modelo que se usa **por defecto** en cada tarea. `argosctl models use` los
reescribe. No se validan contra el catálogo: un ID inventado pasa `Validate()` y falla
después, al cargar el modelo.

### `filters` — qué entra al índice

```yaml
filters:
  include: [".md"]
  exclude: []
  exclude_dirs: [".git", ".obsidian", ".rag", ".trash", "node_modules", "venv", ".venv"]
```

El default es Markdown solamente: un vault lleno de binarios y adjuntos no debe indexarse
por accidente. `include`/`exclude` son **extensiones** de archivo (`NormalizeExt` acepta
`md`, `.md` o `.MD`); `exclude` quita extensiones del conjunto incluido. `exclude_dirs` son
nombres de directorio — se comparan por nombre base a cualquier profundidad, no son rutas
(`internal/vault/vault.go:26-27`, `90-108`).

### `chunking` — tamaño del pasaje

```yaml
chunking:
  max_tokens: 800
  min_tokens: 500
  overlap: 120
```

El default sigue el consenso 400–512 tokens: NVIDIA encontró 128 como peor caso y
512–1024 como mejor, FloTorch encontró 512 como óptimo end-to-end, y los números de
Anthropic asumen 800.

Reglas de `Validate()` (`config.go:247`): sólo se chequean si `max_tokens > 0`.
`min_tokens` debe estar en `0..max_tokens`; `overlap` en `0..max_tokens` (excluido).

### `qdrant` — el vector store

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

### `service` — `argosd`

```yaml
service:
  url: http://127.0.0.1:7712
```

Cuando el daemon responde, el CLI lo usa en vez de cargar el modelo en memoria (ahorra
1,66 GB de RAM). Vacía = no usar el fast path.

### `layout` — docling-serve

```yaml
layout:
  url: http://127.0.0.1:5001
  mode: auto   # auto | always | never
```

Sidecar opcional para OCR y PDFs con layout complejo. `mode: auto` decide por documento.

### `index` — la colección

```yaml
index:
  collection: argos_vault
  dims: 0
  quantization: int8
```

- `collection`: **obligatoria**. ⚠ El default `"argos_vault"` no corresponde a ninguna base
  real: `internal/db/db.go:115` deriva `"argos_" + meta.Name`. Ver **BUG-2**.
- `dims`: 0 = la dimensión por defecto del modelo (ver el catálogo). Cambiarla cambia el
  espacio vectorial y **exige una colección nueva**. Rango válido `0..1024`: 1024 es la
  dimensión más grande que produce cualquier modelo del catálogo (BUG-11, cerrado), así que
  un valor mayor solo puede fallar después, en `EnsureCollection`, con un error de Qdrant.
- `quantization`: `none | int8`. Comprime los vectores almacenados.

### `search` — recuperación

```yaml
search:
  hybrid: true
```

Dense-only se conserva como modo de comparación y debug. Híbrido es el default porque el
sparse resuelve los términos exactos que el embedding difumina.

### `resources` — tuning de la aplicación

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

Los límites de contenedor **no** viven acá: son de Docker y se ajustan con
`argosctl resources`. `devices` elige el proveedor de ejecución por modelo (`auto` = GPU
discreta, luego integrada, luego CPU). `pause_at_pct` es el guardián de RSS: al superarlo,
frena la admisión de archivos. ⚠ Se parsea y se valida, pero **nadie lo lee** (BUG-4).

---

## 4. API

| Función | Qué hace | Errores |
|---|---|---|
| `Default() Config` | El struct de fábrica. Lee el env para los defaults que lo tienen. | — |
| `FilePath() (string, error)` | Dónde está el `config.yaml`. | `cannot resolve the home directory` si no hay `$HOME`. |
| `Load(path) (Config, error)` | Defaults + archivo, validado. | `read config: …`, `parse config <path>: …`, o el error de `Validate()`. |
| `(Config) Save(path) error` | Escribe atómicamente, creando el directorio. | `Validate()` primero; luego errores de filesystem. |
| `(Config) Validate() error` | Rechaza valores que fallarían después con un error confuso. | Primer error encontrado. |
| `Home() string` | Raíz de estado. | — (devuelve `""` si no puede resolverse). |

### Semántica de `Load`

- **Archivo inexistente**: no es un error. Devuelve los defaults (y **no** los valida —
  ver BUG-7).
- **YAML inválido**: error `parse config <path>: …`. Se descarta el struct entero: no hay
  config a medias.
- **YAML válido pero inválido semánticamente**: error de `Validate()`.
- **Claves desconocidas**: se **ignoran en silencio** (`yaml.Unmarshal` sin `KnownFields`).
  Una errata (`chuncking:`) no da error — la sección queda con el default y el usuario
  cree que la configuró (ver BUG-8).

### Semántica de `Save`

Atómico de verdad: se escribe en un temporal `.config-*.yaml` en el mismo directorio y se
hace `os.Rename` al destino (`config.go:190-202`). Un crash a mitad de escritura deja el
config viejo intacto; nunca un archivo truncado. El temporal se borra con `defer`.

---

## 5. Qué está roto (resumen)

| Bug | Severidad | Qué pasa |
|---|---|---|
| **BUG-3** | HIGH | `paths.compose` por defecto apuntaba a `~/Documents/Github/argos`, ruta que ya no existe (el repo se movió a `~/Documents/Github/Argos/argos`). `argosctl init` no escribía el `.env` — y ni avisaba, porque el error `ErrNotExist` está filtrado en `cmd/argosctl/main.go:210`. **Cerrado**: el default se detecta. |
| **BUG-2** | MEDIUM | `index.collection` = `"argos_vault"` no existe: el sistema deriva `"argos_" + <nombre>`. Una búsqueda sin `db` apunta a una colección inexistente. |
| **BUG-5** | MEDIUM | La precedencia real es `archivo > env > default`, al revés de lo que sugiere la convención del stack. Sin documentar. |
| **BUG-4** | LOW | `resources.pause_at_pct` se parsea y se valida, pero ningún código lo lee. |
| **BUG-6** | LOW | `paths.vault` no se validaba: podía ser relativa o vacía. **Cerrado**: se valida como la home. |
| **BUG-7** | LOW | `Load()` con archivo inexistente devuelve los defaults **sin validarlos**. |
| **BUG-8** | LOW | Las claves YAML desconocidas se ignoran en silencio. |
| **BUG-9** | LOW | No hay expansión de `~`: una ruta con `~` se rechaza como relativa, con un mensaje que no menciona la `~`. |
| **BUG-10** | LOW | `ARGOS_HOME` relativo no se rechaza: `FilePath()` devuelve una ruta relativa al CWD. |
| **BUG-11** | LOW | `index.dims` acepta hasta 8192, pero el modelo más grande del catálogo tiene 1024 dims. |
| **BUG-12** | LOW | `index.dims: 0` significa "el default del modelo"; nada ata `defaults.embedding` a la dimensión de la colección ya creada. |

Detalle con `archivo:línea` en `bugs.md`.

---

## 6. Tests

Cobertura, qué cubre cada test y qué falta: `tests.md`.

```bash
go test ./internal/config/... -cover -count=1
```

Los tests de este módulo usan `t.Setenv` y `t.TempDir()`. **`t.Setenv` no es seguro con
`t.Parallel()`** — estos tests no se paralelizan, a propósito.
