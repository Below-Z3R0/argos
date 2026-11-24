# TESTS — internal/vault

## Cobertura

```
antes:  ok  github.com/Below-Z3R0/argos/internal/vault  0.003s  coverage: 73.7% of statements
después: ok  github.com/Below-Z3R0/argos/internal/vault  0.008s  coverage: 96.1% of statements
```

Objetivo del encargo: **>88%**. Obtenido: **96.1%**. 34 tests, 0 skips en esta máquina
(`id -u` = 1000, no root).

```
go test ./internal/vault/... -cover -count=1
go vet ./internal/vault/... && gofmt -l internal/vault/    # sin salida
```

## Las dos capas

| Archivo | Qué es | Tests |
|---|---|---|
| `vault_test.go` | El test original, preexistente | 6 |
| `vault_contract_test.go` | El contrato del módulo: recorrido, filtros, symlinks, permisos, `Hash` | 28 |
| `vault_partial_test.go` | El recorrido parcial: lo que no se pudo leer | 3 |
| `vault_root_test.go` | La raíz ilegible | 2 |
| `vault_stat_test.go` | El error del `d.Info()` | 1 |
| `vault_med2_*.go` (8 archivos) | La tanda MED/LOW: cada archivo es una entrada de `bugs.md` | 12 |

El archivo nuevo se llama `contract` por la misma razón que en `internal/store/qdrant`: los tests
preexistentes probaban **resultados** ("con estos filtros salen estos archivos"), los nuevos
prueban **reglas** ("un symlink nunca entra", "un error de permisos no aborta el recorrido",
"`Hash` es el sha256 del contenido y nada más").

## `vault_contract_test.go` — qué prueba cada test

### Contrato de `File` y de la raíz

| Test | Qué fija |
|---|---|
| `TestWalkMissingRootReturnsError` | Raíz inexistente → error con prefijo `vault:` |
| `TestWalkRootThatIsAFileReturnsError` | Raíz que es un archivo → `"root is not a directory"` |
| `TestWalkFileFields` | `Path` absoluto, `Rel` con slash y **conservando el case** (`sub/doc.MD`), `Ext` minúscula (`.md` a partir de `.MD`), `Size`, `MTime` en segundos unix |
| `TestWalkResultsAreSortedByRel` | El orden es por `Rel`, no por el orden del filesystem |

### Symlinks

| Test | Qué fija |
|---|---|
| `TestWalkSkipsSymlinksAndDoesNotLoop` | Un symlink a archivo, un symlink a directorio y un **loop `a → b → a`** no aparecen en el resultado, el walk **no falla**, y los archivos reales sobreviven. Es el caso que el encargo pedía verificar |
| `TestWalkWithSymlinkRootReturnsNothing` | La raíz symlinkada devuelve **0 archivos sin error**. El log deja ver la inconsistencia: sin slash final 0 archivos, con slash final 1 archivo. Es el bug HIGH de `bugs.md` |

### Ocultos, `.gitignore`, extensiones

| Test | Qué fija |
|---|---|
| `TestWalkDefaultDoesNotExcludeArbitraryHiddenDirs` | `.cache/c.md` **entra**; `.git`, `.obsidian` y `node_modules` no. La lista de ocultos excluidos es explícita, no una regla |
| `TestWalkIncludesHiddenFiles` | `.notas.md` entra: los archivos ocultos no se filtran |
| `TestWalkIgnoresGitignore` | Un `.gitignore` que ignora `b.md` e `ignored/` **no** tiene efecto. Verificado, no supuesto |
| `TestWalkFileWithoutExtension` | `README` (sin extensión) no entra con el default; entra con `Include` vacío |
| `TestWalkIncludeDropsEmptyEntries` | `Include: ["", "md"]` filtra igual que `["md"]`: la entrada vacía no significa "todas" |
| `TestNormalizeExtCases` | `"md"`, `".MD"`, `" .Pdf "`, `"MD"`, `"\t.md\n"`, `""` → las 6 formas |

### Directorios y tamaño

| Test | Qué fija |
|---|---|
| `TestWalkExcludeDirsMatchesBaseNameAtAnyDepth` | `build` se saltea a cualquier profundidad; `buildings` no se saltea |
| `TestWalkDoesNotSkipTheRootItself` | La raíz nunca se saltea por `ExcludeDirs`, aunque se llame `node_modules` |
| `TestWalkTrimsAndDropsEmptyExcludeDirs` | `ExcludeDirs: ["", "  build  "]` saltea `build` |
| `TestWalkMaxSize` | Un archivo de tamaño exacto `MaxSize` **se queda** (la comparación es `>`); uno mayor se saltea; `MaxSize: 0` no limita |

### Permisos

| Test | Qué fija |
|---|---|
| `TestWalkSkipsSubtreeWithoutPermissions` | Un subdirectorio `0000` se saltea y **el resto del árbol sobrevive**: el error de permisos no aborta el walk. Skipea si `os.Geteuid() == 0` |
| `TestWalkWithUnreadableRootReturnsNothingWithoutError` | La raíz `0000` devuelve 0 archivos **sin error** — el `SkipDir` de `vault.go:157` se come la raíz entera. Skipea si root |
| `TestWalkListsFilesItCannotRead` | Un archivo `0000` **se lista igual**: `Walk` no lee contenido, solo stat. Skipea si root |
| `TestWalkAbortsOnANonPermissionError` | Un error que no sea de permisos (`ENAMETOOLONG`, con un árbol de 40 niveles de 200 caracteres) **aborta el recorrido entero** y devuelve `nil` archivos. Es el bug HIGH de `bugs.md` |

Los tres tests de permisos usan `t.Skip` cuando `os.Geteuid() == 0`, porque como root un
directorio o archivo `0000` es legible igual y el test probaría nada. En esta máquina (`uid 1000`)
corren todos.

### `Summarize`

| Test | Qué fija |
|---|---|
| `TestSummarizeEmpty` | `Summarize(nil)` → total 0, bytes 0 y `ByExt` **inicializado** (no nil) |
| `TestSummarizeGroupsByExt` | Agrupa por extensión, acumula bytes y separa la extensión vacía |

### `Hash` — el contrato con el indexador

| Test | Qué fija |
|---|---|
| `TestHashKnownVector` | El sha256 de `"abc"` es exactamente el valor conocido de `sha256sum`. 64 chars hex. Fija el **algoritmo** |
| `TestHashEmptyFile` | El sha256 del archivo vacío es el del string vacío: el archivo vacío tiene hash, no error |
| `TestHashIsStableAcrossCalls` | Tres llamadas seguidas sobre el mismo archivo dan el mismo hash |
| `TestHashDependsOnContentOnly` | Mismo contenido en rutas distintas → mismo hash; cambiar el **mtime** no cambia el hash; cambiar el contenido sí. Fija qué entra y qué no en el hash |
| `TestHashMissingFileReturnsError` | Archivo inexistente → error y hash vacío |
| `TestHashOnADirectoryReturnsError` | Un directorio → error (se puede abrir, pero no se puede leer como stream) |

## `vault_med2_*.go` — la tanda MED/LOW

Cada archivo es **una entrada** de `bugs.md`, y su test documenta el bug: la aserción está
**invertida** (falla antes del arreglo, pasa después). Ninguno borra un test anterior: el de
`TestSummarizeGroupsByExt` teve su aserción invertida, porque fijaba la clave `""`.

| Archivo | Test | Qué fija |
|---|---|---|
| `vault_med2_test.go` | `TestWalkReturnsAbsolutePathsWithARelativeRoot` | Con una raíz relativa, `File.Path` es **absoluta** y apunta al archivo |
| `vault_med2_symlink_test.go` | `TestFilePathStaysUnderTheConfiguredRootWhenTheRootIsASymlink` | Con la raíz symlink, `File.Path` queda bajo la raíz **configurada**, no la resuelta, y `Rel` sigue siendo `a.md` |
| `vault_med2_excludedirs_test.go` | `TestExcludeDirsAcceptsARootAnchoredPathPattern` | `"/build"` saltea solo el `build` de la raíz; `"build"` sigue matcheando a cualquier profundidad |
| `vault_med2_error_test.go` | `TestTheWalkErrorIsWrappedLikeTheRootError` | El error del recorrido sale con el prefijo `vault: ` como el de la raíz, y conserva la causa (`errors.Is`) |
| `vault_med2_summarize_test.go` | `TestSummarizeLabelsTheFilesWithoutExtension` | Los archivos sin extensión van bajo `ExtNone`, y la clave `""` no se usa |
| `vault_med2_hash_test.go` | `TestHashRejectsWhatIsNotARegularFile` | Un directorio o un device no se hashean: error "not a regular file" |
| | `TestHashFailsWhenTheFileChangesWhileItIsRead` | Un archivo que cambió mientras lo leía es un error, no un hash de un estado partido |
| | `TestHashSucceedsWhenTheFileDoesNotChange` | El caso normal: sin error |
| `vault_med2_hash_error_test.go` | `TestHashFailsWhenTheFileCannotBeOpened` | Si el archivo desaparece entre el stat y el open, el error llega al caller y el hash queda vacío |
| | `TestHashFailsWhenTheFinalStatFails` | Si el stat posterior al read falla, también es un error |
| `vault_med2_root_test.go` | `TestWalkFailsWhenTheRootSymlinkCannotBeResolved` | Una raíz symlink que no se puede resolver es un **error explícito**, no cero archivos sin error |
| | `TestWalkSurvivesAFailedResolutionOfAPlainRoot` | Una raíz que no es symlink se recorre igual si la resolución falla |

**Seams.** Tres pasos del código se aíslan con variables de paquete para que los tests sean
deterministas: `walkDir` (el recorrido), `statFile` (el stat de `Hash`) y `evalSymlinks` (la
resolución de la raíz). Los tres son `var` internas, no cambian la API pública.

## `vault_stat_test.go` — el error del `stat`

Cubre el HIGH "el camino de `d.Info()` no registra el error". La aserción está **invertida**:
antes de la corrección, el archivo se saltaba en silencio y `Walk` devolvía **cero archivos sin
error**.

| Test | Qué fija |
|---|---|
| `TestWalkReportsTheErrorWhenTheStatFails` | Un directorio en `0400` (se puede listar, no se puede hacer `stat` de lo que hay adentro): el error del `d.Info()` queda en `Skipped` con su path, `Partial()` es `true`, y `Walk` **devuelve error** en vez de `(nil, nil)`. Sin el arreglo, `Skipped` estaba vacío y `Walk` no decía nada |

## Fixtures

Todo se arma con `t.TempDir()`. No hay archivos en el repo, no hay red, no hay servicios. El
helper `writeFile(t, root, rel, content)` crea los directorios intermedios; `link(t, target,
linkPath)` crea symlinks y hace `t.Skip` si el filesystem no los soporta.

`names` (en `vault_test.go`) delegó en `rels` (en `vault_contract_test.go`) para no tener dos
helpers idénticos.

## Qué NO se testea, y por qué

Tres ramas quedan sin cubrir (3 de 76 statements, el resto del módulo al 100%):

| Rama | Por qué no se cubre |
|---|---|
| `vault.go:156` — error de permisos sobre una entrada que **no** es un directorio | `filepath.WalkDir` reporta el error de lectura con la entrada del directorio, así que `d.IsDir()` es siempre true y se toma el `SkipDir` de la línea 157. La línea 156 pide un error de permisos con `d == nil` o `d` no-directorio: no hay forma de provocarlo en Linux |
| `vault.go:177` — `d.Info()` falla | Necesita un archivo que desaparece **entre** el `readdir` y el `Info()`. Es una carrera: no hay forma determinista de provocarla |
| `vault.go:189` — `filepath.Rel` falla | `Rel` entre dos paths del mismo árbol no falla en Linux. Solo fallaría cruzando volúmenes en Windows |

La de `d.Info()` merece una nota: es una carrera real (un `rm` concurrente mientras se indexa) y
el código la maneja bien — salta el archivo en silencio. Cubrirla con un test sería flaky, así que
se deja documentada acá en vez de fingir que está cubierta.

La de la línea 102 sí es un hueco real de manejo de errores: si algún día `Walk` se cambia a
`filepath.Walk` (que sigue symlinks) o se le pasa un `fs.FS` distinto, esa rama queda sin
verificación. Hoy es inocua.

## Qué falta

| Hueco | Por qué importa | Prioridad |
|---|---|---|
| `Hash` sobre un archivo que crece durante el read | El manifest guardaría `Hash` y `Size` de momentos distintos. Ver `bugs.md` | MEDIA |
| El prune de `ingest` con la raíz symlinkada | Es la consecuencia del bug HIGH: 0 archivos → prune borra el índice | ALTA (pero es de `ingest`) |
| `Walk` con un symlink que apunta fuera del vault | Hoy no importa: los symlinks se saltan. Si algún día se siguen, hay que decidir si se permite salir de la raíz | BAJA |
| Integración de `Walk` con `ingest` | No hay test que verifique que el `Hash` que produce `Walk` es el que `ingest` guarda en el manifest | BAJA |

El tercero y el cuarto son trampas futuras: si `Walk` alguna vez sigue symlinks, la primera
pregunta es si el enlace puede apuntar fuera del vault (loop por el sistema de archivos,-mounted
remoto, etc.).

## Por qué los tests son deterministas

- Nada depende del orden del filesystem: `Walk` ordena por `Rel` y los tests comparan la lista
  completa, no "contains".
- Nada depende del reloj: los tests de `MTime` comparan contra el `os.Stat` del mismo archivo.
- Nada depende de ser root: los tres tests de permisos skipean explícitamente.
- Nada depende del estado del vault real: todo es `t.TempDir()`.
