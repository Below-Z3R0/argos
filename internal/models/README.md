# `internal/models`

## Qué es y por qué existe

El almacén de modelos **en disco**: descarga los artefactos de un modelo del catálogo, verifica su
`sha256`, los instala de forma atómica y los borra.

No sabe qué modelo es mejor ni qué hacer con los vectores: eso es de `internal/registry` (los datos)
y de `internal/service` (el consumo). Este módulo sólo toca disco y red.

Hace tres cosas y ninguna más:

1. **Resuelve** dónde vive un modelo en disco a partir de su `id` y su `task`.
2. **Instala**: descarga, verifica y escribe de forma atómica.
3. **Responde** si un modelo está instalado, y lo desinstala.

Su única dependencia interna es `internal/registry`: de ahí salen el task, el `id`, la lista de
archivos y los pines (`registry.File.SHA256`, `registry.File.SizeBytes`).

## Qué NO hace

- **No sabe qué modelo instalar.** El default por task lo decide `internal/registry`
  (`Catalog.Default`) y el modelo configurado en `internal/config` (los campos de embedding y de
  reranker de su sección `defaults`).
- **No genera vectores ni indexa.** Eso es `internal/service` e `internal/ingest`.
- **No descubre el runtime de ONNX.** Eso es `internal/embed` (`embed.DiscoverRuntime`), que
  resuelve `libonnxruntime.so` por otra jerarquía: `ARGOS_ORT_LIB` → `$ARGOS_HOME/runtime/onnxruntime-*/lib/`
  → `/usr/lib/libonnxruntime.so`.
- **No valida el catálogo.** Que un `id` exista o que un task sea conocido es cosa de
  `internal/registry`; el store sólo necesita que el task sea uno de los dos que conoce.
- **No borra la colección de Qdrant.** `Remove` borra el directorio del modelo en disco, nada más.
- **No repara una instalación a medias.** Si el commit falla, el directorio queda incompleto y
  hay que volver a instalar (ver `bugs.md`, BUG-1).

## Features

### Instalar un modelo

- **Entrada:** un `registry.Model` (el `id`, el `task` y los `files` con su `url`, `dest` y
  `sha256`) y unas `Options`.
- **Salida:** nada (es un error). El resultado es el directorio del modelo en disco con los
  pesos, el tokenizer y el registro `installed.json`.
- **Errores:** `ErrUnpinned` si algún archivo no tiene `sha256` y `Options.AllowUnpinned` es
  falso; `model %s has no files` si el modelo no trae archivos; `no hay espacio: se necesitan %.0f MB
  y quedan %.0f MB` si el filesystem no tiene el 20 % de holgura que se pide; `descarga de %s: …`
  con el error de red o `sha256 mismatch: want %s got %s` si el hash no coincide.

### Verificar un modelo instalado

- **Entrada:** el `task`, el `id` y la lista de `registry.File` que describe lo que debería estar
  instalado.
- **Salida:** `nil` si todo verificado.
- **Errores:** `ErrNotInstalled` si el modelo no está instalado; `ErrUnpinned` (envuelto en
  `UnpinnedFilesError`) si algún archivo no tiene pin — el store **no** afirma integridad sobre
  algo que no comprobó; el error del filesystem si un archivo falta; `%s: sha256 mismatch` si el
  hash no coincide.

### Consultar el estado

- **Entrada:** el `task` y el `id`.
- **Salida:** `Installed` con el `id`, el `task`, el `sha256`, el `size_bytes`, la fecha y la
  `source`; y un booleano que dice si está instalado.
- **Errores:** ninguno. Un directorio sin `meta` legible, un `id` que no coincide o un task
  desconocido devuelven `false` y el `Installed` cero.

### Instalar en curso

- **Entrada:** el `task` y el `id`.
- **Salida:** el `DownloadState` con el estado (`downloading` o `failed`), los bytes hechos, los
  bytes esperados, cuándo empezó y el error si lo hubo.
- **Errores:** ninguno. Un marcador ausente o corrupto devuelve `false`.

### Desinstalar

- **Entrada:** el `task` y el `id`.
- **Salida:** nada. El directorio del modelo desaparece.
- **Errores:** `ErrNotInstalled` si el modelo no estaba instalado, o el error de filesystem al
  borrar.

## Cómo lo consume otro módulo

```go
type Store struct {
	Root   string
	Client *http.Client
}

func New(root string) *Store
func (s *Store) Dir(task, id string) (string, error)
func (s *Store) Status(task, id string) (Installed, bool)
func (s *Store) Install(ctx context.Context, m registry.Model, opts Options) error
func (s *Store) State(task, id string) (DownloadState, bool)
func (s *Store) Verify(task, id string, files []registry.File) error
func (s *Store) Remove(task, id string) error
func (s *Store) InstalledModels(task string, catalog *registry.Catalog) []registry.Model

type Options struct {
	AllowUnpinned bool
	Progress      func(done, total int64)
}
```

Tipos: `Store`, `Installed`, `Options`, `DownloadState`, `UnpinnedFilesError`. Variables:
`ErrNotInstalled`, `ErrUnpinned`.

- **Qué recibe y qué devuelve:** `Dir` devuelve `<Root>/<task plural>/<id>`. `Status` devuelve el
  registro `installed.json` si existe y su `id` y `task` coinciden. `Install` no devuelve nada:
  el resultado es el disco. `Verify` recalcula los hashes de los archivos que le pasan.
- **Qué errores puede devolver y cuándo:** `Dir` propaga el error de `registry.StoreDir` si el
  task no es `embedding` ni `reranker`; `Install` falla antes de descargar si falta un pin o no
  hay espacio; `Verify` falla con `ErrNotInstalled` si el modelo no está o con `ErrUnpinned` si
  no hay nada verificable.
- **Estado propio:** el disco. La raíz es `$ARGOS_HOME/models` (la construyen los `cmd` como
  `filepath.Join(cfg.Paths.Home, "models")`) y dentro hay un directorio por task y otro por `id`.
  `Client` es un campo exportado a propósito: los tests inyectan un `http.RoundTripper` propio y
  **no salen a la red**. `New` deja el cliente sin timeout (`Timeout: 0`) porque los pesos son
  grandes; la cancelación se hace por `context`.

### Layout en disco

```
$ARGOS_HOME/models/
├── embeddings/                       ← registry.StoreDir("embedding")
│   └── qwen3-embed-0.6b/
│       ├── model.onnx                ← pesos (585 MB en el catálogo real)
│       ├── tokenizer.json            ← tokenizer
│       ├── installed.json            ← registro de "instalado"
│       ├── .state.json               ← marcador de descarga en curso
│       └── .tmp/                     ← staging, se borra al terminar
└── rerankers/                        ← registry.StoreDir("reranker")
    └── bge-reranker-v2-m3-int8/
        ├── model.onnx
        ├── tokenizer.json
        └── installed.json
```

El subdirectorio por task lo decide `registry.StoreDir`: `embedding` → `embeddings`,
`reranker` → `rerankers`, cualquier otro → error `unknown task %q`.

Los archivos que componen un modelo **no** los decide el store: salen de `registry.Model.Files`, y
cada `File.Dest` es el nombre dentro del directorio del modelo. El store no distingue pesos de
tokenizer: copia lo que le digan.

### `installed.json`

El registro que escribe el store al final de una instalación:

```json
{
  "id": "qwen3-embed-0.6b",
  "task": "embedding",
  "sha256": "6d0ea8…",
  "size_bytes": 596094464,
  "installed_at": "2026-11-18T14:03:11Z",
  "source": "https://huggingface.co/…/model_int8.onnx"
}
```

`sha256` y `source` son los del **primer** archivo, no un hash de todo el modelo. `size_bytes` sí
es la suma de todos los archivos. Ver `bugs.md`, BUG-2.

### `.state.json`

Marcador de descarga en curso, en el mismo directorio del modelo:

```json
{"id":"…","state":"downloading","done_bytes":1048576,"total_bytes":596094464,
 "started":"2026-11-18T14:03:09Z","error":"…"}
```

`state` es `"downloading"` o `"failed"`. Se borra al completar la instalación. Sirve para que
`argosctl models list` diga *"descargando 42 %"* mientras baja y *"incompleta"* si quedó a medias,
en vez de *"no"*.

### El ciclo de instalación

`Store.Install` es una secuencia con cinco etapas:

1. **Guardia de pinning.** Si `Options.AllowUnpinned` es falso, todo archivo sin `sha256` aborta
   la instalación con `ErrUnpinned`. Es el control que evita instalar un binario sin verificar.
2. **Guardia de tamaño.** Un modelo sin archivos es un error de catálogo, no una descarga.
3. **Guardia de espacio.** Se suman `SizeBytes` (o `SizeMB << 20`) de todos los archivos y se
   compara con el espacio libre del filesystem, exigiendo un 20 % de holgura.
4. **Descarga y verificación.** Cada archivo se baja a `<dir>/.tmp/<dest>` escribiendo en
   streaming y **calculando el sha256 en el mismo paso**. Si el hash no coincide con el del
   catálogo, el archivo se descarta y la instalación falla. El progreso se reporta por
   `Options.Progress` y se persiste en `.state.json`.
5. **Commit.** Se escribe `installed.json` dentro de `.tmp/` y después se mueven los archivos,
   **uno por uno**, al directorio final; el registro se mueve **último**.

### ¿Es atómica?

**Parcialmente.** El `.tmp/` staging y el hecho de que `installed.json` se mueva al final
garantizan la propiedad que importa: **una descarga fallida no deja un modelo que parezca
instalado**. `Status` depende de `installed.json`, así que mientras ese archivo no está, el modelo
no existe para el resto del sistema.

Pero el commit **no** es un rename de directorio sino N renames de archivo, y el comentario de la
función dice que "the rename of the temp directory is the commit point": eso no es lo que hace el
código. Ver `bugs.md`, BUG-1.

### Qué queda si se corta a mitad

| Corte | Estado en disco | ¿Parece instalado? |
|---|---|---|
| Durante la descarga de un archivo | `<dir>/.tmp/` con lo parcial + `.state.json` con `state:"failed"` | **No** |
| Entre dos commits (archivos ya movidos) | `<dir>/` con algunos archivos, sin `installed.json` | **No** |
| Después del commit | `<dir>/` completo con `installed.json` | Sí |

`.tmp/` se limpia con `defer os.RemoveAll(tmp)`, así que un fallo de descarga no deja basura. Lo
que **no** se limpia es un directorio `<dir>/` a medio poblar si el proceso muere entre commits:
los archivos sueltos quedan ahí y `Status` sigue diciendo que no está instalado, pero el directorio
ocupa espacio.

Si el modelo **ya estaba instalado** y se re-instala, el `installed.json` viejo sobrevive al
fallo (el commit nuevo nunca lo reemplaza), así que `Status` puede reportar "instalado" con
metadata vieja mientras los pesos están a medio cambiar. Ver `bugs.md`, BUG-1.

### ¿Cómo se detecta "ya instalado"?

**Por la presencia de `installed.json`**, y nada más.

`Store.Status` lee ese archivo, lo parsea y compara `rec.ID == id && rec.Task == task`. Si el JSON
está corrupto, si el `id` no coincide o si el archivo no existe, devuelve `(Installed{}, false)`.

**No** comprueba el hash, **no** comprueba el tamaño, **no** comprueba que los pesos sigan en disco.
Es una comprobación de metadatos, no de integridad. La integridad la comprueba aparte
`Store.Verify`, que recalcula el sha256 de cada archivo contra el catálogo — y que hay que pedir
explícitamente.

Consecuencia práctica: un modelo al que le borraste `model.onnx` a mano sigue apareciendo como
instalado en `argosctl models list`. Ver `bugs.md`, BUG-3.

### Errores

| Situación | Error |
|---|---|
| task desconocido | `unknown task "xxx"` (de `registry.StoreDir`) |
| modelo ausente | `model not installed: <id>` (`ErrNotInstalled`) |
| archivo sin pin y `AllowUnpinned` apagado | `model has no pinned sha256: <id> (<dest>)` (`ErrUnpinned`) |
| modelo sin archivos | `model <id> has no files` |
| espacio insuficiente | `no hay espacio: se necesitan N MB y quedan M MB` |
| HTTP no-200 | `descarga de <dest>: sin conexión o URL inaccesible (status 404 Not Found)` |
| hash distinto | `descarga de <dest>: sha256 mismatch: want <a> got <b>` |
| error de red | `descarga de <dest>: <error de red>` |
| archivos sin pin al verificar | `<id>: model has no pinned sha256: sin sha256 en el catálogo, sin verificar: <dests>` (`UnpinnedFilesError`) |

`UnpinnedFilesError` implementa `Error()` y `Unwrap()`: el segundo devuelve `ErrUnpinned`, así que
`errors.Is(err, ErrUnpinned)` reconoce el caso sin que el llamador tenga que conocer el tipo
concreto.

### Consumidores

- `cmd/argosctl` — `models list | catalog | show | install | use | remove | verify | sync`.
- `cmd/argosd` — el daemon comparte el mismo store: el servicio carga modelos que el CLI instaló.

El store es la **única** fuente de verdad sobre qué está en disco. El daemon no descarga nada por
su cuenta.

## Archivos

Una fila por archivo `.go` de producción, con las líneas medidas.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `store.go` | 403 | Resuelve el directorio de un modelo, lo instala con verificación de hash y commit atómico, lo verifica, lo lista y lo borra | `Store`, `Installed`, `Options`, `DownloadState`, `UnpinnedFilesError`, `New`, `ErrNotInstalled`, `ErrUnpinned` | `internal/registry` |

### Bloques de `store.go`

| Bloque | Qué resuelve |
|---|---|
| `Store.Dir` | Resuelve `<Root>/<task plural>/<id>` delegando el task a `registry.StoreDir`. |
| `Store.Status` | Lee `installed.json` y decide si el modelo está instalado (sólo metadatos). |
| `Store.Install` | Las cinco etapas: pinning, tamaño, espacio, descarga con hash, commit. |
| `Store.State` / `saveState` | El marcador de descarga en curso (`.state.json`). |
| `Store.download` | La descarga en streaming que calcula el sha256 en el mismo paso. |
| `Store.Verify` | Recalcula los hashes contra el catálogo y falla si no hay nada verificable. |
| `Store.Remove` | Borra el directorio del modelo. |
| `Store.InstalledModels` | Los modelos de un task que están instalados en disco. |
| `freeSpace` / `hashFile` | Espacio libre del filesystem y hash de un archivo. |

### Archivos de prueba

No son filas de código de producción, pero son parte del paquete:

| Archivo | Líneas | Qué prueba |
|---|---|---|
| `store_fixes_test.go` | 121 | `Verify` con archivos sin pin: los nombra, no los da por buenos |
| `store_install_test.go` | 795 | El ciclo completo de instalación con un `RoundTripper` falso: errores de disco, de red, de hash y de progreso |
| `store_test.go` | 121 | Verificación y borrado de un modelo instalado |

Los dobles de red de la suite son dos tipos: `roundTripFunc`, que implementa `RoundTrip` y
responde con una respuesta prefabricada, y `truncBody`, que implementa `Read` y `Close` para
cortar la descarga a mitad de camino.

## Decisiones

### La instalación se verifica contra el pin del catálogo

- **Por qué:** un modelo es un binario que se ejecuta. Sin hash, "instalado" sólo significa
  "había algo en ese directorio".
- **Alternativa descartada:** instalar sin verificar y avisar después. Deja la puerta abierta
  entre la descarga y la verificación.
- **Costo:** un modelo sin pin (`bge-m3`, `embeddinggemma-300m` en el catálogo real) no se puede
  instalar sin `AllowUnpinned`, y `Verify` lo reporta como no verificable en vez de "ok".

### El commit mueve archivos uno por uno

- **Por qué:** cada `File.Dest` es un nombre dentro del directorio del modelo, y el rename del
  directorio entero no serviría sobre un sistema de archivos distinto.
- **Alternativa descartada:** un rename de `.tmp/` al directorio final, que sería atómico de
  verdad. El comentario del código afirma que eso es lo que pasa y no lo es.
- **Costo:** una instalación interrupted deja el directorio a medio poblar. `Status` sigue
  diciendo que no está instalado, así que el sistema no miente, pero el disco queda ocupado.

### `Status` mira el registro, no los bytes

- **Por qué:** el registro es la prueba de que una instalación **terminó**. Es barato y no
  rehasha 600 MB en cada listado.
- **Alternativa descartada:** hashear todo en cada consulta. Caro y, con `bge-m3` sin pin,
  imposible.
- **Costo:** un modelo con los pesos borrados a mano sigue apareciendo como instalado. La
  integridad hay que pedirla explícitamente con `Verify`.

### El `Client` es un campo exportado

- **Por qué:** los tests necesitan cortar la red. Un cliente inyectado lo permite sin tocar
  producción.
- **Alternativa descartada:** una variable de paquete para el cliente o un `http.DefaultClient`.
- **Costo:** el store expone un campo que el llamador puede pisar con un cliente sin timeout.

### `New` no pone timeout al cliente

- **Por qué:** los pesos pesan cientos de MB y una descarga lenta no es un error. La cancelación
  se hace por `context`.
- **Alternativa descartada:** un timeout fijo en el cliente.
- **Costo:** una descarga colgada depende de que el llamador cancele el `context`.

## Documentos relacionados

- `bugs.md` — los defectos verificados de este módulo y su estado final.
- `tests.md` — qué cubre cada test y qué falta.
