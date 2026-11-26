# Bugs y refactors — cmd/argosctl

> Hallazgos verificados contra `cmd/argosctl/` (10 archivos de producción) en la
> rama `mod/test-argosctl`. Severidades: **CRÍTICO** = el comando pierde datos o
> deja el sistema en un estado que hay que reparar a mano; **ALTO** = el comando
> se cae o devuelve un resultado incorrecto; **MEDIO** = UX confusa o
> comportamiento sorprendente; **BAJO** = ruido o ergonomía.

No hay CRÍTICOS abiertos.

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

### BUG-5 — Los errores del parser de la stdlib no son errores de uso

- **Dónde:** `cmd_index.go`, `cmd_misc.go`, `cmd_models.go`, `cmd_search.go`
  (`fs.Parse`) y `exitCode` en `main.go`.
- **Qué se rompe:** una flag mal escrita es un error de uso y tiene que
  salir con código 1, pero el parser de la biblioteca devuelve su propio
  error, que `exitCode` no reconoce como `errUsage` y responde 2. Todos los
  demás errores de uso del CLI salen con 1, así que el mismo error (una
  tilde en una flag) sale con dos códigos distintos según el comando.
- **Cómo se reproduce:** `argosctl index --no-existe`; sale con 2.
  `argosctl db docs --no-existe` sale con 1.
- **Impacto:** un script que mire `exit == 1` para detectar una invocación
  inválida no ve ninguna de las órdenes que usan el parser de la stdlib.
- **Fix propuesto:** envolver el error del parser con `errUsage` (o
  reconocer `flag.ErrHelp` aparte).
- **Test que lo cubre:** `TestStdlibFlagErrorsAreNotUsageErrors`
  (`flags_fuzz_test.go`).

### BUG-6 — `-h` en un subcomando es un error, no la ayuda

- **Dónde:** los mismos `fs.Parse`.
- **Qué se rompe:** `argosctl help` y `argosctl <comando> -h` deberían hacer
  lo mismo: imprimir el uso y salir con 0. El parser responde
  `flag.ErrHelp`, el CLI lo toma como un fallo, imprime "argosctl: flag:
  help requested" y sale con 2. Pedir la ayuda se reporta como un error.
- **Cómo se reproduce:** `argosctl init -h`.
- **Impacto:** el operador que no sabe la sintaxis del comando recibe un
  error en vez de la ayuda, y el código de salida dice que la invocación
  fue mala.
- **Fix propuesto:** tratar `flag.ErrHelp` como un acierto (imprimir el uso
  y salir con 0).
- **Test que lo cubre:** `TestHelpFlagOnASubcommandIsAnError`
  (`flags_fuzz_test.go`).

### BUG-7 — El parser de `db docs` y `db stats` se queda con el último
posicional y toma un flag desconocido por el nombre de la base

- **Dónde:** `cmd_db.go` (`dbDocs`, `dbStats`).
- **Qué se rompe:** `db docs` toma un solo nombre y `db info` avisa cuando
  le dan dos, pero `db docs` y `db stats` se quedan con el último posicional
  y tiran los demás sin decir nada: `db docs notas otro` busca la base
  "otro" y nunca menciona "notas". Peor: un flag que no conocen se toma
  por el nombre de la base, así que `db docs notas --limitt` busca una base
  llamada "--limitt" y responde "db --limitt: ... no such file or
  directory", un nombre que el operador nunca quiso escribir.
- **Cómo se reproduce:** `argosctl db docs notas otro` y
  `argosctl db docs notas --limitt`.
- **Impacto:** el error que recibe el operador habla de una base que no
  existe y no de lo que escribió. Con dos bases parecidas, el que equivoca
  el nombre no se da cuenta.
- **Fix propuesto:** rechazar los nombres de más como error de uso, y
  rechazar los flags desconocidos por su nombre en vez de tomarlos por la
  base.
- **Test que lo cubre:** `TestDBDocsTakesTheLastPositionalAsTheName`,
  `TestDBStatsTakesTheLastPositionalAsTheName` y
  `TestDBDocsTreatsAnUnknownFlagAsTheBaseName` (`flags_fuzz_test.go`).

### BUG-8 — `db reindex --new-model` sin valor reindexa con el modelo viejo
en silencio

- **Dónde:** `cmd_db.go` (`dbReindex`): el flag se consume sólo si hay un
  argumento después.
- **Qué se rompe:** `argosctl db reindex notas --new-model` (el flag al
  final de la línea, sin valor) deja `newModel` vacío, así que la nueva
  generación sale con el modelo que la base ya tenía. El comando imprime
  "nueva generación" y el operador cree que cambió el modelo.
- **Cómo se reproduce:** `argosctl db reindex <base> --new-model`.
- **Impacto:** un cambio de modelo que no ocurre, con un mensaje que dice
  que ocurrió. La base queda con la colección vieja y el operador indexa
  dos veces sin darse cuenta.
- **Fix propuesto:** pedir el valor del flag cuando falta, como ya hace
  `db docs` con `--limit` y `--offset`.
- **Test que lo cubre:** `TestDBReindexWithANewModelFlagWithoutAValueKeepsTheOldModel`
  (`flags_fuzz_test.go`).

### BUG-9 — `search` se traga el flag que sigue a un flag con valor

- **Dónde:** `cmd_search.go` (`cmdSearch`): el mapa `withValue`.
- **Qué se rompe:** el parser que deja la consulta antes de las flags sabe
  qué flags llevan valor, y toma la palabra que sigue sea cual sea:
  `argosctl search q --db --json` usa "--json" como nombre de base. La
  búsqueda corre contra una base llamada "--json" y el JSON que el
  operador pidió nunca sale: se imprime la tabla, sin decir nada.
- **Cómo se reproduce:** `argosctl search "mi consulta" --db --json`.
- **Impacto:** la salida no es la que se pidió y la consulta se fue a una
  base que no existe. Para un consumidor de `--json` esto es un JSON
  inválido silencioso.
- **Fix propuesto:** no tomar como valor de un flag la palabra que empieza
  con "-", o parsear los flags después de separar los posicionales como
  hace el resto de la CLI.
- **Test que lo cubre:** `TestSearchSwallowsTheFlagAfterAFlagWithAValue`
  (`service_fake_test.go`).

### BUG-14 — La ruta local de `search` carga el modelo en el cliente

- **Dónde:** `cmd_search.go` (`localEngineSearch`).
- **Qué se rompe:** si `argosd` no responde, `search` cae al motor local y
  carga una copia completa del modelo de embedding en el proceso del CLI.
- **Cómo se reproduce:** apuntar `service.url` a un puerto cerrado y correr
  `argosctl search "x" --db notas`: la búsqueda tarda lo que tarda la carga.
- **Impacto:** el consumo de RAM del host sube de golpe y la respuesta deja
  de ser de milisegundos.
- **Fix propuesto:** ninguna dentro del CLI: la decisión es del usuario
  (`--local` fuerza el camino local; sin daemon, el camino local es el
  único). Como documentación: `cmd/argos-mcp` tiene el mismo riesgo en su
  fallback.

## BAJO

### BUG-10 — `search --json` imprime lo que responde el daemon sin
verificar que sea JSON

- **Dónde:** `cmd_search.go` (`searchViaService`): la rama de `--json`
  imprime el cuerpo crudo de la respuesta.
- **Qué se rompe:** `--json` promete JSON y el CLI no lo comprueba: si el
  daemon responde 200 con un cuerpo que no es JSON, el CLI lo imprime como
  si fuera el resultado y sale con 0. El que consume
  `argosctl search --json` recibe algo que no parsea y ningún error que lo
  explique.
- **Cómo se reproduce:** un daemon que responde "esto no es json" con 200.
- **Impacto:** el contrato de `--json` no se cumple y el fallo aparece
  aguas abajo, en el consumidor.
- **Fix propuesto:** validar el cuerpo (o el `json.Unmarshal` que ya se
  hace en la rama de texto) antes de imprimirlo.
- **Test que lo cubre:** `TestSearchJSONPrintsWhateverTheDaemonAnswers`
  (`service_fake_test.go`).

### BUG-11 — `models remove` exige la flag antes del id y `db rm` no

- **Dónde:** `cmd_models.go` (`modelsRemove`, parser de la stdlib) y
  `cmd_db.go` (`dbRemove`, parser a mano).
- **Qué se rompe:** el parser de la stdlib se detiene en el primer
  argumento posicional, así que `argosctl models remove qwen3-embed-0.6b
  --force` se rechaza con "usage: models remove <id>" (la flag detrás del
  id se toma por un segundo id). `db rm` se parsea a mano y acepta la flag
  en cualquier posición, así que `argosctl db rm notas --force` funciona.
  Dos subcomandos del mismo CLI, dos reglas para la misma flag.
- **Cómo se reproduce:** `argosctl models remove <id> --force`.
- **Impacto:** ruido: el operador que conoce una de las dos formas se
  equivoca con la otra, y el mensaje no dice que la flag tiene que ir
  antes.
- **Fix propuesto:** usar el mismo parser para los dos, o documentar la
  diferencia.
- **Test que lo cubre:** `TestModelsRemoveNeedsTheFlagBeforeTheId` y
  `TestDBRemoveAcceptsTheFlagAfterTheName` (`flags_fuzz_test.go`).

### BUG-12 — El archivo de producción es único y enormous

- **Dónde:** `cmd/argosctl/` (10 archivos, el más grande `cmd_index.go`).
- **Qué se rompe:** nada funcional; el costo es de mantenimiento: el
  indexado, la búsqueda, la config y los modelos conviven en el mismo
  paquete.
- **Cómo se reproduce:** `wc -l cmd/argosctl/*.go`.
- **Impacto:** los cambios se tocan entre sí y la cobertura está
  concentrada en las familias con tests.
- **Fix propuesto:** el plan de refactor ya existe en `docs/plans/plan.md`.

### BUG-13 — `models sync` es un comando de mantenedor que escribe en el
catálogo del usuario

- **Dónde:** `cmd_models_install.go` (`modelsSync`).
- **Qué se rompe:** el comando recalcula los sha256 y sobreescribe el
  catálogo del usuario; no pide confirmación.
- **Cómo se reproduce:** `argosctl models sync --all`.
- **Impacto:** un pin mal calculado deja el modelo sin verificación, y el
  comando se ejecuta por red contra todos los modelos del catálogo.
- **Fix propuesto:** documentarlo como comando de mantenedor en el `usage`
  (hoy solo dice `sync` en la lista de `models`).

## Resueltos

### BUG-1 — `db docs` entraba en panic con `--limit`/`--offset` negativos

- **Causa:** los flags se usaban sin validar; la ventana se calculaba como
  `all[offset:end]` con `end = offset + limit`, y un valor negativo dejaba
  `end` por debajo de `offset`.
- **Comportamiento anterior:** panic de `slice bounds out of range`; el
  operador perdía la terminal en vez de leer un mensaje.
- **Comportamiento nuevo:** los dos flags se validan al parsearlos y el
  comando devuelve un error de uso.
- **Fix:** `cmd_db.go` (`dbDocs`) — commit `66cc7db`.
- **Test que lo cubre:** `TestDBDocsRejectsNegativeWindowValues`
  (`db_docs_bug_test.go`), más
  `TestDBDocsAcceptsAnEmptyWindowAndAnOffsetPastTheEnd` para los bordes
  válidos.
- **Nota:** el mismo borde quedó abierto por arriba: ver BUG-2.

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
- **Fix:** `cmd_db.go` (`dbRemove`) — commit `0e60e24`.
- **Test que lo cubre:** `TestDBRemoveDeletesABaseWithCorruptMetadata`
  (`db_remove_test.go`).
