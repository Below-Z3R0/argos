# Bugs y refactors — `internal/resources`

Encontrados leyendo el código y verificados en ejecución en esta máquina
(CachyOS, kernel 7.3.3-1-cachyos, Go 1.27.3). Cada uno dice **por qué importa**:
un bug sin impacto explicado no es un bug.

Fecha de verificación: 2026-11-18.

Este módulo **mide**, no decide. El guard de RAM vive en `internal/service`
(`engine.go:797-810`); el mensaje `"RAM insuficiente"` lo produce
`engine.go:806`. Aquí van los bugs del módulo que **mide** y los que hacen
que la medición sirva de poco.

---

## BUG-01 — El módulo mide y el service decide: el error "RAM insuficiente" no sale de aquí

**Severidad:** MEDIUM
**Archivo:** `internal/resources/detect.go:105-124` (la medición),
`internal/service/engine.go:797-810` (la decisión)

El mensaje que el usuario ve **no lo produce este módulo**. Este módulo
devuelve un entero; `internal/service` lo compara con `RAMMB + 256` y arma el
error:

```go
// internal/service/engine.go:805-807
if available > 0 && m.Specs.RAMMB+ramHeadroomMB > available {
    return fmt.Errorf("RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB",
        m.ID, m.Specs.RAMMB, ramHeadroomMB, available)
}
```

El umbral, el margen y el texto están en otro paquete. Este módulo no sabe
que existe un margen de 256 MB, no sabe cuántos MB pide cada modelo y no
tiene ninguna forma de influir en la decisión.

**Por qué importa:** el síntoma aparece en el lugar equivocado y eso
desvía la investigación. El caso concreto: `internal/mcp/tools/tools.go:41-53`
**descarta el error del daemon** y cae al CLI local:

```go
if d.Daemon != nil {
    raw, err := d.Daemon.Search(ctx, ...)
    if err == nil {
        ...
        return text(string(raw)), nil, nil
    }
}   // <- err se pierde acá
args := []string{"search", in.Query, "--json", "--local"]
```

El CLI local carga **otra copia** del modelo en el mismo proceso. Si el
error real del daemon era "la colección no existe", el CLI lo reinterpreta
como un problema de memoria y responde `"RAM insuficiente"`. El mensaje que
ve el usuario **no describe la causa**: es la segunda consecuencia de un
problema que no era de RAM. (Es el BUG-7 de `internal/mcp`.)

El arreglo no es de este módulo: es que `mcp` deje de tragarse el error del
daemon. Pero la raíz es compartida — **el guard de RAM está partido en dos
paquetes** y solo uno de los dos sabe por qué falló.

---

## BUG-02 — El guard lee la RAM del host, no la del contenedor

**Estado:** ✅ **arreglado** — `AvailableRAMMB` lee el límite de cgroup (v2 `memory.max`/`memory.current`, v1 `limit_in_bytes`/`usage_in_bytes`) y lo usa cuando es menor que `MemAvailable` del host. En un contenedor, el host ya no puede aprobar una carga que el kernel va a matar. 5 tests con archivos falsos en `detect_cgroup_test.go`.
**Severidad:** HIGH
**Archivo:** `internal/resources/detect.go:107-124`

```go
data, err := os.ReadFile("/proc/meminfo")
```

`/proc/meminfo` es la vista del **host**, no la del cgroup. Dentro de un
contenedor con `--memory 2g`, `MemAvailable` sigue reportando los 7,8 GB del
host: el guard aprueba una carga de 1,6 GB que después mata el OOM killer
del cgroup. El error que ve el usuario no es "RAM insuficiente" sino un OOM
kill sin mensaje, o un `exit status 137`.

**Verificado** que el repositorio no lee ningún límite de cgroup:

```
$ grep -rn "memory.max\|memory.limit_in_bytes\|memory.current\|cgroup" --include="*.go" .
(sin resultados)
```

Cero conocimiento de `memory.max` (cgroup v2), `memory.limit_in_bytes` (v1)
ni `memory.current`. El módulo no tiene ni una referencia a cgroups.

**Por qué importa:** es el punto ciego más grave del módulo. Argos se
despliega en Docker (`compose.yaml` está en el repo). Si alguien pone
`--memory 2g` esperando que el guard proteja al proceso, **no lo hace**: el
guard lee 7,8 GB, dice que hay memoria de sobra y el OOM killer hace el
trabajo. Peor: el guard da una falsa confianza, porque *parece* que hay un
control que no existe.

El arreglo es leer el límite de cgroup y tomar el **mínimo** entre lo que
queda del host y lo que queda del cgroup:

```go
func availableMB() int {
    host := memAvailableFromProc()      // lo que ya hace este módulo
    cg := cgroupLimitMB()               // memory.max / memory.limit_in_bytes
    if cg > 0 && cg < host { return cg }
    return host
}
```

---

## BUG-03 — `MemAvailable` no ve el swap ni el RSS de nadie

**Severidad:** MEDIUM
**Archivo:** `internal/resources/detect.go:107-124`

`MemAvailable` es una **estimación** del host: memoria libre + caché
reclamable. Dos cosas que no son "memoria disponible":

1. **La caché cuenta como disponible**, pero bajo presión hay que
   reclamarla. La cifra **sobrestima** lo que una asignación nueva puede
   obtener sin swap.
2. **El swap no se mira.** `SwapTotal` y `SwapFree` están en el mismo archivo
   y el módulo los ignora — verificado: `grep -c Swap internal/resources/detect.go`
   da **0**. En esta máquina hay 7,8 GB de swap con 5,4 GB libres, y el
   guard no lo sabe.

**Verificado** en esta máquina el efecto de la caché reclamable: un mmap de
1 GiB de un archivo, ensuciado página por página, baja `MemAvailable` en
**59 MB**, mientras que 1 GiB de memoria anónima lo baja en **912 MB**. La
diferencia es la caché de página: el kernel la puede tirar, así que no la
descuenta de `MemAvailable`.

```
anonymous 1GiB:   MemAvailable dropped 912 MB
file-backed 1GiB: MemAvailable dropped  59 MB
```

**Por qué importa:** el guard de `internal/service` compara `MemAvailable`
contra `RAMMB + 256`. `MemAvailable` es una **estimación** del kernel
(libre + caché reclamable − reservas); no dice si el swap puede absorber
una asignación nueva. El módulo agrega una segunda omisión: tampoco mira
`SwapFree`, así que **no tiene el dato** para decir "el swap está lleno" ni
para reportar el peor caso. Con el swap lleno y la memoria justa, la cifra
optimista aprueba una carga que el sistema va a tener que ir a swap a
buscar — o que va a morir en el OOM killer.

Lo que **sí** está verificado es que el módulo reporta el número tal cual
sale, sin ajuste por swap. Que el sistema sufra luego la presión de swap es
la consecuencia esperable de medir una sola variable de un sistema de
memoria que tiene tres.

---

## BUG-04 — `pause_at_pct` se parsea, se valida y nadie lo lee

**Severidad:** MEDIUM
**Archivo:** `internal/config/config.go:109` (declaración),
`internal/config/config.go:141` (default 90),
`internal/config/config.go:255` (validación 0-100)

```go
PauseAtPct int `yaml:"pause_at_pct"`
```

El campo existe en el struct, tiene default (`90`), se valida al cargar la
config (`config.go:255-257` devuelve error si está fuera de 0-100) y **no lo
lee nadie**. Verificado sobre todo el repo:

```
$ grep -rn "pause_at_pct\|PauseAtPct" --include="*.go" --include="*.yaml" . | grep -v _test.go
./internal/config/config.go:109:	PauseAtPct int     `yaml:"pause_at_pct"`
./internal/config/config.go:141:		Resources: Resources{..., PauseAtPct: 90},
./internal/config/config.go:255:	if c.Resources.PauseAtPct < 0 || c.Resources.PauseAtPct > 100 {
./internal/config/config.go:256:		return fmt.Errorf("resources.pause_at_pct must be 0-100, got %d", ...)
```

Las cuatro apariciones están **dentro de `config`**. Cero consumidores. Es el
BUG-4 de `config`, ya identificado desde ese módulo.

**¿Debería usarla este módulo?** Sí, y es el lugar natural:

- el `docs/plan.md:232-239` la describe como parte de un guardián de RSS
  que "lee `VmRSS` cada 500 ms y, al pasar `pause_at_pct`, frena la admisión
  de archivos. Si hay límite de cgroup, el porcentaje se calcula sobre ese
  límite";
- este módulo **ya sabe leer `/proc/meminfo`** y es el que debería saber
  leer `memory.max` / `memory.current` (BUG-02);
- el guardián necesita el RSS del proceso, que sale de `/proc/self/statm` o
  `/proc/self/status` — el mismo tipo de lectura que este módulo ya hace.

**Por qué importa hoy:** el usuario que pone `pause_at_pct: 50` en su config
está configurando algo que no hace nada, y **no hay ningún aviso**. La
validación le dice "tu valor es correcto", lo que confirma la ilusión de que
está activo. Un campo de config que se valida pero no se consume es peor que
un campo inexistente: el primero promete un control de memoria que no existe.

**Arreglo:** o `internal/resources` implementa el guardián de RSS con este
valor, o `config` deja de declararlo. La segunda opción es más honesta y
más barata.

---

## BUG-05 — `Dedicated()` decide por vendor, no por hardware

**Severidad:** LOW
**Archivo:** `internal/resources/detect.go:39`

```go
func (g GPU) Dedicated() bool { return g.Vendor == "nvidia" || g.Vendor == "amd" }
```

Una APU de AMD (`vendor=0x1002`) que está integrada en la CPU cuenta como
"dedicada". `Best()` prefiere la dedicada, así que en una máquina con APU de
AMD + iGPU, `Best` devuelve la APU y el EP elegido es `ROCM` sobre hardware
integrado.

**Por qué importa:** es menor, pero el nombre `Dedicated` promete una
clasificación de hardware y entrega una de vendor. El discriminator correcto
está en `/sys/class/drm/cardN/device/`: la propia ruta de la GPU, que en una
dGPU cuelga de un bus PCI (`/sys/bus/pci/devices/...`) y en una integrada no,
o el atributo `boot_vga`, o comparar `mem_info_vram` (que solo las dGPU
discrete exponen).

**Arreglo:** leer `cardN/device/mem_info_vram` (las dGPU NVIDIA/AMD lo
exponen con el tamaño de VRAM; las integradas, no) o chequear el bus PCI.

---

## BUG-06 — El guard no tiene override: no hay forma de forzar la carga

**Severidad:** MEDIUM
**Archivo:** `internal/resources/detect.go:105-124` (la fuente),
`internal/service/engine.go:797-810` (el guard)

```go
if available > 0 && m.Specs.RAMMB+ramHeadroomMB > available {
    return fmt.Errorf("RAM insuficiente para %s: necesita %d MB + %d MB de margen y hay %d MB", ...)
}
```

No hay flag, ni variable de entorno, ni parámetro para decir "cargá igual".
Verificado sobre todo el repo: no existe ningún `ARGOS_FORCE*`, ni
`--force-ram`, ni equivalente. El único `--force` que existe
(`cmd/argosctl/main.go:600`) es del borrado de modelos, nada que ver.

**Por qué importa:** el mensaje "RAM insuficiente" es un **error sin
remediación**. El usuario ve que su máquina de 8 GB no puede cargar un modelo
de 1,6 GB y no tiene ninguna salida: no puede bajar el `ram_mb` del catálogo
sin editar un archivo del repo, no puede cambiar la variable de entorno que
no existe, y el daemon sigue reintentando y fallando igual.

Es el caso de uso más común de este módulo y está sin resolver. Y como el
guard se evalúa **solo en cache miss** (`engine.go:667-670` y
`engine.go:742-745` devuelven la sesión cacheada antes de llegar a
`checkRAM`), un modelo ya cargado nunca se descarga por falta de RAM: el
error aparece en el `load` siguiente, no en el que lo dispara. Es decir:
**el error aparece tarde y sin forma de saltárselo**.

**Arreglo:** `ARGOS_SKIP_RAM_CHECK=1` (o un flag de `argosd`), documentado
como "cargar aunque el guard diga que no". Con eso, el diagnóstico de un
"RAM insuficiente" espurio deja de ser un callejón sin salida.

---

## BUG-07 — El margen `RAMMB + 256` está hardcodeado en otro módulo y no escala

**Severidad:** LOW
**Archivo:** `internal/service/engine.go:34`,
`internal/service/engine.go:805`

```go
const ramHeadroomMB = 256
...
if available > 0 && m.Specs.RAMMB+ramHeadroomMB > available {
```

El margen vive en `internal/service`, no en el módulo que mide la memoria.
El módulo que **entrega el número** no sabe nada del margen que se le va a
aplicar.

**Por qué importa:** 256 MB funciona para el embedder (pide 1600 MB y
consume ~1,66 GB reales: el margen cubre el desvío catálogo→real) pero es
una constante, no una regla. No hay:

- **margen proporcional** al tamaño del modelo (un modelo de 8 GB con 256 MB
  de margen es el mismo error que uno de 1600 MB);
- **margen por número de modelos**: cargar embedder + reranker a la vez son
  2400 MB de catálogo, y el margen es 256 MB **por carga**, no 256 MB en
  total;
- **reserva para Qdrant**, que también vive en la misma máquina, ni para la
  caché de páginas, ni para una segunda copia del modelo.

El plan (`docs/plan.md:237-239`) ya dice que `GOMEMLIMIT` no cubre la
memoria nativa de ONNX y que el guardián debería mirar `VmRSS`. Nada de eso
está implementado.

**Arreglo:** que el margen viva junto al catálogo (`ram_mb` es del
catálogo; el margen debería ser del catálogo también), y que sea
proporcional: `RAMMB * 1.15` o `RAMMB + max(256, RAMMB/8)`.

---

## BUG-08 — `AvailableRAMMB` devuelve 0 = "desconocido", y el guard lo interpreta como "no bloquear"

**Severidad:** LOW (contractual, pero es la fuente de un modo de falla silencioso)
**Archivo:** `internal/resources/detect.go:105-106`,
`internal/service/engine.go:805`

```go
// AvailableRAMMB returns MemAvailable in megabytes. It returns 0 when the
// platform does not expose it, which callers treat as "unknown, do not block".
```

El 0 es ambiguo a propósito: "desconocido" y "no hay memoria" son el mismo
número. El caller lo desambigua con `available > 0 &&`, o sea **el 0 no
bloquea nunca**.

Verificado que los tres caminos de error existen y devuelven 0:

| Situación | Resultado | Cubierto por |
|---|---|---|
| `/proc/meminfo` no existe (contenedor mínimo sin `/proc`) | `0` | `TestAvailableRAMMBInFakeProc` caso `missing` |
| `MemAvailable` ausente (kernel < 3.14) | `0` | `TestAvailableRAMMBInFakeProc` caso `nofield` |
| `MemAvailable` no numérico | `0` | `TestAvailableRAMMBInFakeProc` caso `badvalue` |

**Por qué importa:** el modo de falla es **fail-open**. Si la lectura falla,
el guard se desactiva en silencio y Argos carga el modelo que fuera. Un
guard que falla abierto es peor que no tener guard, porque da la impresión
de que hay uno.

No es teórico: un contenedor sin `/proc` montado, o un runtime de
contenedor minimalista, da 0 y el control desaparece. La prueba de que el
camino es real está en `detect_ram_fakeproc_test.go`, que monta un tmpfs
vacío sobre `/proc` y reproduce el caso exacto.

**Arreglo:** que la función devuelva `(int, error)` o un valor centinela
distinto (`-1`) para "desconocido", y que el caller decida qué hacer: hoy
"no bloquear" es una decisión de política escondida en una comparación
numérica.

---

## BUG-09 — `Detect()` no distingue "no hay GPU" de "no puedo mirar"

**Severidad:** LOW
**Archivo:** `internal/resources/detect.go:42-48`

```go
func Detect() []GPU { return detectIn("/sys/class/drm") }

func detectIn(root string) []GPU {
    entries, err := os.ReadDir(root)
    if err != nil {
        return nil
    }
```

Cualquier error de lectura — permisos, `/sys` no montado, macOS — se
convierte en `nil`, que el caller lee como "no hay GPU". No hay forma de
distinguir "esta máquina no tiene GPU" de "no pude mirar".

**Por qué importa:** `cmd/argosctl resources` imprime
`gpu · ninguna detectada (CPU)`. En una máquina donde `/sys/class/drm` no
existe (contenedor, VM rara), el mensaje afirma una hardware que el comando
nunca verificó. Y el módulo **no es multi-plataforma**: en macOS o Windows
`Detect()` devuelve `nil` en silencio, y `AvailableRAMMB()` devuelve 0 (que
el service interpreta como "no bloquear"). Un binario de Argos en macOS
arranca, dice "no hay GPU", y funciona en CPU sin que nadie diga nada.

**Arreglo:** que `Detect()` devuelva `([]GPU, error)`, o al menos exponer
una función `DetectWithError()`. El cambio ripple es chico (tres callers:
`internal/embed`, `internal/rerank`, `cmd/argosctl`).

---

## Refactors (no son bugs)

### R-1 — `AvailableRAMMB` no es inyectable: la lectura es una ruta fija

`detectIn(root)` es inyectable (recibe el root), pero `AvailableRAMMB()`
**no**: lee `/proc/meminfo` hardcodeado (`detect.go:108`). Eso obliga a que
los tests del camino feliz dependan de la máquina real y los del camino de
error sean intesteables sin truquitos.

Truco usado en este repo: `detect_ram_fakeproc_test.go` corre el binario de
test **dentro de un user namespace** con un tmpfs vacío montado sobre
`/proc`, y ahí crea y borra `/proc/meminfo` a voluntad. Cubre los tres
caminos de error sin tocar producción. Es ingenioso pero frágil: depende
de `unshare` y de que los user namespaces sin privilegios estén
habilitados. Donde no estén, el test **skipea** y la cobertura baja a 94,7 %.

El arreglo de fondo es una variable de paquete, no un truco:

```go
var meminfoPath = "/proc/meminfo"   // los tests lo sobreescriben
```

Con eso, los tres casos de error se testearían en el propio proceso, sin
namespaces, y el test del camino feliz dejaría de depender de la máquina.

### R-2 — `readTrim` se usa para leer un archivo entero y descartar el error

`readTrim` (`detect.go:97-103`) devuelve `""` cuando el archivo no existe.
Eso está bien para `product_name` (opcional) y para `uevent` (opcional en
algunos drivers), pero **no** para `vendor`: un `vendor` ilegible produce
`vendorOf("")` → `"unknown"` → la tarjeta se **descarta silenciosamente**
(`detect.go:61-63`). Una GPU con permisos raros es indistinguible de una GPU
que Argos no sabe usar. El mismo patrón pasa con `uevent`: un driver que no
expone `uevent` da `Driver: ""` sin señal.

### R-3 — La carpeta mezcla dos dominios sin relación

`internal/resources` tiene GPU (vendor, EP, discrete/integrated) y RAM
(memoria del host). No comparten ni un tipo, ni una lectura, ni un caller.
El nombre "resources" no dice qué hay adentro: un `internal/hardware` con
`gpu.go` y `memory.go` sería más honesto, y `internal/gpu` separado de
`internal/memory` todavía más.

Hoy conviven porque son 138 líneas. Cuando `pause_at_pct` (BUG-04) y el
límite de cgroup (BUG-02) se implementen, la parte de RAM crece y la
separación se vuelve natural.

### R-4 — El módulo tiene dos mitades con niveles de calidad distintos

La mitad de GPU está bien: `detectIn` es inyectable y testeable al 100 %,
las funciones puras están separadas y son fáciles de verificar. La mitad de
RAM no: la lectura es una ruta fija, el 0 es ambiguo y el consumidor tiene
que adivinar la política. La mitad de GPU es la que otras secciones del
README pueden citar como modelo.
