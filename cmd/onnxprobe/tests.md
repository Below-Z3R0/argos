# Tests — cmd/onnxprobe

> **Sin tests: es una sonda manual.** El paquete tiene un solo archivo
> (`main.go`, 41 líneas) y ninguna suite. Verificarse es correr el comando.

## Cómo verificarlo

```bash
# 1. sin argumento: uso y código de salida 2
onnxprobe
echo $?

# 2. con un modelo real: las entradas y las salidas del modelo
onnxprobe ~/models/qwen3-embed-0.6b/model.onnx

# 3. con la biblioteca embebida de Argos, si la hay
ARGOS_ORT_LIB=~/argos/runtime/onnxruntime-1.31/lib/libonnxruntime.so \
  onnxprobe ~/models/qwen3-embed-0.6b/model.onnx
```

## Qué se mira

| Qué | Cómo se comprueba |
|---|---|
| Que el runtime inicializa | no sale el mensaje `init:` en stderr y el código de salida es 0 |
| Que el modelo se inspecciona | no sale el mensaje `info:` en stderr |
| Que las entradas son las esperadas | la lista `ENTRADAS` tiene los nombres de los tensores de entrada |
| Que las salidas son las esperadas | la lista `SALIDAS` tiene el tensor de estado final |

## Qué NO está cubierto

- **La inicialización del runtime**: si la biblioteca no se puede cargar, sale
  con código 1 y un mensaje; se comprueba a mano.
- **El modelo inexistente o corrupto**: sale con código 1 y el mensaje
  `info:`; se comprueba a mano.
- **El embedder que consume esta información**: eso lo testea
  `internal/embed`, que tiene su propia suite.
