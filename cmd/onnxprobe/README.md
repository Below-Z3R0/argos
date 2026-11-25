# cmd/onnxprobe — la sonda de modelos ONNX

> 41 líneas en un solo archivo (`main.go`). **No es parte del producto**: es
> una herramienta de desarrollo para inspeccionar un modelo.

## Qué es y por qué existe

`onnxprobe` imprime las entradas y las salidas de un modelo ONNX: los nombres,
las dimensiones y el tipo de dato de cada tensor. Existe para responder una
pregunta que aparece al integrar un modelo nuevo: **¿qué espera el modelo y
qué devuelve?**

El embedder de `internal/embed` tiene que nombrar los tensores de entrada y
leer los de salida; con un modelo que nombra sus entradas distinto de lo
esperado, el error aparece como "tensor inválido" sin decir cuál. Esta sonda
muestra los nombres reales y las formas, y con eso se escribe el código
correcto la primera vez.

## Qué NO hace

- **No embebe nada.** Solo describe el modelo: no lo ejecuta.
- **No valida el tokenizer.** Un modelo puede tener entradas correctas y un
  tokenizer incompatible.
- **No es una API.** Es un binario que se corre a mano y termina.
- **No es parte de la imagen de producción.** No lo compila el `make build`
  (que solo produce `argosctl`) ni aparece en el compose.

## Features

### Inspección del modelo

- **Entrada:** la ruta del modelo como argumento posicional, más la variable
  de entorno `ARGOS_ORT_LIB` para ubicar la biblioteca.
- **Salida:** dos listas, `ENTRADAS` y `SALIDAS`, con el nombre, las
  dimensiones y el tipo de dato de cada tensor.
- **Errores:** sin argumento, escribe el uso y sale con código 2; si la
  biblioteca no se puede inicializar o el modelo no se puede inspeccionar,
  sale con código 1.

### La biblioteca de ONNX Runtime

La ruta de `libonnxruntime.so` sale de `ARGOS_ORT_LIB`; si la variable no
está, se usa `/usr/lib/libonnxruntime.so`. Es la única diferencia con
`internal/embed`, que además busca la copia embebida bajo
`<home>/runtime`: la sonda no conoce el home, así que no puede buscarla.

### Formato de salida

Cada tensor en una línea, con el nombre en 16 columnas y después las
dimensiones y el tipo:

```
ENTRADAS
  input_ids       [1 512] int64
SALIDAS
  last_hidden_state [1 512 1024] float32
```

## Cómo lo consume otro módulo

Nadie lo importa: es la entrada. La sonda se corre desde la terminal, así que
en vez de la firma de una API esta sección dice de qué depende y con qué se
corre.

### Depende de

| Dependencia | Para qué |
|---|---|
| `onnxruntime_go` | `ort.SetSharedLibraryPath`, `ort.InitializeEnvironment`, `ort.GetInputOutputInfo` y `ort.DestroyEnvironment`: inicializar el runtime y leer la forma del modelo |

La biblioteca nativa (`libonnxruntime.so`) no es una dependencia de Go: se
resuelve en tiempo de ejecución, por `ARGOS_ORT_LIB` o por la ruta del
sistema.

### Con qué se corre

```bash
onnxprobe <modelo.onnx>
```

| Entrada | Default | Qué hace |
|---|---|---|
| argumento posicional | (obligatorio) | Ruta del modelo ONNX |
| `ARGOS_ORT_LIB` | `/usr/lib/libonnxruntime.so` | Ruta de la biblioteca de ONNX Runtime |

```bash
# con la biblioteca del sistema
onnxprobe ~/models/qwen3-embed-0.6b/model.onnx

# con la biblioteca embebida de Argos
ARGOS_ORT_LIB=~/argos/runtime/onnxruntime-1.31/lib/libonnxruntime.so \
  onnxprobe ~/models/qwen3-embed-0.6b/model.onnx
```

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `main.go` | 41 | Inicializa ONNX Runtime con la biblioteca elegida e imprime las entradas y las salidas del modelo con sus dimensiones y su tipo | El binario `onnxprobe`; nada importable (`package main`) | `onnxruntime_go` |

## Decisiones

### Una sola biblioteca: la del sistema o la de la variable de entorno

- **Por qué:** la sonda corre fuera del producto: no conoce el home y no
  puede buscar la copia embebida bajo `<home>/runtime`. La variable de
  entorno cubre el caso de quien la tiene a mano.
- **Alternativa descartada:** reutilizar `embed.DiscoverRuntime`, que además
  elegiría la versión más nueva de las que encuentra.
- **Costo:** si la biblioteca del sistema es más vieja que la que pide el
  binding, la sonda falla al inicializar y hay que pasar `ARGOS_ORT_LIB`.

### Imprime las formas, no las ejecuta

- **Por qué:** el objetivo es ver qué tensores espera el modelo. Ejecutarlo
  es trabajo del embedder, que ya lo hace.
- **Alternativa descartada:** un forward pass de prueba.
- **Costo:** la sonda no dice si el modelo funciona, solo cómo está hecho.
