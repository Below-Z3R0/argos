# Bugs y refactors — cmd/argosctl

> Hallazgos verificados contra `cmd/argosctl/main.go` (2.881 líneas) en la rama
> `docs/readmes-5`. Severidades: HIGH = resultado incorrecto o pérdida de datos;
> MEDIUM = UX confusa o comportamiento surprising; LOW = ruido o ergonomía.

## MEDIUM — La ruta local de `search` carga el modelo en el cliente

**Dónde:** `main.go:2081` (`localEngineSearch`)
**Qué se rompe:** si `argosd` no responde, `search` cae al motor local y carga
una copia completa del modelo de embedding en el proceso del CLI.
**Cómo se reproduce:** apuntar `service.url` a un puerto cerrado y correr
`argosctl search "x" --db notas`: la búsqueda tarda lo que tarda la carga.
**Impacto:** el consumo de RAM del host sube de golpe y la respuesta deja de
ser de milisegundos.
**Fix propuesto:** ninguna dentro del CLI: la decisión es del usuario (`--local`
fuerza el camino local; sin daemon, el camino local es el único). Como
documentación: `cmd/argos-mcp` tiene el mismo riesgo en su fallback.

---

## LOW — El archivo de producción es único y enormous

**Dónde:** `main.go` (2.881 líneas)
**Qué se rompe:** nada funcional; el costo es de mantenimiento: el indexado, la
búsqueda, la config y los modelos conviven en el mismo archivo.
**Cómo se reproduce:** `wc -l cmd/argosctl/main.go`.
**Impacto:** los cambios se tocan entre sí y la cobertura (43,4 %) está
concentrada en las familias con tests.
**Fix propuesto:** extraer por familia de subcomando (index, search, db,
models, config), empezando por los bloques de más de 100 líneas. El plan de
refactor ya existe en `docs/plans/plan.md`.

---

## LOW — `models sync` es un comando de mantenedor que escribe en el catálogo del usuario

**Dónde:** `main.go:695` (`modelsSync`)
**Qué se rompe:** el comando recalcula los sha256 y sobreescribe el catálogo
del usuario; no pide confirmación.
**Cómo se reproduce:** `argosctl models sync --all`.
**Impacto:** un pin mal calculado deja el modelo sin verificación, y el
comando se ejecuta por red contra todos los modelos del catálogo.
**Fix propuesto:** documentarlo como comando de mantenedor en el `usage` (hoy
solo dice `sync` en la lista de `models`).

---

## Resueltos

### BUG-1 — `db docs` entraba en panic con `--limit`/`--offset` negativos

- **Causa:** los flags se usaban sin validar; la ventana se calculaba como
  `all[offset:end]` con `end = offset + limit`, y un valor negativo dejaba
  `end` por debajo de `offset`.
- **Comportamiento anterior:** panic de `slice bounds out of range`; el
  operador perdía la terminal en vez de leer un mensaje.
- **Comportamiento nuevo:** los dos flags se validan al parsearlos y el
  comando devuelve un error de uso.
- **Fix:** `main.go:2611` (`dbDocs`) — commit `66cc7db`.
- **Test que lo cubre:** `TestDBDocsRejectsNegativeWindowValues`
  (`db_docs_bug_test.go`), más
  `TestDBDocsAcceptsAnEmptyWindowAndAnOffsetPastTheEnd` para los bordes
  válidos.

### R-1 — `db rm` no podía borrar una base con metadata ilegible

- **Causa:** el comando leía el `meta.json` antes de borrar y abortaba si era
  corrupto; esa base es justamente la que el operador necesita sacar.
- **Comportamiento anterior:** `db rm` fallaba con el error de JSON y la base
  seguía en disco.
- **Comportamiento nuevo:** si el metadata no se puede leer pero el directorio
  existe, el comando sigue con el nombre pedido y la colección por
  convención (`argos_<nombre>`); si Qdrant no responde avisa que la colección
  puede quedar huérfana y borra la base igual. Con metadata sana no cambia
  nada: Qdrant caído implica error y no se borra nada.
- **Fix:** `main.go:1914` (`dbRemove`) — commit `0e60e24`.
- **Test que lo cubre:** `TestDBRemoveDeletesABaseWithCorruptMetadata`
  (`db_remove_test.go`).
