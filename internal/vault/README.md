# `internal/vault` — descubrimiento del corpus

## Qué es y por qué existe

Camina el vault y decide **qué archivos entran al índice**. No indexa nada: solo produce la lista.

La frontera está puesta a propósito. Los filtros viven acá y no en el indexador porque el mismo
recorrido alimenta el dry-run, el conteo y el diff incremental futuro. Si el filtro estuviera en
el indexador, el dry-run no podría decir qué se indexaría sin indexarlo.

Es el primer eslabón de la cadena del documento:

```
vault.WalkChecked  →  internal/parse  →  internal/parse/layout (opcional)  →  internal/chunk
 (qué archivos)      (estructura)        (columnas/OCR de PDF)                (pasajes)
```

## Qué NO hace

- **No convierte los archivos en estructura.** Eso es `internal/parse`: acá el archivo es un
  `File` con path, extensión, tamaño y mtime, sin una sola sección.
- **No corta los documentos en pasajes.** Eso es `internal/chunk`: acá un archivo es una unidad
  indivisible de la lista.
- **No extrae el texto.** Ni Markdown, ni HTML, ni PDF: el contenido del archivo no se lee en
  este módulo, salvo su hash.
- **No embebe ni escribe en el índice.** Eso es `internal/embed` e `internal/ingest`.
- **No resuelve enlaces entre documentos.** Un `[[Notas]]` viaja como texto: no hay grafo de
  wikilinks todavía en ningún módulo de la cadena.

## Features

### La superficie pública

- **Entrada:** la raíz del vault (un path) y las `Options` que dicen qué se incluye (extensiones,
  exclusiones, directorios salteados, tamaño máximo). `DefaultOptions()` devuelve el default del
  proyecto: solo Markdown.
- **Salida:** `WalkChecked` devuelve un `WalkResult` con los `File` encontrados y las entradas que
  no pudo leer (`Skipped`); `Walk` devuelve solo los `File`, ordenados por ruta relativa; `Hash`
  devuelve el sha256 del contenido en hex; `Summarize` devuelve el `Summary` agrupado por
  extensión.
- **Errores:** `WalkChecked` y `Walk` fallan solo cuando el recorrido no puede ocurrir: raíz
  inexistente (`vault: <error de os.Stat>`), raíz que no es un directorio (`vault: root is not a
  directory`), symlink de raíz que no se puede resolver, o fallo del recorrido entero. Una
  entrada ilegible **no** es error: queda en `Skipped`.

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

### El filtro de extensiones

- **Entrada:** el nombre del archivo encontrado (`d.Name()`) y las listas `Include` y `Exclude` de
  las `Options`.
- **Salida:** la extensión normalizada (minúsculas, con punto) y la decisión de si el archivo
  entra: `Exclude` gana sobre `Include`.
- **Errores:** ninguno: es un filtro puro. El `Include` vacío significa "todas las extensiones";
  `DefaultOptions()` es el único default seguro.

El orden de la decisión es fijo (`vault.go:238-244`):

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

### Qué NO se ignora

- **Entrada:** las `Options` del recorrido y las reglas del repo (`.gitignore`).
- **Salida:** la lista de cosas que el recorrido **no** filtra: el `.gitignore` no se lee, los
  archivos ocultos no se ignoran en general, y los directorios ocultos solo se saltan si están en
  `ExcludeDirs`.
- **Errores:** ninguno. La consecuencia es de cobertura, no de falla: un archivo que el walker no
  filtra entra al corpus y hay que indexarlo.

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

### Symlinks

- **Entrada:** la entrada del directorio (`d`): su tipo decide si es candidata.
- **Salida:** nada: un symlink (a archivo o a directorio) se saltea, porque `d.Type().IsRegular()`
  es falso. La raíz es la excepción: sí se resuelve.
- **Errores:** ninguno al saltarlos. La raíz sí puede fallar: `vault: cannot resolve the root
  symlink <root>: <error>` si es un symlink que no se puede resolver.

`filepath.WalkDir` **no sigue** symlinks. En `vault.go:235-237` el filtro es:

```go
if !d.Type().IsRegular() {
    return nil
}
```

Un symlink (a archivo o a directorio) tiene tipo symlink, no regular: se saltea. Consecuencias:

- Un symlink a un `.md` real **no** aparece en el resultado. Se indexa el archivo original, no el
  enlace.
- Un symlink a un directorio **no** entra, y por lo tanto **no se recorre**: no hay bucles, no hay
  recursión infinita, no hace falta ninguna protección contra loops.
- Un symloop (`a -> b`, `b -> a`) es inofensivo por la misma razón: nunca se sigue.

Esto es lo contrario de `filepath.Walk`, que sí sigue symlinks y sí puede entrar en un loop. La
elección de `WalkDir` es lo que hace que el bug de loop no exista.

**Excepción:** la raíz. `WalkChecked` la resuelve con `filepath.EvalSymlinks` antes de recorrer
(`vault.go:190-202`), así que una raíz que es symlink a un directorio **sí** entra y sus archivos
aparecen. La resolución es solo para **recorrer**: `File.Path` se expresa bajo la raíz
**configurada** (`~/Vault/a.md`, no `/mnt/datos/a.md`), así que los filtros del llamador —que
comparan contra la ruta configurada— siguen matcheando. `Rel` es relativo a la raíz resuelta: es
el mismo caminando el link o el directorio real, y el manifest no se rompe. Ver `bugs.md`.

### Archivos que cambian durante el recorrido

- **Entrada:** la entrada del directorio y el `d.Info()` que se le pide al momento de recorrerla.
- **Salida:** el `File` con su `Size` y su `MTime` (truncado a segundos): **una foto**, no una
  promesa. Si el archivo cambia después, esos dos valores quedan viejos.
- **Errores:** si el `stat` falla, el archivo se saltea y **queda en `Skipped`**: el error tiene que
  llegar al llamador. Por eso `internal/ingest` no usa estos valores para decidir si reindexa:
  hashea el contenido y compara el hash contra el manifiesto.

El recorrido toma el tamaño y el mtime de cada archivo al momento de recorrerlo (`d.Info()`,
`vault.go:245`). Si el archivo cambia después, esos dos valores quedan viejos — son una foto, no
una promesa. Por eso `internal/ingest` **no** los usa para decidir si reindexa: hashea el
contenido y compara el hash contra el manifiesto (`internal/ingest/ingest.go:175-181`). El mtime
que expone `File.MTime` viene truncado a segundos (`vault.go:266`), así que dos cambios dentro del
mismo segundo son indistinguibles: sirve para el payload, no para decidir. Ver `bugs.md`.

Un archivo que desaparece entre el listado y el `d.Info()` se saltea en silencio
(`vault.go:245-253`): no es un error, no aparece en la lista. `internal/ingest` lo va a tratar como
eliminado en el prune.

### `Hash` — el contrato con el indexador

- **Entrada:** el path de un archivo.
- **Salida:** el **sha256 del contenido**, en hex minúsculas, sin prefijo, sin salt y sin
  canonicalización: el sha256 crudo de los bytes, el mismo que sha256sum imprime.
- **Errores:** el error de `os.Stat` si el archivo no existe; `vault: <path> is not a regular
  file` si es un directorio, un device o un fifo (abrir un fifo bloquearía para siempre); el
  error de apertura o de lectura; y `vault: <path> changed while it was being hashed` si el
  archivo cambió entre el stat previo y el posterior: un hash de un estado a medias no describe
  nada.

```go
func Hash(path string) (string, error)
```

Devuelve el **sha256 del contenido del archivo**, en hex minúsculas. Sin prefijo, sin salt, sin
canonicalización: es el sha256 crudo de los bytes, el mismo que sha256sum imprime.

Qué incluye: **solo el contenido**. No el path, no el mtime, no el tamaño, no el modo.

Qué no cambia: el formato. Es un contrato, no un detalle interno:

- El manifiesto guarda este valor en el estado de cada archivo (`internal/manifest`).
- `internal/ingest` lo compara contra el manifiesto para decidir si reindexa
  (`internal/ingest/ingest.go:166-172`).
- El mismo hash va al payload de Qdrant, que es por donde el prune borra.

**Si cambia el algoritmo, se reindexa el vault entero.** No hay migración: los hashes viejos no
coinciden con los nuevos, así que cada archivo se procesa otra vez y cada payload viejo queda
apuntando a un hash que ya no existe. Esa es exactamente la razón por la que este README fija el
algoritmo en prosa: para que un cambio futuro sea una decisión consciente.

`Hash` es determinista: mismo contenido → mismo hash, siempre. No depende del path ni del mtime,
así que **mover** un archivo dentro del vault no lo reindexa… salvo que también cambie su ruta
relativa, que es la clave del manifiesto, y eso sí dispara el reindex del archivo. Ojo: mover un
archivo es *cambiar su ruta relativa*, y eso invalida la entrada del manifiesto aunque el contenido
sea idéntico.

`Hash` lee el archivo entero en memoria solo si el archivo cabe: `io.Copy` va del archivo al
`hash.Hash`, así que la memoria usada es la del buffer de `io.Copy` (32 KB), no la del archivo.
Un PDF de 200 MB no se carga entero en RAM.

`Hash` **verifica**. Antes de leer: la ruta tiene que ser un archivo regular —un directorio, un
device o un fifo no describen ningún contenido, y abrir un fifo se queda bloqueado para
siempre—. Después de leer: si el archivo cambió mientras se leía (tamaño o mtime), el hash no
describe ningún contenido real, así que es un **error**, no un hash de un estado partido. Los dos
errores salen con el prefijo `vault: `.

### Errores

- **Entrada:** ninguna: esta sección es la tabla de fallas del módulo, no una operación.
- **Salida:** ninguna.
- **Errores:** los de la tabla. La regla: lo que impide **recorrer** es error y vuelve como
  `error`; lo que impide leer **una entrada** no es error y vuelve en `Skipped`.

| Situación | Resultado |
|---|---|
| La raíz no existe | `vault: <error de os.Stat>` (`vault.go:174-177`) |
| La raíz no es un directorio | `vault: root is not a directory` (`vault.go:178-180`) |
| Sin permiso para leer un subdirectorio | Se saltea ese subdirectorio, el resto del recorrido sigue, y **queda en `Skipped`** |
| Sin permiso para leer un archivo | Se saltea el archivo y **queda en `Skipped`** |
| Un archivo desaparece durante el recorrido | Se saltea y queda en `Skipped` con `ENOENT`: no es un recorrido parcial (el archivo ya no está) |
| Cualquier error a mitad del recorrido | La entrada se saltea, **queda en `Skipped`** y el recorrido sigue |
| El recorrido entero falla | `vault: <error del recorrido>`, con la causa intacta (`errors.Is` funciona) |
| La raíz es un symlink que no se puede resolver | `vault: cannot resolve the root symlink <ruta>: <error>` |
| `Hash` sobre algo que no es un archivo regular | `vault: <ruta> is not a regular file` |
| `Hash` sobre un archivo que cambió mientras lo leía | `vault: <ruta> changed while it was being hashed` |

El wrap `"vault: %w"` existe en el `os.Stat` inicial, en el error del recorrido y en el error que
se devuelve cuando la corrida termina sin archivos. Los errores que no terminan la corrida **no se
descartan**: quedan en `WalkResult.Skipped`, que es donde el indexer lee si el recorrido fue
parcial. Ver `bugs.md`.

### Recorrido parcial: `WalkChecked`

- **Entrada:** la raíz y las `Options`, iguales que en `Walk`.
- **Salida:** un `WalkResult` con `Files` y `Skipped`, y el método `Partial()` que dice si el
  recorrido dejó parte del árbol sin leer. `WalkChecked` es el que el indexador tiene que usar:
  `Walk` no puede distinguir "el vault tiene 100 archivos" de "tiene 100 y 3 más que no pude
  leer".
- **Errores:** los mismos que `Walk` (raíz inexistente, raíz que no es un directorio, symlink de
  raíz irresoluble, fallo del recorrido entero), y ninguno por una entrada ilegible: esa queda
  en `Skipped`. `Partial()` no cuenta como parcial un archivo que desapareció (ENOENT): está
  gone, no ilegible, y el prune tiene que sacarlo del índice.

`Walk` tiene dos problemas que no son de la firma sino de lo que **no dice**:

1. Si una entrada no se puede leer, `Walk` la saltea y sigue. Si al final encontró archivos,
   devuelve `(files, nil)`: el llamador no puede distinguir "el vault tiene 100 archivos" de "el
   vault tiene 100 archivos y 3 más que no pude leer".
2. `internal/ingest` usa esa lista como el conjunto `present` y **prunea** lo que no está: un
   recorrido parcial borra del índice archivos que siguen en disco.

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

### Invariantes

- **Entrada:** ninguna: esta sección lista las reglas que el módulo respeta siempre.
- **Salida:** ninguna.
- **Errores:** ninguno: son invariantes, no condiciones de falla. `Exclude` gana sobre
  `Include`; `Include` vacío = todas las extensiones; `ExcludeDirs` matchea por nombre base, a
  cualquier profundidad y sin distinguir mayúsculas.

1. `Walk` no sigue symlinks **dentro** del árbol: un symlink no es un archivo regular y no se
   entra a un directorio enlazado. Sin loops posibles. La raíz **sí** se resuelve
   (`vault.go:190-202`), con las consecuencias en `bugs.md`.
2. `Exclude` gana sobre `Include`.
3. `Include` vacío = todas las extensiones. `DefaultOptions()` es el único default seguro.
4. `ExcludeDirs` matchea por nombre base, a cualquier profundidad, sin distinguir mayúsculas de
   minúsculas (igual que las extensiones).
5. `Hash` es sha256 hex del contenido puro. Cambiarlo reindexa todo.
6. Un error en una rama no aborta el recorrido y **queda registrado** en `WalkResult.Skipped`: el
   llamador puede distinguir "el vault tiene N" de "el vault tiene N y algunos más que no vi".
   `Walk` (la forma corta) no expone esa diferencia; `WalkChecked` sí. Ver `bugs.md`.

## Cómo lo consume otro módulo

```go
// firma exacta
func DefaultOptions() Options
func NormalizeExt(ext string) string
func Walk(root string, opts Options) ([]File, error)
func WalkChecked(root string, opts Options) (WalkResult, error)
func Summarize(files []File) Summary
func Hash(path string) (string, error)
```

- **Qué recibe y qué devuelve.** `WalkChecked` devuelve `WalkResult`: `Files` son los candidatos y
  `Skipped` las entradas que no se pudieron leer. `Walk` devuelve solo `[]File`. `Hash` devuelve el
  sha256 hex del contenido.
- **Qué errores puede devolver y cuándo.** `WalkChecked` y `Walk` devuelven error solo si la
  corrida no puede existir (raíz ausente, raíz que no es un directorio, recorrido que falla entero)
  o si terminó sin archivos con un error que lo explique. Los errores de una entrada suelta no
  cortan la corrida: van a `Skipped`. `Hash` devuelve error si la ruta no es un archivo regular, si
  no se puede leer o si el archivo cambió mientras lo leía.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Ninguno: el módulo es puro. La
  raíz del vault vive en la configuración; el estado del índice, en `internal/ingest`.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `internal/ingest` | `WalkChecked` para el corpus, `Hash` para decidir si reindexar, `File` como entrada del pipeline |
| `cmd/argosctl` | `WalkChecked` y `Summarize` para el comando de conteo por extensión, `DefaultOptions` como base de las opciones de la CLI |

El contrato con el eslabón siguiente es la lista de `File`: `internal/parse` no ve el vault, ve
`File.Path` y `File.Rel` de cada candidato.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `vault.go` | 392 | Camina la raíz aplicando los filtros de extensión, directorio y tamaño; devuelve los candidatos y lo que no pudo leer; hashea el contenido de un archivo | `Options`, `DefaultOptions`, `File`, `NormalizeExt`, `Skip`, `WalkResult`, `WalkChecked`, `Walk`, `ExtNone`, `Summary`, `ExtStat`, `Summarize`, `Hash` | — (solo biblioteca estándar) |

### Bloques de `vault.go`

| Bloque | Qué resuelve |
|---|---|
| `Options`, `DefaultOptions` | La configuración del recorrido y el default seguro del proyecto |
| `NormalizeExt`, `normalizeList`, `dirSet` | La normalización de extensiones y de directorios excluidos, con el ancla `/` para la raíz |
| `underRoot` | Expresa las rutas bajo la raíz **configurada**, no bajo la resuelta |
| `Skip`, `WalkResult`, `WalkResult.Partial`, `WalkResult.firstError` | La diferencia entre "corpus completo" y "corpus parcial" |
| `WalkChecked` | El recorrido: resolución de la raíz, filtros, skips y orden final |
| `Walk` | La forma corta, histórica, que no expone los skips |
| `ExtNone`, `Summary`, `ExtStat`, `Summarize` | El agregado por extensión que usa el resumen de la CLI |
| `statFile`, `hashState`, `stateOf`, `changedSince`, `Hash` | El hash verificado del contenido |

## Decisiones

### Los filtros viven en `vault`, no en el indexador

- **Por qué:** el mismo recorrido alimenta el dry-run, el conteo y el diff incremental futuro. Con
  el filtro en el indexador, el dry-run no podría decir qué se indexaría sin indexarlo.
- **Alternativa descartada:** que `internal/ingest` filtrara al consumir la lista. Se descartó
  porque obliga a duplicar la lógica de filtros en cada consumidor.
- **Costo:** `vault` tiene que conocer la forma del vault (extensiones, directorios typical). Se
  acepta: son datos de configuración, no de dominio.

### `Exclude` gana sobre `Include`

- **Por qué:** `Exclude` es una resta explícita sobre el conjunto que `Include` ya dejó pasar. Si
  ganara `Include`, `Include: [".md"]` + `Exclude: [".md"]` sería ambiguo.
- **Alternativa descartada:** que `Exclude` se aplicara antes que `Include`. Se descartó porque
  `Include` vacío significa "todas" y una resta previa rompería ese default.
- **Costo:** dos listas que se cruzan; el orden importa y está fijado en el código.

### `WalkDir`, que no sigue symlinks, en lugar de `Walk`

- **Por qué:** `filepath.WalkDir` no sigue symlinks: no hay forma de entrar en un symloop, y no hace
  falta ninguna protección extra. `filepath.Walk` sí los sigue y puede entrar en un loop.
- **Alternativa descartada:** `filepath.Walk` con un conjunto de visitados para evitar el loop. Se
  descartó porque el costo es un `map` de visitados en cada recorrido.
- **Costo:** un symlink a un `.md` real no se indexa. Aceptado: se indexa el original.

### La raíz se resuelve para recorrer, pero las rutas salen bajo la raíz configurada

- **Por qué:** una raíz que es symlink a un directorio tenía que entrar (devolvía cero archivos sin
  error), pero los filtros del llamador comparan contra la ruta **configurada**: si `File.Path`
  saliera bajo la ruta resuelta, el filtro por path del CLI no matchearía nada.
- **Alternativa descartada:** devolver las rutas bajo la raíz resuelta, o guardar las dos. Se
  descartó: duplicar el campo obliga a todos los consumidores a saber cuál usar.
- **Costo:** `File.Path` y `File.Rel` no son el mismo prefijo; `Rel` es relativo a la raíz
  resuelta y `Path` a la configurada.

### `WalkChecked` distingue el corpus completo del parcial

- **Por qué:** el prune borra del índice lo que no está en la lista. Con un recorrido parcial, se
  borran archivos que siguen en disco.
- **Alternativa descartada:** hacer que `Walk` devuelva error ante cualquier skip. Se descartó
  porque un solo archivo ilegible dejaría de indexar el vault entero.
- **Costo:** dos funciones que hacen casi lo mismo, y el llamador tiene que elegir la correcta.
  `Walk` queda como wrapper por compatibilidad.

### `Hash` es el sha256 crudo del contenido

- **Por qué:** es lo que guarda el manifiesto y lo que compara el indexador para decidir si
  reindexa. Un formato estable y sin canonicalización evita migraciones.
- **Alternativa descartada:** hashear ruta + contenido, o usar un formato con prefijo de
  algoritmo. Se descartó porque el cambio de algoritmo reindexa todo el vault y no hay migración.
- **Costo:** el hash no dice de qué archivo viene; la ruta va aparte, en el payload.

### Los errores que no cortan la corrida no se descartan

- **Por qué:** un archivo que no se pudo leer y uno que no existe se veían iguales para el
  llamador. Con `Skipped` y `Partial()` el indexer puede distinguir "no lo vi, pero puede estar"
  de "ya no está", y el prune puede correr solo en el segundo caso.
- **Alternativa descartada:** devolver el primer error y abortar. Se descartó porque un permiso
  denegado en una subcarpeta dejaría fuera el resto del corpus.
- **Costo:** `WalkResult` grew con un campo que casi ningún consumidor mira hoy, y `Walk` no lo
  expone.
