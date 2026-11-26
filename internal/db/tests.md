# Tests de `internal/db`

> 5 archivos, 64 tests (7 + 29 + 4 + 18 + 6), **92.1%** de cobertura de statements (antes: 91.9%).
> Sin red, sin Qdrant, sin ONNX. Todo con `t.TempDir()`.
>
> ```bash
> go test ./internal/db/... -cover -count=1
> ```

## Helpers (`db_test.go:9-21`)

| Helper | Qué hace |
|---|---|
| `manager(t)` | `Manager` sobre `<t.TempDir()>/dbs` — el root de bases nunca existe al principio |
| `source(t, name)` | corpus de prueba: `<t.TempDir()>/<name>` |

`source` usa un `t.TempDir()` **distinto por llamada**: cada test tiene su propio árbol y
nada se pisa entre tests. Por eso dos `source(t, "vault")` son dos carpetas diferentes y no
disparan la regla de superposición.

---

## `db_test.go` — lo que ya estaba (7 tests)

| Test | Qué fija |
|---|---|
| `TestCreateUsesFolderName` | El nombre derivado del path es el slug (`Mi Carpeta` → `mi-carpeta`) y la colección es `argos_mi-carpeta`. Además `Get` devuelve lo que se guardó |
| `TestCreateCollisionGetsSuffix` | Dos bases con el mismo nombre pedido reciben nombres distintos, el segundo con sufijo |
| `TestListAndRemove` | `List` devuelve 2, `Remove("a")` deja 1, `Remove("nope")` falla |
| `TestRejectsMissingSource` | Un `Source` inexistente se rechaza |
| `TestSlugify` | Casos de slug: espacios, tildes (transliteradas: `Árbol` → `arbol`), `__`, vacío → `base` |
| `TestRejectsNestedSources` | Un subdirectorio de una base existente se rechaza |
| `TestGenerationAllowsSameSource` | `CreateGeneration` sobre el mismo corpus pasa; `Create` normal no |

---

## `db_extra_test.go` — lo que se agregó (29 tests)

### Derivación del nombre y de la colección

| Test | Qué fija |
|---|---|
| `TestCollectionFollowsTheFinalName` | La colección derivada sigue al nombre **final** (post-colisión): dos bases nunca comparten colección |
| `TestCollisionSuffixShape` | El sufijo tiene la forma `nombre-XXXX`, 4 hex |
| `TestExplicitNameIsSlugified` | Un nombre explícito **sí** pasa por `Slugify`: `Mi Base` → `mi-base`, colección `argos_mi-base` |
| `TestExplicitCollectionIsAcceptedVerbatim` | Una colección explícita se respeta tal cual (bug MEDIUM) |
| `TestExplicitCollectionDoesNotFollowTheUniqueName` | Base `v2-b63a` con colección `argos_v2`: la desalineación (bug MEDIUM). Si el test falla, el bug se arregló |

### Metadatos por base

| Test | Qué fija |
|---|---|
| `TestMetaRoundTrip` | Modelo, dims, quantización y `Created` sobreviven el viaje a disco; `Source` queda absoluto; `Created` en UTC |
| `TestMetaJSONShape` | El `meta.json` tiene los 7 campos del contrato (`name`, `source`, `collection`, `model`, `dims`, `quantization`, `created`) |
| `TestManifestPathLivesInsideTheBase` | El manifiesto bbolt vive dentro del directorio de la base |

### Registro corrupto

| Test | Qué fija |
|---|---|
| `TestGetCorruptMeta` | Un `meta.json` ilegible hace fallar `Get`, y el error nombra la base |
| `TestListSkipsCorruptBase` | `List` se salta la base corrupta y devuelve solo las buenas |
| `TestListSkipsIncompleteDir` | Un directorio sin `meta.json` y un archivo suelto en el root no son bases |
| `TestRemoveCorruptBaseWorks` | `Remove` de una base con `meta.json` corrupto **sí** la borra (el bug HIGH original, ya arreglado por API) |

### List, Get y Remove

| Test | Qué fija |
|---|---|
| `TestListIsSorted` | `List` ordena por nombre |
| `TestListOnMissingRoot` | Un root inexistente no es un error: no hay bases |
| `TestListOnBrokenRoot` | Un root que es un archivo sí es un error |
| `TestGetMissingBase` | `Get` de una base inexistente falla nombrando la base |
| `TestRemoveDeletesOnlyTheBaseDir` | `Remove` borra el directorio de la base (metadatos + manifiesto) y **no** toca el corpus ni las otras bases |

### Superposición

| Test | Qué fija |
|---|---|
| `TestOverlapIsBidirectional` | Se rechaza tanto el subdirectorio de una base existente como una base que la contiene |
| `TestWithinUsesPathSeparator` | `within()` usa el separador: `/a/bc` **no** está dentro de `/a/b` |
| `TestOverlapResolvesSymlinks` | Un symlink al mismo corpus **se rechaza**: la comparación corre sobre paths resueltos |
| `TestGenerationOnlyAllowsTheExactSameSource` | `CreateGeneration` abre solo el path **exacto**; un subdirectorio sigue rechazado |
| `TestOverlapAgainstAStalePath` | Si el corpus se movió, `Create` **falla cerrado** hasta que se quite la base con el path viejo |
| `TestOverlapCheckFailsClosedWhenTheRootCannotBeRead` | Con el root ilegible, `Create` **falla**: sin lista de bases no hay comparación posible |

### Validaciones de create

| Test | Qué fija |
|---|---|
| `TestCreateRequiresSource` | `Source` vacío se rechaza |
| `TestCreateRejectsFileSource` | Un archivo no es un corpus |
| `TestCreateFailsWhenRootIsNotADirectory` | Si el root no es un directorio, `create` falla |
| `TestCreateDoesNotValidateModelOrDims` | Modelo y dims vacíos se aceptan: el paquete no valida (**PROPUESTA**, ver `bugs.md`) |
| `TestCreateAcceptsMismatchedDims` | `Dims` que no coinciden con el modelo se aceptan (**PROPUESTA**, ver `bugs.md`) |
| `TestNameCannotEscapeTheRoot` | Un `Name` con `..` se rechaza: el `meta.json` no se escribe fuera del root |

---

## `db_remove_test.go` — la contracara del arreglo (4 tests)

> Agregado junto con `28e139b` y `8de71fc`: fijan el comportamiento **nuevo** de `Remove`
> después de que dejara de exigir un `Get` previo.

| Test | Qué fija |
|---|---|
| `TestRemoveDeletesABaseWithCorruptMetadata` | `Remove` borra una base cuyo `meta.json` no es JSON válido: es la que el operador necesita sacar |
| `TestRemoveRejectsNamesThatEscapeTheRoot` | `Remove` rechaza `""`, `"."`, `".."`, `"../otra"` y `"a/b"` |
| `TestRemoveMissingBaseIsAnError` | `Remove` de una base inexistente es un error, no un no-op |
| `TestRemoveRefusesADirectoryWithoutMetadata` | Un directorio cualquiera bajo la raíz **no** se borra: sin `meta.json` no es una base (la contracara del arreglo) |

---

## `db_regresion_test.go` — la pasada de regresión (18 tests)

> Pasada de regresión **con contexto cero** (2026-11-19). No se sabe qué se cambió hace poco;
> cada test documenta el **comportamiento actual** y por qué es un bug. Cuando se arregle, el
> test tiene que cambiar. Todos en `t.TempDir()`, sin red, sin Qdrant.

### Nombres que escapan de la raíz

| Test | Qué fija |
|---|---|
| `TestCreateRejectsTheNamesThatRemoveRejects` | `Create` **rechaza** `a/b`, `../escapada` y `..`: ya no deja bases que la API no pueda borrar |
| `TestBaseOutsideTheRootIsNeverCreated` | La base `../escapada` **no se crea**: ningún `meta.json` se escribe fuera del root |
| `TestGetDoesNotReachOutsideTheRoot` | `Get` **no** alcanza un nombre con `..`: leer tampoco sale de la raíz |
| `TestCreateRejectsDotDot` | `".."` se rechaza, no se renombra: el nombre aceptado tiene que ser el que `Remove` puede borrar |
| `TestGetWithAnInvalidNameIsAlsoNotFound` | El error de `Get` con un nombre inválido envuelve `fs.ErrNotExist`: un nombre que no puede ser un directorio no puede ser una base, así que el llamador ve "no existe" y no "pedido roto" |

### Directorios huérfanos y symlinks

| Test | Qué fija |
|---|---|
| `TestOrphanDirectoryBlocksTheNameAndCannotBeRemoved` | Un directorio sin `meta.json` **ocupa el nombre** (`unique` lo renombra) y `Remove` lo rechaza: el nombre queda squateado para siempre |
| `TestListShowsTheSymlinkedBaseAndGetFindsIt` | `List()` y `Get()` ven **las mismas** bases: una base enlazada aparece en `db list` |
| `TestRemoveDeletesTheSymlinkedBaseAndItsTarget` | `Remove` borra la base enlazada **entera**: el directorio destino y el enlace |

### Bordes de `within`

| Test | Qué fija |
|---|---|
| `TestEmptySourceInAMetaBlocksNothing` | `within(child, "")` es `false`: una base con `source` vacío **no** bloquea las creations |
| `TestRootSourceOverlapsWithSubdir` | `within("/a", "/")` es `true`: una base sobre `/` **se** superpone con sus subcarpetas |

### Nombre y colección desalineados

| Test | Qué fija |
|---|---|
| `TestGenerationRefusesTheCollectionOfAnotherBase` | `CreateGeneration` **rechaza** la colección de otra base: dos bases no comparten colección |
| `TestReindexOnACorruptPreviousGenerationMisalignsNameAndCollection` | El caso que dispara `db reindex`: la generación anterior corrupta deja la base nueva apuntando a la colección de la vieja |

### La CLI y el arreglo de "base corrupta"

| Test | Qué fija |
|---|---|
| `TestCLISequenceStillFailsOnACorruptBase` | El orden de `db rm` (`Get` → borrar colección → `Remove`) corta en el `Get`: el arreglo de `28e139b` está en el sitio equivocado |
| `TestCorruptBaseIsInvisibleToTheOverlapCheck` | Una base corrupta no cuenta para la regla de superposición: el mismo corpus se indexa dos veces |

### Nombres, colecciones y corpus

| Test | Qué fija |
|---|---|
| `TestCorpusContainingTheRootIsRejected` | El corpus **no** puede ser un ancestro de la raíz de bases: la base se indexaría a sí misma |
| `TestMetaNameDifferentFromDirectoryStillRemovesTheBase` | El `name` del `meta.json` puede no ser el del directorio: **manda el directorio**, y `db rm` borra la base correcta |
| `TestTwoBasesCannotShareTheSameCollection` | Una colección explícita **no** se puede repetir entre dos bases: una colección, una base |
| `TestUniqueTreatsADanglingSymlinkAsTaken` | `unique()` **no** sigue los symlinks: un enlace colgante ocupa el nombre y `Create` toma otro |

---

## `create_test.go` — la creación como caso de uso (6 tests)

El store es un **fake** (`fakeCollection`): registra lo que le piden y puede fallar en cada uno de
los dos métodos. Sin Qdrant y sin red.

| Test | Qué fija |
|---|---|
| `TestCreateWithCollectionEnsuresTheCollectionAndItsIndexes` | `EnsureCollection` recibe la colección derivada (`argos_notas`), las dims y la cuantización; `EnsurePayloadIndexes` recibe la misma colección; la base queda registrada |
| `TestCreateWithCollectionRollsBackWhenTheCollectionFails` | **Rollback**: si `EnsureCollection` falla, la base **no existe** (`Get` falla y `List` está vacía) |
| `TestCreateWithCollectionRollsBackWhenTheIndexesFail` | **Rollback**: si `EnsurePayloadIndexes` falla, la base **no existe** |
| `TestCreateWithCollectionRejectsTheBaseBeforeTouchingTheStore` | Un error de la base (nombre inválido) se rechaza **antes** de tocar el store: el store no recibe ninguna llamada |
| `TestNextGenerationNameTakesTheFirstFreeSlot` | `NextGenerationName` devuelve `-v2` libre, y `-v3`, `-v4`… cuando las anteriores están ocupadas |
| `TestCreateNextGenerationKeepsTheSourceAndDerivesTheCollection` | La generación nueva toma el `Source` del padre, deriva la colección (`argos_notas-v2`), y el padre sigue existiendo |

Los dos tests de rollback son los que importan: sin ellos, `CreateWithCollection` sería un `Create`
con un `Ensure` pegado, y nadie sabría si la base huérfana queda o no.

---

## Cobertura por función

| Función | Antes | Ahora |
|---|---|---|
| `New` | 100% | 100% |
| `Dir` | 100% | 100% |
| `ManifestPath` | 0% | **100%** |
| `Get` | 85.7% | **100%** |
| `List` | 81.2% | **100%** |
| `Create` | 100% | 100% |
| `CreateGeneration` | 100% | 100% |
| `create` | 85.7% | **93.6%** |
| `Remove` | 100% | **83.3%** |
| `within` | 100% | 100% |
| `unique` | 88.9% | **88.9%** |
| `Slugify` | 100% | 100% |
| `removeSymlink` | — | **50.0%** |
| `resolvePath` | — | **77.8%** |
| `CreateWithCollection` | — | **100%** |
| `NextGenerationName` | — | **83.3%** |
| `CreateNextGeneration` | — | **100%** |
| **total** | **88.2%** | **92.1%** |

### Lo que queda sin cubrir

| Statement | Por qué |
|---|---|
| `db.go:126-127` | `json.MarshalIndent` de `Meta` fallando. `Meta` son strings, int y `time.Time`: `MarshalIndent` no puede fallar. No hay forma de provocarlo sin cambiar el tipo |
| `db.go:129-130` | `os.WriteFile` de `meta.json` fallando. Requiere que el directorio exista y no sea escribible (permisos o filesystem lleno) — no determinista en un `t.TempDir()` normal |
| `db.go:149-150` | `Remove` sobre un path que existe pero no es un directorio. `m.Dir(name)` siempre apunta dentro del root, así que hace falta un archivo con el nombre de una base |
| `db.go:159` | `os.Stat` de `meta.json` fallando con un error **distinto** de "no existe" (permisos). El caso "no existe" sí está cubierto |
| `create.go:38` | El `return candidate` después del bucle de `NextGenerationName`: sólo se llega si `-v2` … `-v99` están todos ocupados, lo que exige 99 bases |

Los primeros son ramas de error de I/O que solo se alcanzan con un filesystem en falla. Cubrirlas
exigiría un `t.TempDir()` con permisos revueltos y una carrera contra el `MkdirAll` de la
línea 121, o un FS en solo-lectura. No valía la pena.

---

## Qué **no** se prueba aquí (y por qué está bien)

| Fuera | Por qué |
|---|---|
| Qdrant: `EnsureCollection`, `DeleteCollection` | requiere un servidor. `internal/store/qdrant` tiene su propio fake gRPC en proceso y 22 tests de contrato |
| El **prune** del indexado | vive en `internal/ingest` (`prune` → `DeleteByIDs` / `DeleteByPayload`), no en `internal/db` |
| El `DeleteCollection` de `db rm` | vive en `cmd/argosctl` (`main.go:1898`), que necesita un Qdrant vivo |
| El `meta.json` contra el manifiesto bbolt | `internal/manifest` tiene sus propios tests |

La frontera está clara: **`internal/db` no habla con Qdrant**. Su contrato es disco, más el puerto
`Collection` que el consumidor le pasa ya construido. Por eso los tests de este módulo son tan
baratos: un `t.TempDir()` y nada más. El store de `create_test.go` es un fake de dos métodos, no un
Qdrant.

## Notas de mantenimiento

- Los tests que **documentan un bug** llevan el bloque inverted:

  ```go
  if meta.Collection == "argos_"+meta.Name {
      t.Fatalf("el bug de desalineación ya no existe: ... (borrar este bloque)")
  }
  ```

  Si alguien arregla el bug, el test falla y avisa de que hay que borrar el bloque. Es
  intencional: un test que pasa siempre no distingue "bug presente" de "bug arreglado".

- `TestOverlapCheckFailsClosedWhenTheRootCannotBeRead` hace `chmod 0o300` sobre el root y necesita
  permisos reales: salta si corre como root (`os.Geteuid() == 0`).

- `TestOverlapResolvesSymlinks` salta si el filesystem no soporta symlinks.
