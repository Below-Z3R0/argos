# `internal/resources`

## Qué es y por qué existe

Detección de hardware para Argos. Dos cosas, sin relación entre sí:

1. **GPU** — qué dispositivos de gráficos existen y qué *execution provider* de ONNX Runtime les
   corresponde (CUDA / ROCM / OpenVINO / CPU).
2. **RAM disponible** — cuánta memoria libre tiene el proceso, en MB, para que el service decida
   si puede cargar un modelo.

No decide, no carga, no bloquea: **mide y describe**. Las decisiones se toman en
`internal/service` (guard de RAM) y en `internal/embed` / `internal/rerank` (elección del EP).

Sus rutas de lectura son **variables**, no constantes: por eso los tests pueden apuntarlas a un
árbol falso y no depender de la máquina donde corren.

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

`Detect()` delega en el core testeable, que recibe la raíz como parámetro. Por cada entrada de
`/sys/class/drm`:

| Qué | Dónde | Qué hace |
|---|---|---|
| índice | nombre de la entrada (`card0`, `card1`, …) | `Atoi` del sufijo; si falla, la tarjeta se ignora |
| vendor | `cardN/device/vendor` | ID PCI: `0x10de`→nvidia, `0x1002`→amd, `0x8086`→intel, otro→unknown |
| nombre | `cardN/device/product_name`, el `Model:` de `/proc/driver/nvidia/gpus/<slot>/information`, o el `PCI_ID` del `uevent` | la mejor fuente disponible, en ese orden. Ver `bugs.md` (BUG-17) |
| driver | `cardN/device/uevent` | línea que empieza con `DRIVER=` |
| VRAM propia | `cardN/device/mem_info_vram` | si el driver publica el tamaño de la VRAM, la tarjeta es discreta; si publica 0, es integrada. Ver `bugs.md` (BUG-05) |

Reglas de filtrado:

- el nombre debe empezar con `card` **y no contener `-`** → se ignoran los conectores
  (`card1-DP-1`, `card1-HDMI-A-1`);
- el índice debe ser un entero → si no, la entrada se ignora;
- el vendor debe ser conocido → si no, la tarjeta **no aparece en la lista**.

El resultado viene ordenado por índice.

### Cómo se elige

`Best`: primero la **dedicada** (`Dedicated()`), si no hay ninguna la primera de la lista (la
integrada), y si no hay ninguna devuelve `(GPU{}, false)`.

`Dedicated()` sigue el **hardware**, no el vendor: una tarjeta discreta tiene VRAM propia y el
driver publica el tamaño (`cardN/device/mem_info_vram`); una APU integrada en la CPU publica 0.
Cuando el driver no publica nada (una tarjeta que nadie escaneó, o un driver sin ese atributo)
**no hay evidencia** y la regla del vendor queda como respaldo. Ver `bugs.md` (BUG-05).

### Quién lo usa

| Caller | Qué hace con el resultado |
|---|---|
| `internal/embed/ort.go:249` | elige el EP de la sesión ORT. `device=gpu` sin GPU detectada es **error**, no un fallback a CPU |
| `internal/rerank/rerank.go:819` | idem para el cross-encoder |
| `cmd/argosctl/main.go:908` | tabla `argosctl resources`: vendor, EP recomendado, devices configurados |

---

## 2. RAM

### API

```go
func AvailableRAMMB() int
```

Devuelve la **memoria que este proceso todavía puede usar**. El número es el menor entre la RAM
disponible del host (`MemAvailable` de `/proc/meminfo`, en MB, truncado `kB / 1024`) y la que
queda libre en el límite de cgroup, si hay uno.

El contrato del número es explícito:

| Valor | Significado |
|---|---|
| **`-1`** (`UnknownRAMMB`) | **No pude medir**: el archivo no existe, no tiene la línea, el valor no es numérico, o el cgroup no se puede leer. El consumidor **no** bloquea |
| **`0`** | La memoria está **agotada de verdad** (cgroup lleno, o límite de 0 bytes). El consumidor **bloquea** |
| **`> 0`** | MB disponibles |

El centinela `-1` existe porque `0` era ambiguo: con el `0` de "no pude leer" y el `0` de "no queda
nada" sharing el mismo número, el guard resolvía la ambigüedad siempre en la dirección que dejaba
pasar la carga (**BUG-08**, **BUG-11**).

### Cómo mide

El core es una función con cinco rutas como parámetros:

```go
host := memAvailableMB(meminfoPath)                 // -1 si no se pudo medir
if free, ok := cgroupFreeMB(cg2Max, cg2Current, cg1Limit, cg1Usage); ok {
    if host < 0 || free < host { return free }
}
return host
```

Si el cgroup tiene límite legible pero su uso **no**, la rama del cgroup se descarta entera
(`cgroupFreeMB` devuelve `false`) y el número cae al host: el módulo no inventa memoria libre
(**BUG-13**).

**De qué cgroup se lee el límite.** Del cgroup **del proceso**, no del de la raíz de la jerarquía:
el módulo resuelve `/proc/self/cgroup` y lee los archivos de ahí. El límite que cuenta es el
**más chico** de la cadena de ancestros (un límite en un slice padre acota a todos sus hijos), y
el uso se lee del **mismo nivel** que ese límite, para que las dos cifras describan el mismo
cgroup. Si `/proc/self/cgroup` no se puede leer, o no nombra el controlador, se cae a la raíz: el
comportamiento histórico, y la única opción dentro de un contenedor sin namespaces de cgroup
(**BUG-10**).

Lo que ve y lo que no ve:

| Lectura | Qué es | Punto ciego |
|---|---|---|
| `MemAvailable` | **estimación** del host: libre + caché reclamable | no es `MemFree`. La caché se cuenta como disponible, pero bajo presión hay que reclamarla: la cifra **sobrestima** lo que una asignación nueva puede obtener sin swap |
| `/proc/meminfo` | vista del **host** | por sí sola ignoraría los límites de cgroup; el módulo los corrige leyendo `memory.max` / `memory.current` |
| `memory.max` / `memory.current` (cgroup v2) | el **límite** del cgroup y lo que ya se usa | se leen en el cgroup **del proceso**, no en la raíz de la jerarquía, y el límite que cuenta es el **más chico** de la cadena de ancestros (**BUG-10**) |
| `memory.limit_in_bytes` / `memory.usage_in_bytes` (cgroup v1) | lo mismo en la jerarquía v1 | las dos jerarquías se leen y gana la **más estricta** (**BUG-12**) |
| `memory.stat` (cgroup v1 y v2) | la page cache **reclamable** del cgroup | se **suma** al `free` del cgroup: `memory.current` la cuenta como usada y el `MemAvailable` del host la cuenta como disponible. Sumarla hace que las dos ramas midan lo mismo y evita el "RAM insuficiente" falso (**BUG-14**). El tmpfs (`shmem`) se resta: el kernel no puede tirarla sin swapearla |
| — | — | el `0` de "cgroup agotado" se confundía con el `0` de "desconocido" y el guard dejaba pasar la carga (**BUG-11**) |
| — | — | **no mira swap**: el swap no cuenta ni como disponible ni como unusable |
| — | — | **no mira el RSS del proceso**: no sabe cuánto consume Argos ni cuántos otros procesos hay |
| — | — | es un **snapshot**: dos cargas concurrentes (embed + rerank) evalúan la misma cifra (**BUG-15**) |

El número tiene un significado contractual: **`-1` = "desconocido"**, **`0` = "no hay memoria"**.
El service trata el `-1` como *no bloquear* (`internal/service/engine.go:836`) y el `0` como
*bloquear*: un cgroup agotado ya no deja pasar la carga (**BUG-11**).

### El margen

El margen **no vive en este módulo**. Vive en el service:

```go
// internal/service/engine.go:41
const ramHeadroomMB = 256

// internal/service/engine.go:840
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
    return fmt.Errorf("RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB", ...)
}
```

El presupuesto de RAM del modelo viene del catálogo (`internal/registry/catalog.yaml`, clave
ram_mb): 1600 MB para el embedder, 800 MB para el reranker. El embedder **pide** 1600 + 256 = 1856
MB y **consume** ~1,66 GB reales: el margen de 256 MB cubre justo el desvío catálogo→real, y no
deja nada para Qdrant, la caché de páginas ni una segunda copia del modelo.

> El mensaje `"RAM insuficiente"` lo produce `internal/service/engine.go:841`, **no** este módulo.
> Este módulo sólo entrega el número. Ver `bugs.md` (BUG-01).

### El guard y su override

El guard de RAM (`internal/service/engine.go:828`) corre **sólo en cache miss**: si el modelo ya
está cargado, el mapa de embedders/rerankers devuelve la sesión y el guard no vuelve a evaluarse.
Consecuencia: un modelo cargado **nunca se descarga por falta de RAM** — el error aparece en la
carga siguiente.

**No hay override.** No existe flag, env var ni parámetro para forzar la carga cuando el guard
dice que no. La única forma de saltárselo hoy es bajar el presupuesto de RAM del modelo en el
catálogo.

### El porcentaje de pausa

`internal/config` declara una clave de porcentaje de pausa (default 90, validado 0-100) y
**nadie la lee**: un grep del repo sólo la encuentra en el propio módulo de configuración y en su
test. Es el BUG-4 de `internal/config`.

El plan (`docs/plan.md`) lo describe como parte de un guardián de RSS que frena la admisión de
archivos al superar el porcentaje, **calculado sobre el límite de cgroup si existe**. Ese guardián
no está implementado. Este módulo es el lugar natural donde viviría: es el que ya sabe leer
`/proc/meminfo` y el que debería saber leer `memory.max` / `memory.limit_in_bytes`.

---

## Qué NO hace

- **No decide.** El umbral y el margen están en `internal/service`; el EP final, en
  `internal/embed` e `internal/rerank`.
- **No tiene override.** Nada fuerza una carga.
- **No mira los otros procesos del mismo cgroup.** El uso que resta es el del cgroup
  (`memory.current`), que incluye a los hermanos: no sabe cuántos procesos hay ni cuánto consume
  cada uno.
- **No mira swap** (ni el swap total ni el libre).
- **No mira otros procesos** por nombre (Qdrant, otro `argosd`, un `argosctl` con su propio CLI).
- **No mira el RSS propio** ni el de Argos.
- **No implementa el guardián de porcentaje de pausa.** La clave está en `internal/config` y el
  guard que la consuma sería de otro paquete.
- **No lee `/sys/fs/cgroup`** para los threads: eso lo resuelve otro camino.
- **No es multi-plataforma**: `Detect()` sólo funciona en Linux (`/sys/class/drm`); en macOS o
  Windows devuelve `nil` en silencio, sin error. `AvailableRAMMB()` tampoco funciona fuera de
  Linux (devuelve `-1` = `UnknownRAMMB` = "no bloquear"). `DetectWithError()` sí distingue los dos
  casos ("no hay GPU" de "no pude mirar"), pero sus tres callers siguen usando `Detect()` y no lo
  ven (**BUG-09**).

---

## Features

### Detectar las GPUs

- **Entrada:** nada — la raíz de sysfs es el parámetro del core interno.
- **Salida:** la lista de `GPU` ordenada por índice. `Detect()` la devuelve siempre; `DetectWithError()`
  además dice si pudo mirar.
- **Errores:** `Detect()` no devuelve error: traga el de la lectura del directorio y devuelve lista
  vacía. `DetectWithError()` devuelve el error tal cual (`no such file or directory` si sysfs no
  está montado, `permission denied` si no se puede leer).

### Elegir el proveedor de ejecución

- **Entrada:** el vendor de la tarjeta.
- **Salida:** `"CUDA"`, `"ROCM"`, `"OpenVINO"` o `"CPU"`.
- **Errores:** ninguno. Un vendor desconocido cae a `"CPU"`.

### Elegir la mejor tarjeta

- **Entrada:** la lista de GPUs detectadas.
- **Salida:** la GPU elegida y `true`, o la GPU cero y `false` si la lista está vacía.
- **Errores:** ninguno.

### Medir la RAM disponible

- **Entrada:** nada — las cinco rutas del cgroup y la del `/proc/meminfo` son variables del módulo.
- **Salida:** los MB disponibles, `0` si están agotados, o `-1` (`UnknownRAMMB`) si no se pudo
  medir.
- **Errores:** ninguno: la inability de medir es un valor, no un error.

### Saber si una tarjeta es discreta

- **Entrada:** el `mem_info_vram` que publica el driver.
- **Salida:** si la tarjeta tiene VRAM propia, y si ese dato es evidencia o un fallback al vendor.
- **Errores:** ninguno. Un `mem_info_vram` ausente o no numérico es "no hay evidencia".

## Cómo lo consume otro módulo

```go
type GPU struct {
    Index  int
    Vendor string
    Name   string
    Driver string
}

func (g GPU) Provider() string
func (g GPU) Dedicated() bool

func Detect() []GPU
func DetectWithError() ([]GPU, error)
func Best(gpus []GPU) (GPU, bool)

func AvailableRAMMB() int

const UnknownRAMMB = -1
```

- **Qué recibe y qué devuelve:** `Detect` no recibe nada y devuelve la lista de tarjetas.
  `DetectWithError` devuelve la misma lista pero distingue "no hay GPU" (lista vacía, error nil)
  de "no pude mirar" (error). `AvailableRAMMB` devuelve un entero con el contrato de tres valores
  de arriba.
- **Qué errores puede devolver y cuándo:** sólo `DetectWithError` devuelve error, y sólo cuando la
  lectura de sysfs falla. `Detect` y `AvailableRAMMB` no fallan: el primero traga el error, el
  segundo lo traduce a `UnknownRAMMB`.
- **Estado propio:** ninguno en memoria. El estado es del filesystem (`/sys/class/drm`,
  `/proc/meminfo`, `/sys/fs/cgroup`), leído en cada llamada: no hay cache, así que dos llamadas
  seguidas pueden dar números distintos.

Quién lo consume:

| Consumidor | Qué pide |
|---|---|
| `internal/embed/ort.go:249` | `Detect`, `Best` y `GPU` para elegir el execution provider de la sesión ORT |
| `internal/rerank/rerank.go:819` | lo mismo para el cross-encoder |
| `internal/service/engine.go:160` | `AvailableRAMMB` como la fuente del guard de carga |
| `cmd/argosctl/main.go:908` | `Detect` y `Best` para la tabla de `argosctl resources` |

## Testabilidad

| Función | ¿Inyectable? | Consecuencia para los tests |
|---|---|---|
| el core de detección | **sí**, la raíz es un parámetro | se testea con `t.TempDir()` |
| `vendorOf`, `driverOf`, `readTrim` | sí, son funciones puras | se testean directo |
| `GPU.Provider`, `GPU.Dedicated`, `Best` | sí, puras | se testean directo |
| `Detect()` | **no** (`/sys/class/drm` fijo) | se testea sólo que no rompa y que sus entradas sean coherentes, sin asumir qué GPU tiene la máquina |
| `AvailableRAMMB()` | **no** (`/proc/meminfo` fijo) | se testea con **invariantes**, nunca con un número de RAM concreto: `0 ≤ valor ≤ MemTotal/1024` y el valor cae dentro de **alguna** de las ventanas medidas alrededor de la llamada — la del `MemAvailable` del host **o** la del cgroup que limita al proceso. Un test que fijara sólo la ventana del host quedaba **rojo dentro de un contenedor con `--memory`**, que es justo donde el módulo existe para servir (**BUG-16**) |
| el core de RAM (`availableRAMMB`) | **sí**, las cinco rutas son parámetros | es el core testeable del cgroup (`detect_cgroup_test.go`) |
| `procSelfCgroupPath`, `cgroupRoot`, `meminfoPath` | **sí**, son *seams* | apuntan el módulo a un árbol de cgroup falso (`detect_cgroup_tree_test.go`): es lo que permite fijar el comportamiento del BUG-10 sin depender de la máquina |

## Archivos

Una fila por archivo `.go` de producción, con las líneas medidas.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `detect.go` | 538 | Detecta las GPUs de sysfs y su execution provider, y mide la RAM disponible del host y del cgroup que limita al proceso | `GPU`, `UnknownRAMMB`, `Detect`, `DetectWithError`, `Best`, `AvailableRAMMB` | — |

### Bloques de `detect.go`

| Bloque | Qué resuelve |
|---|---|
| `GPU` y `Provider` | El modelo de una tarjeta y el mapeo vendor → execution provider. |
| `Dedicated` | Si la tarjeta es discreta, por hardware y no por vendor, con el vendor como fallback. |
| `detectInWithError` / `detectIn` | El core de la detección: lee sysfs, filtra y ordena. `detectIn` es el entry point viejo que traga el error. |
| `gpuName` / `nvidiaModel` / `ueventField` | El nombre de la tarjeta: la mejor fuente disponible, y nada inventado si no hay ninguna. |
| `discreteFromVRAM` | La VRAM que publica el driver, y si ese dato es evidencia o un "no sé". |
| `vendorOf` / `driverOf` / `readTrim` | Los tres lectores de sysfs. |
| `processCgroupDirs` / `cgroupAncestors` | El cgroup del proceso y su cadena de ancestros. |
| `cgroupLimitFile` / `cgroupHierarchyFiles` / `cgroupFiles` | Las cuatro rutas que describen el límite que gobierna el proceso, y el uso del mismo nivel. |
| `availableRAMMB` / `memAvailableMB` / `cgroupFreeMB` | El cálculo: el menor entre el host y el cgroup. |
| `reclaimableBytes` | La page cache reclamable del cgroup, con el tmpfs descontado. |
| `readLimit` / `readBytes` | La lectura de un valor de cgroup, rechazando los "sin límite". |

### Archivos de prueba

No son filas de código de producción, pero son parte del paquete:

| Archivo | Líneas | Qué prueba |
|---|---|---|
| `detect_cgroup_test.go` | 121 | El límite de cgroup contra el del host, y los bordes (cgroup v1, negativo, ilegible) |
| `detect_cgroup_tree_test.go` | 210 | La cadena de ancestros, el mínimo de la cadena y la resolución del cgroup del proceso |
| `detect_gpu_test.go` | 428 | El mapeo de vendor, el nombre de la tarjeta, la VRAM y el orden del resultado |
| `detect_ram_fakeproc_test.go` | 160 | La lectura de la RAM contra un `/proc` falso |
| `detect_ram_test.go` | 358 | El contrato del número: `-1`, `0` y los invariantes de estabilidad |
| `detect_regresion_test.go` | 231 | Los regresiones cerrados: cgroup agotado, jerarquía más estricta, page cache y shmem |
| `detect_test.go` | 62 | El caso sin GPU y la selección de la mejor tarjeta |

El helper de ventanas de RAM de la suite (`ramWindow`) implementa `String` para poder compararse
con la lectura de la máquina en cada aserción.

## Decisiones

### El módulo mide; el service decide

- **Por qué:** el umbral (cuánta RAM hace falta) es política del servicio, y la medición es un
  hecho de la máquina. Separarlos permite que el mensaje de error lo produzca quien sabe por qué
  falló.
- **Alternativa descartada:** que el módulo exponga una función de guard con el umbral adentro. Ataría
  el catálogo y al service a este paquete.
- **Costo:** el contrato del `-1` tiene que estar escrito y respetado por los dos lados; si el
  service lo interpreta mal, el guard deja pasar la carga justo cuando no debe.

### `0` y `-1` son dos hechos distintos

- **Por qué:** `0` significa "no queda nada" (bloquear) y `-1` significa "no pude medir" (no
  bloquear). Con un solo valor, el guard resolvía la ambigüedad siempre en la dirección que dejaba
  pasar la carga.
- **Alternativa descartada:** devolver `(int, error)`. El valor se consume en un guard, no en un
  flujo de error.
- **Costo:** un centinela exportado (`UnknownRAMMB`) que hay que conocer.

### La VRAM manda sobre el vendor

- **Por qué:** las APU de AMD son integradas y el vendor las contaba como discretas, lo que
  mandaba la carga a un EP que no existe.
- **Alternativa descartada:** decidir por vendor, que es lo que hacía antes.
- **Costo:** hay que leer `mem_info_vram`, que no todos los drivers publican. Cuando no hay dato,
  el vendor queda como fallback.

### Las rutas de lectura son variables

- **Por qué:** sin eso, el módulo sólo se puede probar en la máquina donde corre, y la mitad de
  sus reglas (cgroup, jerarquía de ancestros, page cache) no se podrían fijar.
- **Alternativa descartada:** interfaces o inyección por parámetro en las funciones públicas. La
  costura por variables es más chica y no ensucia la API.
- **Costo:** son variables de paquete, mutables desde los tests; cualquier código que las cambie
  en producción rompería el módulo.

### El cgroup del proceso, no el de la raíz

- **Por qué:** en un host con systemd la raíz no tiene archivo de límite y el límite de la unidad
  quedaba sin leer. Adentro de un contenedor, el cgroup del proceso es el que manda.
- **Alternativa descartada:** leer sólo la raíz, que era el comportamiento anterior.
- **Costo:** hay que resolver `/proc/self/cgroup` y recorrer la cadena de ancestros.

### El snapshot no reserva

- **Por qué:** el módulo no puede decidir el orden de las cargas: los locks viven en
  `internal/service`. Dos cargas concurrentes se aprueban contra la misma cifra.
- **Alternativa descartada:** un lock de admisión global acá. No es el lugar: el módulo no sabe
  quién está por cargar.
- **Costo:** dos modelos pesados pedidos a la vez pueden pasar los dos el guard (**BUG-15**).

### La GPU se elige por hardware y el EP por vendor

- **Por qué:** son dos preguntas distintas. *¿Es una tarjeta discreta?* la responde la VRAM que
  publica el driver; *¿qué EP le corresponde?* la responde el vendor. Mezclarlas daba discrete
  cards con el EP equivocado.
- **Alternativa descartada:** un único campo "tipo" que decidiera ambas cosas.
- **Costo:** dos funciones y dos fuentes de verdad.

## Documentos relacionados

- `bugs.md` — los defectos verificados de este módulo y su estado final.
- `tests.md` — qué cubre cada test y qué falta.
