# `internal/db` — el registro de bases

> 427 líneas. Sin red, sin Qdrant, sin ONNX: este paquete solo es **metadato en disco**.
> Todo lo demás (embeddings, vectores) vive en `internal/store/qdrant` e `internal/ingest`.

## Qué es una base

Una **base** es la unidad con la que trabaja Argos: **un corpus (carpeta) + la colección de
Qdrant donde viven sus embeddings + el modelo con el que se indexó**.

```
base "knowledge"
├── corpus     /home/b3low-z3r0/Documents/Knowledge      ← la carpeta que se indexa
├── colección  argos_knowledge                            ← dónde se guardan los vectores
├── model      bge-m3                                    ← con qué se embebió
├── dims       1024                                      ← tamaño del vector
└── quant      int8                                      ← cuantización de la colección
```

La regla que hace que todo funcione: **cada base recuerda con qué modelo se indexó**, así que
pueden convivir bases con modelos distintos y la búsqueda puede filtrar por modelo.

## La colección se deriva, no se elige

El nombre de la colección **nunca se escribe a mano** en el flujo normal. Sale del nombre de la
base:

```go
// db.go:114-116
if meta.Collection == "" {
    meta.Collection = "argos_" + meta.Name
}
```

| Base | Colección |
|---|---|
| `knowledge` | `argos_knowledge` |
| `mi-carpeta` | `argos_mi-carpeta` |
| `knowledge-v2` (generación) | `argos_knowledge-v2` |

Dos consecuencias prácticas:

1. El prefijo `argos_` es espacio de nombres del proyecto: no colisiona con nada que el
   usuario haya creado a mano en Qdrant.
2. La derivación ocurre **después** de resolver la colisión de nombre (`m.unique`, `db.go:113`),
   así que el sufijo aleatorio también queda en el nombre de la colección. Con la derivación
   automática, nunca queda una colección `argos_vault` apuntando a dos bases distintas.

> Excepción: `db reindex` (`cmd/argosctl/main.go:2673`) pasa `Collection: "argos_" + baseName`
> explícito. Es el mismo string, pero lo calcula el caller: si el nombre cambiara entre la
> derivación y la llamada, la colección y la base quedarían desalineadas. **Y eso pasa**: con
> la generación anterior corrupta, el nombre se renombra pero la colección se queda con la
> vieja. Ver `bugs.md` → «HIGH — `db reindex` con la generación anterior corrupta».

## Persistencia: `meta.json` por base, no un registro global

No hay un índice central. Cada base es un directorio bajo el root del manager:

```
<root>/dbs/<nombre>/meta.json      ← la Metadata (JSON indentado)
<root>/dbs/<nombre>/manifest.db    ← bbolt: estado de archivos/chunks (lo abre internal/manifest)
```

- `Manager.Root` es el directorio de bases. En producción es `<HOME>/dbs`
  (`cmd/argosctl/main.go:1714`).
- `Dir(name)` → `<root>/<name>`; `ManifestPath(name)` → `<root>/<name>/manifest.db`.
- `meta.json` se escribe con `json.MarshalIndent` y permisos `0644`.

### La identidad de una base es su directorio

El `name` del `meta.json` es informativo: al leer, **manda el directorio**. `Get("realname")` de
una base cuyo `meta.json` dice `"name": "otro"` devuelve `Meta.Name == "realname"`. Sin eso,
`db rm` borraba la colección y después fallaba al borrar un directorio que no era el suyo, y
dejaba la base a medias.

### `List()` es tolerante, `Get()` es estricto

| Método | Directorio sin `meta.json` válido |
|---|---|
| `Get(name)` | **error** (`db <name>: <errno o error de JSON>`) |
| `List()` | **se lo salta** (`db.go`: "an incomplete directory is not a base") |

`List()` y `Get()` **ven las mismas bases**: las dos siguen los symlinks, así que una base
enlazada aparece en `db list` y se puede leer. `Remove` de una base enlazada borra el directorio
real al que apunta **y** el enlace: borrar solo el enlace dejaba el `meta.json` en disco
apuntando a una colección ya borrada.

`Get()` valida el nombre como `Remove`: un nombre con separadores, `.` o `..` no puede ser un
directorio dentro de la raíz, así que **no puede ser una base**. El error dice las dos cosas:
`db: invalid name "a/b": file does not exist`. El centinela `fs.ErrNotExist` importa: quien
llama (p. ej. `internal/service`) distingue así "esta base no existe" de "el servidor falló", y
un nombre mal escrito no puede aparecer como un error interno.

Consecuencia: una base con `meta.json` corrupto **desaparece de `db list`** pero el directorio
sigue en disco. Por API `Remove` sí la borra (`db.go:139-162`), pero **desde la CLI no**:
`db rm` hace `Get` antes de `Remove` (`cmd/argosctl/main.go:1877`) y aborta ahí. Ver `bugs.md`
→ «HIGH — Una base con `meta.json` corrupto no se puede borrar desde la CLI».

## Creación: `Create` y `CreateGeneration`

```go
meta, err := mgr.Create(dbpkg.Meta{Source: "/ruta/al/corpus", Model: "bge-m3", Dims: 1024})
```

`create()` (`db.go:89`) hace, en orden:

1. **Valida el origen**: `Source` no vacío, se convierte a absoluto con `filepath.Abs`, y tiene
   que existir y ser un directorio.
2. **Chequea superposición** contra todas las bases existentes.
3. **Resuelve el nombre**: si viene vacío, `Slugify(filepath.Base(Source))` (`Mi Carpeta` →
   `mi-carpeta`); si viene explícito, **también pasa por `Slugify`** (`Mi Base` → `mi-base`), así
   que el mismo nombre deriva igual venga del flag o de la carpeta y la colección queda con un
   nombre legal para Qdrant. El nombre **se valida** antes: tiene que ser un solo elemento de
   path (`validName`), el mismo que `Remove` acepta. Un `..` o un `a/b` se rechazan, y con ellos
   se acaba el "nombre con separadores" que `Create` aceptaba y `Remove` no. Después `m.unique()`
   le agrega un sufijo de 4 hex si el directorio ya existe. Ver `bugs.md` → «MEDIUM — `Create`
   acepta nombres que `Remove` rechaza» y «LOW — El nombre explícito no pasa por `Slugify`».
4. **Deriva la colección** (`argos_<nombre>`) si no viene.
5. **Sella `Created`** con `time.Now().UTC()` si viene cero.
6. **Escribe** `<root>/<nombre>/meta.json`.

### `Create` vs `CreateGeneration`

| | `Create` | `CreateGeneration` |
|---|---|---|
| Mismo `Source` que otra base | **rechazado** | **permitido** |
| Colección que ya usa otra base | **rechazado** | **rechazado** |
| Para qué sirve | base nueva | nueva generación del mismo corpus (cambio de modelo) |

Una colección pertenece a **una sola base**: dos bases sobre la misma colección mezclan vectores
de dos modelos, y `db rm` de una borra el índice de la otra.

`CreateGeneration` es lo que usa `db reindex --new-model`: crea `knowledge-v2` sobre el mismo
corpus con otro modelo, y la base vieja **sigue siendo buscable** hasta que la nueva termine de
indexarse. El único path que se abre es el *mismo* `Source` exacto; un subdirectorio de otra
base sigue rechazado.

### La regla de superposición

Dos bases no pueden cubrir el mismo árbol, en ninguna dirección:

```go
// db.go — la comparación corre sobre paths resueltos
newSource := resolvePath(meta.Source)
otherSource := resolvePath(other.meta.Source)
if within(newSource, otherSource) || within(otherSource, newSource) {
    return Meta{}, fmt.Errorf("db: %s se superpone con la base %s (%s)", ...)
}
```

`within(child, parent)` es: `child == parent` **o** `child` empieza con `parent + separador`. El
separador importa: `/a/bc` **no** está dentro de `/a/b`. Tres bordes están cuidados:

| borde | regla |
|---|---|
| `parent` vacío | `false`: un path vacío no es un directorio, no contiene nada |
| `parent` = `/` | `true` para todo path absoluto: la raíz es ancestro de todo |
| symlinks | la comparación corre sobre `resolvePath()`: `/datos/alias` y `/datos/vault` son el mismo árbol |

Por qué importa: indexar la misma carpeta dos veces wastes embeddings (dinero y tiempo de CPU) y
hace que la búsqueda devuelva **duplicados** del mismo pasaje, con scores distintos.

La regla **falla cerrada**:

| situación | qué pasa |
|---|---|
| la raíz no se puede leer | `Create` falla: sin la lista de bases no hay comparación posible |
| una base existente tiene el `meta.json` ilegible | `Create` falla nombrando esa base |
| una base existente apunta a un `Source` que ya no existe | `Create` falla: el path envejeció y el corpus nuevo puede ser el mismo contenido |
| el `Source` contiene la raíz de bases | `Create` falla: la base se indexaría a sí misma |

Ver `bugs.md` → «MEDIUM — La superposición se compara por path léxico, no por path resuelto»,
«MEDIUM — Si `List()` falla…», «MEDIUM — `within("/a", "/")` es falso», «MEDIUM —
`within(child, "")` es `true`», «LOW — El path guardado envejece…» y «LOW — El corpus puede
contener la raíz de bases».

## Borrado: `Remove` no toca Qdrant

```go
// db.go:134-138
// Remove deletes the metadata directory. The collection is the caller's job:
// this package does not talk to Qdrant.
// Remove deletes a base. It does not read meta.json first: a base whose
// metadata is corrupt is exactly the one the operator needs to remove, and
// requiring a valid file made it impossible to delete from the CLI.
```

| Operación | Qué borra | Dónde vive el código |
|---|---|---|
| `index` normal | **solo pods** del corpus que ya no están (prune) | `internal/ingest` → `DeleteByIDs` / `DeleteByPayload` |
| `db rm` | la **colección entera** + el directorio de la base | `cmd/argosctl/main.go:1898` (`st.DeleteCollection`) y luego `mgr.Remove` |

**El indexado normal nunca dropea la colección.** Un reindex con otro modelo crea una base
nueva (`-v2`) y prunea la que corresponde; la colección vieja queda viva y buscable.

El orden en `db rm` es deliberado: primero se borra la colección en Qdrant, y solo después el
metadato. Si Qdrant no responde, el comando falla **sin** borrar la base — el usuario no
termina con una base huérfana que apunta a una colección que ya no existe.

El orden tiene un costo: el paso 1 (`mgr.Get`) aborta el comando si el `meta.json` está roto,
así que una base corrupta **no se puede borrar desde la CLI**. Y si el paso 3 falla (el `name`
del `meta.json` no coincide con el directorio), la colección **ya** se borró y la base queda a
medias. Ver `bugs.md` → «HIGH — Una base con `meta.json` corrupto…» y «MEDIUM — El nombre
dentro de `meta.json` puede no coincidir con el directorio».

## Superficie de la API

```go
func New(root string) *Manager
func Slugify(s string) string

func (m *Manager) Dir(name string) string
func (m *Manager) ManifestPath(name string) string
func (m *Manager) Get(name string) (Meta, error)
func (m *Manager) List() ([]Meta, error)
func (m *Manager) Create(meta Meta) (Meta, error)
func (m *Manager) CreateGeneration(meta Meta) (Meta, error)
func (m *Manager) Remove(name string) error
```

`Meta` es la identidad de una base y **no cambia después de crearse** (salvo el `name`, que al
leer lo impone el directorio):

```go
type Meta struct {
    Name         string    `json:"name"`
    Source       string    `json:"source"`
    Collection   string    `json:"collection"`
    Model        string    `json:"model"`
    Dims         int       `json:"dims"`
    Quantization string    `json:"quantization"`
    Created      time.Time `json:"created"`
}
```

`Slugify` deja pasar `[a-z0-9]`, convierte `- _ . espacio` en un único `-`, recorta los `-` de
los bordes y devuelve `"base"` si no queda nada. **Las tildes se transliteran** a su letra base:
`Árbol` → `arbol`, `Ñandú` → `nandu`. Dos carpetas distintas ya no colapsan al mismo slug, así que
el nombre de la base es reproducible.

## Quién lo usa

| Consumidor | Qué pide |
|---|---|
| `cmd/argosctl` (`db create/list/info/stats/docs/reindex/rm`) | ciclo de vida de la base |
| `cmd/argosctl` (`index --db <n>`) | traduce la base a `cfg.Paths.Vault` + `cfg.Index.Collection` + `Dims` + `Model` |
| `internal/service` | resuelve el target de una búsqueda (`Get` → colección + dims + modelo) y `List()` para `--db all` |
| `internal/api` | no lo importa: habla con `internal/service`, que es quien resuelve las bases |

## Tests

Ver `tests.md`. Suite sin red y sin Qdrant: `t.TempDir()` para el root y para los corpus.

```bash
go test ./internal/db/... -cover -count=1
```
