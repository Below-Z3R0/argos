# Bugs y refactors — cmd/argosd

> Hallazgos verificados contra `cmd/argosd/main.go` (174 líneas) en la rama
> `docs/readmes-5`. Severidades: HIGH = resultado incorrecto o pérdida de
> datos; MEDIUM = UX confusa o comportamiento sorprendente; LOW = ruido o
> ergonomía.

## MEDIUM — El parseo de flags no acepta `--flag=valor`

**Dónde:** `main.go:162` (`flagValue`)
**Qué se rompe:** `--addr=0.0.0.0:7712` se ignora: el parser busca el token
`--addr` exacto y toma el argumento siguiente, así que el daemon arranca
escuchando en `127.0.0.1:7712` sin avisar.
**Cómo se reproduce:** `argosd --addr=0.0.0.0:7712` y mirar la línea de
arranque: el `addr` es el default.
**Impacto:** el servicio queda accesible solo desde localhost y el operador
cree haber configurado otra cosa.
**Fix propuesto:** partir el token en el `=` y usar el flag de la biblioteca
estándar en vez del parser a mano.

---

## MEDIUM — La precarga no puede fallar: el daemon queda sirviendo sin el modelo pedido

**Dónde:** `main.go:121-135`
**Qué se rompe:** si la precarga falla (modelo no instalado, RAM
insuficiente), el proceso arranca igual y solo lo dice por log.
**Cómo se reproduce:** `argosd --preload embed` sin el modelo instalado: el
proceso sigue vivo y `/v1/status` no muestra el embedder cargado.
**Impacto:** un orquestador que espera el modelo cargado tiene que consultar
`/v1/status`; el arranque no falla aunque se haya pedido algo que no se pudo
cargar.
**Fix propuesto:** ninguno por ahora: es la decisión documentada en el README
(un problema de configuración no debe tumbar el servicio). Si se cambia, tiene
que ser una flag (`--preload-strict`).

---

## LOW — El cableado de embedder y reranker está duplicado con el CLI

**Dónde:** `main.go:68-116` (las fábricas) y `cmd/argosctl/main.go` (las
mismas fábricas en el camino local de `search`).
**Qué se rompe:** nada hoy; las dos copias son iguales.
**Cómo se reproduce:** comparar los dos bloques.
**Impacto:** un cambio en la construcción del embedder tiene que hacerse dos
veces; si divergen, el servicio y el CLI indexan con parámetros distintos.
**Fix propuesto:** un composition root propio (por ejemplo
`internal/wiring`) con `Open`, `OpenStore` y `OpenCatalog`, que usen tanto el
daemon como el CLI.

---

## Resueltos

Sin bugs resueltos registrados para este paquete: el historial reciente de
`cmd/argosd` es de refactors y no de arreglos de comportamiento.
