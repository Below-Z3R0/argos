# Bugs de `internal/db`

> Hallazgos verificados con tests en `db_extra_test.go` y `db_regresion_test.go` (todos
> deterministas, `t.TempDir()`, sin red). Severidad: **HIGH** (rompe el uso normal) ·
> **MEDIUM** (degradación o trampa futura) · **LOW** (higiene).
>
> El módulo tiene 427 líneas y 91.9% de cobertura: no hay muchos bugs, pero los que hay son
> de los que importan — todos verificados, ninguno rompe el camino feliz.
>
> **La lista abierta de MEDIUM/LOW está en cero** (ver el historial de revisiones): 13 entradas
> arregladas con test y hash de commit, 1 propuesta por escrito.

**Historial de revisiones de este documento**

| Fecha | Qué pasó |
|---|---|
| 2026-11-19 (fixes) | `28e139b` + `8de71fc` arreglan `Remove` (no exige `Get` previo; exige `meta.json` presente). El HIGH "una base con meta corrupto no se puede borrar" se marcó como cerrado. |
| 2026-11-19 (regresión) | Pasada con contexto cero. **El HIGH sigue abierto**: el arreglo está en `Remove`, pero `cmd/argosctl` llama `Get` **antes** de `Remove`. Ver «R-1». Además aparecieron 6 hallazgos nuevos. |
| 2026-11-24 (MED/LOW) | **Tanda MED/LOW completa**: las 14 entradas abiertas de esta tabla quedan cerradas — 13 **arregladas** (un commit cada una, con test que falla antes y pasa después) y 1 **PROPUESTA** (`Dims` contra el modelo, que necesita el catálogo y tocar otro módulo). Cambió el contrato del paquete: el nombre se valida y se sluguifica, el directorio es la identidad de la base, la superposición corre sobre paths resueltos y **falla cerrada**, una colección es de una sola base, y el corpus no puede contener la raíz de bases. Rama `mod/db-med2` (17 commits sobre `eb6a442`), sin push. |
| 2026-11-24 (cierre) | El fix `1cdb891` (el error de nombre inválido de `Get` envuelve `fs.ErrNotExist`) había quedado **sin test**: `cfd95a1` lo cubre con RED verificado y documenta el contrato de error de `Get` en `bugs.md`, `tests.md` y `README.md`. Sin ese centinela, `internal/service` (`engine.go:183`) no puede distinguir "la base no existe" de "el servidor falló". |
| 2026-11-23 (R-1) | **R-1 cerrado** en la CLI: `db rm --force` borra una base con `meta.json` ilegible. Se sigue con el nombre pedido y la colección por convención (`argos_<nombre>`); si Qdrant no responde se avisa y la base se borra igual. Con metadata sana el comportamiento no cambia (Qdrant caído ⇒ error y no se borra nada). Test: `cmd/argosctl/db_remove_test.go`. Commit: `fix(db rm): borrar una base con meta.json ilegible (R-1)` (rama `mod/db-r1`). |

---

## HIGH — Una base con `meta.json` corrupto no se puede borrar **desde la CLI**

**Estado:** ✅ **arreglado** — la CLI ya no aborta con `meta.json` ilegible (commit de esta
rama, `mod/db-r1`; el fix de `internal/db` sobre el que se apoya es `28e139b`).
**Archivo:** `cmd/argosctl/main.go` (`dbRemove`) — arreglado; `internal/db` ya estaba bien
(`db.go`, `Remove`).

```go
// cmd/argosctl/main.go — dbRemove
meta, err := mgr.Get(positional[0])
corrupt := false
if err != nil {
    // Una base con el meta.json ilegible no se puede leer, pero si
    // borrar: es justamente la que el operador necesita sacar. Se sigue
    // con el nombre pedido y la coleccion por convencion.
    if _, statErr := os.Stat(mgr.Dir(positional[0])); statErr != nil {
        return err
    }
    meta = dbpkg.Meta{Name: positional[0], Collection: "argos_" + positional[0]}
    corrupt = true
}
```

**Qué se rompe.** `28e139b` cambió `Remove` para que no exija un `Get` válido: una base con
`meta.json` corrupto es exactamente la que el operador necesita quitar. Pero `db rm` **pide el
meta primero** para saber qué colección de Qdrant borrar. Ese `Get` sigue fallando con el JSON
roto, así que el comando se corta en el primer paso y la base nunca se borra.

El orden real de `db rm` es:

| paso | código | con `meta.json` roto |
|---|---|---|
| 1. leer la base | `mgr.Get(nombre)` | **falla → se sigue** con el nombre pedido y la colección por convención (`argos_<nombre>`) |
| 2. borrar la colección | `st.DeleteCollection(meta.Collection)` | se intenta; si Qdrant no responde se avisa y la base se borra igual |
| 3. borrar el directorio | `mgr.Remove(meta.Name)` | se llega y borra |

El arreglo de `internal/db` (`db.go:139-162`) funcionaba perfecto por API, pero **ningún camino
de la CLI lo usaba para este caso**: `db rm` es el único que borra la colección, y es justamente
el que abortaba antes. **Arreglado:** `dbRemove` ya no depende de `Get` para borrar.

**Por qué importa.** Es el bug que `28e139b` decía haber cerrado y que la regresión volvió a
abrir:

- `db list` **no muestra** la base (`List()` se la salta: `db.go:71-74`).
- `db rm <base> --force` fallaba con `db <base>: invalid character ...` — y el error ni siquiera
  menciona `--force`, porque el `Get` va antes del chequeo de `force`. **Arreglado:** con el
  `meta.json` ilegible la base se borra igual.
- La **colección de Qdrant seguía viva**: `argos_<nombre>` con todos sus vectores, pagando
  embeddings que no se podían limpiar desde la CLI.
- El directorio quedaba en disco para siempre.

El usuario veía una base que no aparecía en ningún listado y que no podía borrar. Solo se
resolvía a mano, editando o borrando el `meta.json`.

**Cómo se verifica:** `TestDBRemoveDeletesABaseWithCorruptMetadata`
(`cmd/argosctl/db_remove_test.go`) — corre `dbRemove` de verdad sobre una base con
`meta.json` roto y comprueba que la base desaparece del disco, con Qdrant inaccesible.
El paso 1 (`Get`) sigue fallando — por eso la CLI ya no depende de él.

---

## HIGH — Una base corrupta no cuenta para la regla de superposición: doble indexación

**Estado:** ✅ **arreglado** — `48481bc` `fix(db): una base ilegible bloquea la superposicion y el
reindex`. `bases()` lista también las bases con `meta.json` ilegible y `create()` rechaza la
operación con un error que nombra la base. Cubierto por `TestCorruptBaseIsInvisibleToTheOverlapCheck`.

**Archivo:** `db.go:71-74` (`List` se salta la base ilegible) + `db.go:101-109` (el check de
superposición solo mira lo que `List` devuelve)

**Qué se rompe.** `create()` arma la regla de superposición a partir de `List()`:

```go
existing, _ := m.List()          // db.go:101
for _, other := range existing {
    if within(meta.Source, other.Source) || within(other.Source, meta.Source) { ... }
}
```

Pero `List()` se salta en silencio **todo directorio cuyo `meta.json` no se puede parsear**
(`db.go:72-73`: "an incomplete directory is not a base"). Una base corrupta, entonces, **no
existe para la regla**: su `Source` nunca se compara.

Verificado: con una base `rota` de `meta.json` roto sobre el corpus `/tmp/.../corpus`,
`Create(Meta{Name:"nueva", Source: <ese mismo corpus>})` **se acepta sin quejarse**.

**Por qué importa.** Es el daño exacto que la regla existe para evitar, y se vuelve alcanzable
justo cuando el sistema está roto:

1. Una base queda con `meta.json` corrupto (disco lleno, edición a mano, `meta.json` truncado).
2. `db list` no la muestra → el usuario no sabe que existe.
3. `db create` sobre el mismo corpus **entra**: segunda base, mismos documentos, embeddings
   duplicados (dinero y CPU), y **duplicados en la búsqueda** — el mismo pasaje aparece dos
   veces con scores distintos.
4. `db rm` no la borraba (ver R-1, ya arreglado) → el duplicado no se podía limpiar desde la CLI.

El resultado es un índice con duplicados que el usuario no puede quitar sin ir a mano al disco y
a la API de Qdrant.

**Cómo se verifica:** test en `db_regresion_test.go` (`TestCorruptBaseIsInvisibleToTheOverlapCheck`).

---

## HIGH — `db reindex` con la generación anterior corrupta: la base nueva escribe en la colección de la vieja

**Estado:** ✅ **arreglado** — `48481bc`. `create()` rechaza la generación nueva cuando la anterior
tiene el `meta.json` ilegible, en vez de renombrarla y dejarla escribiendo en la colección de la
vieja. El test que afirmaba el comportamiento viejo se invirtió como
`TestReindexRefusesWhenAPreviousGenerationIsCorrupt` (RED verificado sin el arreglo).
`db rm` sobre una base corrupta se cerró aparte en `0e60e24` (R-1).

**Archivo:** `cmd/argosctl/main.go:2663-2677` (loop de nombres + `CreateGeneration` con
`Collection` explícita) + `db.go:113` (`unique` renombra) + `db.go:114-116` (colección explícita
no se recalcula)

```go
// main.go:2663-2669
baseName := name + "-v2"
for i := 3; i < 100; i++ {
    if _, err := mgr.Get(baseName); err != nil {
        break                     // ← "el nombre está libre" si Get falla
    }
    baseName = fmt.Sprintf("%s-v%d", name, i)
}
fresh, err := mgr.CreateGeneration(dbpkg.Meta{
    Name:       baseName,
    Collection: "argos_" + baseName,   // ← explícita: no sigue al nombre final
    ...
})
```

**Qué se rompe.** El loop decide que un nombre está libre **preguntando por `Get`**, y `Get`
falla por dos razones distintas: que el directorio no exista, o que exista con el `meta.json`
roto. En el segundo caso el loop se detiene con `baseName = "<nombre>-v2"`, que **ya está
ocupado en disco**.

Entonces, dentro de `create()` (`db.go:89-132`):

1. `m.unique("knowledge-v2")` ve que el directorio existe → renombra la base a
   `knowledge-v2-<4 hex>` (`db.go:113`).
2. Como `Collection` viene explícita, **no se recalcula** (`db.go:114-116`): queda
   `argos_knowledge-v2`.

Resultado: la base `knowledge-v2-a1b2` (modelo nuevo) y la base vieja `knowledge-v2` (modelo
viejo) **apuntan a la misma colección `argos_knowledge-v2`**.

**Por qué importa.** Son dos bases sobre una sola colección de Qdrant:

- Si el modelo nuevo tiene **dims distintos**, el `upsert` falla con un error de Qdrant sobre
  dims y el indexado de la generación nueva no se puede hacer.
- Si tiene los **mismos dims**, los vectores de dos modelos distintos se **mezclan en la misma
  colección**: la búsqueda devuelve basura que ningún reranker puede arreglar.
- Y el borrado es peor: `db rm knowledge-v2` borra la colección `argos_knowledge-v2`, que ahora
  es **la colección viva de la base nueva**. Borrar la base vieja **destruye el índice de la
  nueva**.

**Cómo se verifica:** `TestReindexOnACorruptPreviousGenerationMisalignsNameAndCollection`
(`db_regresion_test.go`) — deja un `meta.json` roto en `knowledge-v2` y comprueba que la base
nueva queda con nombre `knowledge-v2-<hex>` y colección `argos_knowledge-v2`.

> Nota: este caso **corrige** el HIGH "El nombre único y la colección se pueden desalinear" que
> estaba abajo y decía que la desalineación «no llega a colisionar, es una bomba de tiempo».
> Llega: el disparador es un `meta.json` corrupto o un directorio huérfano de una generación
> anterior, y la ruta es `db reindex`.

---

## MEDIUM — `Create` acepta nombres que `Remove` rechaza: base creada y sin forma de borrarse

**Estado:** ✅ **arreglado** — `72a7832` (`fix(db): Create y Get validan el nombre de la base
como Remove`). `Create` y `CreateGeneration` validan el nombre con la misma regla que `Remove`
(`validName`: un solo elemento de path, ni `.` ni `..`), así que ya no existe una base que la API
no pueda borrar, ni un `meta.json` escrito fuera de la raíz. `Get` valida también, para que leer
tampoco escape de la raíz. El error de nombre inválido envuelve `fs.ErrNotExist` (`1cdb891`,
`fix(db): el error de nombre invalido en Get es tambien un nombre inexistente`): un nombre que no
puede ser un directorio **no puede ser una base**, así que el llamador ve "no existe" y no un
"pedido roto" — que es lo que ya sabía distinguir `internal/service` (`engine.go:183`) para el
nombre bien escrito pero inexistente. Antes, un `Get("a/b")` devolvía un error que no era
`fs.ErrNotExist` y el servicio lo reportaba como error interno en vez de "base inexistente".

**Qué se pierde:** un `Create` con nombre `a/b` o `../x` ahora **falla** en vez de crear. Quien
dependía de ese nombre (nadie en el repo) tiene que usar un nombre plano.

**Archivo:** `db.go:110-113` (`create` no valida el nombre) vs `db.go:140` (`Remove` sí)

```go
// db.go:140 — Remove valida
if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
    return fmt.Errorf("db: invalid name %q", name)
}
// db.go:110-113 — Create no valida nada
if meta.Name == "" { meta.Name = Slugify(filepath.Base(meta.Source)) }
meta.Name = m.unique(meta.Name)
```

**Qué se rompe.** Desde `28e139b`, `Remove` valida el nombre y `Create` no. La asimetría deja
bases que la API **crea pero no puede borrar**:

| nombre pedido | dónde queda el `meta.json` | `Remove` dice |
|---|---|---|
| `a/b` | `<root>/a/b/meta.json` | `db: invalid name "a/b"` |
| `../escapada` | **fuera** de `<root>`: `<padre>/escapada/meta.json` | `db: invalid name "../escapada"` |

Verificado:

- `Create(Meta{Name:"a/b"})` deja el directorio `<root>/a/b/` con su `meta.json`. Después
  `Remove("a/b")` se niega (nombre inválido) y `Remove("a")` también (`db a: not a base (no
  meta.json)` — el `meta.json` está un nivel más abajo). **No hay ninguna llamada de la API que
  borre esa base.**
- `Create(Meta{Name:"../escapada"})` escribe el `meta.json` **fuera de la raíz de bases**:
  `List()` no la ve (lee solo `<root>`) y `Get("../escapada")` **sí** la alcanza
  (`db.go:45-55` no valida el nombre). La base existe fuera del directorio que la administra.

El caso `".."` solo no escapa porque `unique()` lo renombra: `os.Stat(<root>/..)` existe (es el
padre), así que el nombre final queda `..-<4 hex>`, que sí es un directorio normal dentro de
`<root>`. `"../escapada"` escapa porque `os.Stat(<root>/../escapada)` **no** existe → `unique()`
lo devuelve tal cual → `os.MkdirAll` lo crea afuera.

**Por qué importa.** `db create --name` (`main.go:1742-1746`) pasa el flag **literal** a
`Meta.Name`. Con `--name "a/b"`:

1. `Create` escribe `<root>/a/b/meta.json`.
2. `EnsureCollection("argos_a/b")` (`main.go:1803`) falla: `/` no es válido en un nombre de
   colección de Qdrant (`[a-zA-Z0-9_-]`). *(El rechazo del nombre lo hace el servidor de
   Qdrant: no verificado contra un Qdrant vivo, pero es su contrato.)*
3. El rollback `mgr.Remove(meta.Name)` (`main.go:1804`) **falla también** — `Remove` rechaza
   `a/b` — y su error se descarta (`_ =`).

Queda un directorio basura en `<root>/a/` que **ocupa el nombre** para siempre: el próximo
`db create --name "a/b"` no puede reutilizarlo (`unique` lo renombra) y vuelve a dejar basura.
Lo verificado sin Qdrant es lo importante: **`Remove` no puede limpiar lo que `Create` dejó**.

**Cómo se verifica:** `TestCreateRejectsTheNamesThatRemoveRejects`,
`TestBaseOutsideTheRootIsNeverCreated`, `TestGetDoesNotReachOutsideTheRoot`,
`TestCreateRejectsDotDot` (`db_regresion_test.go`).

---

## MEDIUM — `List()` salta los symlinks, `Get()` no: base invisible en `db list` y mal borrada con `db rm`

**Estado:** ✅ **arreglado** — `52c0f08` (`fix(db): List y Get ven las mismas bases y Remove
borra la base enlazada entera`). `List()` y `bases()` usan `isBaseDir`, que **sigue** el symlink:
una base enlazada aparece en `db list` y cuenta para la regla de superposición. `Remove` borra la
base **entera**: el directorio real al que apunta el enlace y el enlace.

**Qué se pierde:** `Remove` de una base enlazada borra también el directorio destino. Es lo que
pide el nombre (`db rm <enlace>`), pero el operador tiene que saber que el destino queda fuera de
la raíz de bases y que ese directorio se borra.

**Archivo:** `db.go:68` (`List` usa `e.IsDir()`) vs `db.go:46` (`Get` sigue el enlace) y
`db.go:143-161` (`Remove` borra el enlace, no el destino)

**Qué se rompe.** `os.ReadDir` devuelve `DirEntry` con el tipo del **enlace**, no del destino: para
un symlink a un directorio, `e.IsDir()` es `false`. Así que:

- `List()` **no muestra** la base enlazada → no aparece en `db list`, ni en `search --db all`
  (`internal/service/engine.go:205` usa `List()`), ni cuenta para la regla de superposición.
- `Get("enlace")` **sí** la encuentra: `os.ReadFile` sigue el enlace.
- `Remove("enlace")` llama `os.RemoveAll(<root>/enlace)`, que borra **el enlace**, no el
  directorio destino. El `meta.json` y el `manifest.db` reales quedan en disco.

Verificado: `List` devuelve 0 bases y `Get("enlace")` funciona; `Remove("enlace")` borra el
enlace y el `meta.json` del destino sigue ahí.

**Por qué importa.** `db rm` (`main.go:1864-1908`) hace `Get` → borra la colección → `Remove`:

- La colección que se borra es la de la base real (el `meta.json` viene por el enlace).
- El directorio que se borra es el enlace, no el de la base real.
- Queda una base **a medias**: directorio y `meta.json` en disco apuntando a una colección que
  ya no existe. `search` contra ella falla con un error de Qdrant de colección inexistente.

**Cómo se verifica:** `TestListShowsTheSymlinkedBaseAndGetFindsIt`,
`TestRemoveDeletesTheSymlinkedBaseAndItsTarget` (`db_regresion_test.go`).

---

## MEDIUM — `within("/a", "/")` es falso: una base sobre `/` no se superpone con sus subcarpetas

**Estado:** ✅ **arreglado** — `0602e1d` (`fix(db): la raiz del sistema cuenta como ancestro en
la regla de superposicion`). `within` normaliza con `filepath.Clean` y trata la raíz del sistema
(`/`) como ancestro de todo path absoluto: el prefijo buscado es `/` y no `//`.

**Nota:** el test se apoya en una base escrita a mano en disco, porque crear una base sobre `/`
ya no es posible (ver «LOW — El corpus puede contener la raíz de bases»).

**Archivo:** `db.go:164-170` (`within`)

```go
func within(child, parent string) bool {
	if child == parent { return true }
	return strings.HasPrefix(child, parent+string(filepath.Separator))
}
```

**Qué se rompe.** Con `parent = "/"`, el prefijo buscado es `"//"`, que ningún path absoluto
empieza. Entonces `within("/a", "/")` es `false` — y también `within("/", "/a")`.

Verificado: con una base cuyo `Source` es `/`, `Create` de una base sobre `/tmp/.../corpus`
**se acepta**. `/` contiene ese directorio, pero la regla no lo ve.

**Por qué importa.** La regla de superposición existe para que dos bases no cubran el mismo
árbol. Una base sobre `/` (o sobre cualquier ancestro) cubre todo lo que hay debajo, y la
regla deja de detectar los subárboles: los mismos documentos se indexan dos veces, con
embeddings duplicados y **duplicados en la búsqueda**. Es el mismo daño que la regla previene,
entrando por un hueco de la implementación.

**Cómo se verifica:** `TestRootSourceOverlapsWithSubdir` (`db_regresion_test.go`).

---

## MEDIUM — `within(child, "")` es `true`: una base con `source` vacío bloquea todas las creadas

**Estado:** ✅ **arreglado** — `9de9221` (`fix(db): una base con source vacío ya no bloquea la
creación de las demás`). `within` devuelve `false` si el hijo o el padre están vacíos: un path
vacío no es un directorio, así que no contiene nada ni está contenido por nada.

**Qué se pierde:** nada. El `source` vacío de una base ya no tiene efecto sobre las demás.

**Archivo:** `db.go:164-170` (`within`) + `db.go:106` (el check)

**Qué se rompe.** Con `parent = ""`, el prefijo buscado es `"/"`, y `strings.HasPrefix("/cualquier/cosa", "/")`
es `true`: **todo path absoluto queda "dentro" de la source vacía**. El `Source` vacío se lee del
`meta.json` sin validarlo (`Get` no valida nada del contenido).

Verificado: una base con `{"name":"fantasma","source":""}` en disco hace que **todo** `Create`
posterior falle con `db: <source> se superpone con la base fantasma ()`.

**Por qué importa.** Una sola base con el `source` vacío (un `meta.json` a mano, uno de una
versión vieja de Argos, un `{}` o un `"source": null`) **deshabilita la creación de bases** para
todo el usuario. Y el mensaje es confuso: dice "se superpone con la base fantasma ()", que no
aparece en `db list` con ese nombre.

**Cómo se verifica:** `TestEmptySourceInAMetaBlocksNothing` (`db_regresion_test.go`).

---

## MEDIUM — El nombre dentro de `meta.json` puede no coincidir con el directorio: `db rm` deja la base a medias

**Estado:** ✅ **arreglado** — `86100c8` (`fix(db): el directorio manda sobre el nombre del
meta.json`). El **directorio** es la identidad de una base: `Get` devuelve `Meta.Name` con el
nombre del directorio, no el que dice el `meta.json`. Con eso, `db rm <dir>` (que hace
`Get` → borra la colección → `Remove(meta.Name)`) borra la base correcta y no otra.

**Nota:** el `name` del `meta.json` sigue escribiéndose (para el `meta.json` legible), pero al
leerlo manda el directorio.

**Archivo:** `db.go:45-55` (`Get` devuelve el `meta.json` tal cual) + `cmd/argosctl/main.go:1903`
(`mgr.Remove(meta.Name)` — se pasa el nombre del **archivo**, no el del directorio)

**Qué se rompe.** La identidad de una base está en dos sitios: el **directorio** (`<root>/<dir>/`)
y el campo `name` del `meta.json`. `Get` devuelve el del archivo. Si no coinciden:

- `Get("<dir>")` funciona, pero devuelve `Meta.Name` = el otro nombre.
- `db rm <dir>` → `Get` OK → borra la colección de Qdrant → `mgr.Remove(meta.Name)` busca
  **otro** directorio → falla con `db <nombre>: no such file or directory`.

Verificado: un `meta.json` con `"name":"otro"` dentro de `<root>/realname/meta.json` →
`Remove("otro")` falla con `no such file or directory`, y `<root>/realname/` sigue en disco.

**Por qué importa.** `db rm` **ya borró la colección** antes de fallar en el paso 3. Queda una
base en `db list` cuyo `meta.json` apunta a una colección inexistente, y que no se puede borrar
por el mismo comando. Y `db list` muestra el nombre del archivo, así que el usuario ve un
nombre que `db rm` no puede usar.

**Cómo se verifica:** `TestMetaNameDifferentFromDirectoryStillRemovesTheBase`
(`db_regresion_test.go`).

---

## LOW — Dos bases pueden compartir la misma colección si se pasa `Collection` explícita

**Estado:** ✅ **arreglado** — `7e56ca7` (`fix(db): una coleccion pertenece a una sola base`).
`Create` rechaza una `Collection` que ya usa otra base, y `CreateGeneration` rechaza la
colección de la base vieja (el caso de `db reindex` con la generación anterior sana).

**Nota:** el nombre único puede desalinearse de la colección explícita (el bug MEDIUM ya
cerrado por `48481bc` y el test `TestExplicitCollectionDoesNotFollowTheUniqueName` lo sigue
documentando); lo que ya no puede pasar es que **dos bases** compartan colección.

**Archivo:** `db.go:114-116` (no hay ninguna comprobación de unicidad de la colección)

**Qué se rompe.** `Meta.Collection` se acepta tal cual, sin verificar que ninguna otra base la
use. `Create(Meta{Name:"a", Collection:"compartida"})` y
`Create(Meta{Name:"b", Collection:"compartida"})` crean dos bases sobre la misma colección.

Verificado: las dos se crean, `List()` devuelve 2 bases con la misma colección, y
`Remove("a")` deja a `b` apuntando a una colección que ya no existe.

**Por qué importa.** Mismo daño que el caso de arriba: `db rm` de una base destruye el índice de
la otra. Hoy solo lo dispara un caller que pase `Collection` a mano (`db reindex`), pero la API
lo permite sin ninguna advertencia.

**Cómo se verifica:** `TestTwoBasesCannotShareTheSameCollection` (`db_regresion_test.go`).

---

## LOW — `unique()` usa `os.Stat` (sigue symlinks): un symlink colgante hace fallar `Create` y no se puede quitar

**Estado:** ✅ **arreglado** — `bd02778` (`fix(db): unique() no sigue los symlinks, un enlace
colgante ocupa el nombre`). `unique()` mira con `os.Lstat`: un symlink colgante **ocupa** el
nombre (el enlace existe aunque su destino no), así que `Create` toma otro nombre en vez de
fallar con `file exists`.

**Efecto lateral:** `Remove` de un symlink colgante ahora lo borra (el enlace apunta a nada: no
hay base detrás). Antes `Remove` fallaba con `no such file or directory` y el nombre quedaba
ocupado para siempre.

**Archivo:** `db.go:174` y `db.go:181` (`os.Stat` en `unique`) vs `db.go:144` (`os.Stat` en `Remove`)

**Qué se rompe.** `unique()` decide que un nombre está libre con `os.Stat`, que **sigue** el
enlace. Un symlink colgante (`enlace -> /destino/inexistente`) da `ENOENT`, o sea
`os.IsNotExist(err)` es `true` → `unique()` devuelve el nombre tal cual → `os.MkdirAll` falla
con `mkdir <root>/enlace: file exists`.

Verificado: `Create(Meta{Name:"enlace"})` sobre un symlink colgante falla con
`file exists`, y ese error no dice qué nombre es el problema.

**Por qué importa.** El nombre queda ocupado de forma permanente y no hay forma de liberarlo
por la API: `Remove("enlace")` llama `os.Stat` sobre el mismo enlace → `ENOENT` → falla con
`no such file or directory` antes de llegar al `RemoveAll`. Solo `rm` a mano.

**Cómo se verifica:** `TestUniqueTreatsADanglingSymlinkAsTaken` (`db_regresion_test.go`).

---

## LOW — El corpus puede contener la raíz de bases: la base se indexa a sí misma

**Estado:** ✅ **arreglado** — `549632f` (`fix(db): el corpus no puede contener la raiz de
bases`). `Create` rechaza un `Source` que contenga la raíz de bases: la base se indexaría a sí
misma (su `meta.json` y su `manifest.db`, que además se reescribe mientras el indexador camina
el corpus).

**Qué se pierde:** `db create ~` (la home entera) ahora **falla** si la raíz de bases está
dentro. Es el comportamiento correcto, pero cambia lo que un `db create` sobre un directorio
ancestro solía hacer.

**Archivo:** `db.go:96-109` (no hay ninguna regla que lo impida)

**Qué se rompe.** Nada impide que el `Source` sea un ancestro de `<root>`: `Create` lo acepta
sin mirar. Con el root por defecto (`<HOME>/dbs`), `db create ~` crea una base cuyo corpus
contiene el directorio de todas las bases.

**Por qué importa.** El indexador camina el corpus y encuentra `<root>/<base>/meta.json` y
`<root>/<base>/manifest.db`. No son formatos indexables (`meta.json` no es `.md`/`.txt`/
`.pdf`/`.docx`/`.epub`/`.html`, `manifest.db` es bbolt), así que hoy no entra texto al índice —
pero el `manifest.db` se **reescribe durante el indexado**, o sea que la base ve cambiar su
propio contenido mientras lo indexa. Con un corpus grande es ruido de I/O y una fuente de
confusión; con un parser nuevo que sí entienda `.json`, el `meta.json` entra al índice.

**Cómo se verifica:** `TestCorpusContainingTheRootIsRejected` (`db_regresion_test.go`).

---

## MEDIUM — La superposición se compara por path léxico, no por path resuelto

**Estado:** ✅ **arreglado** — `be31e0f` (`fix(db): la superposicion compara paths resueltos, no
lexicos`). La comparación de superposición corre sobre `resolvePath()` (symlinks resueltos) en
las dos puntas, así que `/datos/vault` y `/datos/alias -> /datos/vault` son el mismo árbol y la
segunda base se rechaza.

**Archivo:** `db.go:106` + `db.go:164-170` (`within`)

```go
func within(child, parent string) bool {
	if child == parent { return true }
	return strings.HasPrefix(child, parent+string(filepath.Separator))
}
```

**Qué se rompe.** La comparación es de strings sobre paths absolutos. No hay
`filepath.EvalSymlinks` en ningún punto del módulo. Un symlink al mismo corpus es un path
distinto, así que **entra sin quejarse**:

```
/datos/vault        → base "real"   (corpus /datos/vault)
/datos/alias -> /datos/vault
                  → base "alias"   (corpus /datos/alias)   ← aceptado
```

**Por qué importa.** Es exactamente el daño que la regla quiere evitar: dos bases sobre el
mismo árbol → embeddings duplicados (dinero y CPU) y **duplicados en la búsqueda** (el mismo
pasaje aparece dos veces, con scores distintos, y el reranker no sabe cuál es cuál).

**Test:** `TestOverlapResolvesSymlinks`.

---

## MEDIUM — Si `List()` falla, toda la protección por superposición desaparece

**Estado:** ✅ **arreglado** — `cc98d1d` (`fix(db): Create falla cerrado si no puede leer las
bases existentes`). Si la raíz no se puede leer, `Create` **falla** con un error que nombra la
raíz, en vez de seguir como si no hubiera bases. La regla de superposición es la única defensa
contra el double-indexing: si no se puede aplicar, no se sigue.

**Qué se pierde:** con la raíz ilegible (permisos, NFS caído) **no se puede crear ninguna base**
hasta que la raíz se pueda leer. Es fail-closed a propósito.

**Archivo:** `db.go:101`

```go
existing, _ := m.List()     // ← el error se descarta
```

**Qué se rompe.** `List()` devuelve `(nil, err)` si el root no se puede leer (permisos, disco
lleno, path roto). `create()` tira el error y sigue con `existing == nil`: **no hay ninguna
base contra la cual comparar**, así que cualquier corpus superpuesto entra.

**Por qué importa.** La regla de superposición es la única defensa contra el double-indexing.
Un fallo de permisos (un `chmod` de paso, un home montado como root-only, un NFS que no
responde) la desactiva por completo y **sin ningún mensaje**: el usuario cree que la regla se
aplicó.

**Test:** `TestOverlapCheckFailsClosedWhenTheRootCannotBeRead` (reproduce el bug con un root a `0o300`).

---

## MEDIUM — No se valida que `Dims` coincida con el modelo

**Estado:** 📝 **PROPUESTA** — no se arregla dentro de `internal/db` sin romper una regla del
encargo (no cambiar la API pública) o sin meter un acoplamiento nuevo.

**Por qué no se arregla.** `internal/db` no conoce el catálogo de modelos: vive en
`internal/registry` y lo carga `cmd/argosctl` (`registry.LoadEffective`). El paquete solo guarda metadatos
en disco y no tiene ni el modelo ni sus dims. Para contrastar `Dims` con el modelo dentro del
paquete habría que (a) importar el catálogo —acoplamiento de un paquete de disco con el registro
de modelos— o (b) cambiar la API pública de `Create`/`CreateGeneration` (un validador, o un
campo nuevo en `Meta`), y el encargo prohíbe (b).

**La opción, escrita.** Validar donde el modelo ya está cargado, que es el lugar natural:

1. `cmd/argosctl db create`: el catálogo ya está abierto (`cat.Get(modelID)`). Comparar
   `effectiveDims(m, cfg.Index.Dims)` con `m.EffectiveDims()` del catálogo y **rechazar** la
   creación con un error que diga las dos cifras (`la base usaría 1024 dims y el modelo
   bge-m3 produce 768`) en vez de dejar que reviente después en Qdrant.
2. `internal/ingest`, al indexar: comparar `emb.Dim()` con los `Dims` de la base que se está
   indexando y devolver un error con el **nombre de la base y las dos cifras**, en lugar del
   error crudo de dims de Qdrant. Es el punto donde el error es accionable.

Mientras tanto, el error real aparece tarde y como un mensaje de Qdrant sobre dims, no como un
"esa base se indexó con otro modelo". **Lo que se pierde:** el diagnosis sigue siendo del
servidor de vectores, y un `meta.json` editado a mano queda indetectable desde `db create`.

**Archivo:** `db.go:23` (`Meta.Dims`), `db.go:89-132` (`create`)

**Qué se rompe.** `internal/db` **no valida nada** del modelo: `Model` y `Dims` se guardan
como vienen. `Dims: 0` o `Dims: 1024` con un modelo que produce 768 se aceptan sin
quejarse. Verificado: `TestCreateDoesNotValidateModelOrDims` y `TestCreateAcceptsMismatchedDims`.

La validación real existe, pero **en otro lugar y más tarde**:

| capa | qué hace | cuándo falla |
|---|---|---|
| `cmd/argosctl` (`db create`) | `effectiveDims(m, cfg.Index.Dims)` → dims del catálogo | nunca, se lo inventa él |
| `cmd/argosctl` (`db create`) | `EnsureCollection(ctx, meta.Collection, meta.Dims, …)` | al crear, contra la colección real |
| `internal/ingest` (`index`) | `EnsureCollection(ctx, opts.Collection, emb.Dim(), …)` (`ingest.go:99`) | al indexar |

**Por qué importa.** Los dos caminos usan **dims distintos**: `db create` crea la colección
con `meta.Dims`, `index` la verifica contra `emb.Dim()`. Si discrepan, el error aparece
**mucho después**, en el `index`, como un mensaje de Qdrant sobre dims — y no como un
"esa base se indexó con otro modelo". Un `meta.json` editado a mano, o un modelo del
catálogo que cambió de dims, dejan la base en un estado que nadie puede indexar sin
descubrir la causa.

**Test:** `TestCreateDoesNotValidateModelOrDims`, `TestCreateAcceptsMismatchedDims`.

---

## LOW — El nombre explícito no pasa por `Slugify`

**Estado:** ✅ **arreglado** — `81e6472` (`fix(db): el nombre explicito tambien pasa por
Slugify`). Un `Name` explícito pasa por `Slugify` igual que el derivado de la carpeta: el mismo
nombre deriva igual venga del flag o de la carpeta, y la colección (`argos_<nombre>`) queda con un
nombre legal para Qdrant (`[a-zA-Z0-9_-]`).

**Qué se pierde:** `db create --name "Mi Base"` crea la base `mi-base`, no `Mi Base`. El nombre
final es el que devuelve `Create` y el que muestra `db create`.

**Archivo:** `db.go:110-112`

```go
if meta.Name == "" {
	meta.Name = Slugify(filepath.Base(meta.Source))
}
```

**Qué se rompe.** `Slugify` solo se aplica al nombre **derivado**. Un `Name` explícito se usa
literal: `db create /corpus --name "Mi Base"` produce el directorio `Mi Base` y la colección
`argos_Mi Base` — con un espacio, que no es un nombre de colección válido en Qdrant
(`[a-zA-Z0-9_-]`). El error real lo da Qdrant, no Argos, y el `meta.json` se limpia después
(`cmd/argosctl/main.go:1804`), así que el usuario ve un fallo de Qdrant por un nombre que él
no eligió.

**Por qué importa.** El nombre de la base se ve en `db list` y en cada `search --db`. Que el
mismo nombre derive en cosas distintas según venga del flag o de la carpeta es confuso.

**Test:** `TestExplicitNameIsSlugified`.

---

## LOW — El path guardado envejece si el corpus se mueve

**Estado:** ✅ **arreglado** — `7cc39b2` (`fix(db): una base con el origen movido bloquea la
creacion hasta que se quita`). Si una base existente apunta a un `Source` que ya no existe, el
path guardado envejece y la comparación no puede descartar que el corpus nuevo sea ese mismo
contenido en otro path. `Create` **falla cerrado** y dice qué base hay que quitar.

**Qué se pierde:** con una base cuyo origen se movió, **no se puede crear ninguna base nueva**
hasta que esa base se quite (`db rm <base>`). Antes se aceptaba el corpus nuevo y quedaban dos
bases —una rota— sobre el mismo contenido.

**Nota:** el `meta.json` de la base vieja sigue apuntando al path viejo. Arreglar eso (recordar
el origen real del corpus, no su path) es un cambio de contrato: ver «Fuera del módulo».

**Archivo:** `db.go:93-95` + `db.go:106`

**Qué se rompe.** `Source` se guarda absoluto en el momento de crear la base. Si el corpus se
mueve después, la base vieja sigue apuntando al path viejo (que ya no existe) y la base
nueva, sobre el corpus movido, **no choca** con ella: la comparación es contra el path
viejo. Dos bases cubren el mismo contenido y una de las dos está rota.

**Por qué importa.** No es tanto el bug como la falta de un aviso: `db list` muestra un
`origen` que no existe y nada lo denuncia. Un `db info` sobre la base vieja muestra el path
viejo como si fuera válido.

**Test:** `TestOverlapAgainstAStalePath`.

---

## LOW — `Slugify` pierde los acentos

**Estado:** ✅ **arreglado** — `8bff03f` (`fix(db): Slugify translitera los acentos en vez de
perderlos`). `Slugify` translitera los acentos a su letra base (`Árbol` → `arbol`, `Ñandú` →
`nandu`) en vez de descartarlos: dos carpetas distintas ya no colapsan al mismo slug, así que el
nombre de la base es reproducible.

**Qué se pierde:** el nombre ya no es el "slug ascii" crudo de antes (`rbol`): `Árbol` da
`arbol`. Las bases ya creadas conservan su nombre (el nombre vive en el directorio y en el
`meta.json`).

**Archivo:** `db.go:189-210`

**Qué se rompe.** Solo pasan `[a-z0-9]`; los demás caracteres se descartan. `"Árbol"` →
`"rbol"`, `"Ñandú"` → `"nandu"`. Dos carpetas distintas que colapsan al mismo slug (por
ejemplo `Árbol` y `rbol`) se distinguen por el sufijo **aleatorio**, así que los nombres
no son reproducibles: crear la misma base dos veces da nombres distintos.

**Por qué importa.** Cosmético, pero el nombre de la base es lo que el usuario escribe en
`search --db`. Vale la pena mencionarlo en el README (ya está).

**Test:** `TestSlugify` (ya existía, caso `"  Árbol  "` → `"rbol"`).

---

## Fuera del módulo (para el que lo arregle)

- **`cmd/argosctl/main.go:1803-1810`** — en `db create`, si `EnsureCollection` tiene éxito pero
  `EnsurePayloadIndexes` falla, el `mgr.Remove(meta.Name)` de rollback borra el `meta.json`
  pero **deja la colección de Qdrant creada**. Base sin metadato, colección con vectores: el
  mismo huérfano que describe R-1, pero del lado de Qdrant. No es `internal/db`, así que queda
  anotado y no se toca.
- **`cmd/argosctl/main.go:2663-2669`** — el loop de nombres de `db reindex` usa `Get` para
  preguntar "¿este nombre está libre?". Debería preguntar por la **existencia del directorio**
  (`os.Stat`), que es lo que mira `unique()`. Con `Get`, un `meta.json` roto hace que el loop
  se detenga en un nombre ya ocupado (ver el HIGH de arriba).
- **`cmd/argosctl/main.go:1903`** — `mgr.Remove(meta.Name)` debería usar el **directorio** que
  se leyó (`positional[0]`), no el campo `name` del `meta.json`: si difieren, el paso 3 falla
  después de que el paso 2 ya borró la colección.
