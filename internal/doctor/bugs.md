# `internal/doctor` — bugs y refactors

Severidad: **ALTO** (rompe el producto o deja el disco en estado incorrecto),
**MEDIO** (el sistema miente o pierde trabajo), **BAJO** (limpieza o doc).

Cada entrada: dónde, qué se rompe, por qué importa y cómo se reproduce.

---

## Resumen

| # | Severidad | Ubicación | Qué se rompe |
|---|---|---|---|
| BUG-1 | MEDIUM | `internal/doctor/doctor.go:99-118` | El doctor no distingue "la colección no existe" de "Qdrant no contesta": los dos errores de `CollectionDim` salen como `Info` con el texto `todavía no existe`. Con Qdrant apagado, el operador lee que su colección no está indexada. |
| BUG-2 | LOW | `internal/doctor/doctor.go:120-135` | La sonda de `layout` mira sólo el error de transporte: un `500` del servicio se reporta como `✓` (responde). |
| BUG-3 | LOW | `internal/doctor/doctor.go:120-135` (antes: `cmd/argosctl/cmd_doctor.go:104-115`) | La sonda de `layout` ignoraba el error de `http.NewRequestWithContext`: con una URL de layout mal formada, `req` quedaba en `nil` y `http.DefaultClient.Do(nil)` entraba en panic. |
| BUG-4 | LOW | `internal/doctor/doctor.go:162-164` (antes: `cmd/argosctl/cmd_doctor.go:149-152`) | La línea de `device` salía sin símbolo: era la única del informe sin veredicto. |
| BUG-5 | LOW | `internal/doctor/doctor.go:193-199` y `cmd/argosctl/cmd_index_probe.go:110-116` | `ortLib` queda copiado en dos paquetes. |

---

## Detalle

### BUG-1 — "todavía no existe" también dice "Qdrant no contesta" (MEDIUM)

**Dónde:** `internal/doctor/doctor.go:99-118`.

**Qué se rompe.** La sonda de Qdrant hace una sola llamada:

```go
dim, derr := st.CollectionDim(ctx, cfg.Index.Collection)
switch {
case derr != nil:
    add("qdrant", Info, "%s: colección %s todavía no existe", cfg.Qdrant.URL, cfg.Index.Collection)
```

`CollectionDim` devuelve error por dos motivos distintos y el doctor los
confunde:

| Motivo | Error | Lo que el operador debería leer |
|---|---|---|
| la colección no existe | `qstore.ErrCollectionNotFound` | la colección todavía no existe (normal antes del primer indexado) |
| Qdrant no contesta | `Unavailable: connection refused` | Qdrant está apagado |

Como la conexión gRPC es **perezosa** (`wiring.OpenStore` contra un puerto
cerrado devuelve store y `nil`), el segundo caso nunca falla al abrir: falla
en `CollectionDim`. El doctor lo reporta como `Info` con el texto de "todavía
no existe".

**Por qué importa.** El doctor es la herramienta que el operador corre cuando
algo no funciona. Si Qdrant está apagado, el mensaje dice que su colección no
está indexada: lo lleva a reindexar un corpus que ya está indexado, o a
buscar un problema de configuración donde el problema es un servicio que no
arrancó.

**Cómo se reproduce.** Con `qdrant.url` apuntando a un puerto cerrado y sin
ningún Qdrant escuchando:

```bash
argosctl doctor
# qdrant   · 127.0.0.1:6334: colección argos_vault todavía no existe
```

**Arreglo (no aplicado, a propósito).** Distinguir los dos errores con
`errors.Is(derr, qstore.ErrCollectionNotFound)`: el que no es *not found* es
un `Fail` con el error crudo. **No se aplica en este refactor** porque cambia
la salida del comando —el texto de la línea de qdrant y el código de salida—
y este ciclo mueve la lógica, no la cambia. Queda anotado para el siguiente.

---

### BUG-2 — Un `500` se reporta como "responde" (LOW)

**Dónde:** `internal/doctor/doctor.go:120-135`.

**Qué se rompe.** La sonda de `layout` pregunta por `/health` y sólo mira el
error de transporte:

```go
if resp, lerr := http.DefaultClient.Do(req); lerr == nil {
    resp.Body.Close()
    add("layout", OK, "%s (%s)", cfg.Layout.URL, cfg.Layout.Mode)
```

Un servicio que contesta `500 Internal Server Error` es un servicio que no
funciona, y el doctor lo reporta como `✓`.

**Por qué importa.** `layout` es opcional (el indexado usa `pdftotext` si no
está), así que el coste es bajo: el operador ve un ✓ donde debería ver un
aviso. No hay pérdida de trabajo.

**Cómo se reproduce.** Apuntar `layout.url` a un servidor que conteste `500`
en `/health`.

**Arreglo (no aplicado).** Mirar `resp.StatusCode` y tratar `>= 400` como
`Info`. Es un cambio de texto, no de estructura: por eso no entra en un
refactor que mueve código.

---

### BUG-3 — La URL de layout mal formada entraba en panic (LOW)

**Dónde:** `internal/doctor/doctor.go:120-135` (antes:
`cmd/argosctl/cmd_doctor.go:104-115`).

**Qué se rompe.** El código anterior descartaba el error de la construcción de
la petición:

```go
req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ..., nil)
if resp, lerr := http.DefaultClient.Do(req); lerr == nil {
```

Con una `layout.url` que no se puede parsear, `NewRequestWithContext` devuelve
`req == nil` y el error; `Do(nil)` entra en panic (`nil` pointer
dereference). El doctor se caía entero.

**Por qué importa.** Un doctor que se cae no dice nada: el operador pierde
todas las secciones, incluidas las que sí sabían contestar.

**Cómo se reproduce.** `layout.url: "://no-es-una-url"` en la config.

**Arreglo (aplicado).** El error de la petición se trata como "no
responde": el mismo `Info` que da un servicio caído. El panic no vuelve a
poder ocurrir y el texto de la línea no cambia.

---

### BUG-4 — La línea de `device` salía sin símbolo (LOW)

**Dónde:** `internal/doctor/doctor.go:162-164` (antes:
`cmd/argosctl/cmd_doctor.go:149-152`).

**Qué se rompe.** La línea de `device` era la única del informe sin veredicto:

```go
fmt.Printf("device   %s → %s (embed %s, rerank %s)\n", ...)
```

Con el modelo de datos nuevo (`Check{Label, Text, Status}`) toda línea lleva
símbolo, y `device` es un `OK`: dice qué GPU usaría el modo `auto`.

**Por qué importa.** Poco: el contenido y la posición del texto no cambian.
Lo que cambia es que ahora la línea se parece a las otras once.

**Arreglo (aplicado).** `device` es un `Check` con `Status: OK` y el CLI le
pone su `✓`. Es la única diferencia de salida de este refactor, y es
deliberada: el modelo de datos no tiene cómo expresar "una línea sin
veredicto" y el encargo da a `device` un estado `OK`.

---

### BUG-5 — `ortLib` queda copiado en dos paquetes (LOW)

**Dónde:** `internal/doctor/doctor.go:193-199` y
`cmd/argosctl/cmd_index_probe.go:110-116`.

**Qué se rompe.** El helper `ortLib` (el runtime embebido le gana al del
sistema) estaba en `cmd/argosctl` y el doctor lo necesita. Un paquete de
`internal/` no puede importar `cmd/`, así que el helper se copió como
privado.

**Por qué importa.** Es la clase de duplicación que `internal/wiring` ya
resolvió para otras siete copias: el día que la regla del runtime cambie, hay
que cambiarla en dos lugares.

**Cómo se reproduce.** Buscar `ortLib` en el repo.

**Arreglo (no aplicado).** El lugar natural es `internal/embed`, que ya
resuelve el runtime (`embed.DiscoverRuntime`): `embed.OrtLibrary(cfg)` sería
una función con nombre y los dos paquetes la llamarían. Toca la API de
`internal/embed` y su README, así que no entra en este refactor.

---

## Refactors aplicados (no propuestos)

Este ciclo **no** es una tanda de lectura: el paquete `internal/doctor` es
nuevo y el CLI lo usa.

1. **La lógica de diagnóstico sale del CLI.** `cmd/argosctl/cmd_doctor.go`
   pasa de 185 a 45 líneas: parsea flags, carga la config, pide el informe y
   lo imprime.
2. **El paquete devuelve datos.** `Run(cfg) []Check` no imprime un solo
   caracter: el CLI traduce `Status` a símbolo.
3. **Las sondas se prueban sin capturar stdout.** `internal/doctor` tiene
   tests propios: las nueve secciones, un home que no se puede escribir, una
   URL de Qdrant inválida y un puerto cerrado.
4. **`ensureWritable` es privado del paquete.** Antes era un helper del CLI
   que sólo usaba el doctor.
5. **`orNone`, `orNoneList` y `containsString` se copiaron como privados.**
   `doctor` no importa `cmd`; los helpers de presentación que el informe
   necesita viven con el informe. `orNone` sigue en `cmd/argosctl` porque
   `cmd_db.go` lo usa.
