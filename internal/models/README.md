# `internal/models`

Almacén de modelos **en disco**: descarga los artefactos de un modelo del
catálogo, verifica su `sha256`, los instala y los borra. No sabe qué modelo es
mejor ni qué hacer con los vectores: eso es de `internal/registry` (los datos)
y de `internal/service` (el consumo).

El módulo hace tres cosas y ninguna más:

1. **Resuelve** dónde vive un modelo en disco a partir de su `id` y su `task`.
2. **Instala**: descarga, verifica y escribe de forma atómica.
3. **Responde** si un modelo está instalado, y lo desinstala.

## API

```go
type Store struct {
    Root   string        // raíz: $ARGOS_HOME/models
    Client *http.Client  // inyectable: los tests meten un RoundTripper falso
}

func New(root string) *Store
func (s *Store) Dir(task, id string) (string, error)
func (s *Store) Status(task, id string) (Installed, bool)
func (s *Store) Install(ctx context.Context, m registry.Model, opts Options) error
func (s *Store) Verify(task, id string, files []registry.File) error
func (s *Store) Remove(task, id string) error
func (s *Store) InstalledModels(task string, catalog *registry.Catalog) []registry.Model
func (s *Store) State(task, id string) (DownloadState, bool)

var ErrNotInstalled  // el modelo está ausente o incompleto
var ErrUnpinned      // el catálogo no tiene sha256 para un archivo
```

`Client` es un campo exportado a propósito: los tests injectan un
`http.RoundTripper` propio y **no salen a la red**. `New` deja el cliente sin
timeout (`Timeout: 0`) porque los pesos son grandes; la cancelación se hace
por `context`.

## Layout en disco

La raíz del store es `$ARGOS_HOME/models` — la construyen los `cmd`
(`cmd/argosctl/main.go:294`, `cmd/argosd/main.go:65`) como
`filepath.Join(cfg.Paths.Home, "models")`. `ARGOS_HOME` por defecto es
`~/Services/argos` (`internal/config/config.go:264`).

Debajo, un directorio por **task** y uno por **id**:

```
$ARGOS_HOME/models/
├── embeddings/                       ← registry.StoreDir("embedding")
│   └── qwen3-embed-0.6b/
│       ├── model.onnx                ← pesos (585 MB en el catálogo real)
│       ├── tokenizer.json            ← tokenizer (11 MB)
│       ├── installed.json            ← registro de "instalado"
│       ├── .state.json               ← marcador de descarga en curso
│       └── .tmp/                     ← staging, se borra al terminar
└── rerankers/                        ← registry.StoreDir("reranker")
    └── bge-reranker-v2-m3-int8/
        ├── model.onnx
        ├── tokenizer.json
        └── installed.json
```

El subdirectorio por task lo decide `registry.StoreDir` (`internal/registry/catalog.go:281`):
`embedding` → `embeddings`, `reranker` → `rerankers`, cualquier otro → error
`unknown task %q`.

### Cómo se resuelve la ruta

`Store.Dir(task, id)` (`store.go:57`) es el único resolutor:

```go
sub, err := registry.StoreDir(task)   // "embeddings" | "rerankers"
if err != nil { return "", err }
return filepath.Join(s.Root, sub, id), nil
```

O sea: **`Root/<task plural>/<id>`**. El `id` viene del catálogo y es la clave
del modelo; el `task` sale del mismo registro. Ningún otro campo participa.

Los archivos que componen un modelo **no** los decide el store: salen de
`registry.Model.Files`, y cada `File.Dest` es el nombre dentro del directorio
del modelo. En el catálogo real son `model.onnx`, `tokenizer.json` y
`model.onnx_data` (este último, para los modelos ONNX con pesos externos).
El store no distingue pesos de tokenizer: copia lo que le digan.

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

`sha256` y `source` son los del **primer** archivo (`store.go:164-167`), no un
hash de todo el modelo. `size_bytes` sí es la suma de todos los archivos.
Ver `bugs.md`, BUG-2.

### `.state.json`

Marcador de descarga en curso, en el mismo directorio del modelo:

```json
{"id":"…","state":"downloading","done_bytes":1048576,"total_bytes":596094464,
 "started":"2026-11-18T14:03:09Z","error":"…"}
```

`state` es `"downloading"` o `"failed"`. Se borra al completar la instalación
(`store.go:157`). Sirve para que `argosctl models list` (`cmd/argosctl/main.go:325`)
diga *"descargando 42 %"* mientras baja y *"incompleta"* si quedó a medias, en
vez de *"no"*.

## El ciclo de instalación

`Store.Install` (`store.go:89`) es una secuencia con cinco etapas:

1. **Guardia de pinning** (`store.go:90-96`). Si `Options.AllowUnpinned` es
   falso, todo archivo sin `sha256` aborta la instalación con `ErrUnpinned`.
   Este es el control que evita instalar un binario sin verificar.
2. **Guardia de tamaño** (`store.go:97-99`). Un modelo sin archivos es un
   error de catálogo, no una descarga.
3. **Guardia de espacio** (`store.go:101-114`). Se suman `SizeBytes` (o
   `SizeMB << 20`) de todos los archivos y se compara con el espacio libre del
   filesystem, exigiendo un 20 % de holgura. Si no alcanza, error
   `no hay espacio: se necesitan N MB y quedan M MB`.
4. **Descarga y verificación** (`store.go:132-156`). Cada archivo se baja a
   `<dir>/.tmp/<dest>` escribiendo en streaming y **calculando el sha256 en el
   mismo paso** (`store.go:260-293`). Si el hash no coincide con el del
   catálogo, el archivo se descarta y la instalación falla. El progreso se
   reporta por `Options.Progress` y se persiste en `.state.json`.
5. **Commit** (`store.go:161-186`). Se escribe `installed.json` dentro de
   `.tmp/` y después se mueven los archivos, **uno por uno**, al directorio
   final; el registro se mueve **último**.

### ¿Es atómica?

**Parcialmente.** El `.tmp/` staging y el hecho de que `installed.json` se
mueva al final garantizan la propiedad que importa: **una descarga fallida no
deja un modelo que parezca instalado**. `Status` depende de `installed.json`,
así que mientras ese archivo no está, el modelo no existe para el resto del
sistema.

Pero el commit **no** es un rename de directorio sino N renames de archivo
(`store.go:177-185`), y el comentario de la función (`store.go:87-88`) dice
que "the rename of the temp directory is the commit point": eso no es lo que
hace el código. Ver `bugs.md`, BUG-1.

### Qué queda si se corta a mitad

| Corte | Estado en disco | ¿Parece instalado? |
|---|---|---|
| Durante la descarga de un archivo | `<dir>/.tmp/` con lo parcial + `.state.json` con `state:"failed"` | **No** |
| Entre dos commits (archivos ya movidos) | `<dir>/` con algunos archivos, sin `installed.json` | **No** |
| Después del commit | `<dir>/` completo con `installed.json` | Sí |

`.tmp/` se limpia con `defer os.RemoveAll(tmp)` (`store.go:130`), así que un
fallo de descarga no deja basura. Lo que **no** se limpia es un directorio
`<dir>/` a medio poblar si el proceso muere entre commits: los archivos
sueltos quedan ahí y `Status` sigue diciendo que no está instalado, pero el
directorio ocupa espacio y confunde a `argosctl models list`.

Si el modelo **ya estaba instalado** y se re-instala, el `installed.json`
viejo sobrevive al fallo (el commit nuevo nunca lo reemplaza), así que
`Status` puede reportar "instalado" con metadata vieja mientras los pesos
están a medio cambiar. Ver `bugs.md`, BUG-1.

## ¿Cómo se detecta "ya instalado"?

**Por la presencia de `installed.json`**, y nada más.

`Store.Status` (`store.go:66-83`) lee ese archivo, lo parsea y compara
`rec.ID == id && rec.Task == task`. Si el JSON está corrupto, si el `id` no
coincide o si el archivo no existe, devuelve `(Installed{}, false)`.

**No** comprueba el hash, **no** comprueba el tamaño, **no** comprueba que los
pesos sigan en disco. Es una comprobación de metadatos, no de integridad. La
integridad la comprueba aparte `Store.Verify` (`store.go:298`), que recalcula
el sha256 de cada archivo contra el catálogo — y que hay que pedir
explícitamente.

Consecuencia práctica: un modelo al que le borraste `model.onnx` a mano sigue
apareciendo como instalado en `argosctl models list`. Ver `bugs.md`, BUG-3.

`Verify` además **se saltea los archivos sin sha256** (`store.go:307-309`), así
que para los modelos del catálogo sin pinning (`bge-m3`,
`embeddinggemma-300m`) verificar no verifica nada. Ver `bugs.md`, BUG-4.

## Verificación

Dos verificaciones distintas y a veces confundidas:

| | Cuándo | Qué compara | Fuente del hash |
|---|---|---|---|
| `download` (`store.go:288-293`) | durante la instalación | bytes en streaming vs. pin del catálogo | `registry.File.SHA256` |
| `Verify` (`store.go:298-319`) | bajo demanda, post-install | archivo en disco vs. pin del catálogo | el `[]registry.File` que le pasa el caller |

`Verify` primero exige que `Status` diga que el modelo está instalado
(`store.go:303-305`); si no, devuelve `ErrNotInstalled`. Después recalcula el
hash de cada archivo. El `files` que recibe **no** sale del disco: lo pasa
quien llama, normalmente el catálogo.

## Errores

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

## Consumidores

- `cmd/argosctl/main.go` — `models list | catalog | show | install | use |
  remove | verify | sync`. `newStore()` (`main.go:289`) arma el store.
- `cmd/argosd/main.go:65` — el daemon comparte el mismo store: el servicio
  carga modelos que el CLI instaló.

El store es la **única** fuente de verdad sobre qué está en disco. El daemon
no descarga nada por su cuenta.

## Lo que este módulo NO hace

- **No descubre el runtime de ONNX.** Eso es `embed.DiscoverRuntime`
  (`internal/embed/ort.go:87`), que resuelve `libonnxruntime.so` por otra
  jerarquía: `ARGOS_ORT_LIB` → `$ARGOS_HOME/runtime/onnxruntime-*/lib/` →
  `/usr/lib/libonnxruntime.so`. Esa búsqueda ordena las versiones
  **alfabéticamente**, lo que rompe con `1.9` vs `1.10`. Ver `bugs.md`,
  BUG-5 (es de otro módulo, no de éste).
- **No decide qué modelo instalar.** Eso es `registry.Catalog.Default`.
- **No indexa ni genera vectores.** Eso es `internal/service`.

## Tests

`tests.md` tiene el detalle test por test.

```bash
go test ./internal/models/... -cover -count=1
```

Los tests son deterministas: `t.TempDir()` para el disco y un
`http.RoundTripper` propio para la red. **Ningún test baja un modelo de
verdad** — los pesos del catálogo real pesan cientos de MB y no se tocan.
