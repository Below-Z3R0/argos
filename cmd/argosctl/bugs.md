# Bugs y refactors — cmd/argosctl

> Hallazgos verificados contra `cmd/argosctl/` (10 archivos de producción) en la
> rama `mod/test-argosctl`. Severidades: **CRÍTICO** = el comando pierde datos o
> deja el sistema en un estado que hay que reparar a mano; **ALTO** = el comando
> se cae o devuelve un resultado incorrecto; **MEDIO** = UX confusa o
> comportamiento sorprendente; **BAJO** = ruido o ergonomía.

No hay CRÍTICOS ni ALTOS abiertos: los tres ALTOS de la tanda adversarial se
cerraron en `dab88fa` (ver Resueltos).

## MEDIO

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

### BUG-2 — `db docs` entraba en panic cuando la ventana desbordaba el int

- **Causa:** `end = offset + limit` sin mirar el desborde; con `--limit` en el
  máximo int64 y `--offset` mayor que 0 la suma envolvía a negativo y el slice
  `all[offset:end]` paniqueaba. BUG-1 validó los valores y dejó la aritmética
  sin validar.
- **Comportamiento nuevo:** si la ventana pasa del final, el fin es `len(all)`
  y no se suma; el comando lista el corpus entero.
- **Fix:** `cmd_db.go` (`dbDocs`) — commit `dab88fa`.
- **Tests:** `TestDBDocsDoesNotPanicWhenTheWindowOverflows` (texto y JSON),
  `TestDBDocsDoesNotPanicWhenTheWindowIsInRange`.

### BUG-3 — `models show` entraba en panic con un pin de sha256 corto

- **Causa:** `pin = f.SHA256[:12]` no miraba el largo, y el catálogo del usuario
  (`models.yaml`, el que escribe `models sync`) no valida el tamaño del sha256.
- **Comportamiento nuevo:** un pin de 12 caracteres o menos se imprime entero;
  el más largo se corta y lleva `…`.
- **Fix:** `cmd_models.go` (`modelsShow`) — commit `dab88fa`.
- **Tests:** `TestModelsShowDoesNotPanicWithAShortPin`,
  `TestModelsShowDoesNotPanicWithAShortPinInAnOverride`,
  `TestModelsShowWithAWholePinDoesNotPanic`.

### BUG-4 — `index --db all` se recursionaba con una base llamada «all»

- **Causa:** «all» era a la vez la palabra que recorre todas las bases y un
  nombre legal para una base; con esa base el comando se llamaba a sí mismo
  hasta desbordar la pila.
- **Comportamiento nuevo:** `db.Create` rechaza el nombre reservado —cubre
  `--name` y el nombre de la carpeta— e `index --db all` se niega a recorrer
  una base llamada «all» en vez de recursar, para las que ya existen.
- **Fix:** `internal/db/db.go` (`create`), `cmd_index.go` (`cmdIndex`) —
  commit `dab88fa`.
- **Test:** `TestIndexWithABaseNamedAllFailsInsteadOfRecursing` (binario real
  en subproceso: la recursión sin fin se llevaba la suite).
