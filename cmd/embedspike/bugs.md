# Bugs y refactors — cmd/embedspike

> Hallazgos verificados contra `cmd/embedspike/main.go` (135 líneas) en la rama
> `docs/readmes-5`.

## Sin bugs conocidos

Este paquete es una sonda manual de 135 líneas: no hay un contrato de
producción que pueda romperse en silencio. Los dos riesgos que tiene son de
uso, y están documentados en el README:

- Los valores por defecto (`MaxTokens` 512, nombre del modelo
  `qwen3-embed-0.6b`) están fijos en el código y **no** salen de la config: una
  comparación con otro modelo tiene que pasar los flags que importan.
- Con `--batch` mayor que 1 los vectores dejan de ser comparables con los del
  producto, porque la co-residencia puede contaminar el vector. El flag existe
  para medir ese efecto, no para usarlo en producción.

Si algo se rompe, se ve en la salida: el programa no tiene estado y no
escribe en ninguna base.
