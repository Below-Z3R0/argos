# Bugs y refactors — cmd/argos-mcp

> Hallazgos verificados contra `cmd/argos-mcp/main.go` (120 líneas) en la rama
> `docs/readmes-5`. Severidades: HIGH = resultado incorrecto o pérdida de
> datos; MEDIUM = UX confusa o comportamiento sorprendente; LOW = ruido o
> ergonomía.

## MEDIUM — La ruta de reserva del binario apunta a un directorio que no existe

**Dónde:** `main.go:105` (`resolveBinary`)
**Qué se rompe:** cuando `argosctl` no está en el `PATH`, el último recurso es
`~/Documents/Github/argos/argosctl`. En esta máquina el checkout real está en
`~/Documents/Github/Argos/argos/`, con la `Argos` en mayúscula: el candidato
no existe y el error dice "no encontré argosctl; pasá --argosctl /ruta/al/binario".
**Cómo se reproduce:** `argos-mcp` sin `--argosctl` y sin `argosctl` en el
`PATH`: el mensaje de error, aunque la causa real es una ruta mal escrita.
**Impacto:** el mensaje apunta a un error de configuración del servidor, y la
ruta de reserva nunca se usa.
**Fix propuesto:** buscar también bajo `~/Documents/Github/Argos/argos/`, o
aceptar un directorio del repo y buscar el binario adentro. Como mínimo, que
el mensaje de error nombre las dos rutas que se probaron.

---

## MEDIUM — Los jobs viven solo en la memoria del proceso

**Dónde:** `main.go:55` (`jobs.New(jobRunner, 20)`)
**Qué se rompe:** el gestor de jobs no persiste nada; si el servidor se
reinicia, los jobs en curso y su salida se pierden, y el agente que los
lanzó queda con un `job_id` que no vuelve a existir.
**Cómo se reproduce:** lanzar un `index`, reiniciar el servidor y consultar
`job_status` con el id anterior.
**Impacto:** el trabajo pesado (indexar, evaluar) puede quedar a medias sin
que nadie lo retome ni sepa cuánto se había hecho.
**Fix propuesto:** persistir el estado del job (o al menos la salida) en disco
bajo el home, como hace `internal/manifest` con el manifiesto.

---

## LOW — El `--job-timeout` por defecto es 0 (sin límite)

**Dónde:** `main.go:36`
**Qué se rompe:** un job que se cuelga queda vivo para siempre y consume un
slot del gestor (que conserva los últimos 20).
**Cómo se reproduce:** un `index` contra un corpus que no termina.
**Impacto:** el proceso mantiene un hijo zombie y el output acumulado.
**Fix propuesto:** un default finito (por ejemplo 1 h) con la posibilidad
explícita de desactivar el límite.

---

## Resueltos

Sin bugs resueltos registrados para este paquete. El bug de la tool `search`
que descartaba el error del daemon **no** estaba en este binario: estaba en
`internal/mcp/tools`, y el fallback por error de transporte que hoy se
documenta es el comportamiento correcto.
