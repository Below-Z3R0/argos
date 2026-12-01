# cmd/embedspike — la sonda de embeddings

> 135 líneas en un solo archivo (`main.go`). **No es parte del producto**: es
> una herramienta de desarrollo para comparar implementaciones.

## Qué es y por qué existe

`embedspike` embebe un conjunto fijo de textos y vuelca los vectores a un JSON,
para que una segunda implementación (por ejemplo Python con `onnxruntime`)
se pueda comparar contra la de Go. Nace de una pregunta concreta: **¿el
vector que produce Argos es el mismo que produce el otro runtime?** Sin una
sonda, la única forma de saberlo es leyendo el código de los dos lados.

El vector de referencia sale de `internal/embed`, o sea del mismo embedder que
usa el servicio: si la sonda y el producto divergen, la comparación no sirve
para nada.

## Qué NO hace

- **No indexa.** No escribe en Qdrant ni crea ninguna base: solo calcula
  vectores y los vuelca.
- **No es una API.** Es un binario que se corre a mano y termina.
- **No valida nada del catálogo.** El modelo, el tokenizer y la biblioteca se
  pasan por flag; no hay `registry.Load()` ni `config.Load()`.
- **No es parte de la imagen de producción.** No lo compila el `make build`
  (que solo produce `argosctl`) ni aparece en el compose.

## Features

### Texts de prueba y texto propio

Por defecto embebe tres frases fijas, en español e inglés, que comparten tema
(la indexación del vault) pero no son sinónimos: sirven para ver si dos
textos cercanos dan vectores cercanos y dos lejanos dan vectores lejanos.

Con `--text-file` se reemplaza el juego de prueba por un archivo con un texto
por línea; las líneas vacías se descartan.

- **Entrada:** `--model`, `--tokenizer`, `--lib`, `--out`, `--text-file`,
  `--dims`, `--pooling`, `--passage-prefix`, `--batch`.
- **Salida:** un JSON con `texts` y `vectors`, más las medidas por stdout.
- **Errores:** si faltan `--model`, `--tokenizer` o `--out`, el programa
  escribe el mensaje y sale con código 2; un fallo al abrir el modelo, al
  embedber o al escribir el JSON, sale con código 1.

### Cosenos entre los vectores

Antes de escribir el JSON, la sonda imprime el coseno de cada par de textos.
Es la lectura rápida: si dos frases equivalentes dan coseno 1.000000, el
embedding no distingue; si da 0.2, el modelo está degradado o el pooling
está mal.

### Tiempos y memoria

| Medida | Qué es |
|---|---|
| `load` | milisegundos hasta tener el embedder listo (carga del modelo y del tokenizer) |
| `embed` | milisegundos del paso de embedding de todos los textos |
| `ms/text` | el `embed` repartido por texto |
| `mem` | el pico de memoria del proceso, leído de `/proc/self/status` (`VmHWM`) |

El pico de memoria importa: es el número que hay que comparar contra el
presupuesto de RAM del modelo antes de indexar un corpus grande.

### JSON de salida

Un objeto con dos claves: `texts` (los textos que se embebieron) y `vectors`
(los vectores, en el mismo orden). El archivo es el que la otra
implementación lee para comparar.

## Cómo lo consume otro módulo

Nadie lo importa: es la entrada. La sonda se corre desde la terminal, así que
en vez de la firma de una API esta sección dice de qué depende y con qué flags
se corre.

### Depende de

| Dependencia | Para qué |
|---|---|
| `internal/embed` | `embed.NewORT` y `embed.ORTOptions`: el embedder que genera los vectores de referencia |
| `internal/registry` | `registry.Prefixes`: el prefijo de pasaje (e5 usa `passage: `) |

### Con qué flags se corre

```bash
embedspike --model /ruta/model.onnx --tokenizer /ruta/tokenizer.json \
           --out /tmp/vectores.json [flags]
```

| Flag | Default | Qué hace |
|---|---|---|
| `--model` | (obligatorio) | Ruta del `model.onnx` |
| `--tokenizer` | (obligatorio) | Ruta del `tokenizer.json` |
| `--lib` | (vacío) | Ruta de `libonnxruntime.so`; vacío usa la del sistema |
| `--out` | (obligatorio) | Archivo JSON de salida |
| `--text-file` | (vacío) | Archivo con un texto por línea, en vez de los de prueba |
| `--dims` | `1024` | Dimensión del vector |
| `--pooling` | `last_token` | `last_token`, `mean` o `cls` |
| `--passage-prefix` | (vacío) | Prefijo de pasaje (e5: `passage: `) |
| `--batch` | `1` | Textos por forward pass |

```bash
# la sonda básica, con los textos de prueba
embedspike --model ~/models/qwen3-embed-0.6b/model.onnx \
           --tokenizer ~/models/qwen3-embed-0.6b/tokenizer.json \
           --out /tmp/spike.json

# comparar con un corpus propio
embedspike --model ~/models/qwen3-embed-0.6b/model.onnx \
           --tokenizer ~/models/qwen3-embed-0.6b/tokenizer.json \
           --out /tmp/spike.json --text-file /tmp/textos.txt \
           --pooling last_token --dims 1024
```

Los valores por defecto de la sonda están **fijos en el código**, no salen de
la config: `MaxTokens` es 512 y el nombre del modelo es
`qwen3-embed-0.6b`. No es un error del producto: la sonda compara
implementaciones, no indexa.

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `main.go` | 135 | Embebe los textos de prueba (o los de `--text-file`) con el embedder de `internal/embed`, imprime los cosenos, los tiempos y el pico de memoria, y vuelca `texts` + `vectors` a un JSON | El binario `embedspike`; nada importable (`package main`) | `internal/embed`, `internal/registry` |

## Decisiones

### Usa el embedder del producto, no uno propio

- **Por qué:** la sonda compara **implementaciones**, no modelos. Si escribiera
  su propio camino de embedding, compararía el embedder de Go contra sí mismo
  y el resultado no probaría nada.
- **Alternativa descartada:** llamar a ONNX Runtime directamente desde la
  sonda.
- **Costo:** la sonda hereda las decisiones del embedder (pooling, truncado,
  prefijo), y por eso tiene que exponerlos por flag: no lee la config.

### Los vectores van a un JSON, no a la stdout

- **Por qué:** el archivo es el contrato con la otra implementación: se pasa
  tal cual al script de comparación, sin parsear texto humano.
- **Alternativa descartada:** imprimir los vectores en stdout.
- **Costo:** hay que pasar `--out`; si se olvida, el programa sale con código
  2 sin haber computado nada.

### El batch es un flag, no el default del producto

- **Por qué:** el default es 1 (un texto por forward pass) porque es el valor
  seguro: con batch mayor, dos textos que solo difieren después del corte
  pueden quedar co-residentes y contaminar el vector. La sonda expone el
  flag para poder **medir** ese efecto.
- **Alternativa descartada:** heredar el batch de la config.
- **Costo:** con `--batch` mayor que 1, los vectores no son comparables con los
  del producto y la sonda deja de servir para lo que se hizo.
