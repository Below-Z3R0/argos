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

# Tanda HIGH — 2026-11-24 (`mod/resources-bug10`)

| Entrada | Severidad | Estado | Commit | Qué quedó |
|---|---|---|---|---|
| BUG-10 | HIGH | ✅ arreglado | `279be72` | El guard de RAM lee el cgroup **del proceso** (`/proc/self/cgroup`) y el **mínimo** del límite en la cadena de ancestros, no la raíz de la jerarquía |

**RED real**: los tres tests del árbol falso fallaban con el código viejo
(`7812 MB`, la cifra del host) y pasan con el nuevo (`128`, `372` y `50 MB`).

**Verificado con systemd de verdad**: fuera del scope el número es
`4187 MB`; dentro de `systemd-run --user -p MemoryMax=256M --scope` baja a
`232 MB`.

---

# Tanda MED/LOW — 2026-11-24 (`mod/resources-med2`)

Las 13 entradas MED/LOW abiertas de este módulo quedaron con estado final. Ninguna quedó
sin estado: cada una tiene commit, motivo o propuesta, y **qué se pierde** si no se hace.

| Entrada | Severidad | Estado | Commit | Qué quedó |
|---|---|---|---|---|
| BUG-16 | HIGH | ✅ arreglado | `f23b1e5` | Las aserciones miden las **dos** ramas (host y cgroup); la suite queda verde dentro de un contenedor con `--memory` |
| BUG-12 | MEDIUM | ✅ arreglado | `3c7e7fe` | Las dos jerarquías de cgroup se leen y gana la **más estricta** |
| BUG-14 | MEDIUM | ✅ arreglado | `64482c8` | La cache reclamable del cgroup se cuenta como **disponible**, igual que en la rama del host |
| BUG-05 | LOW | ✅ arreglado | `624f219` | `Dedicated()` sigue el **hardware** (`mem_info_vram`), no el vendor |
| BUG-09 | LOW | ✅ arreglado | `0e1d51e` | `DetectWithError()` separa "no hay GPU" de "no pude mirar"; `Detect()` no cambia |
| BUG-17 | LOW | ✅ arreglado | `fc405b4` | El nombre sale de la mejor fuente: `product_name`, el `Model:` de NVIDIA, o el `PCI_ID` |
| BUG-01 | MEDIUM | ✅ ACEPTADO | `45df477` | El reparto "mide acá, decide el service" es intencional; el síntoma real es de `internal/mcp` |
| BUG-03 | MEDIUM | 📌 PROPUESTA | `42a98af` | Medir el swap como dato aparte (`SwapFreeMB`, `SwapLimitMB`); la política la decide el service |
| BUG-04 | MEDIUM | 📌 PROPUESTA | `3c2bacc` | El guardián de RSS en este módulo, o `config` borra el campo hasta que exista |
| BUG-06 | MEDIUM | 📌 PROPUESTA | `a59564d` | `ARGOS_SKIP_RAM_CHECK=1` en `internal/service`, con aviso en el log |
| BUG-15 | MEDIUM | 📌 PROPUESTA | `ad7aff2` | Un lock de admisión global en el service, o una reserva que exponga el módulo |
| BUG-18 | MEDIUM | 📌 PROPUESTA | `d65edc5` | Que los consumidores dejen de pasar `device_id` a ORT |
| BUG-07 | LOW | 📌 PROPUESTA | `1ea5e8e` | El margen vive con el catálogo y es proporcional: `RAMMB + max(256, RAMMB/8)` |

**Verificación del cierre.** Cada entrada ARREGLADA tiene **RED real**: el test falla con el
código viejo y pasa con el nuevo.

| Entrada | RED (código viejo) | GREEN (código nuevo) |
|---|---|---|
| BUG-16 | `docker run --memory=256m` → 3 tests FAIL (`outside the window`, `below MemFree`) | los 8 tests PASS en el mismo contenedor |
| BUG-12 | `availableRAMMB = 3012 MB, want 512` | `ok` |
| BUG-14 | `availableRAMMB = 466 MB, want 1143` | `ok` |
| BUG-05 | `card0 (APU de AMD, 0 bytes de VRAM) = dedicada` | `ok` |
| BUG-17 | `Name = "", want "NVIDIA GeForce RTX 3060"` | `ok` |
| BUG-09 | el error se perdía: `detectIn` devolvía `nil` | `ok` (y `Detect()` no cambió) |

Las entradas PROPUESTA y ACEPTADA **no** se arreglaron a la fuerza: cada una dice qué paquete
o contrato hace falta y qué se pierde mientras tanto. La regla del encargo —"no toques
`internal/service` salvo que el encargo lo pida"— es la razón de fondo de seis de las siete.

---

---

## BUG-01 — El módulo mide y el service decide: el error "RAM insuficiente" no sale de aquí

**Estado:** ✅ **ACEPTADO** — el reparto "este módulo mide, `internal/service` decide" es intencional y está documentado en el README. El síntoma real (el daemon de `internal/mcp` descarta su error) es de otro paquete.

**Commit:** `45df477`

**Severidad:** MEDIUM
**Archivo:** `internal/resources/detect.go:105-124` (la medición),
`internal/service/engine.go:797-810` (la decisión)

El mensaje que el usuario ve **no lo produce este módulo**. Este módulo
devuelve un entero; `internal/service` lo compara con `RAMMB + 256` y arma el
error:

```go
// internal/service/engine.go:838-840
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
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

**Motivo técnico (por qué no se arregla acá):** el módulo **mide y describe**,
no decide: está escrito en el README y es una decisión de diseño, no un
defecto. El número que entrega (`AvailableRAMMB`) es el dato que el service
compara contra `RAMMB + 256`. Mover el umbral o el texto del error acá
invertaría el sentido del módulo y le haría saber cuántos MB pide cada modelo,
cosa que este paquete no tiene por qué saber.

El **síntoma real** —el daemon de `internal/mcp` que descarta su error y deja
que el CLI local reinterprete "la colección no existe" como "RAM
insuficiente"— es el BUG-7 de `internal/mcp`, y este encargo no toca otros
paquetes.

**Qué se pierde:** el mensaje "RAM insuficiente" no dice de dónde salió el
número (del host o del cgroup), así que el usuario no puede distinguir si su
problema es la máquina o el contenedor. Y el error que ve no describe la causa
real cuando la causa está del lado del daemon.

**Opción para otro paquete (no aplicada acá):** que `internal/resources` exponga
el dato con su procedencia — `AvailableRAM()` con
`{MB int, Fuente string, LimiteMB int, UsadoMB int}` — para que el service
pueda decir "hay 251 MB libres según el cgroup (límite 256 MB)". Es un cambio
de contrato del módulo y un ripple en `internal/service`: material para otro
encargo.

---

## BUG-02 — El guard lee la RAM del host, no la del contenedor

**Estado:** ✅ **arreglado** — `AvailableRAMMB` lee el límite de cgroup (v2 `memory.max`/`memory.current`, v1 `limit_in_bytes`/`usage_in_bytes`) y lo usa cuando es menor que `MemAvailable` del host. 5 tests con archivos falsos en `detect_cgroup_test.go`. La parte que quedaba —leer las rutas de la **raíz** de la jerarquía en vez de las del cgroup del proceso— la cerró **BUG-10** (`279be72`). Además el `0` de "cgroup agotado" se confundía con el `0` de "desconocido" (**BUG-11**, ya
arreglado: el centinela de "no pude medir" pasó a ser `-1`).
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

**Estado:** 📌 **PROPUESTA** — la mitad "RSS de nadie" no es exacta (el `MemAvailable` del host ya descuenta la memoria que otros procesos tienen tomada) y la mitad del swap necesita una decisión de política que no es de este módulo.

**Commit:** `42a98af`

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

**Precisión (la mitad de la entrada es inexacta):** `MemAvailable` es memoria
**libre + caché reclamable − reservas**. La memoria que otros procesos tienen
asignada **no** está en esa cifra: ya se descuenta. Verificado en esta máquina:
un mmap de 1 GiB anónimo baja `MemAvailable` en **912 MB**, mientras 1 GiB de
memoria *file-backed* lo baja en **59 MB** — la diferencia es la caché
reclamable, no el RSS. O sea: el módulo **sí** ve el RSS de los demás, de
forma indirecta pero correcta. Lo que el módulo no ve es el **swap**, que es
la mitad real de esta entrada.

**Propuesta (escrita):** que el módulo mida el swap como **dato aparte** y que
la decisión la tome el service:

- `internal/resources` expone `SwapFreeMB()` (de `SwapFree` en `/proc/meminfo`)
  y `SwapLimitMB()` (de `memory.swap.max` del cgroup v2 — el techo de swap del
  contenedor, que hoy no se mira).
- `AvailableRAMMB()` **no cambia de significado**: sigue siendo RAM, no
  RAM + swap. Sumar el swap al número sería cambiar el contrato de un valor
  que el service ya compara contra `RAMMB + 256`.
- `internal/service` decide si el swap cuenta como memoria disponible para el
  guard, con la política explícita (hoy: no cuenta).

**Qué se pierde si no se hace:** con el swap lleno y la RAM justa, la cifra
optimista aprueba una carga que va a swapear — que es lento, y si el swap es
insuficiente termina en OOM igual. El módulo tampoco puede decir "el swap está
lleno", así que el guard no tiene con qué trabajar.

---

## BUG-04 — `pause_at_pct` se parsea, se valida y nadie lo lee

**Estado:** 📌 **PROPUESTA** — el campo es de `internal/config` y su consumidor natural (el guardián de RSS) sería de otro paquete: cerrarlo acá exige tocar `config` y el camino de admisión.

**Commit:** `3c2bacc`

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

**Propuesta (escrita):** las dos opciones que ya proponía la entrada, con el
detalle de qué tocaría cada una:

1. **`internal/resources` implementa el guardián.** Dos funciones nuevas:
   `RSSMB()` (lee `VmRSS` de `/proc/self/status`) y
   `PauseThresholdMB(pct int)` (compara ese RSS contra el techo: el del cgroup
   si existe, si no `MemTotal`). El módulo ya lee `/proc/meminfo` y
   `memory.max`; leer `VmRSS` es el mismo tipo de lectura. Después
   `internal/config` y el camino de admisión la cablean.
2. **`internal/config` borra el campo** hasta que exista el guardián. Es más
   barato y más honesto: hoy la validación le dice al usuario "tu valor es
   correcto", y eso confirma la ilusión de que el control está activo.

**Qué se pierde si no se hace:** un `pause_at_pct: 50` en la config promete un
control de memoria que no existe, y la validación del rango confirma la
ilusión. Un campo de config que se valida pero no se consume es peor que un
campo inexistente: el primero promete un control de memoria que no está.

---

## BUG-05 — `Dedicated()` decide por vendor, no por hardware

**Estado:** ✅ **arreglado** — `Dedicated()` sigue el **hardware**: la tarjeta tiene VRAM propia y
propia si el driver publica un tamaño mayor que cero (`cardN/device/mem_info_vram`); una APU
integrada en la CPU publica 0. Cuando el driver no publica nada, **no hay evidencia** y la regla
del vendor queda como respaldo (una GPU que nadie escaneó se comporta como antes).

**Commit:** `624f219`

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

**Arreglo (aplicado):** `discreteFromVRAM` lee `mem_info_vram` y devuelve dos
cosas: si la tarjeta es discreta y **si hay evidencia**. La GPU guarda las
dos en campos privados, y `Dedicated()` usa la evidencia cuando existe y la
regla del vendor cuando no.

El discriminator se eligió `mem_info_vram` y no el bus PCI porque:
- `mem_info_vram` lo publica el driver (`amdgpu`, `nvidia`) con el tamaño
  exacto de la VRAM: **0** para una APU, un número grande para una dGPU;
- el bus PCI no distingue: una iGPU Intel **también** cuelga de un bus PCI
  (`0000:00:02.0`), así que "está en un bus PCI" no dice nada;
- `boot_vga` dice cuál es la de video por defecto, no si tiene VRAM propia.

**Tests:** `TestDedicatedFollowsTheHardwareNotTheVendor` (APU con 0 bytes de
VRAM = integrada; dGPU con 8 GB = dedicada; iGPU de Intel sin atributo = no
dedicada; y `Best()` elige la dGPU de verdad),
`TestDedicatedFallsBackToTheVendorWithoutEvidence` (una GPU construida a mano
se comporta como antes) y `TestDedicatedIgnoresAnUnparsableVRAM` (un
`mem_info_vram` ilegible es "no sé", no "integrada").

RED verificado: con el código viejo, `card0` (APU) salía como dedicada y
`Best()` devolvía el índice 0.

**Lo que se pierde:** las tarjetas Intel **Arc** (dGPU de Intel) siguen
siendo "integradas" para este módulo, porque `i915`/`xe` no publican
`mem_info_vram`. La regla del vendor tampoco las contaba como discretas, así
que el comportamiento no empeora, pero tampoco mejora. Cubrir Intel Arc
exige leer otro atributo (`/sys/class/drm/cardN/device/` en un bus PCIe
externo, o el `lspci`), que es material para otro encargo.

---

## BUG-06 — El guard no tiene override: no hay forma de forzar la carga

**Estado:** 📌 **PROPUESTA** — el guard se evalúa en `internal/service` (`engine.go:797-810`), así que el override tiene que estar donde el guard vive: este módulo solo entrega el número.

**Commit:** `a59564d`

**Severidad:** MEDIUM
**Archivo:** `internal/resources/detect.go:105-124` (la fuente),
`internal/service/engine.go:797-810` (el guard)

```go
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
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

**Propuesta (escrita):** `internal/service.checkRAM` lee
`ARGOS_SKIP_RAM_CHECK=1` antes de comparar: con la variable puesta, el guard
no bloquea **y deja un aviso en el log** ("carga forzada, se saltó el guard de
RAM"). El aviso importa: un override silencioso es un guard apagado, que es
justo el modo de falla que el BUG-08 documenta.

Alternativa de la misma forma: un flag `--skip-ram-check` de `argosctl` que
viaje por la config hasta el service.

**Qué se pierde si no se hace:** el "RAM insuficiente" es un error **sin
remediación**. El usuario ve que su máquina de 8 GB no puede cargar un modelo de
1,6 GB y no tiene ninguna salida: no puede bajar el `ram_mb` del catálogo sin
editar un archivo del repo, y el daemon sigue reintentando y fallando igual.
Es el caso de uso más común de este módulo y está sin resolver.

**Nota (no lo arregla):** el guard se evalúa **solo en cache miss**, así que un
modelo ya cargado nunca se descarga por falta de RAM — el error aparece en el
`load` siguiente, no en el que lo dispara. El override arregla el diagnóstico,
no el escurrimiento.

---

## BUG-07 — El margen `RAMMB + 256` está hardcodeado en otro módulo y no escala

**Estado:** 📌 **PROPUESTA** — el margen pertenece al catálogo, no a este módulo: el cambio es de contrato (`ram_mb` pasa a ser "necesario + margen") y de paquete (`internal/registry` + `internal/service`).

**Commit:** `1ea5e8e`

**Severidad:** LOW
**Archivo:** `internal/service/engine.go:34`,
`internal/service/engine.go:805`

```go
const ramHeadroomMB = 256
...
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {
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

**Propuesta (escrita):** que el margen viva junto al catálogo (`ram_mb` es del
catálogo; el margen debería ser del catálogo también) y que sea proporcional:
`RAMMB + max(256, RAMMB/8)`. Dos cambios concretos:

- `internal/registry/catalog.yaml`: el `ram_mb` de cada modelo pasa a ser
  "memoria necesaria" y el margen se calcula con la regla de arriba, o se
  declara como un segundo campo (`ram_headroom_mb`) si se quiere que sea
  explícito y auditable por modelo.
- `internal/service`: el `const ramHeadroomMB = 256` desaparece y el margen
  viene del catálogo.

Además, el margen debería ser **por proceso**, no por carga: hoy embedder
+ reranker son 2400 MB de catálogo contra 256 MB de margen total, y no
reserva nada para Qdrant, la caché de páginas ni una segunda copia del modelo.

**Qué se pierde si no se hace:** 256 MB funciona para el embedder (pide 1600 MB
y consume ~1,66 GB reales: el margen cubre el desvío catálogo→real) pero es
una constante, no una regla. Un modelo de 8 GB con 256 MB de margen es el
mismo error que uno de 1600 MB, y el margen no escala con el número de
modelos cargados a la vez.

---

## BUG-08 — `AvailableRAMMB` devuelve 0 = "desconocido", y el guard lo interpreta como "no bloquear"

**Estado:** ✅ **arreglado** — `AvailableRAMMB` devuelve `UnknownRAMMB` (**-1**) cuando no puede
medir, y el `0` queda reservado para "la memoria se agotó de verdad". El guard de
`internal/service` compara `available >= 0`: el `-1` no bloquea (política explícita), el `0` sí.
**Severidad:** LOW (contractual, pero es la fuente de un modo de falla silencioso)
**Archivo:** `internal/resources/detect.go:105-116` (el centinela y la lectura),
`internal/service/engine.go:828-845` (el consumidor)

```go
// UnknownRAMMB es el centinela de "no pude medir". No es 0: cero significa
// que la memoria se agotó, y confundir los dos casos desactiva el guard justo
// cuando tiene que bloquear.
const UnknownRAMMB = -1
```

El 0 era ambiguo: "desconocido" y "no hay memoria" eran el mismo número. El caller lo
desambiguaba con `available > 0 &&`, o sea **el 0 no bloqueaba nunca**.

Verificado que los cuatro caminos de error existen y devuelven `-1`:

| Situación | Resultado | Cubierto por |
|---|---|---|
| `/proc/meminfo` no existe (contenedor mínimo sin `/proc`) | `-1` (`UnknownRAMMB`) | `TestAvailableRAMMBInFakeProc` caso `missing` |
| `MemAvailable` ausente (kernel < 3.14) | `-1` (`UnknownRAMMB`) | `TestAvailableRAMMBInFakeProc` caso `nofield` |
| `MemAvailable` no numérico | `-1` (`UnknownRAMMB`) | `TestAvailableRAMMBInFakeProc` caso `badvalue` |
| `MemAvailableX:` (campo mal escrito) | `-1` (`UnknownRAMMB`) | `TestAvailableRAMMBInFakeProc` caso `wrongfield` |

**Por qué importa:** el modo de falla es **fail-open**. Si la lectura falla,
el guard se desactiva en silencio y Argos carga el modelo que fuera. Un
guard que falla abierto es peor que no tener guard, porque da la impresión
de que hay uno.

No es teórico: un contenedor sin `/proc` montado, o un runtime de
contenedor minimalista, da 0 y el control desaparece. La prueba de que el
camino es real está en `detect_ram_fakeproc_test.go`, que monta un tmpfs
vacío sobre `/proc` y reproduce el caso exacto.

**Arreglo (aplicado):** el centinela `UnknownRAMMB = -1` para "desconocido", y el guard
compara `available >= 0`: el `-1` no bloquea y el `0` sí. La política de "no bloquear" cuando
no hay dato sigue existiendo, pero ya no está escondida en una comparación numérica que
también confundía el `0` de "agotado".

**Lo que queda abierto:** el `-1` sigue siendo *fail-open* — si no se puede medir, la carga
pasa. Eso es una decisión, no un accidente: tratar un número inexistente como "hay memoria"
sería peor. Pero ahora los dos casos son **números distintos** y el consumidor los distingue.

---

## BUG-09 — `Detect()` no distingue "no hay GPU" de "no puedo mirar"

**Estado:** ✅ **arreglado** — `DetectWithError()` dice qué pasó: lista vacía **sin** error = "no hay
GPU"; error = "no pude mirar". `Detect()` sigue igual (devuelve `nil`, sin error) para no cambiar a
sus tres callers.

**Commit:** `0e1d51e`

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

**Arreglo (apreglado):** `DetectWithError() ([]GPU, error)` es el camino
nuevo, y `detectInWithError` es el core testeable. `Detect()` y `detectIn()`
**no cambian de comportamiento**: siguen devolviendo la lista vacía y
tragándose el error, así que los tres callers (`internal/embed`,
`internal/rerank`, `cmd/argosctl`) no se tocan.

La firma pública de `Detect()` **no se cambió** (el encargo lo prohíbe): se
**agregó** una función al lado. Cuando un caller quiera distinguir los dos
casos, adopta `DetectWithError()`.

**Tests:** `TestDetectWithErrorDistinguishesNoGPUFromCannotLook` (root
inexistente → error; root que no es un directorio → error; directorio vacío →
sin error y sin tarjetas; directorio con tarjetas → sin error) y
`TestDetectKeepsSwallowingTheError` (el camino viejo no cambió).

**Lo que se pierde:** nada del módulo. Los tres callers **siguen** sin poder
distinguir, porque no los toqué: `argosctl resources` sigue diciendo
"ninguna detectada (CPU)" en un contenedor sin `/sys`. ElRipple de tres
callers es material para otro encargo: es un cambio de API en `internal/embed`
y `internal/rerank`.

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

---

# Revisión 2026-11-19 — regresión con contexto cero

Pasada con la que se hizo este encargo: **sin saber qué se había tocado**. El
historial dice que lo último fue `4233140 fix(resources): el guard de RAM mira
el cgroup, no solo el host`. Todo lo de abajo se reprodujo contra el código
de hoy en esta máquina (CachyOS, kernel 7.3.3-1-cachyos, Go 1.27.3), en
contenedores reales de Docker y en un scope de systemd con `MemoryMax=`.

Cada hallazgo dice **cómo se verifica** con comandos que se pueden repetir.

---

## BUG-10 — HIGH — El cgroup se lee en la RAÍZ de la jerarquía, no en el del proceso: el arreglo no funciona fuera de Docker

**Estado:** ✅ **arreglado** — commit `279be72`. El módulo resuelve
`/proc/self/cgroup`, lee los archivos del cgroup **del proceso** y toma el
**mínimo** del límite a lo largo de la cadena de ancestros.
**Archivo:** `internal/resources/detect.go:110-116` (las cuatro rutas
hardcodeadas), `detect.go:155-171` (`cgroupMemoryMB`)

`AvailableRAMMB()` lee cuatro rutas fijas:

```go
return availableRAMMB(
    "/proc/meminfo",
    "/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/current",
    "/sys/fs/cgroup/memory/memory.limit_in_bytes", "/sys/fs/cgroup/memory/memory.usage_in_bytes",
)
```

Las cuatro son **raíces de la jerarquía**. El cgroup que gobierna a este
proceso está en la ruta que dice `/proc/self/cgroup`, y el módulo nunca lo
consulta.

**Verificado en esta máquina** (systemd + cgroup v2 unificado):

```
$ cat /proc/self/cgroup
0::/user.slice/user-1000.slice/user@1000.service/app.slice/hermes-gateway.service

$ ls /sys/fs/cgroup | grep '^memory\.'
memory.numa_stat  memory.pressure  memory.reclaim  memory.stat  memory.zswap.writeback
```

El cgroup **del proceso** sí tiene `memory.max`; la **raíz** no lo tiene. Los
archivos de límite "existen en cgroups no-root" (kernel doc,
`Documentation/admin-guide/cgroup-v2.rst`: *"A read-write single value file
which exists on non-root cgroups"*). Es decir: la ruta que el módulo lee
**no existe** en un host normal.

Consecuencia medida, con un scope de systemd de verdad:

```
$ systemd-run --user --wait -p MemoryMax=256M --unit=argos-cg6 --collect /bin/bash /tmp/probe2.sh
  /sys/fs/cgroup/user.slice/.../argos-cg6.service/memory.max = 268435456
  /sys/fs/cgroup/user.slice/.../argos-cg6.service/memory.current = 2293760
  /sys/fs/cgroup/memory.max = cat: /sys/fs/cgroup/memory.max: No such file or directory
  AvailableRAMMB() = 2930            <-- el valor del HOST, el límite de 256 MB ignorado
```

El mismo código **sí** funciona en Docker, y por eso el arreglo parece
correcto cuando se prueba en un contenedor:

```
$ docker run --rm --memory=256m alpine:3 sh -c 'cat /proc/self/cgroup; cat /sys/fs/cgroup/memory.max'
0::/
268435456
```

En Docker el cgroup del contenedor **es** la raíz del montaje (namespace de
cgroup), así que la ruta hardcodeada acierta por casualidad.

**Por qué importa:** el despliegue que el repo documenta
(`docs/systemd/argosd.service`) recibe **cero** protección. El usuario pone
`MemoryMax=2G` en la unit, el guard lee los 7,8 GB del host, aprueba la
carga de 1,6 GB y el OOM killer del cgroup la mata. El BUG-02 figura como
"✅ arreglado" en este mismo archivo, y para la mitad de los despliegues no
lo está.

**Arreglo (aplicado):** resolver `/proc/self/cgroup` → la línea `0::<path>` →
`/sys/fs/cgroup/<path>/memory.max` (v2) y el path del controlador `memory`
en la jerarquía v1. Usar la raíz solo cuando el path es `/`.

**Lo que se implementó (`279be72`):**

- `processCgroupDirs()` lee `/proc/self/cgroup` y devuelve el directorio v2
  (línea `0::<path>`) y el v1 (línea `<n>:memory:<path>`). Si el archivo no se
  puede leer, o no nombra el controlador, devuelve `("", "")` y el módulo cae
  a la raíz: el comportamiento histórico, y la única opción dentro de un
  contenedor sin namespaces de cgroup.
- `cgroupLimitFile()` sube desde el cgroup del proceso hasta la raíz y
  devuelve el archivo con el **límite más chico** de la cadena. Un límite en
  un slice padre acota a todos sus hijos, así que el archivo del cgroup
  propio no es necesariamente el efectivo. `"max"` (v2) y el valor v1
  "sin límite" no cuentan.
- `cgroupHierarchyFiles()` empareja ese límite con el **uso del mismo nivel**
  (`memory.current` / `memory.usage_in_bytes` de al lado), para que las dos
  cifras describan el mismo cgroup: el uso de un slice padre cubre todo su
  subárbol, incluidos los hermanos.
- Los paths pasan a ser *seams* (`procSelfCgroupPath`, `cgroupRoot`,
  `meminfoPath`), así que el test puede apuntar el módulo a un árbol falso.

**Verificado en esta máquina**, con un scope de systemd de verdad:

```
$ go test ./internal/resources/ -count=1 -run TestAvailableRAMMB -v
    AvailableRAMMB() = 4187 MB            <-- el host

$ systemd-run --user -p MemoryMax=256M --scope go test ./internal/resources/ -count=1 -run TestAvailableRAMMB -v
    AvailableRAMMB() = 232 MB             <-- 256 MiB de límite menos el uso
```

**RED real** (el árbol falso falla con el código viejo):

| Test | Código viejo | Código nuevo |
|---|---|---|
| `TestCgroupTreeReadsTheLimitOfTheProcessCgroup` | `7812 MB` (el host) | `128 MB` |
| `TestCgroupTreeHonoursALimitInAParentSlice` | `7812 MB` (el host) | `372 MB` |
| `TestCgroupTreeTakesTheSmallestLimitInTheChain` | `7812 MB` (el host) | `50 MB` |

---

## BUG-11 — HIGH — cgroup agotado devuelve 0, y 0 significa "desconocido, no bloquear": el guard se desactiva justo cuando el OOM es inminente

**Estado:** ✅ **arreglado** — el `0` del cgroup agotado ya no se confunde con el "no sé": el
centinela de "no pude medir" pasó a `-1` (`UnknownRAMMB`) y el guard compara `available >= 0`,
así que un cgroup lleno **bloquea** la carga.
**Archivo:** `internal/resources/detect.go:121-141` (el `free` y el centinela),
`internal/service/engine.go:828-845` (el consumidor)

```go
free := limit - used
if free < 0 { free = 0 }        // agotado de verdad, no desconocido
if host < 0 || free < host { return free }
```

Cuando el cgroup está **lleno** (`used >= limit`), `free` es 0 y el módulo
devuelve 0. El consumidor interpreta ese 0 como *"no sé, no bloquees"*:

```go
if available >= 0 && m.Specs.RAMMB+ramHeadroomMB > available {  // engine.go:840
```

Con el `> 0` viejo, `available > 0` era falso → **no bloquea** → Argos cargaba el modelo de
1,6 GB en un cgroup sin memoria → OOM kill. Justo lo contrario de lo que el arreglo buscaba.
Con `>= 0` y el `-1` de "no sé", el `0` del cgroup agotado **bloquea** y solo el `-1` pasa.

**Verificado** (archivos falsos, `availableRAMMB` con `memory.max` = 2 GiB y
`memory.current` = 2 GiB):

```
cgroup lleno (used == limit): availableRAMMB = 0
=> el guard (available >= 0) lo trata como 'agotado' y BLOQUEA
```

El mismo 0 aparece por el **redondeo a MB**. Antes eso era un bug por sí solo, porque el 0
significaba "desconocido"; ahora el 0 significa "agotado", que es lo que corresponde a un
límite de cero bytes:

```
memory.max=0        => availableRAMMB = 0    (límite legal en v2: "cero bytes")
memory.max=1        => availableRAMMB = 0
memory.max=1048575  => availableRAMMB = 0    (1 MiB - 1 byte)
memory.max=1048576  => availableRAMMB = 1
```

`int(limit / (1 << 20))` trunca: cualquier límite por debajo de 1 MiB se convierte en 0 MB.
Con el límite del host el 0 casi nunca ocurría (`MemAvailable` no baja de 0 en la práctica);
con cgroups el 0 es un valor **legítimo y frecuente** — y ahora significa lo que dice.

**Por qué importa:** el centinela "0 = desconocido, no bloquear" era inocuo
cuando el 0 solo podía significar "no pude leer". Con el cgroup el 0
significa dos cosas distintas —"no sé" y "no hay ni un byte"— y el guard
resuelve la ambigüedad siempre en la dirección que **deja pasar** la carga.

**Arreglo (aplicado):** separar "desconocido" de "cero disponible" con el centinela
`UnknownRAMMB = -1`, y que el guard bloquee cuando el cgroup dice cero (`available >= 0`).
Cubierto por `TestRegresionCgroupExhaustedReturnsZero` (en el módulo) y por `TestCheckRAM`
(en `internal/service`: `available = 0` da `ErrInsufficientRAM`, `available = -1` no bloquea).

---

## BUG-12 — MEDIUM — La precedencia v2/v1 se resuelve por "el primero que exista", no por el mínimo

**Estado:** ✅ **arreglado** — las dos jerarquías se leen y gana la **más estricta**. El
`readLimit` nuevo filtra el centinela de "sin límite" (`max` en v2, `>= 1<<60` en v1) en **las
dos** ramas: la asimetría (solo v1 lo filtraba) era una bomba de tiempo.

**Commit:** `3c7e7fe`

**Archivo:** `internal/resources/detect.go:155-171`

```go
if limit, ok := readBytes(cg2Max); ok {          // v2 gana siempre
    ...
    return ..., true
}
if limit, ok := readBytes(cg1Limit); ok && limit < 1<<60 {   // v1 solo si no hay v2
```

Si la jerarquía v2 tiene un `memory.max` legible, **v1 no se mira nunca**,
aunque el límite de v1 sea más estricto. En un sistema **híbrido** (v2 para
cpu/io y v1 para memory, que todavía es común) las dos jerarquías limitan al
mismo proceso y el límite efectivo es el **mínimo**.

**Verificado** con archivos falsos (v2 = 4 GiB, v1 = 512 MiB):

```
v2 limit=4GiB, v1 limit=512MiB => 3012 MB   <-- el límite de v1 se ignoró por completo
```

Además la guarda de "infinito" es asimétrica: la rama v1 filtra el centinela
con `limit < 1<<60`, la rama v2 no tiene equivalente (v2 usa la cadena
"max", así que hoy se salva, pero la asimetría es una bomba de tiempo si
algún kernel escribe un número gigante).

**Por qué importa:** en un host híbrido el guard lee el número de la
jerarquía equivocada y cree que hay más memoria de la que hay.

**Arreglo (aplicado):** `cgroupFreeMB` recorre **las dos** jerarquías y se
queda con el **menor** `free` de las que son medibles. Un `readLimit` nuevo
filtra el centinela de "sin límite" en las dos ramas, así que la asimetría
desapareció.

La aserción de `TestRegresionV2WinsOverStricterV1` se **invirtió** (el test
ahora se llama `TestRegresionStricterHierarchyWins`): el valor esperado pasó
de 3012 (el host, con el límite de v1 ignorado) a **512** (el límite de v1,
que es el que manda).

RED verificado: con el código viejo el test da `availableRAMMB = 3012 MB,
want 512`; con el código nuevo pasa.

Un efecto secundario **a favor**: si v2 es legible pero su uso no lo es, y v1
sí es medible, ahora se usa la cifra de v1 en lugar de descartar la rama
entera del cgroup. La rama de v2 sigue sin poder aportar nada (no se puede
decir cuánto queda libre si no se sabe cuánto se usó), pero **v1 ya no se
ignora por el mero hecho de que exista un v2 ilegible**.

---

## BUG-13 — MEDIUM — Lectura parcial: si `memory.current` es ilegible, `used = 0` y el módulo reporta el límite ENTERO como libre

**Estado:** ⚠️ **arreglado a medias** — el módulo ya no inventa memoria: cuando el uso del cgroup
no se puede leer, la rama del cgroup se descarta entera (`cgroupMemoryMB` devuelve `false`) y el
número viene del host. Lo que queda abierto es que ese número del host puede **superar** el
límite del cgroup, que es justo el dato que se perdió.
**Archivo:** `internal/resources/detect.go:163-166` y `detect.go:170-173`

**Decisión del usuario (2026-11-26): se acepta por ahora.** El módulo ya distingue «no pude medir» (`-1`) de «agotado» (`0`); reconstruir el límite del cgroup leyendo `memory.max` queda como trabajo futuro junto con la medición por componente.

```go
used, useOK := readBytes(cg2Current)
if !useOK {
    // No pude leer el uso: no puedo decir cuánto queda libre.
    return 0, 0, false
}
```

**Verificado** (`memory.max` legible, `memory.current` inexistente):

```
memory.max legible, memory.current ILEGIBLE => 3012   (la figura del host)
(ya no reporta 2048 = todo el límite como libre)
```

Antes el módulo devolvía **2048 MB libres** —el límite entero— cuando en realidad el cgroup
puede estar casi lleno. Ahora la rama del cgroup se descarta y el número es la medición del
host: no inventa memoria, pero **tampoco aplica el límite** del cgroup.

**Por qué importa:** era el modo de falla más optimista posible ante un error de I/O, y ocurre
con un cambio de permisos o una lectura transitoria. El residuo que queda es del mismo tipo,
aunque menor: si el host tiene más memoria libre que el límite del cgroup, el número reportado
puede ser mayor que lo que el cgroup permite.

**Arreglo (aplicado):** si el uso no se puede leer, la rama del cgroup se descarta en vez de
asumir `used = 0`. Cubierto por `TestRegresionUnreadableUsageFallsBackToTheHost`.

**Arreglo pendiente:** cuando el límite del cgroup es legible pero el uso no, lo correcto sería
reportar el **menor** entre host y límite (el límite es un techo, no una promesa) —o el
centinela `-1`. Requiere que `cgroupMemoryMB` distinga "no hay cgroup" de "hay cgroup pero no
puedo medir el uso".

---

## BUG-14 — MEDIUM — El cgroup descuenta page cache reclamable que la ruta del host cuenta como disponible: las dos ramas miden cosas distintas

**Estado:** ✅ **arreglado** — la cache reclamable del cgroup se vuelve a sumar (desde `memory.stat`,
que vive al lado del archivo de límite), así que las dos ramas contestan la misma pregunta: cuánta
memoria se puede entregar sin ir a swap. El tmpfs (`shmem`) se resta: es cache por nombre pero el
kernel no puede tirarla sin swapearla.

**Commit:** `64482c8` (formato: `a0fca65`)

**Archivo:** `internal/resources/detect.go:120-129`

`memory.current` **incluye** la page cache file-backed, que el kernel puede
reclamar. `MemAvailable` (la rama del host) explícitamente la cuenta como
**disponible**. Son dos convenciones opuestas para la misma magnitud, y el
módulo se queda con la **menor** (`free < host`).

**Verificado** en un contenedor real, escribiendo 150 MB:

```
--- despues de escribir 150MB ---
current=160563200
anon 122880
file 158781440        <-- casi todo es page cache reclamable
```

Con un límite de 2 GiB y `current` de 1,55 GiB (678 MiB de ellos cache
reclamable):

```
cgroup 2GiB, current 1.55GiB (678MiB de cache reclamable) => 466 MB (pesimista)
  la ruta del host (MemAvailable) SI cuenta la cache como disponible
```

El módulo dice 466 MB cuando en realidad hay ~1,4 GB asignables.

**Por qué importa:** produce un **"RAM insuficiente" falso** para cargas que
entrarían, y el número se mueve según el cache de página, así que el mismo
modelo a veces carga y a veces no.

**Arreglo (aplicado):** `reclaimableBytes` lee `memory.stat` (el archivo que
vive **al lado** del de límite) y devuelve la page cache reclamable: en v2 la
clave `file` menos `shmem`, en v1 la clave `cache`. Esa cifra se suma al
`free` del cgroup, así que las dos ramas miden lo mismo.

El tmpfs se resta a propósito: `shmem` es page cache por nombre, pero el
kernel **no puede tirarla** sin swapearla, así que no es memoria que se pueda
entregar. Contarla como disponible sería optimismar en el lado peligroso.

Si `memory.stat` no se puede leer, la respuesta es 0 y la rama del cgroup
**sigue siendo conservadora**: el módulo no inventa memoria.

**Aserciones:** la de `TestRegresionCgroupCountsPageCacheAsUsed` se
**invirtió** — el valor esperado pasó de 466 MB (la cache contada como usada)
a **1143 MB** (la cache contada como disponible). Dos tests nuevos fijan los
bordes: `TestRegresionCgroupWithoutMemoryStatStaysConservative` (sin
`memory.stat` el módulo sigue siendo conservador: 466 MB) y
`TestRegresionCgroupSubtractsShmemFromReclaimable` (el tmpfs no cuenta).

RED verificado: con el código viejo los dos tests dan `availableRAMMB = 466
MB`.

**Lo que se pierde:** la cifra es una **estimación** de lo que el kernel
puede reclamar, no una promesa. Bajo presión de memoria el reclaim puede
fallar y el OOM killer puede actuar igual. La alternativa —contar la cache
como usada— es la que ya existía y produce el "RAM insuficiente" falso.

---

## BUG-15 — MEDIUM — El snapshot no reserva: dos cargas concurrentes se aprueban contra la misma cifra

**Estado:** 📌 **PROPUESTA** — el arreglo es un lock de admisión global, y los locks viven en `internal/service` (`engine.go:665` y `engine.go:729`): este módulo no puede decidir el orden de las cargas.

**Commit:** `ad7aff2`

**Archivo:** `internal/resources/detect.go:110` (la medición),
`internal/service/engine.go:691` y `engine.go:753` (las dos decisiones),
`engine.go:665` y `engine.go:729` (las dos claves de lock)

`checkRAM` lee el número **una vez**, en el momento de decidir, y la carga
ocurre mucho después (el propio repo mide `models_load` en **14,66 s**). El
módulo no ofrece forma de reservar nada.

Peor: embed y rerank **cargan bajo locks distintos**:

```go
key := fmt.Sprintf("embed:%s/%d", t.ModelID, t.Dims)   // engine.go:665
key := "rerank:" + id                                   // engine.go:729
```

Así que las dos cargas corren en paralelo, cada una evalúa **la misma**
cifra libre, cada una approve y las dos suman: 1600 + 800 MB contra un
cgroup que quizá tenía 2000 MB libres.

**Por qué importa:** el guard se puede superar por construcción: dos
consumidores legítimos del mismo número. Con el host era un bug benigno
(el host tenía de sobra); con un cgroup es la diferencia entre "funciona" y
"OOM kill".

**Propuesta (escrita):** dos opciones, y la segunda es un cambio de contrato
de este módulo:

1. **Un lock de admisión global en `internal/service`.** Hoy hay dos locks y
   por eso las dos cargas corren en paralelo:
   `embed:<model>/<dims>` (`engine.go:665`) y `rerank:<id>` (`engine.go:729`).
   Con **un** lock de admisión (no uno por modelo) y el guard evaluado **dentro**
   de ese lock, las dos cargas se aprueban una a una y la segunda ve la cifra
   con la primera descontada.
2. **Que el módulo exponga una reserva**: `ReserveRAMMB(n int) (release
   func(), ok bool)`, que descuenta de un contador interno lo ya reservado
   para que el segundo que llegue vea el número con el primero descontado.
   Es un cambio de contrato de este módulo **y** necesita un consumidor, así
   que queda como propuesta y no como arreglo aplicado.

**Qué se pierde si no se hace:** el guard se puede superar **por construcción**:
dos consumidores legítimos del mismo número. Con el host era un bug benigno
(el host tenía de sobra); con un cgroup es la diferencia entre "funciona" y
"OOM kill": 1600 + 800 MB contra un cgroup con 2000 MB libres.

---

## BUG-16 — HIGH — La suite del módulo queda roja dentro de un contenedor con límite de memoria: regresión de `4233140`

**Estado:** ✅ **arreglado** — las tres aserciones que fijaban el contrato viejo ("AvailableRAMMB ≈
MemAvailable del host") ahora miden **las dos ramas** que el módulo puede tomar: la del host y la
del cgroup. El valor tiene que caer dentro de **alguna** de las ventanas medidas alrededor de la
llamada. Verificado con RED real: el binario viejo falla 3 tests en un contenedor de 256 MB y el
nuevo pasa los 8.

**Commit:** `f23b1e5` (robustez de la ventana: `7c87101`)

**Archivo:** `internal/resources/detect_ram_test.go:93-99` y `:142-144`
(las aserciones), `internal/resources/tests.md:106` y
`internal/resources/README.md:161` (la documentación que quedó vieja)

Los tests del módulo fijan el contrato viejo: *"AvailableRAMMB ≈ MemAvailable
del host"*. Con el arreglo, dentro de un contenedor con límite, el módulo
devuelve el valor del **cgroup**, que es legítimamente distinto. Los tests
no se actualizaron.

**Verificado** — el mismo binario de test, en el mismo contenedor, antes y
después del arreglo:

```
$ docker run --rm --memory=256m -v /tmp/res.test:/res.test:ro alpine:3 /res.test -test.v
--- FAIL: TestAvailableRAMMBContract
    detect_ram_test.go:100: AvailableRAMMB() = 248 MB (253952 kB), outside the window [3723501, 3740908] kB
--- FAIL: TestAvailableRAMMBIsStableAcrossCalls
    detect_ram_test.go:126: call 1 returned 248 MB (253952 kB), outside the window [3723501, 3740908] kB
--- FAIL: TestAvailableRAMMBCountsCacheAsAvailable
    detect_ram_test.go:145: AvailableRAMMB() = 248 MB is below MemFree 1428928 kB: it must count cache as available
```

El binario de `b07e336` (antes del arreglo) y el de la rama, en el mismo
contenedor:

```
$ docker run --rm --memory=256m -v /tmp/res_old.test:/res.test:ro alpine:3 /res.test -test.v
--- FAIL: TestAvailableRAMMBContract
--- FAIL: TestAvailableRAMMBIsStableAcrossCalls
--- FAIL: TestAvailableRAMMBCountsCacheAsAvailable

$ docker run --rm --memory=256m -v /tmp/res_new.test:/res.test:ro alpine:3 /res.test -test.v
--- PASS: TestAvailableRAMMBContract
--- PASS: TestAvailableRAMMBIsStableAcrossCalls
--- PASS: TestAvailableRAMMBCountsCacheAsAvailable
--- PASS: (los 5 de detect_cgroup_test.go)
```

O sea: **el arreglo rompió la suite en el despliegue que el arreglo
targets**, y el arreglo de este bug la deja verde otra vez.

**Por qué importa:** `make test` queda rojo en Docker, que es el
entorno de despliegue documentado. Y el contrato del módulo ahora es
ambiguo por partida doble: qué número entrega y qué significa.

**Además:** `README.md` y `tests.md` affirmaban que el módulo *"no mira
cgroups"* — las dos afirmaciones quedaron falsas con el arreglo y nadie las
actualizó.

**Arreglo (aplicado):** las aserciones miden **las dos ramas**. El helper
`ramWindows` mide, alrededor de la llamada, la ventana del `MemAvailable` del
host **y** la de cada cgroup que puede limitar al proceso (la raíz de la
jerarquía **y** el cgroup del proceso, leído de `/proc/self/cgroup` — que
también cubre el BUG-10 ya arreglado). La aserción pasa a ser *"el
valor cae dentro de **alguna** ventana medida"*, que es el contrato real del
módulo: el **menor** entre host y cgroup.

La aserción de `TestAvailableRAMMBCountsCacheAsAvailable` se **invirtió**:
el `>= MemFree` solo se exige cuando la rama del **host** es la que ganó.
Si ganó la del cgroup, el valor **puede** estar por debajo de `MemFree`
porque `memory.current` cuenta la page cache como usada, y eso es correcto,
no un defecto. La versión vieja de esa aserción era justamente la que
fallaba en el contenedor.

Nota: el helper mide **las dos** rutas del cgroup a propósito, y desde
`279be72` también cada **ancestro** del cgroup del proceso: el módulo toma
el mínimo del límite a lo largo de la cadena, así que la ventana tiene que
cubrir ese mínimo y no solo la hoja.

---

## BUG-17 — LOW — `GPU.Name` nunca se llena en la práctica: `product_name` no existe en sysfs salvo en tarjetas servidor de amdgpu

**Estado:** ✅ **arreglado** — el nombre sale de la mejor fuente disponible: `product_name` primero, el
`Model:` que publica el driver NVIDIA en `/proc/driver/nvidia/gpus/<slot>/information` después, y
como último recurso el **PCI id** del `uevent`. Una tarjeta sin ninguna fuente de nombre conserva el
nombre vacío: el módulo no inventa strings.

**Commit:** `fc405b4`

**Archivo:** `internal/resources/detect.go:67`

```go
Name: readTrim(filepath.Join(device, "product_name")),
```

**Verificado en esta máquina** (card Intel i915):

```
$ ls /sys/class/drm/card1/device/ | grep -E '^(vendor|product_name|label|uevent)$'
uevent
vendor

$ find /sys/class/drm -maxdepth 3 -name product_name
(nada)
```

El driver **amdgpu** documenta `product_name`, pero *"only available for
certain server cards"*. NVIDIA no lo expone ahí (su nombre vive en
`/proc/driver/nvidia/gpus/<pci-id>/information`) y i915 tampoco.

Los fixtures de `detect_gpu_test.go` **crean** el archivo, así que los tests
dan una confianza falsa.

**Por qué importa:** `argosctl resources` imprime la GPU sin modelo:
`gpu ✓ card1 intel integrada · driver i915 · OpenVINO`. No rompe nada, pero
el campo es decorativo y el README lo presenta como el nombre del device.

**Arreglo (aplicado):** `gpuName` recorre las fuentes en orden de
especificidad:

| Orden | Fuente | Qué da |
|---|---|---|
| 1 | `cardN/device/product_name` | el nombre de marketing (solo amdgpu server) |
| 2 | `/proc/driver/nvidia/gpus/<PCI_SLOT_NAME>/information`, línea `Model:` | el nombre real de una NVIDIA |
| 3 | `PCI_ID` del `uevent` (`8086:46A3`) | el identificador del hardware: no es un nombre de marketing, pero identifica la tarjeta |
| — | ninguna | `""` (no se inventa nada) |

El `PCI_SLOT_NAME` del `uevent` es lo que correlaciona la tarjeta de DRM con
el directorio del driver NVIDIA, así que la correlación es exacta y no una
suposición por orden de aparición.

**Tests:** `TestGPUNameFallsBackToTheNvidiaModel` (el nombre de NVIDIA sale
del archivo del driver), `TestGPUNameFallsBackToThePCIID` (el PCI id es el
último recurso), `TestGPUNameKeepsProductNameWhenItExists` (la prioridad) y
`TestGPUNameEmptyWithoutAnySource` (nada de nombres inventados).

RED verificado: con el nombre viejo los dos primeros dan `Name = ""`.

**Lo que se pierde:** el PCI id no es un nombre de marketing: `argosctl
resources` va a mostrar `(8086:46A3)` en vez de "Intel Iris Xe". Es un
identificador, no un nombre, y el README lo dice. Para un nombre de
marketing en Intel hace falta `lspci` (que lee `/usr/share/hwdata/pci.ids`),
o sea una dependencia que este módulo no tiene y no debería tener.

---

## BUG-18 — MEDIUM — `GPU.Index` es el número de tarjeta DRM y se consume como `device_id` de CUDA: dos espacios de índices distintos

**Estado:** 📌 **PROPUESTA** — el índice de CUDA no se puede derivar de sysfs, y los dos consumidores que pasan `device_id` (`internal/embed`, `internal/rerank`) están fuera del alcance de este encargo.

**Commit:** `d65edc5`

**Archivo:** `internal/resources/detect.go:55-57` (de dónde sale el índice),
`internal/embed/ort.go:229` y `internal/rerank/rerank.go:388` (dónde se usa)

El índice sale del **nombre del directorio** (`cardN`). Los consumidores lo
pasan como `device_id` de CUDA:

```go
so.AppendExecutionProvider("CUDAExecutionProvider", map[string]string{
    "device_id": strconv.Itoa(gpu.Index),
})
```

El `device_id` de CUDA es el **ordinal de enumeración de CUDA**, que por
defecto ordena por `CUDA_DEVICE_ORDER=FASTEST_FIRST` (doc de CUDA §5.2) y
además **solo enumera GPUs NVIDIA**. Una iGPU Intel en `card0` consume el
índice DRM 0 pero **ningún** índice CUDA, así que la NVIDIA en `card1` es el
device CUDA **0** mientras el módulo dice `Index: 1`.

El mismo flujo mezcla los dos sentidos de "índice": `embed/ort.go:216`
trata `opts.GPUIndex` como **posición en el slice**, mientras `GPU.Index` es
el número de tarjeta.

**Estado:** el desajuste está verificado leyendo los dos lados y la doc de
ordenamiento de CUDA; **no se reprodujo en runtime** porque esta máquina no
tiene GPU NVIDIA.

**Commit:** `d65edc5`

**Por qué importa:** en el caso típico de un portátil (Intel iGPU + NVIDIA
dGPU), `Best()` elige la NVIDIA con `Index: 1` y se le pide el device CUDA
**1**, que no existe (solo hay un device CUDA visible) → el EP no
inicializa → cae a CPU en silencio, o falla con `device=gpu`.

**Propuesta (escrita):** la segunda alternativa es la de menos superficie y la
que este módulo puede sostener sin cambiar nada:

1. **Que los consumidores dejen de pasar `device_id`.** Hoy lo pasan en
   `internal/embed/ort.go:268` y `internal/rerank/rerank.go:388`. Si no se pasa,
   ORT elige la GPU por su cuenta (`CUDA_VISIBLE_DEVICES` y el orden por
   defecto). Es el arreglo de menos superficie: **no** requiere que el módulo
   sepa enumerar CUDA, que es justamente lo que no sabe.
2. **Que el módulo exponga el índice CUDA real** — que requiere enumerar CUDA
   desde este módulo, duplicando lo que ya hace ORT. No lo conviene: si (1)
   funciona, nadie lo necesita.

**Nota (mismo flujo, dos espacios de índices):** `internal/embed/ort.go:255`
trata `opts.GPUIndex` como **posición en el slice**, mientras `GPU.Index` es el
**número de tarjeta**. Son dos espacios de índices en el mismo flujo.

**Qué se pierde si no se hace:** en el caso típico de un portátil (Intel iGPU +
NVIDIA dGPU), `Best()` elige la NVIDIA con `Index: 1` y se le pide el device
CUDA **1**, que no existe (solo hay un device CUDA visible) → el EP no
inicializa → cae a CPU en silencio, o falla con `device=gpu`.

---

## Notas de la misma pasada (no son bugs)

- **Redondeo a MB, verificado:** 1,5 GiB (`1610612736`) → **1536** exactos;
  `1048576` → 1; `1048575` → 0. La conversión del **límite** es correcta en
  el caso redondo. El `0` ya no significa "desconocido" (BUG-11 arreglado):
  ahora significa "agotado".
- **Swap, extensión de BUG-03:** cgroup v2 expone `memory.swap.max` y
  `memory.swap.current` y el módulo no mira ninguno. Con
  `--memory=256m --memory-swap=768m` el presupuesto real del contenedor es
  `memory.max` **más** el techo de swap, pero el módulo solo ve `memory.max`.
- **Precisión de `used`:** `used` también se trunca a MB, así que el `free`
  puede desviarse 1 MB. Irrelevante al lado de lo anterior.
- **`readBytes` y el centinela "max":** en v2 "max" significa "sin límite" y
  se maneja bien (`detect.go:179`). En v1 el centinela de "infinito" es un
  número gigante y se filtra con `limit < 1<<60`, que también está bien.
