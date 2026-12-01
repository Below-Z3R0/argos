# Tests — cmd/tokdump

> **Sin tests: es una sonda manual.** El paquete tiene un solo archivo
> (`main.go`, 28 líneas) y ninguna suite. Verificarse es correr el comando.

## Cómo verificarlo

```bash
# 1. sin argumentos: uso y código de salida 2
tokdump
echo $?

# 2. con un tokenizer real: los ids del texto
tokdump ~/models/qwen3-embed-0.6b/tokenizer.json "cuál es el plan"
```

## Qué se mira

| Qué | Cómo se comprueba |
|---|---|
| Que el tokenizer se carga | no sale un error en stderr y el código de salida es 0 |
| Que la lista de ids sale | stdout empieza con `[` y termina con `]` |
| Que los ids especiales están | el primer y el último id son los del token inicial y el final |
| Que el prefijo cambia los ids | el mismo texto con y sin `passage: ` da listas distintas |

## Qué NO está cubierto

- **El tokenizer ilegible**: sale con código 1 y el error; se comprueba a mano.
- **El texto vacío**: sale con código 1 (el tokenizer no lo acepta); se
  comprueba a mano.
- **El tokenizador del producto**: eso lo testea `internal/embed`, que usa la
  misma biblioteca.
