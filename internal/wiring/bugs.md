# `internal/wiring` — bugs y refactors

Severidad: **ALTO** (rompe el producto o deja el disco en estado incorrecto),
**MEDIO** (el sistema miente o pierde trabajo), **BAJO** (limpieza o doc).

Cada entrada: dónde, qué se rompe, por qué importa y cómo se reproduce.

---

## Resumen

| # | Severidad | Ubicación | Qué se rompe |
|---|---|---|---|
| BUG-1 | MEDIUM | `cmd/argosctl/cmd_search.go:124-138` (antes) | El motor local del CLI ardía con `ortLib(cfg)`, que traduce la ruta por defecto a `""` para que el binding descubriera solo. `InitORT` con `""` vuelve a descubrir **desde el entorno**, no desde la config: si `paths.home` está en otro lado que `ARGOS_HOME`, el CLI y el daemon usaban runtimes distintos. |
| BUG-2 | MEDIUM | `cmd/argosd/main.go:75` y `cmd/argosctl/cmd_search.go:147` (antes) | El daemon decía `%s no está instalado` y el CLI `%s no está instalado (argosctl models install %s)`. Dos mensajes para el mismo hecho, en dos procesos que el operador compara. |
| BUG-3 | LOW | `cmd/argosctl/cmd_db.go:123`, `cmd_index.go:242`, `cmd_search.go:124`, `cmd_misc.go:208`, `cmd_doctor.go:84`, `cmd_index_probe.go:30` y `:75` (antes) | Siete copias del mismo `SplitHostPort` + `Atoi`, cada una con su propio texto de error: `"qdrant.url debe ser host:puerto: %w"`, `"qdrant.url: %w"`, `"qdrant.url puerto inválido: %w"` o el error crudo. |
| BUG-4 | LOW | `cmd/argosd/main.go:65`, `cmd/argosctl/cmd_db.go:106` y `:465`, `cmd_index.go:205` y `:339`, `cmd_models.go:61`, `cmd_search.go:138` (antes) | Seis copias de `models.New(filepath.Join(cfg.Paths.Home, "models"))`. |
| BUG-5 | LOW | `cmd/argosctl/cmd_index_probe.go:30-43` (antes) | `warnDimsMismatch` abría el store dentro de un `if` anidado y lo cerraba **adentro** del bloque, a dos líneas de la llamada: si mañana se agregaba un `return` entre medio, la conexión se quedaba viva. |
| BUG-6 | LOW | `cmd/argosctl/cmd_search.go:141-183` (antes) | El motor local del CLI dejaba `GPUIndex` en `0` (primera GPU) mientras el daemon pedía `-1` (elige la dedicada). Con un solo GPU no hay diferencia; con varios y una integrada primero, el CLI usaba otra tarjeta. |

---

## Detalle

### BUG-1 — El runtime de ONNX se resolvía distinto en cada entrada (MEDIUM)

**Dónde:** `cmd/argosctl/cmd_index_probe.go:124` (`ortLib`, antes de este
ciclo), usado por `cmd/argosctl/cmd_search.go:139`; el daemon usaba
`embed.DiscoverRuntime(cfg.Paths.Home)` en `cmd/argosd/main.go:66`.

**Qué se rompe.** El helper del CLI hacía:

```go
lib := embed.DiscoverRuntime(cfg.Paths.Home)
if lib == "/usr/lib/libonnxruntime.so" {
    return ""                       // ← que el binding descubriera solo
}
return lib
```

`embed.NewORT` pasa ese valor a `runtime.InitORT`, y `InitORT` con `""` hace
`library = DiscoverRuntime(os.Getenv("ARGOS_HOME"))`: **vuelve a descubrir
desde el entorno**, no desde la config. Si `paths.home` está en un directorio
distinto de `ARGOS_HOME`, el CLI podía cargar el runtime de una casa y el
daemon el de la otra.

**Por qué importa.** El runtime embebido le gana al del sistema porque el del
sistema puede ser más viejo que la API que pide el binding de Go. Si las dos
entradas eligen distinto, una de las dos falla al inicializar con un error
que no dice nada del runtime.

**Cómo se reproduce.** `paths.home: /srv/argos` en la config con
`ARGOS_HOME=/home/user/Services/argos` y un runtime embebido sólo en el
segundo: el CLI carga el de `ARGOS_HOME` y el daemon no lo encuentra.

**Arreglo (aplicado, en parte).** `internal/wiring` resuelve el runtime una
sola vez, con `runtime.DiscoverRuntime(cfg.Paths.Home)`, y el motor de las dos
entradas usa ese valor. El helper `ortLib` **sigue en `cmd/argosctl`**, pero
sólo lo usan los dos caminos que no arman motor: el embedder del indexado
(`cmd_index.go`) y la sonda de providers del doctor (`cmd_doctor.go`). Ambos
son caminos de una sola pasada, no un motor de larga vida.

---

### BUG-2 — Dos mensajes para "el modelo no está instalado" (MEDIUM)

**Dónde:** `cmd/argosd/main.go:75` y `:103` (antes) contra
`cmd/argosctl/cmd_search.go:147` y `:171` (antes).

**Qué se rompe.** El daemon:

```go
return nil, fmt.Errorf("%s no está instalado", m.ID)
```

El CLI:

```go
return nil, fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
```

**Por qué importa.** El daemon es un proceso de larga vida que el operador no
mira: cuando un search falla, el log dice "no está instalado" y nada más. El
CLI, que corre a mano, dice qué comando lo arregla. El mensaje bueno sirve en
los dos: en el daemon, el operador puede ir a la terminal y correr el comando.

**Arreglo (aplicado).** `internal/wiring` usa el mensaje del CLI en las dos
entradas. **Es el único cambio de comportamiento del refactor** y es un
cambio de texto a favor del usuario. (La unificación de la fábrica también
unifica el `GPUIndex`: ver BUG-6, que sólo se nota en una máquina con más de
una GPU.)

---

### BUG-3 — Siete copias del parseo de `qdrant.url` (LOW)

**Dónde:** antes de este ciclo, `cmd/argosctl/cmd_db.go:123`,
`cmd/argosctl/cmd_index.go:242`, `cmd/argosctl/cmd_search.go:124`,
`cmd/argosctl/cmd_misc.go:208`, `cmd/argosctl/cmd_doctor.go:84`,
`cmd/argosctl/cmd_index_probe.go:30` y `:75`, más `cmd/argosd/main.go:51`.

**Qué se rompe.** Cada copia escribía su propio error:

| Sitio | Error de URL mal formada |
|---|---|
| `cmd_db.go` | `qdrant.url debe ser host:puerto: %w` |
| `cmd_index.go` | `qdrant.url debe ser host:puerto: %w` / `qdrant.url puerto inválido: %w` |
| `cmd_search.go` | `qdrant.url debe ser host:puerto: %w` |
| `cmd_misc.go` | el error crudo de `net` |
| `cmd_doctor.go` | ninguno (el error se ignoraba) |
| `argosd/main.go` | `argosd: qdrant.url: %v` |

Un usuario que copia el mensaje de un comando a otro ve textos distintos para
la misma causa.

**Arreglo (aplicado).** `wiring.OpenStore` es el único que parsea la URL, y
todos los sitios comparten su error. El centinela `ErrInvalidURL` marca el
caso de URL mal formada, que es distinto de "Qdrant no contesta": `db rm` y el
doctor lo tratan distinto.

---

### BUG-4 — Seis copias del almacén de modelos (LOW)

**Dónde:** antes de este ciclo, `cmd/argosd/main.go:65`,
`cmd/argosctl/cmd_db.go:106` y `:465`, `cmd/argosctl/cmd_index.go:205` y
`:339`, `cmd/argosctl/cmd_models.go:61` y `cmd/argosctl/cmd_search.go:138`.

**Qué se rompe.** `models.New(filepath.Join(cfg.Paths.Home, "models"))` en
seis lugares. El día que el raíz del almacén cambie (por ejemplo, para
separar los modelos descargados de los pinneados), hay que tocar seis.

**Arreglo (aplicado).** `wiring.OpenModels(cfg)`.

---

### BUG-5 — El cierre del store dependía del camino del `if` (LOW)

**Dónde:** `cmd/argosctl/cmd_index_probe.go:30-43` (antes de este ciclo).

**Qué se rompe.** La función abría el store dentro de tres `if` anidados y lo
cerraba **adentro** del bloque, no con un `defer`:

```go
if host, portStr, err := net.SplitHostPort(cfg.Qdrant.URL); err == nil {
    if port, err := strconv.Atoi(portStr); err == nil {
        if st, err := qstore.NewWithREST(...); err == nil {
            ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
            dim, derr := st.CollectionDim(ctx, cfg.Index.Collection)
            cancel()
            st.Close()             // ← dentro del bloque, a dos líneas de la llamada
```

Hoy no hay fuga: el `Close` se ejecuta en el único camino donde el store se
abrió. El problema es la forma: el cierre está atado a la posición del código,
no a la vida del store. Un `return` entre la apertura y el `Close` —o un
`err` que se olvidara revisar— deja la conexión gRPC viva. La función es una
sonda que corre en cada indexado: cada indexado abre una conexión que depende
de que nadie haya agregado una línea.

**Arreglo (aplicado).** `wiring.OpenStore` + `defer st.Close()` en el mismo
bloque donde se abre: el cierre queda atado al store, no al flujo.

---

### BUG-6 — El motor local del CLI elegía otra GPU que el daemon (LOW)

**Dónde:** `cmd/argosctl/cmd_search.go:141-183` (antes de este ciclo), en las
dos fábricas de `localEngineSearch`.

**Qué se rompe.** El daemon pasaba `GPUIndex: -1` al embedder y al reranker.
El CLI no pasaba el campo: quedaba en `0`, el valor cero del `int`.

```go
// internal/embed/ort.go
if opts.GPUIndex >= 0 && opts.GPUIndex < len(gpus) {
    gpu = gpus[opts.GPUIndex]     // ← GPUIndex 0: la primera
} else if best, ok := resources.Best(gpus); ok {
    gpu = best                    // ← GPUIndex -1: la dedicada
}
```

`resources.Best` prefiere la tarjeta dedicada y sólo cae a la primera si
ninguna lo es. Con **un** GPU los dos caminos dan la misma tarjeta. Con
varios, y una integrada primera en `/sys/class/drm`, el daemon usaba la
dedicada y el CLI usaba la integrada.

**Por qué importa.** El motor local del CLI es el camino de respaldo cuando
`argosd` no responde, y el MCP cae a ese mismo camino. El daemon y el CLI
deberían dar la misma respuesta con la misma config; que elijieran tarjetas
distintas las volvía dos motores distintos con el mismo nombre.

**Arreglo (aplicado).** `internal/wiring` tiene una sola fábrica y pasa
`GPUIndex: -1`, el valor que el daemon ya usaba. Las dos entradas ahora
eligen la misma tarjeta.

**Nota de alcance.** Este es el único otro punto donde el motor unificado no
es un calco exacto del CLI anterior. La diferencia sólo aparece en una
máquina con más de una GPU donde la primera no es dedicada.

---

## Refactors aplicados (no propuestos)

Este ciclo **no** es una tanda de lectura: el paquete `internal/wiring` es
nuevo y sus dos entradas lo usan.

1. **Un composition root compartido** (`internal/wiring`): `OpenStore`,
   `OpenModels` y `Open`, con `App.Close` que suelta motor y store.
2. **`argosd` deja de armar el motor a mano**: `wiring.Open(cfg)` +
   `defer app.Close()`. Antes tenía 68 líneas de cableado propio.
3. **`argosctl` deja de abrir el store en ocho lugares**: los siete
   `NewWithREST` del CLI y el de `argosd` pasan por `wiring.OpenStore`.
4. **`argosctl` deja de abrir el almacén de modelos en seis lugares**:
   `wiring.OpenModels`.
5. **El motor local del CLI** (`localEngineSearch`) borra su bloque entero de
   fábricas: ahora pide `wiring.Open(cfg)` y usa `app.Engine`.
6. **`ErrInvalidURL`**: el único que sabe distinguir una `qdrant.url` mal
   formada de un Qdrant inalcanzable. Sin él, `db rm` no podría seguir
   abortando ante la URL rota y avisando ante el store caído.

---

## Lo que se verificó y **no** es bug

- **El store no comprueba que Qdrant esté al abrirse.** El cliente gRPC
  conecta de forma perezosa: `OpenStore` contra un puerto cerrado devuelve un
  store y `nil`. El error real llega en la primera consulta, con un mensaje
  mejor ("connection refused"). Cambiarlo sería una comprobación de red
  extra en cada arranque, sin ganar nada.
- **`Open` no valida la configuración.** `config.Validate` es de
  `internal/config` y cada entrada la llama antes de usar el motor.
- **El daemon y el CLI siguen usando catálogos distintos**: los dos llaman
  `registry.LoadEffective()`, que es el embebido con el overlay del usuario.
  Eso ya se arregló en el commit `9218cdb`; este refactor no lo toca.