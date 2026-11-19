# Tests de `internal/db`

> 2 archivos, 36 tests (7 + 29), **97.6%** de cobertura de statements (antes: 88.2%).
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
| `TestSlugify` | Casos de slug: espacios, tildes, `__`, vacío → `base` |
| `TestRejectsNestedSources` | Un subdirectorio de una base existente se rechaza |
| `TestGenerationAllowsSameSource` | `CreateGeneration` sobre el mismo corpus pasa; `Create` normal no |

---

## `db_extra_test.go` — lo que se agregó (29 tests)

### Derivación del nombre y de la colección

| Test | Qué fija |
|---|---|
| `TestCollectionFollowsTheFinalName` | La colección derivada sigue al nombre **final** (post-colisión): dos bases nunca comparten colección |
| `TestCollisionSuffixShape` | El sufijo tiene la forma `nombre-XXXX`, 4 hex |
| `TestExplicitNameIsNotSlugified` | Un nombre explícito no pasa por `Slugify` (bug LOW) |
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
| `TestRemoveCorruptBaseFails` | `Remove` de una base corrupta falla y **no** borra el directorio (bug HIGH) |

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
| `TestOverlapDoesNotResolveSymlinks` | Un symlink al mismo corpus **entra**: la comparación es léxica (bug MEDIUM) |
| `TestGenerationOnlyAllowsTheExactSameSource` | `CreateGeneration` abre solo el path **exacto**; un subdirectorio sigue rechazado |
| `TestOverlapAgainstAStalePath` | Si el corpus se movió, la base nueva entra sin conflicto: el path guardado envejece (bug LOW) |
| `TestOverlapCheckIsSkippedWhenListFails` | Con el root ilegible, `List()` falla y la comprobación de superposición desaparece (bug MEDIUM) |

### Validaciones de create

| Test | Qué fija |
|---|---|
| `TestCreateRequiresSource` | `Source` vacío se rechaza |
| `TestCreateRejectsFileSource` | Un archivo no es un corpus |
| `TestCreateFailsWhenRootIsNotADirectory` | Si el root no es un directorio, `create` falla |
| `TestCreateDoesNotValidateModelOrDims` | Modelo y dims vacíos se aceptan: el paquete no valida (bug MEDIUM) |
| `TestCreateAcceptsMismatchedDims` | `Dims` que no coinciden con el modelo se aceptan (bug MEDIUM) |
| `TestNameIsNotSanitized` | Un `Name` con `..` escribe el `meta.json` fuera del root (bug MEDIUM) |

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
| `create` | 85.7% | **92.9%** |
| `Remove` | 100% | 100% |
| `within` | 100% | 100% |
| `unique` | 88.9% | **100%** |
| `Slugify` | 100% | 100% |
| **total** | **88.2%** | **97.6%** |

### Lo que queda sin cubrir (2 statements)

| Statement | Por qué |
|---|---|
| `db.go:126-127` | `json.MarshalIndent` de `Meta` fallando. `Meta` son strings, int y `time.Time`: `MarshalIndent` no puede fallar. No hay forma de provocarlo sin cambiar el tipo |
| `db.go:129-130` | `os.WriteFile` de `meta.json` fallando. Requiere que el directorio exista y no sea escribible (permisos o filesystem lleno) — no determinista en un `t.TempDir()` normal |

Los dos son ramas de error de I/O que solo se alcanzan con un filesystem en falla. Cubrirlas
exigiría un `t.TempDir()` con permisos revueltos y una carrera contra el `MkdirAll` de la
línea 121, o unFS en solo-lectura. No valía la pena: 97.6% ya está muy por encima del 88% que
pide el encargo, y las dos ramas no esconden lógica.

---

## Qué **no** se prueba aquí (y por qué está bien)

| Fuera | Por qué |
|---|---|
| Qdrant: `EnsureCollection`, `DeleteCollection` | requiere un servidor. `internal/store/qdrant` tiene su propio fake gRPC en proceso y 22 tests de contrato |
| El **prune** del indexado | vive en `internal/ingest` (`prune` → `DeleteByIDs` / `DeleteByPayload`), no en `internal/db` |
| El `DeleteCollection` de `db rm` | vive en `cmd/argosctl` (`main.go:1898`), que necesita un Qdrant vivo |
| El `meta.json` contra el manifiesto bbolt | `internal/manifest` tiene sus propios tests |

La frontera está clara: **`internal/db` no habla con Qdrant**. Su contrato es solo
disco. Por eso los tests de este módulo son tan baratos: un `t.TempDir()` y nada más.

## Notas de mantenimiento

- Los tests que **documentan un bug** llevan el bloque inverted:

  ```go
  if meta.Collection == "argos_"+meta.Name {
      t.Fatalf("el bug de desalineación ya no existe: ... (borrar este bloque)")
  }
  ```

  Si alguien arregla el bug, el test falla y avisa de que hay que borrar el bloque. Es
  intencional: un test que pasa siempre no distingue "bug presente" de "bug arreglado".

- `TestOverlapCheckIsSkippedWhenListFails` hace `chmod 0o300` sobre el root y necesita
  permisos reales: salta si corre como root (`os.Geteuid() == 0`).

- `TestOverlapDoesNotResolveSymlinks` salta si el filesystem no soporta symlinks.
