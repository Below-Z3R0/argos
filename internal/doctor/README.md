# `internal/doctor`

## Qué es y por qué existe

El **diagnóstico del entorno**: sondea la configuración, las rutas que ella
apunta, el catálogo de modelos, los modelos instalados, Qdrant, el layout
opcional, los providers de ONNX, la GPU y Docker, y devuelve **qué encontró**
sin imprimir nada.

Existía porque esas sondas vivían en `cmd/argosctl/cmd_doctor.go`: 145 líneas
que mezclaban dos cosas —**sondear** el entorno y **formatear** cada resultado
con su símbolo— y que sólo se podían probar capturando stdout. Una sonda que
no se puede probar sin capturar la salida es una sonda que se rompe en
silencio: el día que Qdrant cambia un mensaje, nadie se entera salvo que
alguien esté mirando la terminal.

Acá el paquete devuelve datos y el comando decide cómo se ven:

```go
for _, c := range doctor.Run(cfg) {
    fmt.Printf("%-8s %s %s\n", c.Label, symbol(c.Status), c.Text)
}
```

Ver también: `bugs.md` — los hallazgos de este módulo y las decisiones que
tomó el refactor; `tests.md` — qué cubre cada test.

## Qué NO hace

- **No imprime.** Ni un `fmt.Printf`: el paquete devuelve `[]Check` y el CLI
  los imprime. Un paquete que imprime no se puede testear ni reutilizar.
- **No decide si el diagnóstico es un problema.** Devuelve el estado de cada
  sonda (`OK`, `Fail`, `Info`) y que el CLI lo traduzca a un código de salida.
- **No repara nada.** No crea directorios, no instala modelos, no arranca
  servicios: informa.
- **No es el CLI.** `cmd/argosctl` sigue siendo el que parsea flags, lee la
  config e imprime; acá sólo vive el **qué** se comprueba.
- **No valida la configuración del usuario.** `config.Validate` es de
  `internal/config`; acá se llama para informar, no para corregir.

## Features

### `Run(cfg)`

- **Entrada:** la `config.Config` del proceso.
- **Salida:** un `[]Check`, en el orden en que un operador los lee: config,
  home, vault, catálogo, embedding, reranker, qdrant, layout, runtime, gpu,
  device, docker.
- **Errores:** ninguno. `Run` no falla: lo que no se puede comprobar sale como
  `Fail` o como `Info`, con el motivo en el texto.

```go
checks := doctor.Run(cfg)
for _, c := range checks {
    switch c.Status {
    case doctor.OK:
        // ✓
    case doctor.Fail:
        // ✗
    case doctor.Info:
        // ·
    }
}
```

### `Check` y `Status`

- **Entrada:** ninguna: son los datos que devuelve `Run`.
- **Salida:** `Check{Label, Text, Status}`. `Label` es la sección
  (`"home"`, `"qdrant"`…), `Text` es el valor y `Status` el veredicto. El
  símbolo **no** está en el texto: el que lo decide es el que imprime.
- **Errores:** ninguno.

`Status` tiene tres valores:

| Estado | Qué significa |
|---|---|
| `OK` | lo que la sonda buscaba está y funciona |
| `Fail` | hay algo que hay que arreglar |
| `Info` | ni bien ni mal: un dato que el operador tiene que saber |

### Las sondas, una por una

| Etiqueta | Qué comprueba | Texto |
|---|---|---|
| `config` | que la config cargada sea válida | `válida` o el error de `Validate` |
| `home` | que el home exista y se pueda escribir (un temporal dentro) | la ruta o el error |
| `vault` | que el vault exista y sea un directorio | la ruta, el error o `no es un directorio` |
| `catálogo` | que el catálogo se pueda cargar | el error de `LoadEffective` |
| `embedding`, `reranker` | que el modelo por defecto de cada task esté instalado | `<id> instalado`, `<id> no instalado (argosctl models install <id>)` o el error |
| `qdrant` | que el store conteste y que la colección tenga los dims de la config | `<url> · <colección> (<dims> dims, quant <q>)`, el error o `<url>: colección <c> todavía no existe` |
| `layout` | que el servicio opcional de layout conteste | `<url> (<modo>)` o `<url> no responde (opcional; se usa pdftotext)` |
| `runtime` | qué execution providers puede cargar este build de ONNX | `EP disponibles: <lista>` o el error |
| `gpu` | qué GPUs ve el sistema | `card0 <vendor> <integrada|dedicada> · driver <d> · <provider> (<EP>)` o `ninguna detectada (CPU)` |
| `device` | qué GPU usaría el modo `auto` | `<vendor> → <provider> (embed <x>, rerank <y>)` |
| `docker` | si hay `docker` en el PATH | la ruta o `no encontrado (normal dentro de un contenedor; los límites del host no aplican)` |

Las sondas opcionales (`layout`, `docker`) y las que informan de un estado
normal (`qdrant` antes del primer indexado) son `Info`: no son un fallo.

### El silencio de la URL inválida

`qdrant.url` mal formada **no se reporta**. El parseo de la URL vivía aparte
en `internal/wiring` y su error se ignoraba; `Run` conserva ese silencio con
`errors.Is(serr, wiring.ErrInvalidURL)`. Una URL rota no es un problema del
entorno: es un problema de la config, que `config.Validate` ya dice.

## Cómo lo consume otro módulo

```go
// Run sondea el entorno y devuelve lo que encontró.
func Run(cfg config.Config) []Check

// Check es una línea del informe.
type Check struct {
    Label  string
    Text   string
    Status Status
}

// Status es el veredicto de una sonda.
type Status int

const (
    OK Status = iota
    Fail
    Info
)
```

Quién lo usa hoy:

| Quién | Qué usa |
|---|---|
| `cmd/argosctl` | `Run` en el subcomando `doctor` |

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `doctor.go` | 226 | Las sondas del entorno: config, home, vault, catálogo, modelos, Qdrant, layout, providers de ONNX, GPU y Docker | `Run`, `Check`, `Status`, `OK`, `Fail`, `Info` | `internal/config`, `internal/embed`, `internal/registry`, `internal/resources`, `internal/runtime`, `internal/wiring` |

## Decisiones

### El paquete devuelve datos y el CLI imprime

- **Por qué:** la razón del refactor. Con los datos afuera, las sondas se
  pueden testear sin capturar stdout, y el mismo informe puede servirse por
  JSON o por un `TUI` sin tocar las sondas.
- **Alternativa descartada:** que el paquete imprima y que el CLI loieri. Los
  tests del CLI capturan stdout, y eso ata el formato a los tests.
- **Costo:** el CLI tiene que traducir `Status` a un símbolo. Es una línea y
  es el formato del comando, no del dominio.

### El símbolo no está en el texto

- **Por qué:** `Check.Text` es el **valor** (`"válida"`, `"/home/user"`,
  `"qwen3-embed-0.6b no instalado"`). El símbolo es de quien imprime: el
  mismo dato sirve para una tabla, para un JSON o para un color.
- **Alternativa descartada:** meter el `✓` en el texto. Mezcla el dato con su
  presentación y rompe cualquier consumidor que no quiera el símbolo.
- **Costo:** el CLI tiene que saber qué símbolo va con qué estado.

### El texto y el orden no cambian

- **Por qué:** los tests de `cmd/argosctl` capturan stdout y afirman
  subcadenas exactas (`"home     ✗"`, `"✓ válida"`). Son el contrato del
  comando y este refactor no los toca.
- **Alternativa descartada:** "mejorar" los textos mientras se movía el código.
- **Costo:** algunos textos son (o parezcan) redundantes, y el que quiera
  cambiarlos tiene que cambiar los tests con ellos.

### La URL inválida se sigue callando

- **Por qué:** `wiring.ErrInvalidURL` marca una `qdrant.url` que no es
  `host:puerto`, que es distinto de "Qdrant no contesta". Antes de este
  refactor el doctor no lo reportaba y `db rm` sí lo hace: cada comando
  decide qué le importa.
- **Alternativa descartada:** reportar la URL inválida como `Fail` porque
  "es un error". Cambiaría la salida del comando.
- **Costo:** una config con la URL rota no produce línea de qdrant: el
  operador tiene que mirar el error de `config` y el de la config cargada.

### Las sondas que no se pueden hacer no son un error del paquete

- **Por qué:** `Run` no devuelve error. Un Qdrant caído es un dato del
  entorno, no un fallo del diagnóstico: el CLI decide si eso es un problema.
- **Alternativa descartada:** `Run(cfg) ([]Check, error)`. El único error
  posible —el catálogo— ya es una línea del informe, con su texto.
- **Costo:** el que quiera abortar ante un fallo tiene que mirar los
  `Status`, no el error de la llamada.
