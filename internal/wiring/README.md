# `internal/wiring`

## Qué es y por qué existe

El **composition root compartido**: el único lugar donde se arma el motor de
búsqueda y se abre el store de vectores.

Existía porque las dos entradas del proyecto (`cmd/argosd` y `cmd/argosctl`)
armaban lo mismo a mano y las copias se divergían: el store de vectores se
abría en **nueve lugares** (ocho en `argosctl`, uno en `argosd`), cada uno con
su propio `SplitHostPort` + `Atoi` + `NewWithREST`, y el almacén de modelos se
construía en **siete** lugares más (nueve chamadas contando las que pasan por
newStore). Cuando una de esas copias cambia, las otras quedan viejas: el
daemon cargaba el catálogo del usuario mientras el CLI lo aplicaba de otra
manera.

Acá no hay reglas de negocio: sólo se conectan las piezas que los dominios
definen. Los valores (qué modelo, qué dims, qué thread) siguen saliendo de la
configuración; el catálogo, del registro; el runtime de ONNX, de
`internal/runtime`.

Los tres constructores:

| Constructor | Qué arma |
|---|---|
| `OpenStore` | la conexión a Qdrant |
| `OpenModels` | el almacén de modelos instalados bajo `<home>/models` |
| `Open` | el catálogo, el store, el motor y las fábricas de embedder/reranker |

Ver también: `bugs.md` — los hallazgos de este módulo y las diferencias de
comportamiento que dejó el refactor; `tests.md` — qué cubre cada test.

## Qué NO hace

- **No decide qué modelo se usa.** Eso lo dicen la configuración
  (`defaults.embedding`) y el catálogo (`internal/registry`).
- **No indexa ni busca.** Eso es `internal/ingest` e `internal/service`.
- **No implementa el store ni el embedder.** Los adapters son
  `internal/store/qdrant`, `internal/embed` e `internal/rerank`; acá sólo se
  eligen y se conectan.
- **No es un contenedor de dependencias.** No hay registro de tipos, ni
  inyección por reflexión, ni ciclo de vida automático: tres funciones y un
  `App` whose `Close` suelta lo que abrió.
- **No valida la configuración.** `config.Validate` es de `internal/config` y
  se llama antes, en cada entrada.
- **No reintenta.** Si Qdrant no está, `OpenStore` no lo comprueba: la
  conexión gRPC es perezosa y el error aparece en la primera consulta.

## Features

### `OpenStore(cfg)`

- **Entrada:** la `config.Config` del proceso.
- **Salida:** un `*qstore.Store` conectado a `qdrant.url` (host y puerto),
  con la URL REST y el path de snapshots que dice la config.
- **Errores:** `qdrant.url debe ser host:puerto: …` si la URL no tiene
  `host:puerto`, y `qdrant.url: …` si el puerto no es un número. Los dos
  llevan `ErrInvalidURL`.

```go
st, err := wiring.OpenStore(cfg)
if err != nil {
    return err
}
defer st.Close()
```

La conexión gRPC es perezosa: abrir el store contra un puerto cerrado **no**
falla; el error aparece en la primera llamada al store. Es el
comportamiento de siempre, sin cambios.

### `OpenModels(cfg)`

- **Entrada:** la `config.Config` del proceso.
- **Salida:** un `*models.Store` con raíz en `<paths.home>/models`.
- **Errores:** ninguno. El store no toca el disco al construirse.

```go
store := wiring.OpenModels(cfg)
if _, ok := store.Status(m.Task, m.ID); !ok {
    return fmt.Errorf("%s no está instalado (argosctl models install %s)", m.ID, m.ID)
}
```

### `Open(cfg)`

- **Entrada:** la `config.Config` del proceso.
- **Salida:** un `*App` con el motor (`service.Engine`) y el store.
- **Errores:** los del catálogo (`registry.LoadEffective`) y los de
  `OpenStore`.

```go
app, err := wiring.Open(cfg)
if err != nil {
    return err
}
defer app.Close()
```

Las fábricas que arma son las mismas en las dos entradas: el embedder y el
reranker se construyen con el modelo del catálogo, el runtime que resuelve
`internal/runtime` y los recursos que dice la config.

### `App.Close()`

- **Entrada:** la app.
- **Salida:** `nil`.
- **Errores:** el de `Store.Close()` (el del cierre de la conexión gRPC).

Cierra el motor (los modelos residentes) y después el store. Sobre una `App` nil
no hace nada: un `defer app.Close()` antes de chequear el error es seguro.

## Cómo lo consume otro módulo

```go
// Store de vectores.
func OpenStore(cfg config.Config) (*qstore.Store, error)

// Almacén de modelos instalados.
func OpenModels(cfg config.Config) *models.Store

// Catálogo + store + motor.
func Open(cfg config.Config) (*App, error)

// App es lo que una entrada de larga vida necesita.
type App struct {
    Engine *service.Engine
    Store  *qstore.Store
}

func (a *App) Close() error

// ErrInvalidURL marca una qdrant.url que no es "host:puerto".
var ErrInvalidURL = errors.New("qdrant.url")
```

Quién lo usa hoy:

| Quién | Qué usa |
|---|---|
| `cmd/argosd` | `Open` y `App.Close` |
| `cmd/argosctl` | `Open` (motor local de `search`), `OpenStore` y `OpenModels` |

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `wiring.go` | 129 | El composition root: abre el store, el almacén de modelos y arma el motor con sus fábricas de embedder y reranker | `OpenStore`, `OpenModels`, `Open`, `App`, `App.Close`, `ErrInvalidURL` | `internal/config`, `internal/embed`, `internal/models`, `internal/registry`, `internal/rerank`, `internal/runtime`, `internal/service`, `internal/store/qdrant` |

## Decisiones

### Un composition root y no un contenedor de dependencias

- **Por qué:** el problema eran nueve copias de la misma secuencia de cinco
  líneas. Un contenedor lo resolvería con más maquinaria y el mismo resultado.
- **Alternativa descartada:** un paquete `di` con registro de tipos por
  reflexión. Go no tiene las primitivas y el resultado sería menos legible que
  el cableado explícito.
- **Costo:** el que quiera otra implementación del store tiene que escribir su
  propio `App`: el paquete no es extensible por configuración.

### La ruta del runtime se pasa explícita

- **Por qué:** el CLI traducía la ruta por defecto a `""` para que el binding
  descubriera solo. `runtime.InitORT` con `""` vuelve a descubrir **desde el
  entorno**, no desde la config; pasar la ruta explícita es lo que respeta
  `paths.home`. El daemon ya lo hacía así.
- **Alternativa descartada:** dejar el helper ortLib del CLI y usarlo en las
  dos entradas.
- **Costo:** el motor local del CLI ahora resuelve el runtime por
  `paths.home` y no por la variable de entorno. Es la misma regla que el
  daemon.

### `GPUIndex: -1` en las dos fábricas

- **Por qué:** el daemon pasaba `-1` (que deja que `resources.Best` elija la
  GPU dedicada) y el CLI no pasaba el campo, así que quedaba en `0` (la
  primera). Con una sola GPU no hay diferencia; con varias y una integrada
  primero, el daemon y el CLI elegían tarjetas distintas.
- **Alternativa descartada:** dejar cada entrada con su valor, o sea mantener
  la divergencia dentro del cableado unificado.
- **Costo:** el motor local del CLI ahora elige la misma GPU que el daemon.
  Con más de una GPU y una integrada primera, cambia la tarjeta que usa el
  camino de respaldo.

### Un solo mensaje de "no está instalado"

- **Por qué:** el daemon decía `%s no está instalado` y el CLI `%s no está
  instalado (argosctl models install %s)`. El segundo dice qué hacer, y en el
  daemon también sirve: el operador puede instalar el modelo que falta.
- **Alternativa descartada:** dos mensajes según la entrada.
- **Costo:** es el único cambio de comportamiento del refactor, y es un
  cambio de texto a favor del usuario.

### El store se abre sin comprobar que Qdrant esté

- **Por qué:** el cliente gRPC conecta de forma perezosa; una comprobación
  extra sería una conexión de red en cada arranque, y el error real ya llega
  en la primera consulta con un mensaje mejor.
- **Alternativa descartada:** un `Health` al abrir, para fallar rápido.
- **Costo:** `Open` puede devolver una app que no va a poder buscar. El
  primer `search` es el que lo dice.

### `Close` cierra el motor antes que el store

- **Por qué:** los modelos residentes hablan con el store al cerrarse; si el store
  ya estuviera cerrado, el cierre de un modelo fallaría.
- **Alternativa descartada:** cerrar el store primero.
- **Costo:** ninguno observable.
