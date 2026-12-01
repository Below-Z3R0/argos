# `internal/models` — tests

## Cómo correrlos

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/models
go test ./internal/models/... -cover -count=1
```

```text
ok  github.com/Below-Z3R0/argos/internal/models  0.031s  coverage: 97.0% of statements
```

Antes de esta tanda: **70.2%**. Objetivo del encargo: **>85%**. Actual: **97.0%**.

45 tests en total (6 preexistentes + 39 nuevos), 0 skips, 0 flakes.

Verificado además con `-race -count=3` (sin carreras, sin flakes) y con la
suite completa del repo (`go test ./... -count=1`, todo en verde).

## Reglas de los tests

- **Sin red.** El store tiene `Client *http.Client` como campo exportado: los
  tests inyectan un `http.RoundTripper` propio (`roundTripFunc`). Ningún test
  abre un socket ni baja un modelo. Los pesos del catálogo real pesan cientos
  de MB y no se tocan.
- **Sin disco compartido.** Todo el estado vive en `t.TempDir()`, que Go
  borra al terminar.
- **Sin reloj.** Ningún test depende del reloj del sistema: las marcas de
  tiempo se comparan por valor, no por cercanía a `time.Now()`.
- **Sin `skip` silenciosos.** El único `t.Skip` posible es
  `TestInstallFailsWhenTheWriteFails`, que necesita `/dev/full`. En el host
  donde se corrió la suite el archivo existe y el test **no** se salta
  (45 RUN / 45 PASS / 0 SKIP).

## Cobertura por función

| Función | Antes | Ahora |
|---|---|---|
| `New` | 100 % | 100 % |
| `Dir` | 75 % | 100 % |
| `Status` | 75 % | 100 % |
| `Install` | 78.9 % | 96.5 % |
| `statePath` | 75 % | 100 % |
| `State` | 0 % | 100 % |
| `saveState` | 71.4 % | 85.7 % |
| `download` | 76.3 % | 97.4 % |
| `Verify` | 64.3 % | 100 % |
| `Remove` | 83.3 % | 100 % |
| `InstalledModels` | 0 % | 100 % |
| `freeSpace` | 75 % | 100 % |
| `hashFile` | 75 % | 87.5 % |
| **total** | **70.2 %** | **97.0 %** |

## `store_test.go` — lo que ya existía

121 líneas, 6 tests. Cubren el camino feliz y dos guards.

| Test | Qué prueba |
|---|---|
| `TestInstallVerifiesAndCommits` | Instalación completa: el archivo queda, `installed.json` se escribe, `SizeBytes` es el tamaño real y `.tmp/` desaparece |
| `TestInstallRejectsHashMismatch` | Un sha256 que no coincide aborta la instalación; el modelo no queda instalado ni el artefacto en disco |
| `TestInstallRefusesUnpinned` | Sin `sha256` en el catálogo y sin `AllowUnpinned`, la instalación se rechaza con `ErrUnpinned` |
| `TestInstallAllowUnpinned` | Con `AllowUnpinned: true` la instalación proceeds y el modelo queda instalado |
| `TestVerifyAndRemove` | `Verify` da verde sobre lo instalado y `Remove` lo borra |
| `TestRemoveMissing` | `Remove` sobre un modelo inexistente devuelve `ErrNotInstalled` |

**Lo que no cubrían:** la resolución de rutas por `task`, los caminos de error
de `Status`, el marcador `.state.json`, `InstalledModels`, y todas las ramas
de error de la descarga.

## `store_install_test.go` — lo que se agregó

### Layout: cómo se resuelve la ruta

| Test | Qué prueba |
|---|---|
| `TestDirResolvesTaskAndID` | `Dir(task, id)` = `Root/<embeddings\|rerankers>/<id>`, con el subdirectorio que decide `registry.StoreDir` |
| `TestDirRejectsUnknownTask` | Un task desconocido da error en vez de una ruta inventada |

### Detección de "ya instalado"

| Test | Qué prueba |
|---|---|
| `TestStatusIsFalseWithoutRecord` | Sin `installed.json` no está instalado |
| `TestStatusRejectsRecordOfAnotherModel` | Un registro con otro `id` o otro `task` no cuenta |
| `TestStatusRejectsCorruptRecord` | Un `installed.json` con JSON roto no cuenta |
| `TestStatusIsFalseForUnknownTask` | Task desconocido → no instalado |
| `TestStatusTrueAfterInstall` | Tras instalar, el registro trae `id`, `task`, `source` y `installed_at` |

### Instalación: guardas

| Test | Qué prueba |
|---|---|
| `TestInstallRejectsModelWithoutFiles` | Un modelo sin archivos es un error de catálogo |
| `TestInstallRejectsUnknownTask` | El task inválido aborta antes de tocar el disco |
| `TestInstallFailsWhenDiskIsFull` | La guardia de espacio corta la instalación con "no hay espacio" |
| `TestInstallSkipsTheSpaceGuardWhenTheRootDoesNotExist` | **Pino de BUG-6:** con la raíz inexistente el `statfs` falla y la guardia se salta entera |
| `TestInstallFailsWhenModelPathIsAFile` | Si la ruta del modelo es un archivo, `MkdirAll` falla |
| `TestInstallFailsWhenStagingCannotBeRemoved` | Un `.tmp/` previo en un directorio read-only hace fallar el `RemoveAll` |
| `TestInstallFailsWhenStagingCannotBeCreated` | Un directorio read-only impide crear el staging |

### Instalación: commit

| Test | Qué prueba |
|---|---|
| `TestInstallFailsWhenArtifactTargetIsADirectory` | Si el destino final es un directorio, el `Rename` del commit falla con "commit model.onnx" |
| `TestInstallFailsWhenRecordTargetIsADirectory` | Si `installed.json` final es un directorio, falla el commit del registro ("commit record") |
| `TestInstallRemovesTheStateMarkerOnSuccess` | Al completar, el marcador `.state.json` desaparece |
| `TestInstallAddsUpSizeBytes` | `SizeBytes` del catálogo se suma al total esperado y el registro guarda el tamaño real |
| `TestInstallReportsProgress` | `Options.Progress` recibe `done` y `total` (total = `SizeMB << 20`) |

### Instalación: la red

| Test | Qué prueba |
|---|---|
| `TestInstallRejectsUnparsableURL` | Una URL inválida falla en la construcción del request |
| `TestInstallSurfacesTransportError` | Un error de transporte llega envuelto en "descarga de …" |
| `TestInstallRejectsNonOKStatus` | Un 404 se reporta como status, no como éxito |
| `TestInstallFailsWhenDestinationDirectoryIsMissing` | Un `Dest` con subdirectorio inexistente falla al crear el archivo |
| `TestInstallCleansUpAfterTruncatedDownload` | **El corte a mitad:** la descarga truncada falla, no deja artefacto, no deja `.tmp/`, el modelo no parece instalado y el marcador queda en `state:"failed"` con el error |
| `TestInstallFailsWhenTheWriteFails` | Una escritura a `/dev/full` (ENOSPC) corta la instalación. Se salta si el host no tiene `/dev/full` |

### Marcador de descarga

| Test | Qué prueba |
|---|---|
| `TestStateRoundTrip` | Se escribe y se relee un `.state.json` completo |
| `TestStateIsFalseWithoutMarker` | Sin marcador, `State` devuelve `false` |
| `TestStateIsFalseForCorruptMarker` | Un marcador corrupto no se lee |
| `TestStatePathIsEmptyForUnknownTask` | `statePath` devuelve `""` para un task desconocido y `saveState` no hace nada |

### Verificación

| Test | Qué prueba |
|---|---|
| `TestVerifyRequiresAnInstalledModel` | Verificar un modelo no instalado da `ErrNotInstalled` |
| `TestVerifyRejectsUnknownTask` | Task desconocido → error |
| `TestVerifyDetectsCorruptedArtifact` | Un artefacto pisado se detecta por sha256 |
| `TestVerifyDetectsMissingArtifact` | Un artefacto borrado se detecta (error `os.ErrNotExist`) |
| `TestVerifySkipsFilesWithoutPin` | **Pino de BUG-4:** un archivo sin `sha256` se saltea en silencio y `Verify` da verde |

### Listado y borrado

| Test | Qué prueba |
|---|---|
| `TestRemoveRejectsUnknownTask` | `Remove` con task desconocido da error |
| `TestInstalledModelsListsOnlyWhatIsOnDisk` | `InstalledModels` devuelve sólo los modelos con registro en disco, y respeta el task |

### Utilidades internas

| Test | Qué prueba |
|---|---|
| `TestFreeSpaceFailsOnMissingPath` | `freeSpace` falla en una ruta inexistente |
| `TestHashFileFailsOnMissingFile` | `hashFile` falla en un archivo inexistente |
| `TestHashFileReadsTheWholeFile` | `hashFile` devuelve el sha256 correcto |

## Lo que NO queda cubierto

Tres ramas son inalcanzables sin tocar producción o sin rarezas de kernel:

| Rama | Por qué |
|---|---|
| `store.go:171` — `json.MarshalIndent` falla | `Installed` sólo tiene strings, `int64` y un `time.Time`: `MarshalIndent` de ese struct no puede fallar |
| `store.go:174` — `WriteFile` de `installed.json` falla | Habría que filled el disco entero entre la descarga y el commit; el guard de espacio ya impide el caso normal |
| `store.go:235` — `json.Marshal` del marcador falla | `DownloadState` es JSON plano: no puede fallar |

`store.go:157` (borrar el marcador al completar) y `store.go:286` (`out.Sync`)
y `store.go:361` (`io.Copy` de `hashFile`) quedan como ramas de error de I/O
sin test específico: los caminos felices que las atraviesan sí están
cubiertos.

## Cobertura por rama que no se fuerza

Una nota sobre el método: **no se usa monkey-patching ni se inyectan fallos
en `os`**. Los errores de I/O se provocan con el sistema de archivos
(`chmod 0500` para "sin permiso", `/dev/full` para "sin espacio", un
directorio donde va un archivo para "destino ocupado"). Es más fiel que
mockear la función y no depende de librerías de mocking.

## Cobertura y `DiscoverRuntime`

`DiscoverRuntime` **no está en este módulo**: vive en
`internal/embed/ort.go:87`. Por lo tanto **no hay test de orden de versiones
acá** — el paquete `internal/models` ni siquiera importa `internal/embed`
(auditaría una dependencia cruzada inversa).

El bug está documentado en `internal/models/bugs.md` (BUG-5) con la
reproducción exacta, y el módulo `embed` lo tiene registrado en su propio
`bugs.md`. El test que lo cubre tiene que ir en el módulo `embed`, junto con
el fix: `DiscoverRuntime` con un `home` temporal que tenga
`onnxruntime-1.9` y `onnxruntime-1.10` debe elegir la `1.10`, y hoy elige la
`1.9`.
