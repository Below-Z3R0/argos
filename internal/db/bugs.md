# Bugs de `internal/db`

> Hallazgos verificados con tests en `db_extra_test.go` (todos deterministas, `t.TempDir()`,
> sin red). Severidad: **HIGH** (rompe el uso normal) · **MEDIUM** (degradación o trampa
> futura) · **LOW** (higiene).
>
> El módulo tiene 189 líneas y 97.6% de cobertura: no hay muchos bugs, pero los que hay son
> de los que importan — todos verificados, ninguno rompe el camino feliz.

---

## HIGH — Una base con `meta.json` corrupto no se puede borrar

**Estado:** ✅ **arreglado** — `Remove` ya no hace `Get` previo: valida el nombre, exige que el directorio exista y borra. Una base con `meta.json` corrupto es la que el operador necesita sacar. De paso rechaza nombres que escapan de la raíz (`..`, `a/b`).
**Archivo:** `db.go:136-141` (`Remove`) + `db.go:71-74` (`List`)

```go
func (m *Manager) Remove(name string) error {
	if _, err := m.Get(name); err != nil {   // ← falla si el JSON está roto
		return err
	}
	return os.RemoveAll(m.Dir(name))
}
```

**Qué se rompe.** `Remove` exige un `Get` exitoso antes de borrar nada. `Get` falla si
`meta.json` no es JSON válido. Y `List` se salta ese mismo directorio en silencio
(`db.go:71-74`: "an incomplete directory is not a base"). O sea:

- `db list` → la base **no aparece**.
- `db rm <base>` → falla con `db <base>: invalid character ...`.
- El directorio sigue en disco para siempre.

**Por qué importa.** Es una base que el usuario no ve y no puede quitar. Peor: la **colección
de Qdrant sigue viva** (`argos_<nombre>`), porque `db rm` es el único que la borra y no llega
a esa parte. Quedás pagando embeddings que no se pueden limpiar desde la CLI. Solo se
resuelve a mano, editando o borrando el `meta.json`.

**Test:** `TestRemoveCorruptBaseFails` (+ `TestGetCorruptMeta`, `TestListSkipsCorruptBase`).

---

## MEDIUM — La superposición se compara por path léxico, no por path resuelto

**Archivo:** `db.go:106` + `db.go:144-149` (`within`)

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

**Test:** `TestOverlapDoesNotResolveSymlinks`.

---

## MEDIUM — Si `List()` falla, toda la protección por superposición desaparece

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

**Test:** `TestOverlapCheckIsSkippedWhenListFails` (reproduce el bug con un root a `0o300`).

---

## MEDIUM — El nombre único y la colección se pueden desalinear

**Archivo:** `db.go:113-116`

```go
meta.Name = m.unique(meta.Name)          // puede cambiar "v2" → "v2-b63a"
if meta.Collection == "" {
	meta.Collection = "argos_" + meta.Name
}
```

**Qué se rompe.** `unique()` corre **antes** de derivar la colección, así que el caso normal
está bien. Pero si el caller pasa `Collection` explícita y el nombre cambia por colisión,
la derivación no se recalcula: la base se llama `v2-b63a` y su colección se llama `argos_v2`.
Base y colección se contradicen.

Hoy solo lo dispara `db reindex` (`cmd/argosctl/main.go:2673` pasa `Collection: "argos_" +
baseName` a mano), y ahí el nombre ya está elegido para estar libre, así que no llega a
colisionar. Es una bomba de tiempo en la API, no un bug que muerda hoy.

**Por qué importa.** El invariante "una base ⇔ una colección" es la base de todo el
razonamiento de `db list`, `search --db` y `db rm`. Si se rompe, `db rm` borra una colección
que no es de la base que dice borrar.

**Test:** `TestExplicitCollectionDoesNotFollowTheUniqueName`.

---

## MEDIUM — El nombre de la base no se sanea: un `..` escapa del root

**Archivo:** `db.go:37` (`Dir`) + `db.go:110-113` (`create`)

```go
func (m *Manager) Dir(name string) string { return filepath.Join(m.Root, name) }
```

**Qué se rompe.** `Name` se usa tal cual para armar el path del directorio. `filepath.Join`
normaliza, pero `../` sube: `Name: "../escapada"` escribe el `meta.json` **fuera** de
`<home>/dbs`, en `<home>/escapada/`. La base no aparece en `List()` (que solo mira el root) y
queda invisible para todo el sistema.

**Por qué importa.** `db create --name` toma el nombre de la línea de comandos. No hay
validación de que el nombre sea un identificador. El caso realista es benigno (el usuario se
equivoca y la base desaparece), pero el caso patológico es `Remove` con un nombre que
contenga `..`: `os.RemoveAll(m.Dir(name))` borra un árbol **fuera** del root de bases. Hoy
`Get` lo frena (el `meta.json` tiene que existir y ser JSON válido), así que no es
arbitrario — pero la barrera es accidental, no deliberada.

**Test:** `TestNameIsNotSanitized`.

---

## MEDIUM — No se valida que `Dims` coincida con el modelo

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

**Test:** `TestExplicitNameIsNotSlugified`.

---

## LOW — El path guardado envejece si el corpus se mueve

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

**Archivo:** `db.go:168-189`

**Qué se rompe.** Solo pasan `[a-z0-9]`; los demás caracteres se descartan. `"Árbol"` →
`"rbol"`, `"Ñandú"` → `"nandu"`. Dos carpetas distintas que colapsan al mismo slug (por
ejemplo `Árbol` y `rbol`) se distinguen por el sufijo **aleatorio**, así que los nombres
no son reproducibles: crear la misma base dos veces da nombres distintos.

**Por qué importa.** Cosmético, pero el nombre de la base es lo que el usuario escribe en
`search --db`. Vale la pena mencionarlo en el README (ya está).

**Test:** `TestSlugify` (ya existía, caso `"  Árbol  "` → `"rbol"`).

---

## Fuera del módulo (para el que lo arregle)

`cmd/argosctl/main.go:1803-1810` — en `db create`, si `EnsureCollection` tiene éxito pero
`EnsurePayloadIndexes` falla, el `mgr.Remove(meta.Name)` de rollback borra el `meta.json`
pero **deja la colección de Qdrant creada**. Base sin metadato, colección con vectors: el
mismo huérfano que describe el primer bug, pero del lado de Qdrant. No es `internal/db`,
así que queda anotado y no se toca.
