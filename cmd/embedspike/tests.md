# Tests — cmd/embedspike

> **Sin tests: es una sonda manual.** El paquete tiene un solo archivo
> (`main.go`, 135 líneas) y ninguna suite. Verificarse es correr el comando y
> mirar lo que imprime.

## Cómo verificarlo

```bash
# 1. el modelo y el tokenizer tienen que estar instalados
argosctl models list

# 2. la sonda: imprime cosenos, tiempos y memoria, y escribe el JSON
embedspike \
  --model ~/models/qwen3-embed-0.6b/model.onnx \
  --tokenizer ~/models/qwen3-embed-0.6b/tokenizer.json \
  --out /tmp/spike.json

# 3. el JSON tiene los vectores
cat /tmp/spike.json | head -c 200
```

## Qué se mira

| Qué | Cómo se comprueba |
|---|---|
| Que el modelo abre | el programa no escribe "open:" en stderr y sale con código 0 |
| Que el vector tiene la dimensión pedida | la línea `dim=1024 n=3 load=…ms embed=…ms` |
| Que dos textos cercanos dan coseno alto | los pares del principio de la salida |
| Que el pico de memoria es el esperado | la línea `mem: pico …` contra el presupuesto de RAM del modelo |
| Que el JSON tiene los vectores | `texts` y `vectors` con la misma cantidad de elementos |

## Qué NO está cubierto

- **El embedder en sí** (la carga del modelo, el pooling, el truncado): eso
  lo testea `internal/embed` con su propia suite.
- **La comparación contra otra implementación**: es el motivo de la sonda y
  se hace a mano, comparando el JSON con el de la otra implementación.
- **La ruta de error** (faltan `--model`, `--tokenizer` o `--out`): sale con
  código 2 y un mensaje; se comprueba a mano.
