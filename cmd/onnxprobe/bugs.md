# Bugs y refactors — cmd/onnxprobe

> Hallazgos verificados contra `cmd/onnxprobe/main.go` (41 líneas) en la rama
> `docs/readmes-5`.

## Sin bugs conocidos

Este paquete es una sonda manual de 41 líneas: solo inicializa ONNX Runtime e
imprime la forma de un modelo. No tiene estado, no escribe nada y no hay
contrato de producción que pueda romperse en silencio.

El único riesgo es de uso, y está documentado en el README: la biblioteca se
toma de `ARGOS_ORT_LIB` o de `/usr/lib/libonnxruntime.so`, y **no** de la copia
embebida que usa el producto (`embed.DiscoverRuntime` busca bajo
`<home>/runtime`). Con una biblioteca del sistema más vieja que la que pide el
binding, la sonda falla al inicializar; el mensaje `init:` lo dice.
