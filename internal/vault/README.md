# internal/vault

Descubrimiento del corpus. Camina el vault y decide **qué archivos entran al índice**. No indexa
nada: solo produce la lista.

La frontera está puesta a propósito. Los filtros viven acá y no en el indexador porque el mismo
recorrido alimenta el dry-run, el conteo y el diff incremental futuro. Si el filtro estuviera en
el indexador, el dry-run no podría decir qué se indexaría sin indexarlo.

## Superficie pública

| Símbolo | Qué hace |
|---|---|
| `Options` | Qué se incluye: extensiones, exclusiones, directorios salteados, tamaño máximo |
| `DefaultOptions()` | El default del proyecto: solo Markdown |
| `Walk(root, opts) ([]File, error)` | Recorre `root` y devuelve los candidatos, ordenados por ruta relativa |
| `WalkChecked(root, opts) (WalkResult, error)` | Igual, pero **informa qué no pudo leer**: el que indexa necesita esa diferencia |
| `WalkResult` | `Files []File` + `Skipped []Skip`; `Partial() bool` dice si el recorrido fue incompleto |
| `Skip` | Una entrada que el recorrido no pudo leer: `Path` + `Err` |
| `File` | Un candidato: path absoluto (siempre), rel, ext, tamaño, mtime |
| `NormalizeExt(ext) string` | `"md"`, `".MD"`, `" .Pdf "` → `".md"`, `".pdf"`, `""` |
| `Summarize(files) Summary` | Agrupa por extensión: cantidad y bytes |
| `ExtNone` | La clave de `Summary.ByExt` para los archivos sin extensión: `"(sin extensión)"` |
| `Hash(path) (string, error)` | sha256 del contenido, hex |

`Options`:

| Campo | Significado | Default |
|---|---|---|
| `Include` | Extensiones a conservar (`".md"`, `"pdf"`). **Vacío significa todas** | `[".md"]` |
| `Exclude` | Extensiones a quitar del conjunto incluido | vacío |
| `ExcludeDirs` | Directorios a saltear por **nombre base**, a cualquier profundidad, **sin distinguir mayúsculas**. Una entrada que empieza con `/` es un patrón anclado a la raíz | `[".git", ".obsidian", ".rag", ".trash", "node_modules", "venv", ".venv"]` |
| `MaxSize` | Saltea archivos mayores a N bytes. `0` = sin límite | `0` |

## El filtro de extensiones

El orden de la decisión es fijo (`vault.go:170-176`):

1. `ext := NormalizeExt(filepath.Ext(d.Name()))` — minúsculas, con punto.
2. Si `Include` no está vacío y `ext` no está en él → el archivo no entra.
3. Si `ext` está en `Exclude` → el archivo no entra. **Exclude gana sobre Include.**

Por eso `Exclude` no es "todo lo que no sea Markdown": es una resta sobre lo que Include ya dejó
pasar. `Include: [".md", ".txt"]` + `Exclude: ["txt"]` deja solo `.md`.

`Include` vacío significa "todo". Es un default peligroso si se arma a mano: un `Options{}` a mano
indexa PDFs, `.txt`, `.png` y cualquier cosa que haya en el disco. `DefaultOptions()` es el único
constructo seguro.

Extensiones aceptadas por defecto: **`.md` únicamente**. Los PDF se incluyen recién cuando el
caller pasa `Include: [".md", ".pdf"]`.

Un archivo sin extensión (`README`) tiene ext `""`, así que **no entra** con el default. Con
`Include` vacío, entra.

## Qué NO se ignora

| Cosa | ¿Se ignora? | Por qué |
|---|---|---|
| `.gitignore` | **No** | `vault` no lo lee. El filtro es por extensión y por directorio, no por reglas de git |
| Archivos ocultos | **No**, en general | Un `.notas.md` entra. Solo se saltan los directorios ocultos que están en `ExcludeDirs` |
| Directorios ocultos | Solo los de `ExcludeDirs` | `.git`, `.obsidian`, `.rag`, `.trash` sí. `.cache`, `.config`, `.venv2` **no** |
| Archivos dentro de `.git` | Sí | `.git` está en `ExcludeDirs` por nombre base, a cualquier profundidad |
| `node_modules`, `venv` | Sí | idem, por nombre base |

`ExcludeDirs` matchea el **nombre base**, no la ruta: `ExcludeDirs: ["build"]` saltea
`/a/build/` y `/b/build/`. Para excluir solo el `build` de la raíz hay que anclar el patrón con
`/`: `ExcludeDirs: ["/build"]` saltea `<root>/build` y nada más. Las dos formas conviven: un
nombre sin `/` sigue matcheando a cualquier profundidad.

El `.gitignore` no se sigue por decisión de diseño: el vault personal no es un checkout de git, y
un archivo ignorado por git puede ser justo el documento que se quiere indexar. Cuando el filtro
por `.gitignore` haga falta, tiene que entrar como una capa explícita (y con su propio conjunto de
tests), no como efecto colateral del recorrido.

## Symlinks

`filepath.WalkDir` **no sigue** symlinks. En `vault.go:167-169` el filtro es:

```go
if !d.Type().IsRegular() {
    return nil
}
```

Un symlink (a archivo o a directorio) tiene tipo `ModeSymlink`, no `ModeRegular`: se saltea. Consecuencias:

- Un symlink a un `.md` real **no** aparece en el resultado. Se indexa el archivo original, no el
  enlace.
- Un symlink a un directorio **no** entra, y por lo tanto **no se recorre**: no hay bucles, no hay
  recursión infinita, no hace falta ninguna protección contra loops.
- Un symloop (`a -> b`, `b -> a`) es inofensivo por la misma razón: nunca se sigue.

Esto es lo contrario de `filepath.Walk`, que sí sigue symlinks y sí puede entrar en un loop. La
elección de `WalkDir` es lo que hace que el bug de loop no exista.

**Excepción:** la raíz. `Walk` la resuelve con `filepath.EvalSymlinks` antes de recorrer
(`vault.go:141-143`), así que una raíz que es symlink a un directorio **sí** entra y sus archivos
aparecen. La resolución es solo para **recorrer**: `File.Path` se expresa bajo la raíz
**configurada** (`~/Vault/a.md`, no `/mnt/datos/a.md`), así que los filtros del llamador —que
comparan contra la ruta configurada— siguen matcheando. `Rel` es relativo a la raíz resuelta: es
el mismo caminando el link o el directorio real, y el manifest no se rompe. Ver `bugs.md`.

## Archivos que cambian durante el recorrido

`Walk` toma el tamaño y el mtime de cada archivo al momento de recorrerlo (`d.Info()`). Si el
archivo cambia después, esos dos valores quedan viejos — son una foto, no una promesa. `ingest` lo
sabe: por eso compara mtime y tamaño contra el manifest **antes** de hashear
(`internal/ingest/ingest.go:162-165`) y vuelve a hashear si no coinciden. Ojo: el mtime viene
truncado a segundos (`vault.go:198`), así que dos cambios dentro del mismo segundo son
indistinguibles y el archivo se saltea. Ver `bugs.md`.

Un archivo que desaparece entre el listado y el `d.Info()` se saltea en silencio (`vault.go:131-134`):
no es un error, no aparece en la lista. `ingest` lo va a tratar como eliminado en el prune. El
mismo camino se usa cuando el `stat` falla por permisos, así que "no lo pude leer" y "no existe"
son indistinguibles para el caller. Ver `bugs.md`.

## `Hash` — el contrato con el indexador

```go
func Hash(path string) (string, error)
```

Devuelve el **sha256 del contenido del archivo**, en hex minúsculas. Sin prefijo, sin salt, sin
canonicalización: es el sha256 crudo de los bytes, el mismo que `sha256sum` imprime.

Qué incluye: **solo el contenido**. No el path, no el mtime, no el tamaño, no el modo.

Qué no cambia: el formato. Es un contrato, no un detalle interno:

- `manifest.FileState.Hash` guarda este valor (`internal/manifest/manifest.go:21`).
- `ingest` lo compara contra el manifest para decidir si reindexa
  (`internal/ingest/ingest.go:166-172`).
- El mismo hash va al payload de Qdrant como `file_hash`
  (`internal/ingest/ingest.go:248`), que es por donde el prune borra (`ingest.go:333`).

**Si cambia el algoritmo, se reindexa el vault entero.** No hay migración: los hashes viejos no
coinciden con los nuevos, así que cada archivo se procesa otra vez y cada payload viejo queda
apuntando a un `file_hash` que ya no existe. Esa es exactamente la razón por la que este README
fija el algoritmo en prosa: para que un cambio futuro sea una decisión consciente.

`Hash` es determinista: mismo contenido → mismo hash, siempre. No depende del path ni del mtime,
así que **mover** un archivo dentro del vault no lo reindexa… salvo que también cambie su ruta
relativa, que es la clave del manifest (`man.Get(file.Rel)`), y eso sí dispara el reindex del
archivo. Ojo: mover un archivo es *cambiar su ruta relativa*, y eso invalida la entrada del
manifest aunque el contenido sea idéntico.

`Hash` lee el archivo entero en memoria solo si el archivo cabe: `io.Copy` va del archivo al
`hash.Hash`, así que la memoria usada es la del buffer de `io.Copy` (32 KB), no la del archivo.
Un PDF de 200 MB no se carga entero en RAM.

`Hash` **verifica**. Antes de leer: la ruta tiene que ser un archivo regular —un directorio, un
device o un fifo no describen ningún contenido, y abrir un fifo se queda bloqueado para
siempre—. Después de leer: si el archivo cambió mientras se leía (tamaño o mtime), el hash no
describe ningún contenido real, así que es un **error**, no un hash de un estado partido. Los dos
errores salen con el prefijo `vault: `.

## Errores

| Situación | Resultado |
|---|---|
| La raíz no existe | `vault: <error de os.Stat>` (`vault.go:131-133`) |
| La raíz no es un directorio | `vault: root is not a directory` (`vault.go:135-137`) |
| Sin permiso para leer un subdirectorio | Se saltea ese subdirectorio, el resto del recorrido sigue, y **queda en `Skipped`** |
| Sin permiso para leer un archivo | Se saltea el archivo, sin aviso |
| Un archivo desaparece durante el recorrido | Se saltea y queda en `Skipped` con `ENOENT`: no es un recorrido parcial (el archivo ya no está) |
| Cualquier error a mitad del recorrido | La entrada se saltea, **quelta en `Skipped`** y el recorrido sigue |
| El recorrido entero falla | `vault: <error del recorrido>`, con la causa intacta (`errors.Is` funciona) |
| La raíz es un symlink que no se puede resolver | `vault: cannot resolve the root symlink <ruta>: <error>` |
| `Hash` sobre algo que no es un archivo regular | `vault: <ruta> is not a regular file` |
| `Hash` sobre un archivo que cambió mientras lo leía | `vault: <ruta> changed while it was being hashed` |

El wrap `"vault: %w"` existe en el `os.Stat` inicial, en el error del recorrido y en el error que
se devuelve cuando la corrida termina sin archivos. Los errores que no terminan la corrida **no se
descartan**: quedan en `WalkResult.Skipped`, que es donde el indexer lee si el recorrido fue
parcial. Ver `bugs.md`.

## Recorrido parcial: `WalkChecked`

`Walk` tiene dos problemas que no son de la firma sino de lo que **no dice**:

1. Si una entrada no se puede leer, `Walk` la saltea y sigue. Si al final encontró archivos,
   devuelve `(files, nil)`: el llamador no puede distinguir "el vault tiene 100 archivos" de "el
   vault tiene 100 archivos y 3 más que no pude leer".
2. `ingest` usa esa lista como el conjunto `present` y **prunea** lo que no está: un recorrido
   parcial borra del índice archivos que siguen en disco.

`WalkChecked` resuelve las dos:

```go
res, err := vault.WalkChecked(root, opts)
// res.Files   → los que se pudieron leer
// res.Skipped → los que no: {Path, Err}
// res.Partial() → true si quedó algo sin leer
```

`Partial()` ignora los `ENOENT`: un archivo que desapareció entre el `readdir` y el `stat` **no
está** en disco, así que el prune tiene que borrarlo del índice. Todo lo demás (permisos,
`ENAMETOOLONG`, `EIO`) es "no lo vi, pero puede estar": el prune no puede correr.

`Walk` sigue existiendo con su firma de siempre y su comportamiento de siempre: es un wrapper de
`WalkChecked` que devuelve solo los archivos y el error de siempre (cero archivos con un error
dentro **sí** es un error). Para el indexador, `WalkChecked` es la entrada correcta.

## Invariantes

1. `Walk` no sigue symlinks **dentro** del árbol: un symlink no es un archivo regular y no se
   entra a un directorio enlazado. Sin loops posibles. La raíz **sí** se resuelve
   (`vault.go:141-143`), con las consecuencias en `bugs.md`.
2. `Exclude` gana sobre `Include`.
3. `Include` vacío = todas las extensiones. `DefaultOptions()` es el único default seguro.
4. `ExcludeDirs` matchea por nombre base, a cualquier profundidad, sin distinguir mayúsculas de
   minúsculas (igual que las extensiones).
5. `Hash` es sha256 hex del contenido puro. Cambiarlo reindexa todo.
6. Un error en una rama no aborta el recorrido y **queda registrado** en `WalkResult.Skipped`: el
   llamador puede distinguir "el vault tiene N" de "el vault tiene N y algunos más que no vi".
   `Walk` (la forma corta) no expone esa diferencia; `WalkChecked` sí. Ver `bugs.md`.
