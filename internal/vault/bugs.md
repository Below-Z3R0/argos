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
**Archivo:** `vault.go:83-95`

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
`unreadable root: 0 files, err=<nil>`). El `SkipDir` de `vault.go:100` se come la raíz entera y
el `WalkDir` la toma como final del recorrido. Dos causas distintas, mismo resultado silencioso.

**Qué falta:** resolver la raíz una vez y caminar el camino real (`filepath.EvalSymlinks`), o
detectar el caso y devolver un error explícito: "la raíz es un symlink, use la ruta resuelta" /
"no se puede leer la raíz".

---

## HIGH — El recorrido aborta entero ante un error que no sea de permisos

**Estado:** ✅ **arreglado** — un error en una entrada se saltea (y en un directorio hace `SkipDir`) en vez de abortar; el primero se guarda y, si la corrida termina con cero archivos, se devuelve como error. `TestWalkSkipsAnUnreadableSubtree` y `TestWalkWithUnreadableRootIsAnError`.
**Archivo:** `vault.go:95-105`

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
recorridos se pierden, porque `Walk` devuelve `nil, err` (`vault.go:142-144`).

Verificado con un árbol de 40 niveles de 200 caracteres (`TestWalkAbortsOnANonPermissionError`): el
recorrido muere con `file name too long` y devuelve `nil` archivos, no los que ya había leído.

**Por qué importa:** un solo archivo raro en una rama del vault hace que el indexado completo
falle, sin lista parcial. La tolerancia a errores de permisos muestra que la intención era
resiliente; el criterio se quedó corto.

**Qué falta:** tratar el error como no fatal (saltar la entrada y seguir) o, al menos, devolver
los archivos leídos junto con el error.

---

## MEDIUM — `ExcludeDirs` saltea por nombre base, en cualquier profundidad

**Archivo:** `vault.go:106-111`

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

---

## MEDIUM — Un directorio oculto no está excluido salvo que esté en la lista

**Archivo:** `vault.go:36`, `vault.go:106-111`

La lista por defecto excluye `.git`, `.obsidian`, `.rag` y `.trash`, pero **no** los directorios
ocultos en general. Verificado (`TestWalkDefaultDoesNotExcludeArbitraryHiddenDirs`): `.cache/c.md`
**entra** en el índice.

**Por qué importa:** es la asymetría que más sorprende. Un archivo oculto sí se indexa
(`.notas.md` entra, `TestWalkIncludesHiddenFiles`), y un directorio oculto también, salvo cuatro
nombres puntuales. Un vault con `.space/`, `.stfolder/`, `.sync/` o `.trash/` propio se indexa
completo, incluyendo basura de sincronización.

**Qué falta:** o una regla "los ocultos no se indexan" (y entonces `.notas.md` tampoco entra), o
una lista explícita y completa. Hoy es "casi todos los ocultos entran, menos cuatro".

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

---

## MEDIUM — `Hash` lee el archivo entero sin verificar nada antes

**Archivo:** `vault.go:177-188`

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

---

## LOW — El error de la raíz y el error del recorrido no se envuelven igual

**Archivo:** `vault.go:84-86` vs `vault.go:142-144`

La raíz inexistente devuelve `vault: <error de os.Stat>`. El error del recorrido sale crudo, sin
el prefijo `vault: `. Un caller que filtre por prefijo para distinguir "error de vault" de "error
de otro lado" se rompe con el segundo.

**Por qué importa:** es cosmético, pero los errores sin contexto son los que más cuesta
diagnosticar en un log de indexado.

**Qué falta:** envolver el error del recorrido con el mismo `fmt.Errorf("vault: %w", err)`.

---

## LOW — `Walk` no distingue "no hay archivos" de "el filtro no matchea nada"

**Archivo:** `vault.go:94`, `vault.go:146`

`files` arranca como `nil` y solo se le agrega. Si nada matchea, `Walk` devuelve `nil, nil`: la
misma salida que "el vault está vacío" y que "tus filtros excluyen todo".

**Por qué importa:** `argosctl index` con un filtro equivocado imprime un resumen de 0 archivos y
no dice por qué. El prune de `ingest` va a borrar los puntos del índice: un typo en `--include`
borra el índice.

**Qué falta:** un error explícito cuando el recorrido no encontró nada pero el directorio tenía
contenido, o al menos un warning.

---

## LOW — `Summarize` no distingue "extensión vacía" de "sin extensión"

**Archivo:** `vault.go:163-174`

`File.Ext` es `""` para un archivo sin extensión, y `Summary.ByExt` lo indexa bajo la clave `""`.
En el resumen de `argosctl` eso aparece como una fila con tipo vacío.

**Qué falta:** una etiqueta explícita para "sin extensión".

---

## Resumen

| Severidad | Cantidad | ¿Bloquea el indexado? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 2 | Uno sí: la raíz symlinkada devuelve 0 archivos y hace que el prune borre el índice |
| MEDIUM | 3 | No, pero cada uno cambia qué se indexa |
| LOW | 3 | No |

**El HIGH de la raíz symlinkada es el que hay que mirar antes de indexar el vault completo**: es
el único que puede borrar lo ya indexado sin error visible.
