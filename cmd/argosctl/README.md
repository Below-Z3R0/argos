# cmd/argosctl — el CLI de administración

> Diez archivos de producción (uno por familia) y ocho de test.
> Es la entrada del proyecto: `make build` produce este binario.

## Qué es y por qué existe

`argosctl` es el control del host: crea la raíz de estado, instala y verifica
modelos, administra bases (corpus + colección + modelo), dispara el indexado y
consulta el estado del servicio. Vive en la máquina que tiene el corpus y el
disco, **no** en el contenedor: el servicio (`cmd/argosd`) es otro proceso y
este binario le habla por HTTP cuando hace falta (búsqueda, estado, carga de
modelos).

Existe porque el vault se indexa desde la máquina del usuario y el modelo pesa
gigabytes: las dos cosas no pueden vivir en el mismo proceso. El CLI es la
pieza que se ejecuta a mano.

## Qué NO hace

- **No indexa por su cuenta.** El recorrido del vault, el corte en chunks y el
  prune los hacen `internal/vault`, `internal/chunk` e `internal/ingest`; el
  CLI solo les pasa las opciones.
- **No mantiene modelos residentes.** Eso es `cmd/argosd`; el CLI carga y suelta
  el modelo en cada comando (la ruta local de `search` paga esa carga).
- **No es el servidor HTTP.** Las rutas las expone `cmd/argosd` sobre
  `internal/api`.
- **No es la capa MCP.** Las tools están en `cmd/argos-mcp`, que invoca a este
  binario.
- **No borra sin que se lo pidan explícitamente.** `db rm` exige `--force` y
  `models remove` se niega a borrar el modelo por defecto o el que usa una
  base registrada.
- **No es una librería.** Nadie lo importa: todo es `package main`.

## Features

### Despacho por tabla

`run` resuelve el primer argumento contra el mapa `commands` y devuelve el
error del handler. Un alias (`-v`, `--version`) es una entrada más del mapa.

- **Entrada:** `argosctl <comando> [flags]`.
- **Salida:** texto en stdout; los errores de uso salen por stderr con el
  prefijo `argosctl:`.
- **Errores:** sin argumentos o con un comando desconocido, `usage()` y un
  error de uso (`errUsage`), que se traduce en código de salida 1.

### Families de comandos

| Familia | Qué hace | Flags |
|---|---|---|
| `init` | crea la raíz de estado, guarda la config y escribe el `.env` del stack | `--home`, `--vault`, `--no-compose` |
| `paths` | muestra config, home, models, data, qdrant, vault y compose en uso | — |
| `models` | `list`, `catalog`, `show`, `install`, `use`, `remove`, `verify`, `sync` | `--task`, `--all`, `--tier`, `--yes`, `--allow-unpinned`, `--from-store` |
| `config` | `path`, `list`, `get`, `set`, `reset` sobre claves con punto | — |
| `index` | indexa el vault en una base | `--dry-run`, `--full`, `--chunks`, `--limit`, `--path`, `--include`, `--exclude`, `--exclude-dir`, `--max-tokens`, `--min-tokens`, `--overlap`, `--db` |
| `db` | `create`, `list`, `info`, `stats`, `docs`, `reindex`, `rm`; `create` deja su colección como `index.collection` si no había ninguna | `--name`, `--model`, `--json`, `--offset`, `--limit`, `--new-model`, `--force` |
| `search` | busca en una base o en todas | `--k`, `--db`, `--model`, `--exclude-db`, `--min-score`, `--max-per-file`, `--rerank`, `--rerank-depth`, `--mode`, `--json`, `--explain`, `--local`, `--path-prefix`, `--filter` |
| `service` | estado y carga/descarga de modelos en `argosd` | — |
| `snapshot` | `create`, `list`, `delete`, `restore` | `--db` |
| `eval` | recall@k y MRR contra un set de consultas | `--db`, `--k`, `--file`, `--rerank`, `--mode` |
| `doctor` | pide el informe a `internal/doctor` y lo imprime con el símbolo de cada estado | — |
| `completion` | script de autocompletado | `bash`, `zsh`, `fish` |
| `version` | versión del binario | — |

### Búsqueda con dos caminos

`cmdSearch` pide la consulta antes de los flags (lo que la gente escribe) y
después intenta `argosd` si hay `service.url`. Si el daemon **no contesta**
(fallo de transporte: connection refused, timeout), cae al motor local
(`localEngineSearch`), que pide el motor armado a `internal/wiring` y carga el
modelo en el proceso. `--local` fuerza ese camino sin tocar la red.

Si el daemon **contesta con un error**, no hay fallback: el error es la
respuesta y se muestra como vino. `serviceError` lee el sobre de `argosd`
(`{"error":{"code":"...","message":"..."}}`) y muestra el mensaje sin el
prefijo `argosd:`; un cuerpo que no es el sobre (un daemon viejo, un proxy) se
muestra crudo. Un 200 que no parsea tampoco es un motivo para caer al local:
es un error (`respuesta ilegible`).

El flag `--filter` se repite (`--filter tag=go --filter year=2026`) y lo
recoge el tipo `kvFlag`: implementa `flag.Value` con `String` y `Set`, y
expone el mapa con `Map`.

- **Entrada:** la consulta como argumento posicional, más los flags de la tabla.
- **Salida:** tabla con score, archivo y sección; con `--json`, el JSON crudo;
  con `--explain`, también tokens y posición del chunk.
- **Errores:** consulta vacía o `--mode` inválido → error de uso; Qdrant
  caído → el error del store; la colección que no existe → el mensaje real
  (`la colección "X" no existe; creá una base o cambiá index.collection`); el
  daemon contesta con un error → ese error, sin fallback local; en modo
  híbrido `--min-score` avisa que el score es RRF y no comparable con coseno.

### Indexado y prune

`cmdIndex` recorre el vault con `vault.WalkChecked`. Si el recorrido fue
parcial (entradas ilegibles) o la lista se filtró por `--path`, `--limit` o
filtros distintos de los de la config, la lista **no es el corpus completo** y
el prune se omite (`ingest.Options.Partial`): sin ese dato, borrar del índice
todo lo que no aparece en la lista.

`cmdIndex` le pasa a `internal/ingest` las **dims de la base** (`meta.Dims`) en
`ingest.Options.Dims`: el pipeline las contrasta con las del modelo antes de
escribir y corta la corrida si no coinciden. El base se lee del `--db`; sin
`--db` no hay base y la comprobación se saltea.

`cmdIndex` le pasa también el **umbral del guardián de RSS**
(`ingest.Options.PauseAtPct`): el pipeline mide la memoria del proceso antes
de cada archivo y deja de admitir archivos cuando pasa ese porcentaje de la
RAM total. El valor sale de `resources.pause_at_pct` de la config (default
**90**) y el flag `--pause-at-pct` lo sobreescribe **en esa corrida**:

| `--pause-at-pct` | qué hace |
|---|---|
| `-1` (default) | usa el valor de `resources.pause_at_pct` |
| `0` | desactiva el guardián |
| `1..100` | fija el umbral para esta corrida |

Un valor fuera de `-1..100` es error de uso. El guardián que lo aplica vive en
`internal/ingest` (`guardian.go`); el CLI sólo decide el número.

- **Entrada:** la config, el catálogo y el modelo de embedding por defecto.
- **Salida:** el resumen por extensión y, al indexar, los contadores de
  chunks, vectores nuevos, reusados y errores.
- **Errores:** modelo no instalado, Qdrant caído o error de parseo → el error
  correspondiente; con `--chunks` se cuentan los chunks antes de indexar.

### Crear y reindexar una base

`dbCreate` resuelve el modelo (catálogo, instalado, dims efectivas), abre el store y le pide a
`internal/db` la operación completa: `CreateWithCollection` registra la base **y** deja su
colección lista, con rollback si la colección no se puede dejar. El CLI no sabe qué pasa con la
colección: sólo pasa el store y recibe el `Meta` final.

`dbReindex` hace lo mismo con la generación: `CreateNextGeneration` calcula el nombre libre
(`-v2`, `-v3`…) y registra la base nueva sobre el mismo corpus. El nombre de la generación lo
calcula `internal/db`, no el CLI.

- **Entrada:** los flags (`--name`, `--model`, `--new-model`) y el corpus.
- **Salida:** las mismas líneas de siempre (base, origen, colección, modelo / nueva generación y
  siguiente paso).
- **Errores:** los de `internal/db` y los del store, sin cambios.

#### Las dims se validan contra el catálogo

La medida que va a la colección **no se puede cambiar después**: Qdrant la fija al crearla. Por
eso `db create` (y `db reindex --new-model`) contrastan las dims efectivas con la entrada del
catálogo **antes** de tocar el store (`validateDims`, `cmd_index_probe.go`):

| condición | error |
|---|---|
| el modelo no produce vectores (es un reranker) | `el modelo X no produce vectores` |
| las dims no son mayores que cero | `las dims tienen que ser mayores que cero` |
| las dims superan las del modelo | `las dims 2048 no entran: el modelo X produce hasta 1024` |
| las dims no son las del modelo y el modelo no es MRL | `las dims 512 no son las del modelo X (768): no es MRL y no soporta truncado` |

Un modelo con Matryoshka (`mrl: true`) **sí** puede truncarse: `512` sobre un modelo de `1024`
es legal. Uno que no lo es, no: truncarlo no es «un vector más corto», es un vector que el
modelo no fue entrenado para producir, y la base quedaría con una medida que no se puede buscar.

El valor que se valida es el **efectivo**: el override de `index.dims` si está, y si no el
`default_dims` del catálogo. El `registry` ya rechaza un `default_dims` negativo o mayor que
`dims`; lo que se valida acá es el override de la config, que el registry no ve.

### Configuración por clave

`getKey`, `setKey` y `resetKey` trabajan sobre claves con punto
(`paths.home`, `index.collection`, `index.dims`, `index.upsert_batch`, `chunking.max_tokens`,
`resources.batch`, `resources.cpu_arena` (true/false, se aplica en la próxima carga del modelo),
`search.hybrid`, `layout.url`…). `setKey` valida el tipo y vuelve a validar la
config completa; `resetKey` edita el YAML crudo para que **una sola** clave
vuelva al default del código y no se materialicen los demás.

`index.collection` es la colección del indexado y de la búsqueda **sin** una base. El default es
vacío (no hay colección hasta que se crea una base): `db create` deja la suya como configuración
inicial si el valor está vacío, y `config set index.collection <nombre>` la cambia siempre. Un
`set` con valor vacío falla: la vuelta al default es `config reset index.collection`.

### Diagnóstico

`doctor --mem` no corre las sondas: pide `GET /v1/status`, lee `docker stats` y `/proc/meminfo`, y
arma una tabla por componente (`argosd`, cada modelo residente con su delta, cada contenedor `argos-*`)
con `TOTAL ARGOS` y el uso del host. `--json` da la misma estructura. Lo que no se pudo medir sale
`---`, nunca `0`.

`cmdDoctor` pide el informe a `internal/doctor` y lo imprime: cada chequeo
sale con su símbolo (`✓`, `✗`, `·`) y el comando devuelve
`doctor encontró problemas` si algún chequeo obligatorio falló. Las sondas
(config, home, vault, catálogo, modelos por defecto, Qdrant con los dims
contra la config, layout opcional, providers de ONNX, GPU y Docker) viven en
el paquete: el CLI sólo formatea. Lo opcional se informa pero no rompe.

## Cómo lo consume otro módulo

Nadie lo importa: es la entrada. El binario se usa desde la terminal, así que
en vez de la firma de una API esta sección dice de qué depende y con qué flags
se corre.

### Depende de

| Dependencia | Para qué |
|---|---|
| `internal/config` | `config.FilePath`, `config.Load` y el guardado de la config |
| `internal/registry` | catálogo de modelos (`registry.LoadEffective`: el embebido con el overlay del usuario) |
| `internal/models` | instalación y estado de los modelos en disco |
| `internal/db` | registro de bases (`dbpkg.New`, `Meta`) |
| `internal/manifest` | manifiesto por base (`manifest.Open`) |
| `internal/vault` | recorrido del corpus (`vault.WalkChecked`, `vault.WalkResult`) |
| `internal/chunk` | corte en chunks (`chunk.Splitter`) |
| `internal/parse` | parsers por tipo de archivo (`parse.DefaultRegistry`) |
| `internal/ingest` | pipeline de indexado y prune (`ingest.RunWalk`) |
| `internal/embed` | embedder ONNX (`embed.NewORT`, `embed.ORTOptions`) |
| `internal/service` | motor de búsqueda (`service.SearchRequest`) |
| `internal/wiring` | el motor armado y el store: `wiring.Open`, `wiring.OpenStore`, `wiring.OpenModels` |
| `internal/doctor` | el diagnóstico del entorno (`doctor.Run`): config, rutas, modelos, Qdrant, GPU |
| `internal/runtime` | versión del binario (`runtime.String`) |
| `tokenizers`, `uuid`, `yaml.v3` | tokenización, UUID de chunk y config |

### Se corre

```bash
argosctl <comando> [flags]
```

| Comando | Ejemplo |
|---|---|
| Estado inicial | `argosctl init --vault ~/Documents/Knowledge` |
| Modelos | `argosctl models install qwen3-embed-0.6b` |
| Bases | `argosctl db create ~/Documents/Knowledge --name knowledge` |
| Indexar | `argosctl index --db knowledge` |
| Buscar | `argosctl search "cuál es el plan" --db knowledge` |
| Servicio | `argosctl service load all` |
| Diagnóstico | `argosctl doctor` |

Códigos de salida: `1` para error de uso, `2` para el resto (modelo
inexistente, modelo no instalado, store caído).

## Archivos

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `main.go` | 171 | El arranque: el despacho por tabla (`commands`), versión, ayuda, carga de config y los helpers genéricos (`truncate`, `orNone`, `splitList`…) | El binario `argosctl`; nada importable (`package main`) | `internal/config`, `internal/models`, `internal/registry`, `internal/runtime` |
| `cmd_db.go` | 505 | La familia `db`: crear, listar, inspeccionar, borrar y reindexar bases, con `stats` y `docs` sobre el manifiesto; `db create` deja su colección como configuración inicial si no hay ninguna | Los subcomandos de `db`; nada importable (`package main`) | `internal/config`, `internal/db`, `internal/manifest`, `internal/registry`, `internal/wiring` |
| `cmd_models.go` | 351 | La familia `models`: lista, catálogo, ficha, borrado y verificación de lo instalado | Los subcomandos de `models`; nada importable (`package main`) | `internal/config`, `internal/db`, `internal/models`, `internal/registry`, `internal/wiring` |
| `cmd_models_install.go` | 237 | Instalar y sincronizar modelos: descarga, sha256, pin y elección del default | La instalación de modelos; nada importable (`package main`) | `internal/config`, `internal/models`, `internal/registry` |
| `cmd_config.go` | 360 | La familia `config`: leer, escribir y resetear claves con punto sobre el YAML crudo, avisar cuando una variable del entorno pisa la clave escrita, y la clave nueva `index.upsert_batch` | Los subcomandos de `config`; nada importable (`package main`) | `internal/config` |
| `cmd_index.go` | 416 | La familia `index`: recorrer el vault, validar las dims de la base contra el modelo, resolver el umbral del guardián de RSS, decidir el prune y correr el pipeline de indexado | El subcomando `index`; nada importable (`package main`) | `internal/chunk`, `internal/config`, `internal/db`, `internal/embed`, `internal/ingest`, `internal/manifest`, `internal/parse`, `internal/registry`, `internal/vault`, `internal/wiring` |
| `cmd_index_probe.go` | 168 | Las sondas del indexado: dims efectivos, validación de las dims contra el catálogo, truncado, nombres de colección, provider de ONNX y filtro por path | Las sondas que comparte `cmd_index.go`; nada importable (`package main`) | `internal/config`, `internal/db`, `internal/embed`, `internal/registry`, `internal/vault`, `internal/wiring` |
| `cmd_search.go` | 300 | La familia `search`: el camino por `argosd` y el motor local | El subcomando `search`; nada importable (`package main`) | `internal/config`, `internal/service`, `internal/wiring` |
| `cmd_doctor.go` | 50 | El subcomando `doctor`: parsea los flags, pide el informe a `internal/doctor` y lo imprime con el símbolo de cada estado | El subcomando `doctor`; nada importable (`package main`) | `internal/doctor` |
| `cmd_doctor_mem.go` | 229 | El informe de memoria de `doctor --mem`: el RSS del proceso, la RAM del host, los contenedores de Argos y el delta por modelo | `cmdDoctorMem` (privado); nada importable (`package main`) | `internal/config` |
| `cmd_misc.go` | 441 | Las familias sueltas: `init`, `paths`, `service`, `snapshot`, `completion` y `eval`, más el tipo `kvFlag` | Los subcomandos sueltos; nada importable (`package main`) | `internal/config`, `internal/db`, `internal/wiring` |
### Archivos de prueba

No forman parte del mapa de producción (la regla 4 los excluye de la tabla
principal), pero son los que sostienen el CLI.

| Archivo | Líneas | Qué prueba |
|---|---|---|
| `catalog_test.go` | 356 | `models list`, `models catalog`, `models show` y `doctor`: tabla, filtros, default y descargas interrumpidas |
| `cli_test.go` | 127 | `paths` y los bordes de `doctor` (home no escribible, colección inexistente) |
| `cmd_doctor_mem_test.go` | 70 | `doctor --mem`: el parser de `docker stats` (`210MiB / 2GiB`), las unidades que no conoce y la tabla de modelos |
| `cmd_index_pause_test.go` | 97 | El flag `--pause-at-pct`: la resolución del umbral, el rango válido y la ayuda del comando |
| `config_test.go` | 653 | `getKey`, `setKey` y `resetKey`: cada clave documentada (incluido `index.upsert_batch`), valores inválidos, defaults, el aviso de variable que pisa la clave y que el entorno no queda congelado en el archivo |
| `db_docs_bug_test.go` | 116 | `db docs` con `--limit`/`--offset` negativos: error de uso en vez de panic (BUG-1) |
| `db_remove_test.go` | 34 | `db rm` borra una base con `meta.json` ilegible y Qdrant caído (R-1) |
| `db_test.go` | 535 | `db create`, `list`, `info`, `stats`, `docs`, `reindex` y `rm` |
| `dims_test.go` | 131 | Las dims que van a la colección: `validateDims` contra el catálogo y `db create` que rechaza las que el modelo no produce |
| `flags_fuzz_test.go` | 510 | Las invocaciones mal formadas: flags sin valor, errores de la biblioteca estándar que no son de uso, y el fuzz de `--help` |
| `init_test.go` | 189 | `init`: raíz de estado, `.env` del stack, y los bordes de doctor y config |
| `panic_test.go` | 292 | Los caminos que antesпанiqueaban: ventanas del prune que se desbordan, pins cortos y `--db all` recursivo |
| `run_test.go` | 286 | El despacho `run`, los alias y `exitCode` |
| `service_fake_test.go` | 685 | El daemon falso de `httptest`: `search`, `service`, `eval`, `index --dry-run`, `snapshot`, `models` y `config` |

### Bloques de `cmd_config.go`

Las funciones más largas del archivo, con las líneas medidas entre su
declaración y la siguiente.

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `setKey` | 112 | Escribe una clave de config validando el tipo, y deja `index.dims` en `auto` cuando el valor es `auto` |
| `cmdConfig` | 51 | Despacha `path`, `list`, `get` y `reset` de la config; `set` sale antes, a `configSet` |
| `getKey` | 63 | Lee una clave con punto de la config ya cargada |
| `resetKey` | 44 | Borra una clave del YAML crudo para que vuelva el default del código |
| `configSet` | 31 | Escribe una clave en el archivo (sin congelar el entorno) y avisa si una variable la pisa |
| `warnEnvOverride` | 11 | El aviso a stderr: la variable que pisa la clave escrita |

### Bloques de `cmd_db.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `dbDocs` | 88 | Lista los documentos del manifiesto con ventana `--offset`/`--limit`, en tabla o JSON |
| `dbStats` | 80 | Cuenta archivos y chunks por extensión desde el manifiesto, en tabla o JSON |
| `dbCreate` | 76 | Crea la base con su colección: resuelve el modelo, valida sus dims contra el catálogo, pide a `internal/db` la operación completa (que hace el rollback) e imprime las cuatro líneas |
| `dbReindex` | 62 | Reindexa una base con otro modelo: valida las dims del modelo nuevo, pide la siguiente generación de `internal/db` e imprime los dos pasos siguientes |
| `dbRemove` | 61 | Borra la base y su colección, con las comprobaciones de `--force` |

### Bloques de `cmd_index.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `cmdIndex` | 182 | Recorre el vault, resuelve la base, arma los filtros, decide si el prune puede correr y muestra el resumen por extensión |
| `runIndex` | 135 | Cablea el pipeline real: modelo, Qdrant, manifiesto, splitter e `ingest.RunWalk` con el flag de recorrido parcial, las dims de la base y el umbral del guardián de RSS |
| `chunkStats` | 58 | Cuenta los chunks con el tokenizador real del modelo de embedding |
| `pauseAtPctFor` | 8 | Resuelve el umbral del guardián: el flag sobreescribe la config para esa corrida |

### Bloques de `cmd_misc.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `cmdSnapshot` | 88 | Los cuatro subcomandos de snapshot contra la colección de la base pedida |
| `cmdService` | 67 | Estado, carga y descarga de modelos en `argosd` |
| `cmdEval` | 55 | Corre el set de eval contra el servicio residente y calcula recall@k y MRR |
| `cmdInit` | 52 | Crea la raíz de estado, guarda la config y escribe el `.env` del stack |
| `memoryStates` | 36 | Pregunta a `argosd` qué modelos tiene cargados en memoria |
| `cmdCompletion` | 39 | El script de autocompletado para bash, zsh y fish |

### Bloques de `cmd_models.go`

| Bloque | Líneas | Qué resuelve |
|---|---|---|
| `modelsShow` | 73 | Ficha de un modelo: task, dims, licencia, archivos y pins |
| `modelsList` | 65 | Tabla de los modelos del catálogo con RAM, disco, instalado y default |
| `modelsCatalog` | 54 | Catálogo completo del registro con filtros por task y tier |
| `modelsRemove` | 50 | Borra un modelo instalado, negándose si es el default o lo usa una base |
| `modelsVerify` | 38 | Verifica el sha256 de los archivos instalados contra el pin |

## Decisiones

### El motor lo arma `internal/wiring`, no el CLI

- **Por qué:** el daemon y el camino local de `search` necesitan el mismo motor
  con las mismas fábricas. Armado en los dos lados ya divergió: el daemon
  decía "no está instalado" y el CLI decía qué comando lo arregla.
- **Alternativa descartada:** que el CLI siga cableando sus propias fábricas.
- **Costo:** el CLI pierde el acceso directo a `internal/embed` y
  `internal/rerank`: pide `wiring.Open(cfg)` y usa `app.Engine`. El runtime
  de ONNX lo resuelve el composition root desde `paths.home`, no desde
  `ARGOS_HOME`.

### Un archivo por familia, no por subcomando

- **Por qué:** 2.870 líneas en un solo archivo no se revisan de un tirón; el
  CLI creció por subcomando y la tabla de despacho (`commands`) ya marcaba
  las fronteras. Partirlo deja cada bloque con su contexto.
- **Alternativa descartada:** un archivo por subcomando: `models` e `index`
  se parten por su eje (instalar/verificar y las sondas del indexado), no
  por tamaño arbitrario, y los helpers genéricos (`splitList`, `truncate`)
  se quedan en `main.go` porque los usan dos o más familias.
- **Costo:** el mismo paquete `main`, once archivos y una tabla de despacho
  que sigue siendo la única fuente de enrutado. La cobertura está en
  66,9 % de las sentencias (`go test ./cmd/argosctl/ -cover -count=1`),
  concentrada en las familias que tienen red de tests.

### La consulta va antes de los flags

- **Por qué:** `argosctl search "consulta" --db notas` es lo que la gente
  escribe; el parser de la biblioteca estándar se detiene en el primer
  argumento posicional.
- **Alternativa descartada:** exigir los flags primero y documentarlo.
- **Costo:** el parseo de `search` es manual y mantiene una lista de flags que
  aceptan valor; si un flag nuevo no está en esa lista, se trata como
  posicional.

### El prune solo corre sobre el corpus completo

- **Por qué:** una lista parcial (filtrada, recortada o con entradas
  ilegibles) deja fuera archivos que siguen en disco; podar contra ella
  borra del índice contenido vivo.
- **Alternativa descartada:** podar siempre y avisar.
- **Costo:** un `--path` o un `--limit` deja el índice sin podar hasta la
  corrida completa; el CLI avisa que se omitió.

### `argosd` primero, motor local de respaldo

- **Por qué:** con el daemon vivo, la respuesta es de milisegundos; el motor
  local carga el modelo en el proceso y cuesta segundos.
- **Alternativa descartada:** solo motor local, o solo daemon.
- **Costo:** una caída del daemon se traduce en una carga de modelo en el
  cliente; `--local` permite elegir el camino explícitamente.

### El fallback local es solo para el daemon que no contesta

- **Por qué:** el fallback existía para cuando el daemon no está, no para cuando
  el daemon contesta con un error. Con `(false, nil)` en cualquier fallo, un
  error real (la colección que no existe) se cambiaba por una carga de modelo y
  el mensaje que veía el usuario era el del camino local, no el del daemon.
- **Alternativa descartada:** seguir con el fallback pero avisando por stderr.
- **Costo:** un daemon que responde con un 5xx obliga al cliente a mirar el
  daemon; el mensaje lo dice.

### El CLI no sabe qué pasa con la colección

- **Por qué:** la garantía de "la base y su colección, o nada" es una regla del dominio. En el CLI
  era un `defer` con un `_ = mgr.Remove(...)` al lado: nadie lo podía testear sin levantar
  Qdrant, y por eso no estaba testeado.
- **Alternativa descartada:** dejar el rollback en el CLI.
- **Costo:** el CLI abre el store antes de crear la base (el puerto se pasa ya construido) y no
  puede registrar una base sin su colección.

### `resetKey` edita el YAML crudo

- **Por qué:** guardar la struct cargada materializaría **todos** los defaults
  en el archivo, y el archivo dejaría de decir qué fue configurado a mano.
- **Alternativa descartada:** `cfg.Save` con la clave borrada.
- **Costo:** el borrado tiene que reimplementar el camino de la clave en el
  documento YAML.

### Las dims se validan en la CLI y en el pipeline

- **Por qué:** la colección de Qdrant fija su medida al crearse y no la cambia
  nunca. Una base con `dims: 512` en su metadata que recibe vectores de 1024
  falla tarde: el error de Qdrant, o peor, búsquedas que no devuelven nada.
  El CLI valida las dims **antes** de crear la base (`validateDims`) y el
  pipeline las vuelve a contrastar contra el modelo antes de escribir
  (`ingest.Options.Dims`).
- **Alternativa descartada:** que el store rechace el vector de otra medida:
  el error llega después de haber abierto la sesión y nombra la colección, no
  la causa.
- **Costo:** el CLI tiene que saber leer la metadata de la base para pasarle
  las dims al pipeline, y el catálogo pasa a ser la referencia de la medida
  válida de cada modelo.
