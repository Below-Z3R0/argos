# BUGS — internal/vault

Hallazgos de la auditoría. Ninguno fue arreglado en esta pasada: la regla del proyecto es que un
módulo sin bugs documentados no está auditado.

Severidad: **CRITICAL** (rompe el uso normal) · **HIGH** (puede fallar en producción) ·
**MEDIUM** (degradación o trampa futura) · **LOW** (higiene).

Los cuatro casos que pedía el encargo — symlink loop, permisos denegados, archivos que cambian
durante el recorrido y raíz inexistente — están verificados con tests, no con lectura. El test
que verifica cada uno está nombrado en la sección correspondiente.

---

## HIGH — Una raíz que es un symlink devuelve cero archivos, sin error

**Estado:** ✅ **arreglado** — `Walk` resuelve la raíz con `EvalSymlinks` antes de recorrer. Con y sin barra final se cubican los mismos archivos; `TestWalkFollowsASymlinkedRoot`.
**Archivo:** `vault.go:130-143`

`Walk` valida la raíz con `os.Stat`, que **sigue** symlinks: una raíz que es un symlink a un
directorio pasa la validación y `st.IsDir()` es true. Pero el recorrido usa
`filepath.WalkDir`, que hace `os.Lstat` sobre la raíz: la entrada de la raíz es el symlink, no un
directorio, y el recorrido no entra.

Resultado verificado (`TestWalkWithSymlinkRootReturnsNothing`):

```
root symlink (no trailing slash): 0 files []
root symlink (trailing slash):    1 files [a.md]
```

**Por qué importa:** un symlink es la forma normal de montar un vault (`~/Vault -> /mnt/datos`).
El usuario configura la ruta, Argos no reporta ningún error, y el índice sale **vacío**. Peor: como
`ingest` hace prune de lo que no está en `present`, un reindex con la raíz symlinkada **borra los
puntos del índice anterior**. Un vacío silencioso que además destruye lo indexado.

La inconsistencia de la barra final agrava el diagnóstico: `root/` (con slash) entra y `root` (sin
slash) no, sobre el mismo symlink. El slash final hace que el kernel resuelva el enlace.

**Cómo se verifica:** `TestWalkWithSymlinkRootReturnsNothing` — el log del test deja ver los dos
comportamientos distintos.

**Caso gemelo, verificado:** la raíz **sin permiso de lectura** (`0000`) devuelve lo mismo —
0 archivos, `err == nil` (`TestWalkWithUnreadableRootReturnsNothingWithoutError`, log:
`unreadable root: 0 files, err=<nil>`). El `SkipDir` de `vault.go:157` se come la raíz entera y
el `WalkDir` la toma como final del recorrido. Dos causas distintas, mismo resultado silencioso.

**Qué falta:** resolver la raíz una vez y caminar el camino real (`filepath.EvalSymlinks`), o
detectar el caso y devolver un error explícito: "la raíz es un symlink, use la ruta resuelta" /
"no se puede leer la raíz".

---

## HIGH — El recorrido aborta entero ante un error que no sea de permisos

**Estado:** ✅ **arreglado** — un error en una entrada se saltea (y en un directorio hace `SkipDir`) en vez de abortar; el primero se guarda y, si la corrida termina con cero archivos, se devuelve como error. `TestWalkSkipsAnUnreadableSubtree` y `TestWalkWithUnreadableRootIsAnError`.
**Archivo:** `vault.go:150-160`

```go
if err != nil {
    if errors.Is(err, fs.ErrPermission) {
        ...
    }
    return err   // ← aborta el recorrido completo
}
```

Solo `fs.ErrPermission` se trata con tolerancia. Cualquier otro error — `ENAMETOOLONG`,
`ENOTDIR`, `ELOOP`, `EIO` — sale del `WalkDir` y **cancela el recorrido**: los archivos ya
recorridos se pierden, porque `Walk` devuelve `nil, err` (`vault.go:202-204`).

Verificado con un árbol de 40 niveles de 200 caracteres (`TestWalkAbortsOnANonPermissionError`): el
recorrido muere con `file name too long` y devuelve `nil` archivos, no los que ya había leído.

**Por qué importa:** un solo archivo raro en una rama del vault hace que el indexado completo
falle, sin lista parcial. La tolerancia a errores de permisos muestra que la intención era
resiliente; el criterio se quedó corto.

**Qué falta:** tratar el error como no fatal (saltar la entrada y seguir) o, al menos, devolver
los archivos leídos junto con el error.

---

## MEDIUM — `ExcludeDirs` saltea por nombre base, en cualquier profundidad

**Archivo:** `vault.go:152-157`

```go
if path != root && skipDirs[d.Name()] {
    return fs.SkipDir
}
```

El match es por **nombre base**, no por ruta. `ExcludeDirs: ["build"]` saltea
`/a/build/` y también `/b/build/`, a cualquier nivel. Verificado en
`TestWalkExcludeDirsMatchesBaseNameAtAnyDepth`.

**Por qué importa:** es la diferencia entre "excluir la carpeta `build` de la raíz" y "excluir
*todas* las carpetas `build` del vault". Con el default (`node_modules`, `venv`, `.venv`) es lo
correcto: esos nombres casi nunca son contenido. Con un nombre genérico como `build`, `dist` o
`tmp`, el surprise es fácil. Y un documento que viva en `/notas/build/2026.md` desaparece sin
aviso.

**Qué falta:** documentarlo (ya está en el README), o admitir un patrón de ruta
(`/build` vs `build`).

**Estado:** ✅ **arreglado** — `ExcludeDirs` admite las dos formas:

| Entrada | Qué saltea |
|---|---|
| `"build"` | el **nombre base** `build`, a cualquier profundidad (comportamiento viejo, intacto) |
| `"/build"` | solo el `build` **de la raíz**, por ruta relativa a la raíz |

El default no cambia (ninguna de sus entradas tiene `/`). Cubierto por
`TestExcludeDirsAcceptsARootAnchoredPathPattern` (el test documentaba el bug: la aserción está
invertida).

---

## MEDIUM — Un directorio oculto no está excluido salvo que esté en la lista

**Archivo:** `vault.go:36`, `vault.go:161-165`, `vault.go:152-157`

La lista por defecto excluye `.git`, `.obsidian`, `.rag` y `.trash`, pero **no** los directorios
ocultos en general. Verificado (`TestWalkDefaultDoesNotExcludeArbitraryHiddenDirs`): `.cache/c.md`
**entra** en el índice.

**Por qué importa:** es la asymetría que más sorprende. Un archivo oculto sí se indexa
(`.notas.md` entra, `TestWalkIncludesHiddenFiles`), y un directorio oculto también, salvo cuatro
nombres puntuales. Un vault con `.space/`, `.stfolder/`, `.sync/` o `.trash/` propio se indexa
completo, incluyendo basura de sincronización.

**Qué falta:** o una regla "los ocultos no se indexan" (y entonces `.notas.md` tampoco entra), o
una lista explícita y completa. Hoy es "casi todos los ocultos entran, menos cuatro".

**Estado:** 📌 **propuesta** — no se arregla acá: las dos salidas cambian **qué entra al índice**,
y esa decisión no es del paquete `vault`.

**Por qué no se arregla:** las dos opciones tienen consecuencias que `vault` no puede decidir solo:

| Opción | Qué cambia | Qué cuesta |
|---|---|---|
| Regla "los ocultos no se indexan" | `.cache/`, `.config/`, `.venv2/` dejan de entrar, **y `.notas.md` también** | Rompe el test de contrato `TestWalkIncludesHiddenFiles` (que hoy exige que `.notas.md` entre) y cambia el corpus de quien ya indexó |
| Lista explícita y completa | La lista de `ExcludeDirs` crece | Es una lista sin fin (`.space`, `.stfolder`, `.sync`, `.venv2`, …): no hay "completa" |

**La opción, escrita:** agregar `Options.ExcludeHidden bool` (default `false`, para no cambiar el
comportamiento de nadie) con dos variantes documentadas:

- `ExcludeHidden: true` → se saltea **todo** directorio cuyo nombre empieza con `.`, a cualquier
  profundidad. Los archivos ocultos (`.notas.md`) siguen entrando: son documentos, no directorios.
- `ExcludeHiddenDirs: [...]` → una lista explícita de directorios ocultos que el usuario quiera
  excluir sin nombrar de a uno.

Eso deja la decisión en `config` (`internal/config/config.go:85`, junto a `exclude_dirs`), que es
donde ya viven los filtros del proyecto, y no en el default de un paquete. **No se implementa en
esta tanda:** tocar `internal/config` y `cmd/argosctl` es otro módulo, y el encargo excluye
tocarlos.

**Nota:** mientras tanto el comportamiento es el documentado (README, sección "Qué NO se ignora")
y está cubierto por `TestWalkDefaultDoesNotExcludeArbitraryHiddenDirs`.

---

## MEDIUM — `.gitignore` no se sigue, y no hay forma de pedirlo

**Archivo:** todo el módulo; no hay ninguna lectura de `.gitignore` en el repo
(`grep -rn "gitignore" --include=*.go .` → vacío).

Verificado (`TestWalkIgnoresGitignore`): un `.gitignore` que ignora `b.md` e `ignored/` **no**
tiene efecto. `b.md` e `ignored/c.md` entran al índice.

**Por qué importa:** es una decisión, pero no está escrita como decisión en el código — y un
usuario que espera que el vault respete `.gitignore` va a indexar directorios que él mismo marcó
como excluidos. En un vault con `.gitignore` usado para excluir notas privadas o borradores, el
índice las contiene.

**Qué falta:** si se quiere, una capa explícita de `.gitignore` con su propia suite de tests. Si
no, al menos una línea en el doc comment de `Walk` que diga que no se sigue.

**Estado:** ⛔ **aceptado** — no se sigue el `.gitignore`, y ahora la decisión está escrita donde
se lee: el doc comment de `Walk` dice que el recorrido **no** sigue el `.gitignore` (además del
README, sección "Qué NO se ignora"). Eso cierra la mitad del hallazgo ("no está escrita como
decisión en el código").

**Motivo técnico:** el vault no es un checkout de git —es un corpus personal, y `git init` no es
un requisito— y un archivo ignorado por git puede ser justo el documento que se quiere indexar.
Las reglas de `.gitignore` son un lenguaje entero (negación con `!`, globs `**`, patrones
anclados, directorios-only, un `.gitignore` por directorio): seguirlas a medias es peor que no
seguirlas.

**Qué se pierde:** quien espera semántica de gitignore —excluir borradores o notas privadas
marcados en el `.gitignore`— tiene que traducirlo a mano a `ExcludeDirs`/`Exclude`, y las reglas
que no se traducen (negación, globs) no tienen equivalente en las opciones actuales. El README lo
dice para que no sea sorpresa.

**La parte "no hay forma de pedirlo" queda como propuesta dentro de esta entrada:** un
`Options.FollowGitignore` con su propio matcher es un módulo nuevo (patrones, negación,
`.gitignore` por directorio) y otra suite de tests. No entra en un arreglo de MED/LOW, y tocarlo
sin su suite deja la regla a medias.

---

## MEDIUM — `Hash` lee el archivo entero sin verificar nada antes

**Archivo:** `vault.go:258-269`

```go
f, err := os.Open(path)
...
io.Copy(h, f)
```

No hay límite de tamaño, ni chequeo de que sea un archivo regular, ni verificación posterior.
`Hash` es el gate que decide si un archivo se reindexa: si el hash cambia por una razón que no es
un cambio de contenido, todo el vault se reindexa.

**Por qué importa:** un archivo que crece entre el `Walk` (que tomó `Size` y `MTime`) y el `Hash`
(que lo lee) produce un hash de un contenido y un `Size` de otro. El manifest guarda `Hash` y
`Size` de momentos distintos. Con `ingest` el fast-path (mtime + size) saltea el hash, así que el
caso es raro; pero el `Full` index (`--full`) hashea todo y el manifest queda con datos
inconsistentes.

**Qué falta:** hashear el archivo y devolver su tamaño en la misma pasada, o al menos hashear
desde el `File` que ya se leyó.

**Estado:** ✅ **arreglado (la parte que no cambia la firma)** — `Hash` ahora **verifica antes de
leer** (la ruta tiene que ser un archivo regular: un directorio, un device o un fifo no
describen ningún contenido, y abrir un fifo se queda bloqueado para siempre) y **verifica después
de leer** (si el archivo cambió mientras se leía —tamaño o mtime— el hash no describe nada real,
así que es un error y no un hash de un estado partido). Cubierto por
`TestHashRejectsWhatIsNotARegularFile`, `TestHashFailsWhenTheFileChangesWhileItIsRead` y
`TestHashSucceedsWhenTheFileDoesNotChange`.

**Lo que queda como PROPUESTA:** que `Hash` devuelva el tamaño que leyó, para que el manifest
guarde `Hash` y `Size` de la **misma** pasada. Eso cambia la firma pública de `Hash` —
`Hash(path string) (string, error)` → `Hash(path string) (hash string, size int64, err error)`— y
por lo tanto toca `internal/ingest/ingest.go:178` y el contrato del manifest. No se hace acá.

**Nota de contrato:** `Hash` ahora devuelve error en dos casos que antes pasaban: una ruta que no
es un archivo regular, y un archivo que cambió mientras se leía. Los callers que dependían de que
`Hash` nunca fallara (o que tolerate un hash de un estado partido) tienen que revisar eso. Hoy el
único caller es `internal/ingest/ingest.go:178`, que ya trata el error como error.

---

## LOW — El error de la raíz y el error del recorrido no se envuelven igual

**Archivo:** `vault.go:131-133` vs `vault.go:212-214` vs `vault.go:202-204`

La raíz inexistente devuelve `vault: <error de os.Stat>`. El error del recorrido sale crudo, sin
el prefijo `vault: `. Un caller que filtre por prefijo para distinguir "error de vault" de "error
de otro lado" se rompe con el segundo.

**Estado:** ✅ **arreglado** — el error del recorrido sale con el mismo `fmt.Errorf("vault: %w", err)`
que el de la raíz, y conserva la causa (`errors.Is` sigue funcionando). Cubierto por
`TestTheWalkErrorIsWrappedLikeTheRootError` (el test documentaba el bug: la aserción está
invertida).

**Por qué importa:** es cosmético, pero los errores sin contexto son los que más cuesta
diagnosticar en un log de indexado.

**Qué falta:** envolver el error del recorrido con el mismo `fmt.Errorf("vault: %w", err)`.

---

## LOW — `Walk` no distingue "no hay archivos" de "el filtro no matchea nada"

**Archivo:** `vault.go:131`, `vault.go:222`, `vault.go:197`

`files` arranca como `nil` y solo se le agrega. Si nada matchea, `Walk` devuelve `nil, nil`: la
misma salida que "el vault está vacío" y que "tus filtros excluyen todo".

**Por qué importa:** `argosctl index` con un filtro equivocado imprime un resumen de 0 archivos y
no dice por qué. El prune de `ingest` va a borrar los puntos del índice: un typo en `--include`
borra el índice.

**Qué falta:** un error explícito cuando el recorrido no encontró nada pero el directorio tenía
contenido, o al menos un warning.

**Estado:** 📌 **propuesta** — `vault` no puede distinguir los dos casos por sí solo, y la
diferencia que importa no es "la lista está vacía" sino **"la lista vacía no es el corpus"**.

**Por qué no se arregla acá:** para decir "el filtro no matchea nada" hay que contar **qué se
excluyó**, y hoy la exclusión no deja rastro: `WalkChecked` cuenta los archivos que **entran**
(`WalkResult.Files`) y los que **no se pudieron leer** (`WalkResult.Skipped`), pero no los que
el filtro tiró. Sumarlos exige un campo nuevo en `WalkResult` —un contrato público— o una
estadística nueva en `Walk`. Y el aviso que importa lo tiene que dar **quien llama**, no el
paquete: `argosctl index` es el que sabe si `--include` vino de un flag o del config, y el que
tiene que decidir si aborta o avisa.

**Lo que sí está resuelto hoy, y es la parte que podía perder datos:** el `prune` de `ingest` ya
no corre cuando la lista no es el corpus completo. Por dos caminos, ambos ya en el código:

- `ingest.Options.Partial` (`internal/ingest/ingest.go:54`): lo declara quien llama.
- `WalkResult.Partial()` (`vault.go:98`): lo declara el recorrido, cuando quedó algo sin leer.

Y `cmd/argosctl` marca `partial = true` cuando el walk fue parcial
(`cmd/argosctl/main.go:1356`). Con eso, **un typo en `--include` ya no borra el índice**: es el
escenario que el hallazgo describe como "borra el índice", y ya no ocurre por ese camino.

**La opción, escrita:** agregar a `WalkResult` un contador de lo que el filtro descartó
(`WalkResult.Filtered int`, o `WalkResult.Matched bool` + el total de candidatos vistos), y que
`cmd/argosctl` avise por stderr cuando `len(Files) == 0 && Filtered > 0`: "el filtro no matchea
nada". Es un cambio de contrato público de `WalkResult` **más** un cambio en `cmd/argosctl`: dos
módulos. Por eso es propuesta y no un arreglo.

**Qué se pierde mientras tanto:** `argosctl index` con un filtro equivocado imprime un resumen de
0 archivos sin decir por qué. El daño (borrar el índice) ya no ocurre; lo que falta es el
diagnóstico.

---

## LOW — `Summarize` no distingue "extensión vacía" de "sin extensión"

**Archivo:** `vault.go:226-241`

`File.Ext` es `""` para un archivo sin extensión, y `Summary.ByExt` lo indexa bajo la clave `""`.
En el resumen de `argosctl` eso aparece como una fila con tipo vacío.

**Qué falta:** una etiqueta explícita para "sin extensión".

**Estado:** ✅ **arreglado** — `Summarize` agrupa los archivos sin extensión bajo la constante
exportada `ExtNone` (`"(sin extensión)"`), así que el resumen del CLI muestra una fila con tipo
explícito en vez de una celda vacía. La clave `""` ya no se usa. El test de contrato que fijaba
el comportamiento defectuoso (`TestSummarizeGroupsByExt`) teve su aserción **invertida**: ahora
exige la etiqueta y que la clave vacía no exista. Cubierto por
`TestSummarizeLabelsTheFilesWithoutExtension`.

**Nota de contrato:** la firma de `Summarize` no cambió, pero **la clave de `ByExt` para los
archivos sin extensión sí** (de `""` a `ExtNone`). Los callers que leían `ByExt[""]` tienen que
usar `ByExt[vault.ExtNone]`. Hoy el único caller es `cmd/argosctl`, que itera el mapa entero: no
toca la clave `""`.

---

## Revisión 2026-11-19 — regresión con contexto cero

Pasada con el mismo encargo pero sin saber qué se había arreglado. Se leyó `vault.go` entero, el
historial (`9447283 fix(vault): resolver la raiz symlink y no abortar por un archivo roto`,
`e0cee16 docs(vault)`, `37d7d26 feat`) y los tres archivos de test. Los hallazgos de abajo son
nuevos: no están en las secciones anteriores.

Todos los casos marcados **verificado** se reprodujeron con un test temporal dentro del paquete
(el test se borró después; el texto del log está citado para que se pueda rearmar). Los marcados
**sospecha** no se pudieron disparar.

---

## HIGH — Un error a mitad del recorrido deja archivos afuera SIN avisar, y el prune borra del índice lo que sigue en disco

**Archivo:** `vault.go:150-160` (el error se guarda) + `vault.go:217-221` (el error solo se` (el error se guarda) + `vault.go:222-226` (el error solo se
devuelve si la corrida terminó en cero archivos)
**Estado:** ✅ **arreglado** — `36b96ac` `fix(vault): el recorrido parcial se informa y el prune no
borra lo que sigue en disco`. `WalkChecked` devuelve el resultado con los saltados
(`WalkResult.Files` + `WalkResult.Skipped`), `Partial()` dice si el recorrido fue incompleto, y
`ingest.RunWalk` saltea el prune cuando lo fue. Cubierto por
`TestWalkCheckedReportsTheEntriesItCouldNotRead` (vault) y `TestPruneIsSkippedWhenTheWalkWasPartial`
(ingest).

Esta es la pregunta central del encargo: **si `Walk` devuelve 100 archivos habiendo salteado 3,
¿el que llama se entera? No.** `firstErr` se guarda pero se devuelve **únicamente** cuando
`len(files) == 0`:

```go
// vault.go:221
if len(files) == 0 && firstErr != nil {
    return nil, fmt.Errorf("vault: %w", firstErr)
}
```

Con un archivo legible arriba, el error se descarta y `Walk` devuelve `(files, nil)`. El caller
no tiene forma de distinguir "el vault tiene 100 archivos" de "el vault tiene 100 archivos y 3
más que no pude leer".

**Verificado** (`Walk` con `ok.md` arriba y un subárbol que no se puede leer):

| Escenario | `Walk` devuelve |
|---|---|
| Subárbol con modo `0000` | `files=[ok.md] err=<nil>` — el subárbol desapareció sin aviso |
| Subárbol con ruta de 40 niveles (`ENAMETOOLONG`) | `files=[ok.md] err=<nil>` — **error que no es de permisos, y tampoco se reporta** |
| Directorio con modo `0400` (legible, no ejecutable) | `files=[top.md] err=<nil>` — el `d.Info()` falla y el archivo se pierde en silencio |

El segundo caso importa por sí solo: el fix `9447283` cambió el criterio de "solo los errores de
permisos son tolerables" a "todos los errores son tolerables". La tolerancia ahora es correcta,
pero el **silencio** no: `ENAMETOOLONG`, `EIO`, `ESTALE` (un NFS que se cae a mitad) ahora
producen una lista parcial y un `err == nil`.

**Por qué importa — y por qué es HIGH y no MEDIUM.** `ingest` construye el conjunto `present` a
partir de lo que devuelve `Walk` y prunea todo lo que no está (`internal/ingest/ingest.go:110`,
`:137`, `:337-372`). Un `Walk` parcial es indistinguible de "el archivo fue borrado". Verificado
de punta a punta: se indexa un árbol, después se le saca el permiso de lectura a un subdirectorio
y se reindexa.

```
PROBE: after first run:  map[a.md:1 sub/b.md:1]
PROBE: second walk files=[…/a.md] err=<nil>      ← sin aviso
PROBE: stats removed=1 errors=[]
PROBE: after second run: map[a.md:1]             ← sub/b.md ya no está en el índice
PROBE: sub/b.md was DELETED from the index but the file is still on disk
```

O sea: **un permiso que cambia, un NFS que parpadea o un directorio que se recrea borra del
índice documentos que siguen existiendo en el disco**, y el run reporta `removed=1` como si
fuera una baja legitima. El `vault` es la mitad del problema: la otra mitad es que el prune
trata "ausente del recorrido" como "borrado".

**Nota sobre el guard de tests.** `TestWalkAbortsOnANonPermissionError`
(`vault_contract_test.go:415`) ya no verifica lo que su nombre dice: ahora hace
`t.Skip()` cuando `err == nil`, así que el día que alguien agregue un archivo legible arriba del
árbol profundo, el test **salta** en vez de fallar. La guarda de regresión quedó neutra.

**Qué falta:** `Walk` no puede seguir devolviendo `([]File, error)` con la ambigüedad que tiene.
Hace falta o bien devolver el error **junto con** la lista parcial (y que el caller decida), o
bien un tipo de resultado que exponga qué entradas se saltearon y por qué:

```go
type Result struct {
    Files   []File
    Skipped []Skipped // {Path, Err}
}
```

Y del lado de `ingest`: el prune no debería borrar por "ausente del recorrido" sin distinguir
"no lo vi" de "no está".

**Cómo quedó resuelto.** `WalkChecked(root, opts) (WalkResult, error)` es el recorrido que
informa:

```go
type Skip struct { Path string; Err error }
type WalkResult struct { Files []File; Skipped []Skip }
func (r WalkResult) Partial() bool
```

- `Walk` sigue existiendo con su firma de siempre: es un wrapper de `WalkChecked` que devuelve
  solo los archivos. **El default no rompe a nadie.**
- `Partial()` es `true` si quedó algo sin leer. Un `ENOENT` (un archivo que desapareció entre el
  `readdir` y el `stat`) **no** cuenta: ese archivo ya no está en disco, y el prune tiene que
  borrarlo del índice.
- `ingest.RunWalk(ctx, res, ...)` (el hermano de `Run`) saltea el prune cuando `res.Partial()`,
  con la misma precaución que `Options.Partial`. `Run` sigue existiendo con su firma: es el
  wrapper que arma un `WalkResult` sin saltados.
- `cmd/argosctl` usa `WalkChecked` + `RunWalk` y avisa por stderr qué entradas no pudo leer.

El prune sigue corriendo cuando el recorrido fue completo: `TestPruneStillRunsWhenTheWalkWasComplete`.

---

## HIGH — El camino de `d.Info()` no registra el error: un directorio legible-pero-no-ejecutable deja el vault en cero archivos sin error

**Archivo:** `vault.go:177-186`
**Estado:** ✅ **arreglado** — `c51e014` `fix(vault): registrar el error del d.Info() en vez de
perderlo`. El error del `d.Info()` se registra igual que el del callback: entra en
`WalkResult.Skipped`, con su path y su error. Cubierto por
`TestWalkReportsTheErrorWhenTheStatFails`.

```go
info, ierr := d.Info()
if ierr != nil {
    return nil   // ← se salta el archivo y NO se toca firstErr
}
```

Este camino es el que saltea el archivo **sin registrar nada**. Es la diferencia entre el error
que llega por el callback de `WalkDir` (que sí se guarda en `firstErr`) y el error de stat
(propiamente del archivo), que se pierde.

**Verificado** — directorio con modo `0400` (se puede listar, no se puede hacer `stat` de lo que
hay adentro):

```
PROBE P (0400, readdir ok / stat fails): files=[] err=<nil>
PROBE O (0111, readdir falla):            files=[] err=vault: open …/locked: permission denied
PROBE Q (0500, todo bien):                files=[locked/a.md] err=<nil>
```

Con `0400`, el `readdir` funciona y el `stat` de cada entrada falla: cada archivo se saltea en
silencio, `firstErr` queda en `nil`, y `Walk` devuelve **`(nil, nil)` — cero archivos, sin
error**. Eso rompe exactamente la invariante que el fix `9447283` dice haber establecido:

> "Zero files with an error is never a valid answer: it is the shape of the silent failures this
> package keeps producing." (`vault.go:220-221`)

La invariante es cierta solo para la mitad de los caminos de error. `TestWalkNeverReturnsZeroFilesAndNoError`
(`vault_root_test.go:41`) no la alcanza: ese test le pone `0000` a la **raíz**, que hace fallar el
`readdir` y sí pasa por `firstErr`. Con `0400` el mismo vault vacío pasa sin avisar.

Y no es un caso exótico: `d.Info()` también falla con `ENOENT` cuando el archivo desaparece
entre el `readdir` y el `stat` — que es el caso que el README ya documenta como "se saltea en
silencio" (`README.md:105-108`). O sea, **"no pude statsarlo" y "no existe" son el mismo
código**, y los dos pueden dejar el vault en cero sin error.

**Por qué importa:** combinado con el HIGH anterior, cero archivos sin error es la forma exacta
del bug que `9447283` dice haber cerrado: índice vacío y prune que borra lo indexado.

**Qué falta:** `d.Info()` fallido debería registrarse igual que el error del callback, y la
distinción entre "el archivo no existe" (`ENOENT`) y "no lo puedo leer" (todo lo demás) debería
llegar al caller.

**Cómo quedó resuelto.** El `d.Info()` fallido entra en `WalkResult.Skipped` con su path y su
error, igual que el error del callback:

```go
info, ierr := d.Info()
if ierr != nil {
    skipped = append(skipped, Skip{Path: path, Err: ierr})
    return nil
}
```

Y la distinción que pedía el bug llega al caller por dos lados:

| Error | `Skipped` | `Partial()` | Qué hace el prune |
|---|---|---|---|
| `ENOENT` (el archivo desapareció) | sí | **no** | borra el archivo del índice: ya no está en disco |
| Cualquier otro (`EACCES`, `EIO`, …) | sí | **sí** | **no** corre: el archivo puede seguir en disco |

Y la invariante de "cero archivos con un error adentro nunca es una respuesta válida" ahora se
cumple también por este camino: `Walk` (la forma corta) devuelve error cuando el recorrido
terminó sin archivos y hay algo que no pudo leer. Antes, con el directorio en `0400`, devolvía
`(nil, nil)`: cero archivos, sin error.

---

## MEDIUM — `File.MTime` tiene granularidad de un segundo: una edición del mismo tamaño dentro del mismo segundo no se reindexa

**Archivo:** `vault.go:198` (`MTime: info.ModTime().Unix()`), contrato en `vault.go:46` (`MTime: info.ModTime().Unix()`), contrato en `vault.go:46`
**Impacto en:** `internal/ingest/ingest.go:163`
**Verificado:** de punta a punta

`Walk` trunca el mtime a segundos enteros. El fast-path de `ingest` compara mtime y tamaño contra
el manifest:

```go
// internal/ingest/ingest.go:163
if !opts.Full && known && prev.Model == opts.Model &&
    prev.MTime == file.MTime && prev.Size == file.Size {
    return "skipped", 0, 0, 0, nil
}
```

Si el archivo se edita en el sitio con **el mismo número de bytes** dentro del **mismo segundo**
en que se leyó, el mtime truncado no cambia y el archivo se saltea. Verificado:

```
PROBE L: mtime1=1795095965 mtime2=1795095965 equal=true size1=4 size2=4
PROBE L: after 1.1s mtime3=1795095966 equal=false
```

Y de punta a punta, con el contenido real en el índice:

```
PROBE: after first run: map[a.md:1]
PROBE: walk2 mtime=1795096234 size=25 (walk1 mtime=1795096234 size=25)
PROBE: stats skipped=1 updated=0 added=0
PROBE: indexed text="A\n\nTexto de la nota A."      ← el archivo ya decía "B"
```

El índice sigue sirviendo el texto viejo. `skipped=1` y ningún error: el sistema reporta que
todo bien mientras la respuesta de búsqueda es de una versión que ya no está en el disco.

**Por qué importa:** es la respuesta incorrecta servida al usuario, no un crash. Y el README
(`README.md:98-103`) presenta el fast-path como la red de seguridad que salva el caso
"el archivo cambió": *"por eso compara mtime y tamaño contra el manifest antes de hashear y vuelve
a hashear si no coinciden"*. Con la granularidad de un segundo, "coinciden" no significa "no
cambió".

**Qué falta:** `File.MTime` con nanosegundos (`info.ModTime().UnixNano()`), o el `ingest`
validando el hash cuando el mtime no pasó de largo. Los dos son cambios en otro módulo; la
decisión de la granularidad es de acá.

**Estado:** 📌 **propuesta** — el arreglo completo toca **otro módulo** (`internal/ingest`), que
esta tanda no puede tocar. La parte que sí es de `vault` se puede dejar lista.

**Lo que ya se sabe del otro lado:** el fast-path de `ingest`
(`internal/ingest/ingest.go:175`) compara `prev.MTime == file.MTime && prev.Size == file.Size`.
Con el mtime truncado a segundos, dos cambios dentro del mismo segundo son indistinguibles y el
archivo se saltea. El bug **no está en `vault`**: `vault` entrega un mtime de un segundo y
`ingest` lo compara con uno de un segundo. Arreglar solo un lado no arregla nada.

**La opción, escrita** (dos alternativas, ambas fuera del alcance de esta tanda):

1. **`File.MTime` en nanosegundos** (`info.ModTime().UnixNano()`). Es el arreglo de una línea en
   `vault.go:198`, pero cambia el **significado de un campo público** (`File.MTime` está
   documentado como "unix seconds" en `vault.go:46` y en el README) y el formato del manifest
   (`manifest.FileState.MTime`, `internal/manifest/manifest.go:36`), que hoy guarda segundos. Un
   manifest viejo con segundos y uno nuevo con nanosegundos no son comparables: hay que migrar
   o versionar. **Rompe el contrato público de `File`**: es una propuesta, no un parche.
2. **El mtime se queda en segundos y `ingest` valida el hash** cuando el mtime es demasiado
   reciente (los últimos N segundos) o cuando el tamaño no cambió pero el mtime sí. Es la opción
   más chica y la que menos contrato toca, pero vive entera en `internal/ingest`.

**Lo que se pierde mientras tanto:** el índice puede servir el texto viejo de un documento
editado en el sitio, con el mismo tamaño, dentro del mismo segundo de la corrida. Es la
respuesta incorrecta, no un crash: el run reporta `skipped=1` y ningún error.

**Por qué no se hace acá:** las dos opciones tocan `internal/manifest` o `internal/ingest`, y el
encargo dice que si un arreglo obliga a tocar otro paquete, es PROPUESTA.

---

## MEDIUM — Con la raíz symlink, `File.Path` queda bajo la raíz **resuelta**, no la configurada: el filtro por path deja de matchear

**Archivo:** `vault.go:141-143`
**Impacto en:** `cmd/argosctl/main.go:1672-1685` (`filterByPath`)
**Estado:** ✅ **arreglado** — la raíz resuelta se usa solo para **recorrer**; las rutas que salen
del paquete se expresan bajo la raíz que el llamador configuró (`underRoot`). `File.Path` vuelve a
empezar por la ruta configurada, así que `filterByPath` vuelve a matchear. `Rel` sigue siendo
relativo a la raíz resuelta (mismo `Rel` caminando el link o el directorio real: el manifest no se
rompe). Cubierto por `TestFilePathStaysUnderTheConfiguredRootWhenTheRootIsASymlink` (el test
documentaba el bug: la aserción está invertida).

El fix `9447283` resuelve la raíz antes de recorrer:

```go
// vault.go:141
if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
    root = resolved
}
```

A partir de ahí, `path` (y por lo tanto `File.Path`) es la ruta **real**, no la que el usuario
configuró. Verificado con una raíz que es symlink a un directorio real:

```
PROBE E: Path="…/001/a.md"          Rel="a.md"          ← ruta resuelta
PROBE E: real Path="…/001/a.md"     Rel="a.md"          ← idéntica
PROBE S: filterByPath(link) matched 0 of 1
```

`Rel` sí es estable (mismo `Rel` caminando el link o el directorio real — esto está bien y es lo
que hace que el manifest no se rompa). El problema es `Path`: `filterByPath` compara contra
`filepath.Abs(target)`, o sea contra la ruta **configurada**, y `File.Path` ya no empieza con
ella:

```go
// cmd/argosctl/main.go:1680
if f.Path == abs || strings.HasPrefix(f.Path, abs+string(filepath.Separator)) {
```

El `--path` del CLI no matchea nada y `argosctl index --path …` sale con "no hay archivos que
coincidan con …" (`main.go:1349`).

**Por qué importa:** el escenario que motivó el fix —un vault montado con
`~/Vault -> /mnt/datos`— es justo el escenario en que el filtro por path deja de funcionar.
Antes del fix ese caso no funcionaba para nada (cero documentos); ahora funciona el indexado y
funciona mal el filtro. Es un bug de la regresión, no del código original.

**Qué falta:** o `Walk` devuelve la ruta bajo la raíz **original** y solo usa la resuelta para
recorrer, o `filterByPath` resuelve el target antes de comparar.

---

## MEDIUM — `File.Path` no es absoluto cuando la raíz es relativa, contra el contrato documentado

**Archivo:** `vault.go:42` (`Path string // absolute`), `vault.go:130-137` (no se llama a` (`Path string // absolute`), `vault.go:130-137` (no se llama a
`filepath.Abs`)
**Estado:** ✅ **arreglado** — `WalkChecked` hace `filepath.Abs(root)` antes de validar la raíz,
así que `File.Path` es absoluta aunque la raíz sea relativa. Cubierto por
`TestWalkReturnsAbsolutePathsWithARelativeRoot` (el test documentaba el bug: la aserción está
invertida).

El contrato dice `Path` absoluta y el test de contrato lo exige:

```go
// vault_contract_test.go:106
if !filepath.IsAbs(f.Path) {
    t.Fatalf("path %q is not absolute", f.Path)
}
```

Pero `Walk` valida la raíz con `os.Stat` y la resuelve con `EvalSymlinks`, y **ninguno de los dos
hace la ruta absoluta**: con una raíz relativa, la ruta queda relativa.

```
PROBE D: Walk(".")  → Path="sub/a.md" abs=false
PROBE R: Walk("sub") → Path="sub/a.md" abs=false
```

El test de contrato no lo alcanza porque `t.TempDir()` siempre es absoluta.

**Por qué importa:** `Walk` es API pública del módulo y su contrato dice "absoluta". El impacto
concreto está en `filterByPath` otra vez: compara `f.Path` (relativa) contra `filepath.Abs(target)`
(absoluta) y no matchea nada — verificado:

```
PROBE R: filterByPath would match 0 of 1 files
```

Una raíz relativa es alcanzable: `config.Validate()` no chequea que `Paths.Vault` sea absoluta
(`internal/config/bugs.md:226` lo dice explícitamente), y `ARGOS_VAULT` o el `paths.vault` del
YAML pueden ser relativos.

**Qué falta:** `filepath.Abs(root)` al principio de `Walk`, antes de `os.Stat`.

---

## LOW — `ExcludeDirs` matchea por nombre base con mayúsculas/minúsculas exactas, a diferencia de las extensiones

**Archivo:** `vault.go:71-79` (`dirSet`: solo `TrimSpace`) vs `vault.go:61-69` (`normalizeList`:
también `ToLower`)
**Estado:** ✅ **arreglado** — `dirSet` normaliza con `ToLower` como `normalizeList`, y la
comparación del nombre del directorio también baja a minúsculas. `ExcludeDirs: ["node_modules"]`
saltea `Node_Modules`, `VENV` y `.Venv`. Cubierto por
`TestExcludeDirsMatchesTheBaseNameIgnoringCase` (el test documentaba el bug: la aserción está
invertida).

Las extensiones se normalizan a minúsculas; los nombres de directorio no. Verificado:

```
PROBE U: exclude=node_modules → files=[Node_Modules/x.md keep.md]   ← no excluyó
PROBE U: exclude=Node_Modules → files=[keep.md]                       ← excluyó
```

Con el default (`node_modules`, `venv`, `.venv` en minúsculas), un directorio `Node_Modules` o
`VENV` en el vault **no se salta** y sus `.md` se indexan.

**Por qué importa:** en Linux los nombres de directorio importan; en macOS (case-insensitive) el
problema es al revés y no se ve. La asimetría con las extensiones —que sí son case-insensitive—
es la que hace que el default parezca más fuerte de lo que es.

**Qué falta:** aplicar la misma normalización a `ExcludeDirs` que a las extensiones, o
documentar que el match es case-sensitive.

---

## Sospecha no verificada — el error de `EvalSymlinks` se descarta y devuelve el recorrido al comportamiento viejo

**Archivo:** `vault.go:141-143`

```go
if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
    root = resolved
}
```

Si `EvalSymlinks` falla, el error se tira y el recorrido sigue con la raíz **sin resolver**. Si
esa raíz es un symlink, `WalkDir` la ve con `Lstat` como un symlink, no entra y `Walk` devuelve
cero archivos sin error: exactamente el bug que `9447283` dice haber arreglado, reintroducido por
la otra puerta.

**No verificado:** no logré construir un caso donde `os.Stat(root)` funcione y `EvalSymlinks(root)`
falle. En Linux `EvalSymlinks` usa `lstat`/`readlink`, que necesitan el mismo permiso de
búsqueda que `stat`, así que los dos fallan juntos en la mayoría de los casos (loop, symlink
roto, padre sin `+x`). Queda como **sospecha**, no como bug confirmado: el día que aparezca un
caso, el fallback es silencioso y reproduce el HIGH histórico.

**Qué falta:** si `EvalSymlinks` falla, devolver el error en vez de seguir con la raíz sin
resolver.

**Estado:** ✅ **arreglado** — el fallback ya no es silencioso. Si la resolución de la raíz falla
**y la raíz es un symlink**, `WalkChecked` devuelve un error explícito
(`vault: cannot resolve the root symlink …`) en vez de recorrer un link sin resolver —que es
justo el camino que devuelve cero archivos sin error. Si la raíz **no** es un symlink, la
resolución puede fallar sin consequence: se recorre tal cual.

Cubierto por `TestWalkFailsWhenTheRootSymlinkCannotBeResolved` y
`TestWalkSurvivesAFailedResolutionOfAPlainRoot` (el caso real sigue siendo raro: por eso el
test fuerza el fallo con un seam, `evalSymlinks`, en vez de esperar a que el filesystem lo
produzca).

---

## Revisión 2026-11-19 — resumen

> Los hallazgos de esta revisión ya tienen estado final: los que estaban abiertos en la tanda
> MED/LOW están resueltos en la tabla de abajo. Este resumen es el registro de la revisión.

| Severidad | Cantidad | Hallazgos |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 2 | **Los dos arreglados** (`36b96ac` y `c51e014`): recorrido parcial sin aviso (→ el prune borraba del índice) · `d.Info()` dejaba cero archivos sin error |
| MEDIUM | 3 | mtime de 1 segundo (contenido viejo en el índice) · `Path` bajo la raíz resuelta (filtro roto) · `Path` no absoluta con raíz relativa |
| LOW | 1 | `ExcludeDirs` case-sensitive |
| Sospecha | 1 | El error de `EvalSymlinks` se descarta |

Los dos HIGH eran la misma raíz: **`Walk` no puede decir "esto no lo vi"**. El primero lo decía y
no lo escuchaba; el segundo ni siquiera lo decía. Y el prune de `ingest` trata la ausencia como una
baja, así que cualquier "no lo vi" se convierte en "borrado del índice".

**Los dos están arreglados.** `WalkChecked` + `WalkResult.Skipped` + `Partial()` hacen que el
recorrido diga qué no pudo leer, e `ingest.RunWalk` saltea el prune cuando el recorrido fue
parcial. `Walk` sigue existiendo con su firma de siempre.

---

## Resumen

| Severidad | Cantidad | ¿Bloquea el indexado? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 2 | Ya no: los dos están arreglados (`36b96ac` y `c51e014`) |
| MEDIUM | 3 | No, pero cada uno cambia qué se indexa |
| LOW | 3 | No |

**El HIGH de la raíz symlinkada fue el que había que mirar antes de indexar el vault completo**: es
el único que puede borrar lo ya indexado sin error visible. Ya está arreglado (`9447283`), y ahora
el caso hermano —un recorrido parcial— también lo está (`36b96ac`).


---

## Tanda MED/LOW — 2026-11-24 (rama `mod/vault-med2`)

Las once entradas abiertas de la tanda MED/LOW. Cada una quedó **arreglada** (test que falla
antes y pasa después, con el hash del commit), **aceptada** (con el motivo técnico y qué se
pierde) o **propuesta** (con la opción escrita).

| # | Severidad | Entrada | Estado | Commit |
|---|---|---|---|---|
| 1 | MEDIUM | `ExcludeDirs` saltea por nombre base, en cualquier profundidad | ✅ arreglado | `fc54311` |
| 2 | MEDIUM | Un directorio oculto no está excluido salvo que esté en la lista | 📌 propuesta | `2c3191b` |
| 3 | MEDIUM | `.gitignore` no se sigue, y no hay forma de pedirlo | ⛔ aceptado | `9d71c2e` |
| 4 | MEDIUM | `Hash` lee el archivo entero sin verificar nada antes | ✅ arreglado (+ propuesta) | `08870f2` |
| 5 | MEDIUM | `File.MTime` tiene granularidad de un segundo | 📌 propuesta | `72561cc` |
| 6 | MEDIUM | Con la raíz symlink, `File.Path` queda bajo la raíz resuelta | ✅ arreglado | `db29bef` |
| 7 | MEDIUM | `File.Path` no es absoluto cuando la raíz es relativa | ✅ arreglado | `5d803f4` |
| 8 | LOW | El error de la raíz y el error del recorrido no se envuelven igual | ✅ arreglado | `b13f6dd` |
| 9 | LOW | `Walk` no distingue "no hay archivos" de "el filtro no matchea nada" | 📌 propuesta | `1bfd282` |
| 10 | LOW | `Summarize` no distingue "extensión vacía" de "sin extensión" | ✅ arreglado | `62d9aa0` |
| 11 | LOW | `ExcludeDirs` matchea por nombre base con mayúsculas/minúsculas exactas | ✅ arreglado | `4ebb169` |

Los hashes de las propuestas y del aceptado son los de los commits de documentación: cada
entrada tiene su commit.

**Ocho arreglos** (siete de las once entradas + la sospecha del `EvalSymlinks`) no cambian ninguna
firma pública: `Walk`, `WalkChecked`, `Hash` y `Summarize` mantienen su firma. Lo que sí cambió
es el **comportamiento**, en cuatro puntos que los callers tienen que conocer:

1. `File.Path` es **siempre** absoluta y está bajo la raíz **configurada** (`~/Vault/a.md`, no
   `/mnt/datos/a.md`). El filtro por path del CLI (`filterByPath`) vuelve a matchear.
2. `Hash` **falla** si la ruta no es un archivo regular, o si el archivo cambió mientras lo leía.
3. `Summarize` agrupa los archivos sin extensión bajo `ExtNone` (`"(sin extensión)"`), no bajo la
   clave `""`.
4. `ExcludeDirs` acepta un patrón anclado a la raíz (`"/build"`) además del nombre base
   (`"build"`), y el match de nombres ignora mayúsculas.

**Las cuatro propuestas** (#2, #4 parcial, #5, #9) quedan escritas con su opción y su motivo en
las secciones de arriba. **El aceptación** (#3) queda con su motivo técnico y con qué se pierde.

Los ocho arreglos son: `4ebb169`, `5d803f4`, `db29bef`, `b13f6dd`, `62d9aa0`, `fc54311`,
`08870f2` y `8689009`.

*(Los dos HIGH de arriba están arreglados — `9447283` y `e0cee16`, más `36b96ac` y `c51e014` para
los de la revisión del 2026-11-19.)*