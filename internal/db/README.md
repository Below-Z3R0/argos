# `internal/db`

## Qué es y por qué existe

El registro de bases: **qué corpus hay, con qué modelo se indexó y en qué colección de Qdrant
vive**.

> Sin red, sin Qdrant, sin ONNX: este paquete sólo es **metadato en disco**. Todo lo demás
> (embeddings, vectores) vive en `internal/store/qdrant` e `internal/ingest`.

Una **base** es la unidad con la que trabaja Argos: **un corpus (carpeta) + la colección de Qdrant
donde viven sus embeddings + el modelo con el que se indexó**.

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

### La colección se deriva, no se elige

El nombre de la colección **nunca se escribe a mano** en el flujo normal. Sale del nombre de la
base:

```go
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

1. El prefijo `argos_` es espacio de nombres del proyecto: no colisiona con nada que el usuario
   haya creado a mano en Qdrant.
2. La derivación ocurre **después** de resolver la colisión de nombre, así que el sufijo aleatorio
   también queda en el nombre de la colección. Con la derivación automática, nunca queda una
   colección apuntando a dos bases distintas.

Una colección puede pasarse explícitamente (`Meta.Collection`), pero una base no puede compartir
colección con otra: el módulo lo rechaza (ver "Una colección, una base", más abajo).

### Persistencia: `meta.json` por base, no un registro global

No hay un índice central. Cada base es un directorio bajo el root del manager:

```
<root>/dbs/<nombre>/meta.json      ← la Metadata (JSON indentado)
<root>/dbs/<nombre>/manifest.db    ← bbolt: estado de archivos/chunks (lo abre internal/manifest)
```

- `Manager.Root` es el directorio de bases. En producción es `<HOME>/dbs`
  (`cmd/argosctl/main.go:630` y `internal/service/engine.go:154`).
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
| `List()` | **se lo salta** ("an incomplete directory is not a base") |

`List()` y `Get()` **ven las mismas bases**: las dos siguen los symlinks, así que una base
enlazada aparece en `db list` y se puede leer. `Remove` de una base enlazada borra el directorio
real al que apunta **y** el enlace: borrar sólo el enlace dejaba el `meta.json` en disco
apuntando a una colección ya borrada.

`Get()` valida el nombre como `Remove`: un nombre con separadores, `.` o `..` no puede ser un
directorio dentro de la raíz, así que **no puede ser una base**. El error dice las dos cosas:
`db: invalid name "a/b": file does not exist`. El centinela `fs.ErrNotExist` importa: quien llama
(p. ej. `internal/service`) distingue así "esta base no existe" de "el servidor falló", y un
nombre mal escrito no puede aparecer como un error interno.

Consecuencia: una base con `meta.json` corrupto **desaparece de `db list`** pero el directorio
sigue en disco. Por API `Remove` sí la borra, pero **desde la CLI no**: `db rm` hace `Get` antes de
`Remove` y aborta ahí. Ver `bugs.md` → «HIGH — Una base con `meta.json` corrupto no se puede borrar
desde la CLI».

### Creación: `Create` y `CreateGeneration`

```go
meta, err := mgr.Create(dbpkg.Meta{Source: "/ruta/al/corpus", Model: "bge-m3", Dims: 1024})
```

La creación interna hace, en orden:

1. **Valida el origen**: `Source` no vacío, se convierte a absoluto con `filepath.Abs`, y tiene
   que existir y ser un directorio.
2. **Chequea la superposición** contra todas las bases existentes.
3. **Resuelve el nombre**: si viene vacío, `Slugify(filepath.Base(Source))` (`Mi Carpeta` →
   `mi-carpeta`); si viene explícito, **también pasa por `Slugify`** (`Mi Base` → `mi-base`), así
   que el mismo nombre deriva igual venga del flag o de la carpeta y la colección queda con un
   nombre legal para Qdrant. El nombre **se valida** antes: tiene que ser un solo elemento de
   path (`validName`), el mismo que `Remove` acepta. Un `..` o un `a/b` se rechazan, y con ellos
   se acaba el "nombre con separadores" que `Create` aceptaba y `Remove` no. Después `unique()`
   le agrega un sufijo de 4 hex si el directorio ya existe.
4. **Deriva la colección** (`argos_` + nombre) si no viene.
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
indexarse. El único path que se abre es el *mismo* `Source` exacto; un subdirectorio de otra base
sigue rechazado.

### Crear la base con su colección: `CreateWithCollection`

`Create` sola deja la base en el disco sin su colección: el registro queda, la búsqueda no. Por eso
existe `CreateWithCollection(ctx, st, meta)`, que hace las dos cosas y **deshace la primera si la
segunda falla**:

```go
meta, err := mgr.CreateWithCollection(ctx, st, dbpkg.Meta{Source: corpus, Model: "bge-m3", Dims: 1024})
```

El store entra por el **puerto `Collection`** (los dos métodos que `internal/ingest` también
declara): `internal/db` no importa `internal/store/qdrant` ni `internal/ingest`. El adapter es el
mismo `*qstore.Store` de siempre, así que `db` sigue siendo un paquete sin red y sus tests no
necesitan un Qdrant vivo.

El **rollback** está dentro del caso de uso, no en el CLI: una base sin colección es peor que no
tener base, porque la búsqueda falla más tarde sin nombrar ni la base ni la colección, y el prune
y el listado la cuentan como si existiera.

### La siguiente generación: `NextGenerationName` y `CreateNextGeneration`

`NextGenerationName("knowledge")` devuelve el primer `knowledge-vN` libre, desde `-v2` hasta
`-v99`. `CreateNextGeneration(spec)` registra la generación nueva sobre el `Source` del padre,
derivando la colección (`argos_knowledge-v2`), y **el padre sigue existiendo**: una generación es
una base más, no un reemplazo.

La regla "nunca pisar la generación anterior" es de la base, no de la interfaz, así que el cálculo
del nombre vive acá y no en el CLI.

### Una colección, una base

Después de derivar el nombre, el módulo recorre otra vez las bases existentes y rechaza que dos
compartan `Collection`:

```go
for _, other := range existing {
    if other.meta.Collection != "" && other.meta.Collection == meta.Collection {
        return Meta{}, fmt.Errorf("db: la colección %s ya la usa la base %s", meta.Collection, other.name)
    }
}
```

La razón es la mezcla de vectores de dos modelos y, peor, que `db rm` de una borra el índice de
la otra.

### La regla de superposición

Dos bases no pueden cubrir el mismo árbol, en ninguna dirección:

```go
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

### Borrado: `Remove` no toca Qdrant

```go
// Remove deletes the metadata directory. The collection is the caller's job:
// this package does not talk to Qdrant.
```

| Operación | Qué borra | Dónde vive el código |
|---|---|---|
| `index` normal | **sólo pods** del corpus que ya no están (prune) | `internal/ingest` (los borra por ID o por payload) |
| `db rm` | la **colección entera** + el directorio de la base | `cmd/argosctl/main.go:1959` borra la colección y después llama a `Remove` |

**El indexado normal nunca dropea la colección.** Un reindex con otro modelo crea una base nueva
(`-v2`) y prunea la que corresponde; la colección vieja queda viva y buscable.

El orden en `db rm` es deliberado: primero se borra la colección en Qdrant, y sólo después el
metadato. Si Qdrant no responde, el comando falla **sin** borrar la base — el usuario no termina
con una base huérfana que apunta a una colección que ya no existe.

El orden tiene un costo: si el `meta.json` está roto, el comando aborta antes de borrar nada, así
que una base corrupta **no se puede borrar desde la CLI**. Ver `bugs.md` → «HIGH — Una base con
`meta.json` corrupto…».

Ver también: `bugs.md` — los defectos verificados de este módulo y su estado final; `tests.md` — qué cubre cada test y qué falta.

## Qué NO hace

- **No habla con Qdrant.** Este paquete no importa `internal/store/qdrant`: declara el **puerto**
  `Collection` (los dos métodos que `internal/ingest` también declara) y el adapter es
  `*qstore.Store`. `CreateWithCollection` **ordena** la creación de la colección a través del
  puerto, pero no sabe cómo se hace.
- **No borra la colección.** `Remove` borra el directorio de la base; la colección la borra quien
  la creó (`db rm` la borra en Qdrant antes de llamar a `Remove`). El rollback de
  `CreateWithCollection` tampoco toca la colección: si `EnsureCollection` falla no hay colección
  que borrar, y si falla `EnsurePayloadIndexes` la colección queda vacía y sin índices.
- **No indexa ni genera vectores.** Eso es `internal/ingest` e `internal/service`.
- **No abre el manifiesto.** `ManifestPath` sólo devuelve la ruta del `manifest.db`; el bbolt lo
  abre `internal/manifest`.
- **No sabe qué modelos existen.** `Meta.Model` y `Meta.Dims` se guardan como vienen: que el
  modelo exista y que las dims coincidan con él es cosa de `internal/registry`.
- **No sabe qué hay en el corpus.** Sólo guarda la ruta; leerla es `internal/vault`.
- **No valida las rutas contra el disco más allá del `Source`.** El `Source` tiene que existir y
  ser un directorio en el momento de crear; después puede desaparecer (ver `bugs.md` → «LOW — El
  path guardado envejece…»).

## Features

### Registrar una base

- **Entrada:** un `Meta` con el `Source` (obligatorio), y opcionalmente `Name`, `Collection`,
  `Model`, `Dims`, `Quantization` y `Created`.
- **Salida:** el `Meta` final, con el nombre ya resuelto (slug + sufijo si colisionaba), la
  colección derivada y la fecha sellada.
- **Errores:** `db: source is required`; `db: source %s is not a directory`;
  `db: invalid name %q`; `db: el corpus %s contiene la raíz de bases %s`;
  `db: no se puede validar la superposición: …` (raíz ilegible o base existente con metadata
  ilegible); `db: la base %s apunta a un origen que ya no existe (%s)`;
  `db: %s se superpone con la base %s (%s)`; `db: la colección %s ya la usa la base %s`.

### Registrar una generación

- **Entrada:** igual que `Create`.
- **Salida:** igual que `Create`, pero permite el mismo `Source` exacto que otra base ya usa.
- **Errores:** los mismos, salvo la superposición por source idéntico, que es el caso permitido.

### Crear una base con su colección

`CreateWithCollection(ctx, st, meta)` — el caso de uso completo: **la base y su colección, o nada**.

- **Entrada:** el `Meta` de la base y el puerto `Collection` (el adapter: `*qstore.Store`).
- **Salida:** el `Meta` final de la base, con la colección ya creada y con sus índices de payload.
- **Errores:** los de `Create`, más los del store. Si `EnsureCollection` o `EnsurePayloadIndexes`
  fallan, **la base se borra** (`Remove`) y se devuelve el error del store: el error que ve el
  operador es el del store, no un "la base ya existe" del intento siguiente.
- **Rollback:** una base sin colección es peor que no tener base: la búsqueda falla más tarde, sin
  nombrar ni la base ni la colección, y el prune y el listado la cuentan como si existiera. Por eso
  el rollback es parte del caso de uso y no un `defer` del CLI.

### Calcular el nombre de la siguiente generación

`NextGenerationName(name)` — el primer `<nombre>-vN` libre, desde `-v2` hasta `-v99`.

- **Entrada:** el nombre de la base padre.
- **Salida:** el nombre del candidato libre.
- **Errores:** ninguno.

Una generación nunca pisa la anterior: el índice viejo sigue buscable mientras se construye el
nuevo.

### Registrar la siguiente generación

`CreateNextGeneration(spec)` — la generación nueva sobre el mismo corpus.

- **Entrada:** un `GenerationSpec` con `Parent`, `Source`, `Model`, `Dims` y `Quantization`.
- **Salida:** el `Meta` de la generación nueva, con `Collection` derivada (`argos_<nombre>`).
- **Errores:** los de `CreateGeneration`.

El padre **sigue existiendo**: una generación es una base más, no un reemplazo.

### Leer una base

- **Entrada:** el nombre de la base.
- **Salida:** el `Meta` con el `name` del **directorio** (puede diferir del que dice el
  `meta.json`).
- **Errores:** `db: invalid name %q: file does not exist` para un nombre que no puede ser un
  directorio; `db %s: …` para un `meta.json` ilegible o con JSON inválido.

### Listar las bases

- **Entrada:** nada.
- **Salida:** la lista de `Meta` ordenada por nombre. Un directorio sin `meta.json` se salta.
- **Errores:** los del `os.ReadDir` de la raíz. Una raíz que no existe devuelve lista vacía, sin
  error.

### Borrar una base

- **Entrada:** el nombre de la base.
- **Salida:** nada. El directorio desaparece.
- **Errores:** `db: invalid name %q`; `db %s: …` si el directorio no existe o no se puede leer;
  `db %s: not a directory`; `db %s: not a base (no meta.json)`.

### Derivar un nombre

- **Entrada:** cualquier string.
- **Salida:** un slug: minúsculas, sólo `[a-z0-9]` y guiones simples, sin guiones en los bordes, y
  `base` si no queda nada.
- **Errores:** ninguno.

## Cómo lo consume otro módulo

```go
func New(root string) *Manager
func Slugify(s string) string

func (m *Manager) Dir(name string) string
func (m *Manager) ManifestPath(name string) string
func (m *Manager) Get(name string) (Meta, error)
func (m *Manager) List() ([]Meta, error)
func (m *Manager) Create(meta Meta) (Meta, error)
func (m *Manager) CreateGeneration(meta Meta) (Meta, error)
func (m *Manager) CreateWithCollection(ctx context.Context, st Collection, meta Meta) (Meta, error)
func (m *Manager) NextGenerationName(name string) string
func (m *Manager) CreateNextGeneration(spec GenerationSpec) (Meta, error)
func (m *Manager) Remove(name string) error
```

El puerto que el consumidor pasa:

```go
type Collection interface {
    EnsureCollection(ctx context.Context, name string, dim int, quantization string) (created bool, err error)
    EnsurePayloadIndexes(ctx context.Context, collection string) error
}
```

Los mismos dos métodos que declara `internal/ingest.Store`: cada consumidor declara lo que usa
(interfaces chicas del lado del consumidor) y el adapter es el mismo `*qstore.Store`.

Tipo: `Meta` — la identidad de una base, que **no cambia después de crearse** (salvo el `name`, que
al leer lo impone el directorio):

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

- **Qué recibe y qué devuelve:** `Create` y `CreateGeneration` devuelven el `Meta` **final**, que
  puede no ser el que se pasó (el nombre puede haber cambiado por el slug o por el sufijo de
  colisión). `Get` y `List` devuelven lo que está en el `meta.json`, con el nombre corregido.
- **Qué errores puede devolver y cuándo:** los de la tabla de arriba; `Get` envuelve el error del
  filesystem con el nombre de la base.
- **Estado propio:** el disco. El `Manager` no tiene cache: cada `List()` vuelve a leer la raíz.
  La raíz es el `Root` que le pasen — en producción `<HOME>/dbs`.

Quién lo consume:

| Consumidor | Qué pide |
|---|---|
| `cmd/argosctl` (`db create/list/info/stats/docs/reindex/rm`) | ciclo de vida de la base: `Create`, `CreateWithCollection`, `CreateNextGeneration`, `NextGenerationName`, `List`, `Get`, `Remove` |
| `cmd/argosctl` (`index --db <n>`) | traduce la base a la ruta del vault, la colección, las dims y el modelo del indexado |
| `internal/service` | resuelve el target de una búsqueda (`Get` → colección + dims + modelo) y `List()` para el selector de varias bases |

## Archivos

Una fila por archivo `.go` de producción, con las líneas medidas.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `create.go` | 75 | El caso de uso de creación: la base y su colección como una sola operación, con rollback, y el nombre de la siguiente generación | `Collection`, `GenerationSpec`, `CreateWithCollection`, `NextGenerationName`, `CreateNextGeneration` | — |
| `db.go` | 427 | Registra, lee, lista y borra las bases: deriva la colección, valida el nombre y la superposición entre corpus y escribe el `meta.json` de cada base | `Manager`, `Meta`, `New`, `Slugify` | — |

### Bloques de `db.go`

| Bloque | Qué resuelve |
|---|---|
| `Meta` y `Manager` | El modelo: la identidad de una base y el directorio que la contiene. |
| `Dir` / `ManifestPath` | Las dos rutas derivadas del root: la base y su manifiesto. |
| `validName` | Un nombre tiene que ser un solo elemento de path dentro de la raíz: ni separadores, ni `.`, ni `..`. |
| `Get` | Lee una base; el **directorio** manda sobre el nombre del `meta.json`. |
| `bases` / `isBaseDir` | El inventario completo, **incluidas** las bases con metadata ilegible: una base que no se puede leer es una base que no se puede descartar. |
| `List` | El listado ordenado por nombre, tolerante con los directorios incompletos. |
| `Create` / `CreateGeneration` | El alta de una base y de una generación: origen, nombre, superposición, colección y `meta.json`. |
| `unique` | El sufijo de 4 hex cuando el nombre ya está ocupado (sin seguir symlinks). |
| `Remove` / `removeSymlink` | El borrado del directorio de la base, y del destino real cuando hay un symlink. |
| `resolvePath` / `within` | La comparación de árboles con symlinks resueltos. |
| `Slugify` / `accentFolds` | El slug: minúsculas, guiones simples y **acentos transliterados**. |

### Archivos de prueba

No son filas de código de producción, pero son parte del paquete:

| Archivo | Líneas | Qué prueba |
|---|---|---|
| `create_test.go` | 178 | La creación con colección: los índices se crean, el rollback borra la base cuando falla la colección o los índices, y el nombre de la generación |
| `db_extra_test.go` | 621 | La derivación de la colección, los sufijos de colisión, el `meta.json` corrupto y la regla de superposición |
| `db_regresion_test.go` | 443 | Los regresiones cerrados: el nombre que escapa de la raíz, el symlink, la generación con la colección de otra base |
| `db_remove_test.go` | 63 | El borrado de una base con metadata ilegible y el rechazo de los nombres inválidos |
| `db_test.go` | 135 | El ciclo básico: alta, colisión de nombre, listado, borrado y slug |

## Decisiones

### El directorio es la identidad de la base

- **Por qué:** el `name` del `meta.json` puede no coincidir con el directorio (un archivo editado a
  mano, una base copiada). Confiar en él hacía que `db rm` borrara el directorio equivocado, con la
  colección ya eliminada.
- **Alternativa descartada:** validar que coincidan y fallar. Un archivo editado a mano no
  debería dejar la base sin borrar.
- **Costo:** el `Meta` que sale de `Get` puede no ser el que está escrito en el disco.

### La colección se deriva del nombre

- **Por qué:** una colección mal elegida rompe cosas en silencio: dos bases sobre la misma
  colección mezclan vectores y `db rm` de una borra el índice de la otra.
- **Alternativa descartada:** que el usuario escriba el nombre de la colección. Es un paso más y
  una fuente de colisiones.
- **Costo:** la colección sigue a la base: renombrar la base cambia la colección.

### El slug transliteriza los acentos

- **Por qué:** sin transliteración, `Árbol` y `rbol` colapsaban al mismo slug y el segundo
  recibía un sufijo aleatorio: el nombre de la base dejaba de ser reproducible.
- **Alternativa descartada:** tirar el acento. `Árbol` → `rbol` pierde información y además
  colisiona.
- **Costo:** una tabla de transliteración que hay que mantener.

### La superposición falla cerrada

- **Por qué:** si la raíz no se puede leer o una base existente tiene el metadata ilegible, no hay
  lista con la cual comparar. Dejar pasar sería indexar dos veces el mismo corpus: embeddings
  gastados y duplicados en la búsqueda.
- **Alternativa descartada:** seguir con la lista parcial de las bases legibles.
- **Costo:** una base con metadata roto bloquea los `Create` hasta que se quite.

### `Remove` no lee el `meta.json`

- **Por qué:** una base con metadata corrupto es exactamente la que el operador necesita borrar, y
  exigir un archivo válido impedía borrarla desde la CLI.
- **Alternativa descartada:** leer y validar el metadata antes de borrar.
- **Costo:** un directorio cualquiera bajo la raíz **no** se borra: la existencia del `meta.json` es
  lo que lo convierte en base, aunque su contenido no se compruebe.

### El manifiesto es de otro paquete

- **Por qué:** `internal/manifest` sabe abrir y escribir el bbolt; `internal/db` sólo sabe dónde
  vive.
- **Alternativa descartada:** que `db` lo abriera. Habría que duplicar el formato y el manejo de
  locks.
- **Costo:** `ManifestPath` es una ruta y nada más.

### El puerto `Collection` vive en `db`

- **Por qué:** la base es el dominio y el store es el adapter. `internal/db` no importa
  `internal/store/qdrant` ni `internal/ingest`: declara los dos métodos que necesita y el
  adapter (`*qstore.Store`) los cumple. Los puertos viven en el consumidor (regla 2 de
  `ARCHITECTURE.md`), y `internal/ingest` declara los mismos dos métodos para su propio uso.
- **Alternativa descartada:** que `db` importara `internal/store/qdrant`. Convertiría un paquete
  sin red en uno que habla con Qdrant, y sus tests necesitarían un Qdrant vivo.
- **Costo:** `CreateWithCollection` necesita que el consumidor le pase el store.

### El rollback es parte del caso de uso

- **Por qué:** una base sin colección rompe en silencio: la búsqueda falla más tarde, sin nombrar
  ni la base ni la colección, y el prune y el listado la cuentan como si existiera. La garantía
  de "la base y su colección, o nada" es una regla del dominio, no de la interfaz: en el CLI era
  un `defer` que nadie podía testear sin levantar Qdrant.
- **Alternativa descartada:** dejar el rollback en el CLI. Era lo que había, y por eso no había
  ningún test que lo respaldara.
- **Costo:** `CreateWithCollection` devuelve el error del store (no el de la base), y el store
  queda a cargo del llamador.

### El nombre de la generación lo calcula `db`

- **Por qué:** "nunca pisar la generación anterior" es una regla de la base, no de la interfaz. Y
  es la clase de bucle que se copia mal: el CLI lo hacía de 3 a 99 y no estaba testeado.
- **Alternativa descartada:** dejarlo en el CLI como un `for` sobre `Get`.
- **Costo:** ninguno: `NextGenerationName` es un método del `Manager`.

### La medida de la base la fija la base, no el store

- **Por qué:** Qdrant fija la medida de la colección cuando la crea y no la cambia nunca. El
  `Meta.Dims` que se escribe en el `meta.json` es la promesa de qué medida va a tener la
  colección; por eso el CLI la valida contra el modelo **antes** de crear la base y el pipeline
  la vuelve a contrastar antes de escribir. Si el `Meta` dijera una medida y la colección
  otra, el desajuste se descubre tarde: el error de Qdrant, o búsquedas que no devuelven nada.
- **Alternativa descartada:** dejar que el store rechace el vector de otra medida. El error llega
  después de abierta la sesión y nombra la colección (el síntoma), no la causa (el modelo no
  produce esa medida).
- **Costo:** `internal/db` guarda la medida pero no la valida: el `Meta` puede llevar una medida
  que su modelo no produce si alguien lo escribe a mano. La validación vive en la CLI
  (`validateDims`) y en el pipeline (`ingest.Options.Dims`).
