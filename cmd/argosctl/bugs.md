# Bugs y refactors — cmd/argosctl

> Hallazgos verificados contra `cmd/argosctl/` (10 archivos de producción) en la
> rama `mod/test-argosctl`. Severidades: **CRÍTICO** = el comando pierde datos o
> deja el sistema en un estado que hay que reparar a mano; **ALTO** = el comando
> se cae o devuelve un resultado incorrecto; **MEDIO** = UX confusa o
> comportamiento sorprendente; **BAJO** = ruido o ergonomía.

## ALTO

### BUG-2 — `db docs` entra en panic cuando la ventana desborda el int

- **Dónde:** `cmd_db.go` (`dbDocs`): `end := offset + limit` y el slice
  `all[offset:end]`.
- **Qué se rompe:** los dos flags se validan como enteros `>= 0`, pero la
  suma no. Con `--offset 1 --limit 9223372036854775807` (el int64 más
  grande) la suma desborda y `end` queda negativo: el slice entra en panic
  con "slice bounds out of range". Con `--json` el panic es el del `make`:
  "makeslice: cap out of range".
- **Cómo se reproduce:**
  `argosctl db docs <base> --offset 1 --limit 9223372036854775807`.
  El offset tiene que ser al menos 1: con offset 0 la suma es el límite y
  el slice queda vacío.
- **Impacto:** el operador pierde la terminal y lee un stack trace. Es el
  mismo borde que BUG-1 dejó abierto: se validaron los valores, no la
  aritmética.
- **Fix propuesto:** validar `offset+limit` (o acotar el `--limit` a un
  máximo) antes de cortar la ventana.
- **Test que lo cubre:** `TestDBDocsPanicsWhenTheWindowOverflows`
  (`panic_test.go`), más `TestDBDocsDoesNotPanicWhenTheWindowIsInRange`
  para el borde que sí tiene que funcionar.

### BUG-4 — `index --db all` se recursiona si hay una base llamada "all"

- **Dónde:** `cmd_index.go` (`cmdIndex`): la rama `if *dbName == "all"`.
- **Qué se rompe:** `--db all` recorre las bases y se llama a sí mismo una
  vez por base con `--db <nombre>`. El nombre "all" está reservado para la
  recursión, pero nada impide que una base se llame "all":
  `db create --name all` es un nombre legal. El comando vuelve a entrar con
  `--db all`, imprime "== all ==" una vez por nivel y no termina: la
  recursión acaba con un desbordamiento de la pila, que es un error fatal.
- **Cómo se reproduce:** crear una base llamada "all" y correr
  `argosctl index --db all --dry-run`.
- **Impacto:** el CLI no termina. Llena la terminal y hay que cortarlo; con
  un indexado real reindexaría el mismo corpus una y otra vez.
- **Fix propuesto:** distinguir el "all" de la recursión del nombre de la
  base (por ejemplo, con un parámetro interno en vez de con el nombre) o
  rechazar el nombre "all" al crear la base.
- **Test que lo cubre:** `TestIndexWithABaseNamedAllLoopsOverItself`
  (`panic_test.go`): corre el binario real en un subproceso y lee la salida
  mientras corre, porque un desbordamiento de pila dentro del binario de
  test se llevaría la suite entera.

## MEDIO

### BUG-3 — `models show` entra en panic con un pin de sha256 corto
### BUG-3 — `models show` entra en panic con un pin de sha256 corto

- **Dónde:** `cmd_models.go` (`modelsShow`): `pin = f.SHA256[:12]`.
- **Qué se rompe:** el comando imprime los primeros 12 caracteres del sha256
  de cada archivo y el slice no mira la longitud. Los pins vienen del
  catálogo del usuario (el archivo que escribe `models sync`) y nada
  valida su largo, así que un pin de menos de 12 caracteres rompe el
  comando con "slice bounds out of range [:12] with length 4".
- **Cómo se reproduce:** en `$ARGOS_HOME/models.yaml`:
  ```yaml
  models:
    - id: qwen3-embed-0.6b
      files:
        - dest: model.onnx
          sha256: "cafe"
  ```
  y después `argosctl models show qwen3-embed-0.6b`.
- **Impacto:** el operador no puede inspeccionar el modelo. El comando que
  tenía que explicar el estado de la instalación es el que se cae.
- **Fix propuesto:** imprimir el pin entero cuando sea más corto que 12
  caracteres (o un placeholder), y validar el largo de los pins al cargar
  el catálogo.
- **Test que lo cubre:** `TestModelsShowPanicsWithAShortPin` y
  `TestModelsShowPanicsWithAShortPinInAnOverride` (`panic_test.go`), más
  `TestModelsShowWithAWholePinDoesNotPanic` para el camino sano.


## MEDIO — La ruta local de `search` carga el modelo en el cliente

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
