# cmd/tokdump — la sonda de tokenizadores

> 28 líneas en un solo archivo (`main.go`). **No es parte del producto**: es
> una herramienta de desarrollo para ver los ids de un texto.

## Qué es y por qué existe

`tokdump` imprime los ids de token de un texto, usando un `tokenizer.json`.
Existe para comparar tokenizadores: cuando el número de tokens que dice el
modelo no coincide con el que cuenta el chunker, la causa casi siempre está
en el tokenizer, y ver los ids es la forma rápida de encontrarla.

También sirve para ver qué hace un prefijo (e5 usa `passage: `) con el
tokenizador: los prefijos cambian los ids y, con ellos, los vectores.

## Qué NO hace

- **No embebe nada.** Solo tokeniza e imprime ids.
- **No valida el modelo.** Un `tokenizer.json` puede ser perfectly bueno y
  no corresponder con ningún `model.onnx`.
- **No es una API.** Es un binario que se corre a mano y termina.
- **No es parte de la imagen de producción.** No lo compila el `make build`
  (que solo produce `argosctl`) ni aparece en el compose.

## Features

### Volcado de ids

- **Entrada:** la ruta del tokenizer y el texto, los dos como argumentos
  posicionales.
- **Salida:** la lista de ids de token en stdout, uno por línea en el formato
  de Go (`[101 872 2535 ...]`).
- **Errores:** sin los dos argumentos, escribe el uso y sale con código 2; si
  el tokenizer no se puede leer o no se puede aplicar al texto, sale con
  código 1.

El texto se tokeniza con los **ids especiales activados** (el `true` del
segundo argumento de `EncodeWithOptionsErr`): la salida incluye el token
inicial y el final, que es lo que el modelo recibe de verdad.

## Cómo lo consume otro módulo

Nadie lo importa: es la entrada. La sonda se corre desde la terminal, así que
en vez de la firma de una API esta sección dice de qué depende y con qué se
corre.

### Depende de

| Dependencia | Para qué |
|---|---|
| `tokenizers` | `tokenizers.FromFile`: cargar el `tokenizer.json` y tokenizar el texto (`EncodeWithOptionsErr`) |

Es la misma biblioteca que usa `internal/embed`: los ids que imprime esta
sonda son los que ve el embedder.

### Con qué se corre

```bash
tokdump <tokenizer.json> <texto>
```

| Argumento | Qué es |
|---|---|
| el primero | la ruta del `tokenizer.json` |
| el segundo | el texto a tokenizar |

```bash
tokdump ~/models/qwen3-embed-0.6b/tokenizer.json "cuál es el plan"
tokdump ~/models/e5-base/tokenizer.json "passage: un texto de ejemplo"
```

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `main.go` | 28 | Carga un `tokenizer.json`, tokeniza el texto con los ids especiales activados e imprime la lista de ids | El binario `tokdump`; nada importable (`package main`) | `tokenizers` |

## Decisiones

### Imprime solo los ids

- **Por qué:** el objetivo es comparar tokenizaciones, y los ids son la
  representación que ambos lados pueden comparar directamente. Los tokens
  decodificados agregaría ruido sin información nueva.
- **Alternativa descartada:** imprimir id y token decodificado por línea.
- **Costo:** para leer qué palabra es cada id hay que mirar el
  `tokenizer.json` a mano.

### Sin flags, solo argumentos posicionales

- **Por qué:** el uso es "un tokenizer y un texto", una vez. Una sonda de 28
  líneas no necesita un parser de flags.
- **Alternativa descartada:** un flag `--text` y otro `--tokenizer`.
- **Costo:** un texto con espacios hay que entrecomillarlo, y no hay forma de
  leer el texto de un archivo sin pasar por la shell.

### Los ids especiales van activados

- **Por qué:** el modelo ve el token inicial y el final; si la sonda los
  ocultara, su salida no comparableía con la del embedder.
- **Alternativa descartada:** tokenizar sin los especiales, que es más limpio
  de leer.
- **Costo:** el primer y el último id de la salida no son del texto.
