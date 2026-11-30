# internal/embed

## Qué es y por qué existe

Convierte texto en vectores. El módulo esconde la familia del modelo: quien
llama nunca arma prefijos ni sabe qué runtime corre por debajo.

Eso importa porque un prefijo `"query: "` que falta no produce un error: el
modelo sigue devolviendo un vector, sólo que otro. La búsqueda se degrada en
silencio y nadie se entera hasta que un resultado desaparece del ranking.

La implementación de hoy corre un export ONNX de un encoder/decoder de
transformers sobre ONNX Runtime, a través del binding `onnxruntime_go`.

Instalación: no hay nada que instalar — el módulo abre el modelo que ya está en
`$ARGOS_HOME/models` y usa el runtime de `$ARGOS_HOME/runtime`, o el del sistema
si no hay ninguno; quien instala los modelos es `argosctl install` y quien
descarga el runtime es el compose o el paquete.

### Estado

- Cobertura: 36.3 % de las sentencias del paquete sin cargar el modelo, y 75.4 %
  con el modelo instalado (los tests que lo necesitan skipean sin
  `ARGOS_TEST_MODEL_DIR`).
- Tests: `go test ./internal/embed/ -cover -count=1`.
- Bugs abiertos: ver `bugs.md`.
- Tests y huecos: ver `tests.md`.

## Qué NO hace

- No decide qué modelo se usa: eso es de `internal/registry` y del catálogo.
- No trocea los documentos: `internal/chunk` arma los pasajes y
  `internal/ingest` los indexa.
- No busca: el store y el servicio comparan vectores, este módulo sólo los
  produce.
- No reordena: `internal/rerank` es otro módulo.
- No inicializa el entorno de ONNX Runtime: eso vive en `internal/runtime` y lo
  comparte con `internal/rerank`. Los dos llaman a `runtime.InitORT` y a
  `runtime.DiscoverRuntime`, porque el entorno de ONNX Runtime acepta una sola
  inicialización por proceso y la biblioteca que gana es la del primero que
  abre una sesión.
- No comparte el **ciclo de vida de la sesión** con `internal/rerank`: cada
  módulo abre y cierra la suya (`NewORT` acá, `New` en rerank). La duplicación
  es real y está medida: el bloque de opciones de sesión, hilos y optimización
  de grafo es el mismo texto en los dos archivos (46 tokens idénticos), y el
  bloque de armado de tensores (`input_ids`, `attention_mask` y `Destroy`) se
  repite. `dupl` los marca como clones cruzados: `ort.go:188-192` duplica
  `rerank.go:148-152` (el bloque de hilos de la sesión) y `ort.go:257-261`
  duplica `rerank.go:824-828` (la selección de GPU). Unificarlo es la fase F2
  del plan de refactor; hoy está duplicado a propósito de los dos módulos y el
  error se paga una vez, no dos.

## Features

### Pooling

- **Entrada:** la matriz de estados ocultos de los tokens, `[tokens x dims]`.
- **Salida:** un vector `float32` de `dims` componentes, normalizado a norma 1.
- **Modos:** `last_token` (el último token real, el que usa Qwen3),
  `mean` (promedio de los tokens reales) y `cls` (el primero).
- **Errores:** ninguno: un modo desconocido cae a `last_token` en vez de
  devolver un vector vacío.
- El truncado Matryoshka (Qwen3 conserva ~99 % de la calidad de búsqueda con
  la mitad de las dimensiones) se aplica **después** del pooling y el vector
  se renormaliza, que es el uso documentado.

### Prefijos e instrucción

- **Entrada:** el texto y la configuración de la familia.
- **Salida:** el texto que realmente entra al modelo.
- **Reglas:** el passage lleva el prefijo de passage; el query lleva el
  prefijo de query, salvo que la familia defina una instrucción, y en ese
  caso la instrucción gana: `"Instruct: <instruccion>\nQuery: <texto>"`.
- **Errores:** ninguno en el armado; el texto vacío o que no tokeniza a nada
  se rechaza con `embed: empty input`.

### Batching

- **Entrada:** una lista de pasajes.
- **Salida:** un vector por pasaje, en el orden de la entrada.
- Con `BatchSize > 1` los pasajes se agrupan por largo de token y cada
  grupo se pasa en una sola corrida, sin padding; con `BatchSize <= 1` se
  embebe de a uno.
- **Errores:** propaga los del runtime.

### Truncado

El input **no** se corta: si el pasaje tiene más tokens que `MaxTokens`, el
embedder **devuelve un error** en vez de truncar en silencio.

El recorte silencioso era un bug (ver `bugs.md`, el ALTO): dos pasajes que
sólo diferían después del corte llegaban al modelo como la misma secuencia y
salían con **el mismo vector**, bit a bit. Dos documentos distintos, un
punto en el espacio, indistinguibles en el ranking. Cortar en silencio hacía
que el vector mintiera sobre el texto que representa.

El error dice cuántos tokens tenía el pasaje y cuál era el límite, y el
indexador le agrega el archivo y el chunk (`internal/ingest`).

`MaxTokens` sale del `max_tokens` del catálogo, así que ese número tiene que ser
el que **el export de ONNX aguanta**, no el del paper. Para
`qwen3-embed-0.6b` el export acepta 4096: por encima, el nodo `Tile` de la
máscara de atención pide más de 4 GiB y el runtime falla o el proceso se
cuelga (medido el 2026-11-19; ver `bugs.md`). `config.Validate` rechaza un
`chunking.max_tokens` mayor que ese límite, para que el chunker no produzca
pasajes que el embedder va a rechazar.

Hay otro truncado en el módulo, que sí es correcto: el **Matryoshka**, que
recorta el vector ya pooled a `dims` y lo renormaliza (ver abajo).

### Runtime y proveedor

- `DiscoverRuntime` resuelve la biblioteca de ONNX Runtime: primero la
  variable de entorno `ARGOS_ORT_LIB`, después la copia que viene bundled
  bajo `$ARGOS_HOME/runtime`, y por último la del sistema. La resolución vive
  en `internal/runtime`; acá es un reenvío.
- `attachProvider` elige el execution provider según el dispositivo
  detectado: CUDA, ROCm u OpenVINO; con `device: cpu` no busca GPU, y con
  `device: gpu` falla si no hay ninguna en vez de correr en CPU sin avisar.
- `AvailableProviders` lista los providers que el runtime de esta máquina
  puede cargar de verdad.

## Cómo lo consume otro módulo

```go
// La interfaz que usan el indexador y la búsqueda.
type Embedder interface {
	Dim() int
	Name() string
	MaxTokens() int
	EmbedPassages(ctx context.Context, texts []string) ([][]float32, error)
	EmbedQuery(ctx context.Context, text string) ([]float32, error)
}
```

```go
// La implementación concreta.
func NewORT(opts ORTOptions) (*ORT, error)
func DiscoverRuntime(home string) string
func AvailableProviders(libraryPath string) ([]string, error)
```

```go
// El error que devuelve cuando el texto no entra.
type TooLongError struct {
	Label     string // "passage" o "query"
	Index     int    // posición en el lote, o -1
	Tokens    int
	MaxTokens int
}

func (e *TooLongError) Error() string
func (e *TooLongError) OverLimitIndex() int
```

- `ORTOptions` lleva el path del modelo, el del tokenizer, la biblioteca del
  runtime, el nombre, las dimensiones, `MaxTokens`, el modo de pooling, la
  instrucción de query, los prefijos (`registry.Prefixes`), los hilos, el
  `BatchSize`, el dispositivo, el índice de GPU y `CPUArena` (el arena de CPU de ONNX: apagado por
  defecto, porque nunca devuelve memoria al sistema y `unload` no baja el RSS).
- `NewORT` puede fallar por: tokenizer ilegible, modelo ilegible, modelo sin
  salida `last_hidden_state`, dimensión pedida mayor que la del modelo, o
  runtime que no se puede inicializar.
- `Close` destruye la sesión, el tokenizer y los tensores de la caché KV.
- `Provider` informa el execution provider que quedó en uso.
- `CountTokens` cuenta los tokens de un texto con el mismo tokenizer, para
  que el indexador no cargue un segundo tokenizer sólo para trocear.
- `OverLimitIndex` le dice al indexador cuál de los pasajes del lote fue el
  que no entró, para que pueda nombrar el chunk.
- Estado propio: ninguno en disco. La sesión vive en memoria y los tensores
  de la caché KV se liberan en `Close`. La caché tiene un tope de **4**
  tamaños de lote: el que se desaloja es el menos usado recientemente y
  sus tensores se destruyen con `Destroy` (esa memoria vive fuera del heap
  de Go, así que el guard de RAM no la ve).

Los que lo usan hoy: `cmd/argosd`, `cmd/argosctl` y `cmd/embedspike`.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `embed.go` | 22 | La interfaz `Embedder`: el contrato que ven el indexador y la búsqueda. | `Embedder` | — (sólo stdlib) |
| `kvcache.go` | 81 | La caché de tensores KV: tope de `kvCacheCap` tamaños de lote y desalojo del menos usado recientemente. | — (todo privado) | — (sólo stdlib) |
| `ort.go` | 687 | La implementación sobre ONNX Runtime: sesión, tensores, batching, pooling y el error de truncado. | `ORT`, `ORTOptions`, `TooLongError`, `NewORT`, `DiscoverRuntime` | `internal/registry`, `internal/resources`, `internal/runtime` |
| `probe.go` | 39 | `AvailableProviders`: qué execution providers puede cargar este runtime. | `AvailableProviders` | — (sólo `onnxruntime_go`) |

### Bloques de `ort.go`

| Bloque | Qué resuelve |
|---|---|
| `NewORT` | Abre el modelo, deduce la dimensión, arma la sesión y deja lista la caché KV. |
| `attachProvider` | Traduce `Device` y `GPUIndex` a un execution provider; con `gpu` y sin GPU falla en vez de caer a CPU. |
| `encode` | Tokeniza y **se niega a truncar**: devuelve `TooLongError` con los tres números que el indexador necesita. |
| `kvFor` | Cachea los tensores vacíos de la KV por tamaño de lote, con desalojo LRU y tope de `kvCacheCap`. |
| `EmbedPassages` | El camino de entrada: en lotes de `BatchSize` o de a uno. |
| `embedSequential` | El camino de a uno, con el prefijo de passage. |
| `embedBatch` | El camino en lote: tokeniza todo, agrupa por largo y corre un forward pass por grupo. |
| `groupByLength` / `embedGrouped` | Agrupa las filas por largo de token y reensambla los vectores en el orden de la entrada. |
| `runGroup` | Un forward pass con filas del mismo largo: sin padding, máscara en uno y posiciones desde cero. |
| `embedOne` | Un forward pass de una sola fila, con los tensores de entrada creados y destruidos en el momento. |
| `pool` | Reduce la matriz de tokens a un vector, recorta a Matryoshka y normaliza a norma 1. |
| `Close` / `Provider` | Liberan la sesión, el tokenizer y los tensores; informan el provider en uso. |
| `TooLongError` | El error tipado del truncado, con la posición del input culpable. |

## Decisiones

### La interfaz esconde los prefijos

- **Por qué:** un prefijo que falta no falla, degrada. Si el llamador lo
  arma, cada llamador puede olvidarse.
- **Alternativa descartada:** que el catálogo le pase el prefijo ya armado a
  cada consumidor. Se descartó porque duplica la regla en tres lugares.
- **Costo:** un modelo con una familia rara necesita un caso en el embedder,
  no sólo una entrada de catálogo.

### Sólo se pide `last_hidden_state`

- **Por qué:** el export también devuelve 56 tensores `present.*` con la
  caché KV. Pedirlos obliga al runtime a materializar ~180 MB por secuencia
  de 800 tokens que nadie lee.
- **Alternativa descartada:** pedirlos y usar la caché entre chamadas. Se
  descartó porque el export está compilado como un solo paso.
- **Costo:** la caché KV se alimenta con tensores vacíos y se descarta.

### El truncado Matryoshka va después del pooling

- **Por qué:** es el uso documentado de Qwen3: se embebe a 1024 dimensiones,
  se recorta y se renormaliza.
- **Alternativa descartada:** truncar la matriz de tokens antes del pooling.
  Se descartó porque el modelo no fue entrenado así.
- **Costo:** el vector recortado no es el mismo que el del modelo nativo, así
  que los índices tienen que usar siempre las mismas dimensiones.

### El batching agrupa por largo de token

- **Por qué:** el export cuantiza de forma dinámica (int8), así que la
  escala se calcula sobre el tensor completo. Rellenar a la derecha cambia
  el ancho, cambia las escalas y cambia el vector de los tokens reales: el
  mismo pasaje embebido con `BatchSize=1` y con `BatchSize=N` daba vectores
  distintos (coseno 0.88-0.97). Agrupando por largo de token cada tensor
  es exacto y el resultado coincide con el del camino secuencial
  (coseno 1.000000 medido).
- **Alcance:** cierra el eje del padding, no el de la convivencia. El
  export calcula una sola escala de cuantización por forward pass, así que
  dos filas que comparten forward pass se contaminan igual, aunque midan
  lo mismo (coseno 0.925 medido). Ver `bugs.md`.
- **Alternativa descartada:** rellenar con `attention_mask=0`, con
  contenido real o a la izquierda. Descartadas: el ancho del tensor sigue
  cambiando las escalas (medido: 0.933 a 0.949). Ver `bugs.md`.
- **Costo:** un forward pass por grupo de largos distintos, en vez de uno
  por lote. Consecuencia: la ventaja del batching es menor y depende de
  cuántos textos comparten largo.

### El entorno de ONNX Runtime se inicializa en un solo lugar

- **Por qué:** la biblioteca C de ONNX Runtime acepta una sola inicialización
  por proceso. Dos inicializaciones independientes (una por módulo) dejaban
  que el orden de carga decidiera si la app arrancaba.
- **Alternativa descartada:** un `sync.Once` por módulo. Se descartó porque
  un fallo congelaría el error para todo el proceso: el siguiente llamador
  puede conocer una biblioteca que sí funciona.
- **Costo:** `embed` y `rerank` dependen de `internal/runtime` para el
  arranque. Es una dependencia de una hoja, no un ciclo.

### La sesión no se comparte con `internal/rerank`

- **Por qué:** un `runtime.Session` común (F2 del plan de refactor) es el
  camino, pero unificar los dos ciclos de vida nativos en una sola ronda
  toca dos lugares donde un `Close` mal hecho filtra memoria, y hoy no hay
  una red de tests que cubra ambos a la vez.
- **Alternativa descartada:** que `rerank` reuse el embedder o al revés. Se
  descartó porque son modelos y contratos distintos.
- **Costo:** la duplicación queda explícita y documentada: 46 tokens
  idénticos en el bloque de opciones de sesión e hilos, y el bloque de
  tensores repetido en los dos archivos.
