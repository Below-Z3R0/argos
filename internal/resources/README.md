# `internal/resources`

Detección de hardware para Argos. Dos cosas, sin relación entre sí:

1. **GPU** — qué dispositivos de gráficos existen y qué *execution provider* de ONNX Runtime les
   corresponde (CUDA / ROCM / OpenVINO / CPU).
2. **RAM disponible** — cuánta memoria libre tiene el host, en MB, para que el service decida si
   puede cargar un modelo.

No decide, no carga, no bloquea: **mide y describe**. Las decisiones se toman en
`internal/service` (guard de RAM) y en `internal/embed` / `internal/rerank` (elección del EP).

---

## 1. GPU

### API

```go
type GPU struct {
    Index  int
    Vendor string // nvidia | amd | intel | unknown
    Name   string
    Driver string
}

func (g GPU) Provider() string   // "CUDA" | "ROCM" | "OpenVINO" | "CPU"
func (g GPU) Dedicated() bool    // hardware: VRAM propia; si no hay evidencia, vendor

func Detect() []GPU                        // escanea /sys/class/drm (traga el error)
func DetectWithError() ([]GPU, error)      // escanea y dice si pudo mirar
func Best(gpus []GPU) (GPU, bool)          // dGPU > iGPU > nada
```

### De dónde lee

`Detect()` es `detectIn("/sys/class/drm")` (`detect.go:42`). Por cada entrada de ese directorio:

| Qué | Dónde | Qué hace |
|---|---|---|
| índice | nombre de la entrada (`card0`, `card1`, …) | `Atoi` del sufijo; si falla, la tarjeta se ignora |
| vendor | `cardN/device/vendor` | ID PCI: `0x10de`→nvidia, `0x1002`→amd, `0x8086`→intel, otro→unknown |
| nombre | `cardN/device/product_name`, el `Model:` de `/proc/driver/nvidia/gpus/<slot>/information`, o el `PCI_ID` del `uevent` | la mejor fuente disponible, en ese orden. Ver `bugs.md` (BUG-17) |
| driver | `cardN/device/uevent` | línea que empieza con `DRIVER=` |
| VRAM propia | `cardN/device/mem_info_vram` | si el driver publica el tamaño de la VRAM, la tarjeta es discreta; si publica 0, es integrada. Ver `bugs.md` (BUG-05) |

Reglas de filtrado (`detect.go:52-63`):

- el nombre debe empezar con `card` **y no contener `-`** → se ignoran los conectores
  (`card1-DP-1`, `card1-HDMI-A-1`);
- el índice debe ser un entero → si no, la entrada se ignora;
- el vendor debe ser conocido → si no, la tarjeta **no aparece en la lista**.

El resultado viene ordenado por índice.

### Cómo se elige

`Best` (`detect.go:128`): primero la **dedicada** (`Dedicated()`), si no hay ninguna
la primera de la lista (la integrada), y si no hay ninguna devuelve `(GPU{}, false)`.

`Dedicated()` sigue el **hardware**, no el vendor: una tarjeta discreta tiene VRAM propia y el
driver publica el tamaño (`cardN/device/mem_info_vram`); una APU integrada en la CPU publica 0.
Cuando el driver no publica nada (una tarjeta que nadie escaneó, o un driver sin ese atributo)
**no hay evidencia** y la regla del vendor queda como respaldo. Ver `bugs.md` (BUG-05).

### Quién lo usa

| Caller | Qué hace con el resultado |
|---|---|
| `internal/embed/ort.go:230` | `attachProvider`: elige el EP de la sesión ORT. `device=gpu` sin GPU detectada es **error**, no un fallback a CPU |
| `internal/rerank/rerank.go:380` | idem para el cross-encoder |
| `cmd/argosctl/main.go:903` | tabla `argosctl resources`: vendor, EP recomendado, devices configurados |

---

## 2. RAM

### API

```go
func AvailableRAMMB() int
```

Devuelve el **menor** entre la RAM disponible del host (`MemAvailable` de
`/proc/meminfo`, en MB, truncado `kB / 1024`) y la que queda libre en el
límite de cgroup, si hay uno.

El contrato del número es explícito:

| Valor | Significado |
|---|---|
| **`-1`** (`resources.UnknownRAMMB`) | **No pude medir**: el archivo no existe, no tiene la línea, el valor no es numérico, o el cgroup no se puede leer. El consumidor **no** bloquea |
| **`0`** | La memoria está **agotada de verdad** (cgroup lleno, o límite de 0 bytes). El consumidor **bloquea** |
| **`> 0`** | MB disponibles |

El centinela `-1` existe porque `0` era ambiguo: con el `0` de "no pude leer" y el `0` de "no
queda nada" sharing el mismo número, el guard resolvía la ambigüedad siempre en la dirección
que dejaba pasar la carga (**BUG-08**, **BUG-11**).

### Cómo mide (y sus puntos ciegos)

`detect.go:110-131`:

```go
host := memAvailableMB(meminfoPath)      // -1 si no se pudo medir
if limit, used, ok := cgroupMemoryMB(...); ok {
    free := limit - used
    if free < 0 { free = 0 }              // agotado de verdad, no desconocido
    if host < 0 || free < host { return free }
}
return host
```

Si el cgroup tiene límite legible pero su uso (`memory.current`) **no**, la rama del cgroup se
descarta entera (`cgroupMemoryMB` devuelve `false`) y el número cae al host: el módulo no
inventa memoria libre (**BUG-13**, arreglado a medias).

**De qué cgroup se lee el límite.** Del cgroup **del proceso**, no del de la
raíz de la jerarquía: el módulo resuelve `/proc/self/cgroup` y lee los
archivos de ahí. El límite que cuenta es el **más chico** de la cadena de
ancestros (un `MemoryMax` en un slice padre acota a todos sus hijos), y el uso
se lee del **mismo nivel** que ese límite, para que las dos cifras
describan el mismo cgroup. Si `/proc/self/cgroup` no se puede leer, o no
nombra el controlador, se cae a la raíz: el comportamiento histórico, y la
única opción dentro de un contenedor sin namespaces de cgroup
(**BUG-10**, arreglado en `279be72`).

Lo que ve y lo que no ve:

| Lectura | Qué es | Punto ciego |
|---|---|---|
| `MemAvailable` | **estimación** del host: libre + caché reclamable | no es `MemFree`. La caché se cuenta como disponible, pero bajo presión hay que reclamarla: la cifra **sobrestima** lo que una asignación nueva puede obtener sin swap |
| `/proc/meminfo` | vista del **host** | por sí sola ignoraría los límites de cgroup; el módulo los corrige leyendo `memory.max`/`memory.current` |
| `memory.max` / `memory.current` (cgroup v2) | el **límite** del cgroup y lo que ya se usa | se leen en el cgroup **del proceso** (`/proc/self/cgroup`), no en la raíz de la jerarquía, y el límite que cuenta es el **más chico** de la cadena de ancestros: un `MemoryMax` en un slice padre acota a todos sus hijos (**BUG-10**, arreglado en `279be72`) |
| `memory.stat` (cgroup v1 y v2) | la page cache **reclamable** del cgroup | se **suma** al `free` del cgroup: `memory.current` la cuenta como usada y el `MemAvailable` del host la cuenta como disponible. Sumarla hace que las dos ramas midan lo mismo y evita el "RAM insuficiente" falso (**BUG-14**). El tmpfs (`shmem`) se resta: el kernel no puede tirarla sin swapearla |
| — | — | el `0` de "cgroup agotado" se confundía con el `0` de "desconocido" y el guard dejaba pasar la carga (**BUG-11**, arreglado: el centinela de "no pude medir" es `-1`) |
| — | — | **no mira swap** (`SwapTotal`/`SwapFree`, ni `memory.swap.max`): el swap no cuenta ni como disponible ni como unusable |
| — | — | **no mira el RSS del proceso**: no sabe cuánto consume Argos ni cuántos otros procesos hay |
| — | — | es un **snapshot**: dos cargas concurrentes (embed + rerank) evalúan la misma cifra (**BUG-15**) |

El número tiene un significado contractual: **`-1` = "desconocido"**, **`0` = "no hay memoria"**.
El service trata el `-1` como *no bloquear* (`engine.go:840`: `if available >= 0 && ...`) y el
`0` como *bloquear*: un cgroup agotado ya no deja pasar la carga (**BUG-11**).

### El margen

El margen **no vive en este módulo**. Vive en el service:

```go
// internal/service/engine.go:34
const ramHeadroomMB = 256

// internal/service/engine.go:840
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
    return fmt.Errorf("RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB", ...)
}
```

`RAMMB` viene del catálogo (`internal/registry/catalog.yaml`, clave `ram_mb`): 1600 MB para el
embedder, 800 MB para el reranker. El embedder **pide** 1600 + 256 = 1856 MB y **consume** ~1,66 GB
reales: el margen de 256 MB cubre justo el desvío catálogo→real, y no deja nada para Qdrant, la
caché de páginas ni una segunda copia del modelo.

> El mensaje `"RAM insuficiente"` lo produce `internal/service/engine.go:806`, **no** este módulo.
> Este módulo solo entrega el número. Ver `bugs.md` (BUG-01).

### El guard y su override

`checkRAM` (`engine.go:797`) corre **solo en cache miss**: si el modelo ya está cargado, el
`embedders`/`rerankers` map devuelve la sesión y el guard no vuelve a evaluarse. Consecuencia: un
modelo cargado **nunca se descarga por falta de RAM** — el error aparece en el `load` siguiente.

**No hay override.** No existe flag, env var ni parámetro para forzar la carga cuando el guard
dice que no. La única forma de saltárselo hoy es bajar el `ram_mb` del modelo en el catálogo.

### `pause_at_pct`: parseada y sin uso

`internal/config/config.go:109` declara `pause_at_pct` (default 90, validado 0-100 en
`config.go:255`), y **nadie lo lee**: un grep del repo solo lo encuentra en `config.go` y en su
propio test. Es el BUG-4 de `config`.

El plan (`docs/plan.md` §4.2) lo describe como parte de un guardián de RSS que frena la admisión de
archivos al superar el porcentaje, **calculado sobre el límite de cgroup si existe**. Ese guardián no
está implementado. Este módulo es el lugar natural donde viviría: es el que ya sabe leer
`/proc/meminfo` y el que debería saber leer `memory.max` / `memory.limit_in_bytes`.

---

## Lo que este módulo **no** hace

- **No decide.** El umbral está en `internal/service`; el EP final, en `internal/embed`.
- **No tiene override.** Nada fuerza una carga.
- **No mira los otros procesos del mismo cgroup.** El uso que resta es el del
  cgroup (`memory.current`), que incluye a los hermanos: no sabe cuántos
  procesos hay ni cuánto consume cada uno.
- **No mira swap** (ni `SwapFree` ni `memory.swap.max`).
- **No mira otros procesos** por nombre (Qdrant, otro `argosd`, un `argosctl` con su propio CLI).
- **No mira el RSS propio** ni el de Argos.
- **No implementa `pause_at_pct`.**
- **No lee `/sys/fs/cgroup`** para los threads: eso lo resuelve otro camino.
- **No es multi-plataforma**: `Detect()` sólo funciona en Linux (`/sys/class/drm`); en macOS o
  Windows devuelve `nil` en silencio, sin error. `AvailableRAMMB()` tampoco funciona fuera de Linux
  (devuelve `-1` = `UnknownRAMMB` = "no bloquear"). `DetectWithError()` sí distingue los dos casos
  ("no hay GPU" de "no pude mirar"), pero sus tres callers siguen usando `Detect()` y no lo ven
  (**BUG-09**).

---

## Testabilidad

| Función | ¿Inyectable? | Consecuencia para los tests |
|---|---|---|
| `detectIn(root)` | **sí**, `root` es un parámetro | se testea con `t.TempDir()` |
| `vendorOf`, `driverOf`, `readTrim` | sí, son funciones puras | se testean directo |
| `GPU.Provider`, `GPU.Dedicated`, `Best` | sí, puras | se testean directo |
| `Detect()` | **no** (`/sys/class/drm` fijo) | se testea solo que no rompa y que sus entradas sean coherentes, sin asumir qué GPU tiene la máquina |
| `AvailableRAMMB()` | **no** (`/proc/meminfo` fijo) | se testea con **invariantes**, nunca con un número de RAM concreto: `0 ≤ valor ≤ MemTotal/1024` y el valor cae dentro de **alguna** de las ventanas medidas alrededor de la llamada — la del `MemAvailable` del host **o** la del cgroup que limita al proceso. Un test que fijara solo la ventana del host quedaba **rojo dentro de un contenedor con `--memory`**, que es justo donde el módulo existe para servir (**BUG-16**). Los caminos de error (archivo ausente, campo ausente, `Atoi` inválido) **no son alcanzables** sin tocar producción |
| `availableRAMMB(...)` | **sí**, las cinco rutas son parámetros | es el core testeable del cgroup (`detect_cgroup_test.go`) |
| `procSelfCgroupPath`, `cgroupRoot`, `meminfoPath` | **sí**, son *seams* | apuntan el módulo a un árbol de cgroup falso (`detect_cgroup_tree_test.go`): es lo que permite fijar el comportamiento del BUG-10 sin depender de la máquina |

Detalle en `tests.md`.
