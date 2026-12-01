# TESTS — `internal/resources`

## Estado

```
go test ./internal/resources/... -cover -count=1
ok  github.com/Below-Z3R0/argos/internal/resources  0.026s  coverage: 97.3% of statements
```

**Antes de esta pasada la cobertura era 63.2%** (3 tests, 62 líneas de test
para 138 de producción). Ahora es **97.3%**, con 7 archivos de test:

| Archivo | Líneas | Qué cubre |
|---|---|---|
| `detect_test.go` | 62 | Lo que ya existía: detección, provider, `Best`, sin GPU |
| `detect_gpu_test.go` | 198 | La mitad GPU: funciones puras, filtros, orden, `Detect()` real |
| `detect_ram_test.go` | 156 | La mitad RAM: contrato, truncamiento, invariantes |
| `detect_ram_fakeproc_test.go` | 160 | Los tres caminos de error de `AvailableRAMMB` |
| `detect_cgroup_test.go` | 121 | El cgroup manda, `max` en v2, v1, y los caminos donde no se puede medir |
| `detect_cgroup_tree_test.go` | 210 | **BUG-10**: el cgroup del **proceso**, el mínimo de la cadena de ancestros, y el fallback a la raíz |
| `detect_regresion_test.go` | 190 | Los bugs documentados en `bugs.md`, fijados por su nombre |

**Los dos huecos que quedan** (preexistentes a BUG-10, que los subió de 96.5% a
97.3%): `DetectWithError` (0%) y tres ramas de `reclaimableBytes` (77.8%, las
del `memory.stat` de v1 y la del error de lectura).

| Función | Antes | Ahora |
|---|---|---|
| `Provider` | 60.0% | **100.0%** |
| `Dedicated` | 100.0% | 100.0% |
| `Detect` | 0.0% | **100.0%** |
| `detectIn` | 84.2% | **100.0%** |
| `vendorOf` | 60.0% | **100.0%** |
| `driverOf` | 75.0% | **100.0%** |
| `readTrim` | 100.0% | 100.0% |
| `AvailableRAMMB` | 0.0% | **100.0%** |
| `Best` | 100.0% | 100.0% |

---

## La regla que gobierna estos tests

**No se asume la RAM de la máquina.** Ningún test dice "la máquina tiene
7 GB". Todos **miden** el `/proc/meminfo` de la máquina en el momento del test
y comparan contra eso, o comparan contra invariantes que un número fijo
rompería.

Esto no es una preferencia estética: un test que asume 7 GB pasa en la
máquina del autor y falla en la de CI, en la de un contributor, y en un
contenedor con 512 MB. La suite de Argos corre en máquinas que nadie
controla.

La forma concreta es una **ventana**: se lee `MemAvailable` antes y después de
la llamada, y se acepta un rango.

```go
before := meminfo(t)
got := AvailableRAMMB()
after := meminfo(t)
// lo <= got*1024 <= hi, con 8 MB de slack
```

El kernel recalcula `MemAvailable` en cada lectura, así que dos lecturas
independientes difieren. Comparar una contra la otra sin rango sería una
carrera.

**La ventana tiene que ser simétrica.** El kernel mueve `MemAvailable` en
las dos direcciones, así que el valor que devuelve una llamada puede quedar
**por debajo** de una lectura tomada antes. Esto no es teórico: con la
ventana mal escrita (min/max de los extremos solamente, sin tolerancia) el
test falló en esta máquina con

```
call 1 returned 3788 MB (3878912 kB), outside the window [3880168, 3880396] kB
```

— una caída de 1,2 MB. La tolerancia (`ramDriftKB = 8 MB`) es mucho mayor que
la deriva observada y mucho menor que cualquier defecto real: un divisor
equivocado se desvía 1024x, un campo equivocado, gigabytes.

---

## Qué prueba cada test

### `detect_test.go` (preexistente)

| Test | Qué fija |
|---|---|
| `TestDetectAndProvider` | Detecta intel + nvidia, el conector `card1-DP-1` se ignora, `Best` elige la nvidia |
| `TestBestFallsBackToIntegrated` | Sin dGPU, `Best` devuelve la integrada con provider OpenVINO |
| `TestNoGPU` | Un directorio vacío no produce GPU |

### `detect_gpu_test.go` (nuevo)

| Test | Qué fija |
|---|---|
| `TestVendorOf` | La tabla PCI completa: `0x10de`→nvidia, `0x1002`→amd, `0x8086`→intel, cualquier otra cosa→unknown. Incluye `TrimSpace`, `ToLower` y los falsos positivos (`0X10DE` sí es nvidia; `nvidia` y `0x10deX` no) |
| `TestDriverOf` | El parseo de `uevent`: gana la primera línea `DRIVER=`, una línea sin `DRIVER=` da `""`, `DRIVERS=` **no** cuenta como `DRIVER=` |
| `TestReadTrim` | Lee y recorta espacios; un archivo inexistente da `""` en vez de panic |
| `TestGPUProviderAndDedicated` | El mapa vendor→EP completo (CUDA/ROCM/OpenVINO/CPU) y la clasificación dedicated/integrada, incluido el vendor vacío. **Ojo:** una GPU construida a mano (sin evidencia de hardware) cae a la regla del vendor |
| `TestDedicatedFollowsTheHardwareNotTheVendor` | **BUG-05:** `Dedicated()` sigue el hardware, no el vendor. Una APU de AMD (0 bytes de VRAM) es **integrada**, una dGPU de AMD (8 GB) es **dedicada**, una iGPU de Intel (sin atributo) no es dedicada, y `Best()` elige la dGPU de verdad |
| `TestDedicatedFallsBackToTheVendorWithoutEvidence` | Una GPU que nadie escaneó (sin evidencia de hardware) se comporta como antes: el vendor decide |
| `TestDedicatedIgnoresAnUnparsableVRAM` | Un `mem_info_vram` ilegible es "no sé", no "integrada": el vendor decide |
| `TestGPUNameFallsBackToTheNvidiaModel` | **BUG-17:** el nombre de una NVIDIA sale del `Model:` de `/proc/driver/nvidia/gpus/<slot>/information`, correlacionado por el `PCI_SLOT_NAME` del `uevent` |
| `TestGPUNameFallsBackToThePCIID` | Sin nombre de marketing, el nombre es el `PCI_ID` del `uevent`: un identificador del hardware, no un nombre inventado |
| `TestGPUNameKeepsProductNameWhenItExists` | `product_name` gana sobre las otras fuentes |
| `TestGPUNameEmptyWithoutAnySource` | Sin ninguna fuente de nombre, el nombre queda vacío: el módulo no inventa strings |
| `TestBestSelection` | El orden de `Best`: dGPU primero, si no la primera de la lista, si no `(GPU{}, false)`. Un vendor `unknown` **igual** es una tarjeta y se devuelve (con provider CPU) |
| `TestDetectInFilters` | Cada entrada que el escaneo debe descartar: conector (`card1-DP-1`), no-card (`renderD128`), índice no numérico (`cardfoo`), vendor desconocido (`0x1234`), y card sin archivo `vendor` |
| `TestDetectInSortsByNumericIndex` | `card9` va **antes** que `card10`. El orden del directorio es lexicográfico (`card10` < `card9`); el orden del resultado es numérico. Un `sort.Slice` por string sería un bug |
| `TestDetectInMissingRoot` | Un root inexistente devuelve `nil`, no un error |
| `TestDetectWithErrorDistinguishesNoGPUFromCannotLook` | **BUG-09:** `DetectWithError()` separa "no hay GPU" (lista vacía, sin error) de "no pude mirar" (error). Un root inexistente o que no es un directorio da error; un directorio vacío no |
| `TestDetectKeepsSwallowingTheError` | El camino viejo (`Detect`/`detectIn`) no cambió: sigue devolviendo la lista vacía sin error |
| `TestDetectOnThisMachine` | `Detect()` contra el `/sys/class/drm` real. Solo **invariantes**: el vendor tiene que ser conocido, el índice no negativo, el resultado ordenado. La máquina puede tener la GPU que quiera —o ninguna— y el test pasa igual |

### `detect_ram_test.go` (nuevo)

| Test | Qué fija |
|---|---|
| `TestAvailableRAMMBContract` | El contrato completo: sin `/proc/meminfo` → `-1` (`UnknownRAMMB`); sin línea `MemAvailable` (kernel < 3.14) → `-1`; con ella → el **menor** entre el `MemAvailable` del host y la memoria libre del cgroup que limita el proceso, nunca más que el RAM total. La aserción es **"el valor cae dentro de alguna ventana medida"**: la del host o la del cgroup (raíz **y** cgroup del proceso). Un test que fijara solo la ventana del host quedaba rojo dentro de un contenedor con `--memory` (**BUG-16**) |
| `TestAvailableRAMMBIsStableAcrossCalls` | El número es un **snapshot vivo**, no un valor aleatorio ni una constante cacheada al inicio. Las dos llamadas tienen que caer dentro de una ventana medida alrededor |
| `TestAvailableRAMMBCountsCacheAsAvailable` | El número incluye la caché reclamable (`>= MemFree`), no es `MemFree` puro, y nunca excede `MemTotal`. **La aserción está invertida respecto de la versión vieja**: el `>= MemFree` solo se exige cuando la rama del **host** es la que ganó; si ganó la rama del cgroup, el valor **puede** estar por debajo de `MemFree` (el `memory.current` del cgroup cuenta la page cache como usada) y eso es correcto, no un defecto. La versión vieja de esta aserción era la que quedaba **roja dentro de un contenedor con `--memory`** (**BUG-16**) |
| `detect_cgroup_test.go` (nuevo en `4233140`) | El cgroup manda cuando es más estricto que el host; `max` en v2 = sin límite; v1; sin nada legible = `-1` (`UnknownRAMMB`); **uso ilegible** (v2 y v1) → cae al host, nunca el límite entero como libre (BUG-13); `free` negativo → 0 = "agotado"; archivo de cgroup con basura → se ignora. **Todos con rutas falsas**: el módulo nunca ve el cgroup real del proceso (**BUG-10**) |
| `detect_cgroup_tree_test.go` (nuevo en `279be72`) | **BUG-10:** el módulo lee el cgroup **del proceso**. Con un árbol falso (`/proc/self/cgroup` + `sys/fs/cgroup/...`) se fija que el número es el del cgroup del proceso (128 MB), que un límite en un **slice padre** también se respeta (372 MB), que gana el **límite más chico** de la cadena (50 MB) y que sin `/proc/self/cgroup` se cae a la raíz (7812 MB). Además: el resolvedor de `/proc/self/cgroup` (v2 y v1) y el que busca el límite más chico |
| `TestAvailableRAMMBPrefersTheCgroupLimit` | Un cgroup de 2 GiB con 1 GiB usado manda sobre el host: el módulo devuelve 1024 MB |
| `TestAvailableRAMMBFallsBackToTheHostWithoutACgroupLimit` | `memory.max` = "max" (sin límite) → cae al host |
| `TestAvailableRAMMBUsesTheCgroupWhenItIsBigger` | Un cgroup más grande que el host no inventa RAM: el host sigue siendo el techo |
| `TestAvailableRAMMBCgroupV1` | La jerarquía v1 (legacy) también cuenta: `memory.limit_in_bytes` - `memory.usage_in_bytes` |
| `TestAvailableRAMMBUnknownWhenNothingIsReadable` | Nada legible → `-1` (`UnknownRAMMB`), no 0 |
| `TestAvailableRAMMBCgroupV1UnreadableUsageFallsBackToTheHost` | v1 con límite legible y uso ilegible → cae al host, nunca el límite entero como libre (BUG-13) |
| `TestAvailableRAMMBClampsNegativeFreeToZero` | Uso por encima del límite (redondeo) → `free` negativo recortado a 0 = "agotado de verdad" |
| `TestAvailableRAMMBIgnoresUnparsableCgroupFiles` | Un archivo de cgroup con basura donde va el número se ignora: es "no hay cgroup", no "cgroup de 0 bytes" |
| `TestRegresionCgroupExhaustedReturnsZero` | **BUG-11:** un cgroup lleno da 0, que el consumidor bloquea (no "desconocido") |
| `TestRegresionCgroupLimitUnderOneMegabyteReturnsZero` | **BUG-11:** un límite por debajo de 1 MiB da 0 MB por truncamiento, y `memory.max` = 0 es legal en v2 |
| `TestRegresionStricterHierarchyWins` | **BUG-12:** con las dos jerarquías legibles gana la **más estricta** (512 MiB de v1, no los 4 GiB de v2) |
| `TestRegresionUnreadableUsageFallsBackToTheHost` | **BUG-13:** `memory.current` ilegible → la rama del cgroup se descarta entera y el número es el del host, nunca el límite entero como libre |
| `TestRegresionModuleReadsTheCgroupOfTheProcess` | **BUG-10:** el módulo lee el cgroup **del proceso** (`/proc/self/cgroup`) y no la raíz de la jerarquía, así que el número nunca puede ser mayor que el límite que lo gobierna. La aserción se **invirtió**: antes fijaba que el módulo devolviera la cifra del **host** (que es mayor que el límite) |
| `TestRegresionCgroupCountsPageCacheAsUsed` | **BUG-14:** la page cache reclamable del cgroup se cuenta como **disponible**, igual que en la rama del host. `memory.stat` (al lado del archivo de límite) aporta la cifra: v2 usa `file` menos `shmem`, v1 usa `cache`. El valor esperado pasó de 466 MB (cache contada como usada) a 1143 MB (cache contada como disponible) |
| `TestRegresionCgroupWithoutMemoryStatStaysConservative` | Sin `memory.stat` legible el módulo **no inventa** memoria: la rama del cgroup sigue siendo conservadora (466 MB) |
| `TestRegresionCgroupSubtractsShmemFromReclaimable` | El tmpfs (`shmem`) **no** cuenta como reclamable: el kernel no puede tirarlo sin swapearlo |

### `detect_ram_fakeproc_test.go` (nuevo)

| Test | Qué fija |
|---|---|
| `TestAvailableRAMMBInFakeProc` | El **helper**: corre dentro de un `/proc` falso, instala cinco `/proc/meminfo` distintos y escribe el valor de `AvailableRAMMB()` de cada uno en un archivo. No es un test por sí mismo — se skipea si se corre directo |
| `TestAvailableRAMMBErrorPaths` | Los tres caminos de error que un proceso normal no puede alcanzar, más el caso del campo mal escrito |

Los cinco casos del `/proc` falso:

| `/proc/meminfo` | `AvailableRAMMB()` | Por qué |
|---|---|---|
| (no existe) | `-1` | La lectura falla → `UnknownRAMMB` = "desconocido, no bloquear" |
| `MemTotal` solamente | `-1` | No hay línea `MemAvailable:` → kernel pre 3.14 |
| `MemAvailable: notanumber kB` | `-1` | `strconv.Atoi` falla → "desconocido" |
| `MemAvailable: 1572864 kB` | `1536` | El camino normal: 1572864 / 1024 |
| `MemAvailableX: 1572864 kB` | `-1` | El match es **exacto** (`fields[0] != "MemAvailable:"`), no un prefijo |

El último caso importa: un `grep` por prefijo dejaría pasar `MemAvailableX`
y devolvería 1536 en vez de `-1`.

**El hijo escribe los resultados en un archivo**, no en stdout. La razón es
que el padre necesita distinguir dos situaciones que en stdout se
confunden: "el sandbox no pudo correr" (→ skip) y "el código devolvió el
número equivocado" (→ fail). Si el hijo no escribe el archivo, el padre
skipea; si lo escribe, el padre **falla** con el valor que recibió.

**Verificado** que el test falla cuando el código está mal. Cambiando el
divisor de `detect.go:121` de `/ 1024` a `/ 1000`:

```
--- FAIL: TestAvailableRAMMBErrorPaths (0.01s)
    detect_ram_fakeproc_test.go:152: case "ok": AvailableRAMMB() = 1572, want 1536
```

---

## El truco del `/proc` falso

`AvailableRAMMB()` lee `/proc/meminfo` de una **ruta fija** (`detect.go:108`).
No hay forma de inyectarle otra. Los tres caminos de error —archivo
inexistente, campo ausente, valor no numérico— son inaccesibles desde un
proceso normal.

El encargo fue explícito: **no tocar `detect.go`**. Así que en vez de tocar
producción, el test **cambia el mundo** en el que corre el código:

```
unshare -Urm --propagation private sh -c 'mount -t tmpfs none /proc && exec <binario-de-test>'
```

Dentro de ese user namespace, `/proc` es un tmpfs vacío: el helper crea
`/proc/meminfo`, lo borra y lo reescribe a voluntad, y `AvailableRAMMB()`
—el mismo binario, el mismo código de producción— lee lo que encuentra ahí.

El hijo es **el mismo binario instrumentado**, y se le pasa
`-test.gocoverdir` con el mismo `GOCOVERDIR` del padre, así que sus
contadores se **fusionan con el perfil del padre**. Sin eso, el hijo
probaría el comportamiento pero la cobertura seguiría en 94,7 %.

**El test skipea, nunca falla, si el namespace no está disponible** (sin
`unshare`, o sin user namespaces sin privilegios). Lo que se prueba es el
comportamiento del código de producción, no la capacidad del sandbox: que
falte `unshare` no es un bug de Argos.

### Por qué no se hizo más simple

La alternativa limpia sería una variable de paquete:

```go
var meminfoPath = "/proc/meminfo"   // los tests lo sobreescriben
```

Eso es lo que hace `detectIn(root)` con el root del DRM, y es la razón por
que la mitad GPU es fácil de testear y la mitad RAM no. Pero tocar
`detect.go` está fuera del alcance de este encargo, así que quedó
documentado como **R-1 de `bugs.md`** en vez de aplicado.

---

## Qué falta

| Hueco | Por qué importa | Prioridad |
|---|---|---|
| La lectura de RAM no es inyectable | Obliga al truco del namespace para cubrir 3 ramas, y hace que la cobertura dependa de que el sandbox tenga user namespaces. Con una variable de paquete, los tres casos serían tests de una línea en el propio proceso | ALTA |
| El guard de `internal/service` no tiene test con `AvailableRAMMB` real | `checkRAM` está testeado con un `ramAvailable` inyectado (`engine_test.go:273`), nunca contra el valor real del host. Un cambio en el módulo no rompería ningún test del service | MEDIA |
| `Detect()` con un `/sys/class/drm` real y varied | Solo se prueba la máquina actual. Un `/sys` de verdad con GPU Intel + NVIDIA simultáneas no se puede fabricar sin una máquina con las dos | BAJA |
| ~~El `0` de "desconocido" no está distinguido de "no hay memoria"~~ | **Cerrado**: el centinela `UnknownRAMMB = -1` separa los dos casos y el guard de `internal/service` bloquea con `0` y no con `-1` | — |

El primero es el importante: es la razón de que este módulo tenga la mitad
GPU al 100 % y la mitad RAM al 75 % sin truco.

---

## Reproducir

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/resources
go test ./internal/resources/... -cover -count=1
go test ./internal/resources/... -coverprofile=/tmp/cov.out -count=1 && go tool cover -func=/tmp/cov.out
go vet ./internal/resources/... && gofmt -l internal/resources/
```

Sin user namespaces, el fake-proc skipea y la cobertura queda en **94,7 %**
— igual o arriba del objetivo de 85 % de todas formas.

```bash
# Verificar que el fake-proc efectivamente corre (no skipea):
go test ./internal/resources/ -run TestAvailableRAMMBErrorPaths -v -count=1
```

La suite es determinista: `-count=5` da el mismo resultado, y ningún test
depende de la cantidad de RAM de la máquina.
