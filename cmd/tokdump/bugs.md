# Bugs y refactors — cmd/tokdump

> Hallazgos verificados contra `cmd/tokdump/main.go` (28 líneas) en la rama
> `docs/readmes-5`.

## Sin bugs conocidos

Este paquete es una sonda manual de 28 líneas: carga un `tokenizer.json`,
tokeniza un texto e imprime los ids. No tiene estado, no escribe nada y no hay
contrato de producción que pueda romperse en silencio.

Dos cosas quedan documentadas en el README porque cambian cómo se lee la
salida, no porque sean defectos:

- Los ids especiales van activados: el primer y el último id de la lista no
  son del texto, son del tokenizer.
- Solo hay argumentos posicionales: un texto con espacios hay que
  entrecomillarlo, y no hay forma de leer el texto de un archivo sin pasar por
  la shell.
