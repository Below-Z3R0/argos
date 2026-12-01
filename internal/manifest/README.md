# `internal/manifest` — el plano de control del indexado

## Qué es y por qué existe

Registro por archivo del estado del indexado: qué se indexó, con qué hash, con qué modelo y
**con qué ids de chunk**. Es el **plano de control** del indexado incremental: no guarda
vectores, guarda *qué se indexó y con qué ids*.

Sin este registro, el indexado incremental no existiría. Para no reprocesar un archivo hay que
saber cómo estaba la corrida anterior, y para borrar los puntos de un archivo que desaparece del
vault hay que saber **qué puntos son**. Qdrant no sabe a qué archivo pertenece un punto más allá
del payload, y el payload del hash de contenido cambia cuando el archivo cambia: por eso los
chunks viejos de un archivo *modificado* no se pueden borrar por payload, sólo por id.

### Lo primero: no es un JSON

El encargo original daba por hecho un archivo JSON con un objeto por archivo. **No lo es.**

El manifiesto es una base [bbolt](https://github.com/etcd-io/bbolt) v1.5.0 — **un solo
archivo** — y el JSON aparece en un solo lugar: como codificación del *valor* de cada
entrada dentro del bucket `files`.

| Pregunta | Respuesta |
|---|---|
| ¿Un archivo o varios? | **Uno**: `manifest.db` |
| ¿Formato? | bbolt (bucket `files`), no JSON |
| ¿Dónde vive? | `<home>/data/<coleccion>/manifest.db` (ver abajo) |
| ¿Se puede editar a mano? | No. Es un archivo binario de páginas bbolt |
| ¿Es atómico? | **Sí**, a nivel de commit de bbolt. **No** ante corrupción de datos (ver abajo) |

**Lo que el archivo NO tiene:** checksum de datos. bbolt solo hashea las dos páginas
`meta`, no las de datos: un byte alterado dentro de un valor se acepta en silencio.
Ver abajo y `bugs.md`, BUG-4.

El JSON es interno a cada entrada:

```json
{
  "rel": "learning/ia/harness/harness-index.md",
  "hash": "9f2c…",
  "mtime": 1762000000,
  "size": 4180,
  "model": "bge-m3",
  "chunks": [{"id": "0f7a…", "hash": "c1d4…"}],
  "indexed_at": "2026-11-18T12:00:00Z"
}
```

`ChunkRef` (`manifest.go:37-40`) es solo `{id, hash}`: el **id** es el id del punto en Qdrant y
el **hash** es el hash del texto del chunk. El `id` es lo que permite borrar; el `hash` sirve para
detectar reuso.

### Dónde vive

| Productor | Ruta |
|---|---|
| `argosctl index` | `<home>/data/<coleccion>/manifest.db` (`cmd/argosctl/main.go:1509`, con `safeName()` sobre el nombre de la colección) |
| Bases administradas | `<dir de la base>/manifest.db` (`internal/db/db.go:42`, `Manager.ManifestPath`) |

`Open` crea el directorio padre si no existe (`os.MkdirAll`, `manifest.go:61`), así que el
primer index sobre una colección nueva no necesita que nadie prepare `data/`.

## Qué NO hace

- **No indexa.** Eso es `internal/ingest`: acá sólo se le pregunta y se le escribe el estado.
- **No guarda vectores.** Eso es `internal/store/qdrant`: el manifiesto guarda los **ids** de los
  puntos, no los puntos.
- **No borra nada del store.** El prune de `internal/ingest` decide qué borrar y con qué
  criterio; la lista de ids sale de acá.
- **No valida que el hash corresponda al archivo.** No abre el archivo del vault para
  comprobarlo: es un registro de lo que *se dijo* que se indexó.
- **No repara nada.** No regenera ids, no verifica contra Qdrant, no detecta drift entre el
  manifiesto y la colección.
- **No versiona.** `Put` sobreescribe y `Delete` borra. No hay historial.
- **No es multi-proceso.** Un `Open` por archivo, en un proceso (ver abajo).

## Features

### El contrato de la API

- **Entrada:** un path (para `Open`), una ruta relativa al vault (para `Get` y `Delete`) o un
  `FileState` completo (para `Put`). Nada más: el manifiesto no recibe ni devuelve vectores.
- **Salida:** `Open` devuelve un `*Manifest` listo; `Get` devuelve el `FileState` y un booleano
  de encontrado; `Put` y `Delete` no devuelven nada más que el error; `All` y `AllWithCorrupt`
  devuelven la lista de estados legibles (y, en el segundo caso, las claves dañadas).
- **Errores:** `Open` falla si no puede crear el directorio, si el lock lo tiene otro proceso
  (espera 5 s y da `timeout`), si el archivo no es una base válida o si no puede crear el bucket;
  `Put` falla si el estado no describe un archivo o si no se puede serializar; `Get` y `All`
  fallan **solo** por fallo de la base, marcado con `ErrDatabase`. Un registro dañado **no** es
  error: se reporta como ausente.

| Método | Garantía | Detalle |
|---|---|---|
| `Open(path)` | Devuelve un manifiesto usable o error. Crea el archivo y el bucket `files` | `manifest.go:59` |
| `Close()` | Cierra la base | `manifest.go:88` |
| `Get(rel)` | `(FileState{}, false, nil)` si no existe, **o si el registro no es usable**; `(estado, true, nil)` si existe y es legible | `manifest.go:105` |
| `Put(st)` | Escribe el registro de `st.Rel` **completo**, o falla si `st` no describe un archivo | `manifest.go:166` |
| `Delete(rel)` | Borra el registro. **Borrar algo que no existe no es error** | `manifest.go:183` |
| `All()` | Todos los registros **legibles**, **ordenados por clave** (byte a byte). Los ilegibles se saltean y se loguean | `manifest.go:193` |
| `AllWithCorrupt()` | Lo mismo, y además las **claves** que no se pudieron leer | `manifest.go:208` |

Cuatro detalles que no son obvios:

1. **`Put` reemplaza, no fusiona.** El registro entero se sobreescribe. Si llamás con un
   `FileState` sin `Chunks`, **borrás la lista de ids del archivo**. Esto no es un detalle:
   ver "El contrato de los ids de chunks" y BUG-1.
2. **`Put` con `Rel` vacío falla** con `key required` de bbolt: la clave es el `rel`.
   Y `Put` con un estado que **no describe ningún archivo** (ni `hash` ni ids de chunks)
   falla antes de tocar la base, con `manifest: put <rel>: the state describes no file`:
   ese registro no se podría leer después (BUG-10). La regla que decide qué es "describir un
   archivo" está en `describesFile` (`manifest.go:155`): el hash **o** los ids de chunks.
   Un archivo que no produjo chunks **no** es ese caso: tiene su hash igual, y sólo la lista
   de ids es vacía (BUG-1).
3. **`Get` y `All` tratan igual un registro dañado.** `Get` **no falla**: un registro
   ilegible —o uno que decodifica pero no describe un archivo— se devuelve como
   **ausente** (`(FileState{}, false, nil)`), para que el archivo se reindexe y el `Put` de
   la corrida siguiente repare la entrada (BUG-7, BUG-10). `All` tampoco falla: saltea el
   registro, lo loguea con `slog.Warn` y devuelve el resto, y `AllWithCorrupt` lo nombra
   aparte. Lo que **sí** falla es la base, y ese error sale marcado con `ErrDatabase` —
   **nunca** con `ErrCorruptValue`: un fallo de la base no vuelve dañado al dato (BUG-8).
4. **`All` no es un snapshot ordenado por tiempo**: es el orden de clave de bbolt, o sea
   lexicográfico por `rel`. No confíes en el orden de `All` para nada temporal.

Los dos centinelas del paquete dicen justo eso:

```go
var ErrCorruptValue = errors.New("corrupt value")   // manifest.go:29
var ErrDatabase = errors.New("database failure")    // manifest.go:34
```

`ErrCorruptValue` marca un valor que no se pudo decodificar: la base está sana, **ese** valor
está dañado. `ErrDatabase` marca un fallo de la base: las entradas están bien y no deben
borrarse por eso. La distinción importa porque la primera es reparable (se borra esa entrada)
y la segunda no.

### `Put` y el error de serialización

- **Entrada:** el `FileState` a guardar: su `Rel` es la clave y su cuerpo es el valor.
- **Salida:** nada: el valor queda escrito en el bucket `files`, replacing el registro anterior
  por completo.
- **Errores:** `manifest: put <rel>: the state describes no file: it has neither a hash nor chunk ids`
  si el estado no tiene hash ni ids de chunks (falla **antes** de tocar la base); el error de
  `json.Marshal` si `Indexed` tiene un año fuera de `[0,9999]`; `key required` de bbolt si el
  `Rel` viene vacío; y el error de la base si la transacción de escritura falla.

`FileState` se serializa con `json.Marshal` antes de escribir. El único campo que puede
fallar es `Indexed time.Time`: `time.Time.MarshalJSON` rechaza años fuera de `[0,9999]`.
Un `Indexed` con año 10000 hace fallar el `Put` **antes de tocar la base**.

### Atomicidad

- **Entrada:** las operaciones de escritura (`Put`, `Delete`) sobre la base abierta.
- **Salida:** el estado de la base **siempre** es el del último commit completo: si el proceso
  muere en cualquier punto, no queda un "corte a mitad".
- **Errores:** un fallo de la base sale como error de la transacción, y `Open` sobre un archivo
  que no es una base válida falla con `invalid database` sin borrarlo ni pisarlo. El límite de la
  garantía: bbolt solo hashea las dos páginas `meta`, no las de datos, así que un byte corrupto
  dentro de un valor se acepta en silencio.

La pregunta "qué pasa si el proceso muere escribiendo" tiene respuesta distinta a la de un
JSON, y es mejor:

- bbolt es **copy-on-write con una sola página meta**. Un commit escribe páginas nuevas,
  fsynchea, y recién después actualiza la página meta. Si el proceso muere en cualquier
  punto, la base queda en el **estado del último commit completo**.
- **Ojo con el alcance de esa garantía**: bbolt solo hashea las dos páginas `meta`, **no
  las páginas de datos**. Un byte corrupto dentro de un valor se acepta en silencio: el
  manifiesto devuelve un id de chunk alterado y no dice nada. Ver `bugs.md`, BUG-4.
- El `Put` de un `FileState` es **una sola clave/valor**: o entra entero o no entra.
- `Open` sobre un archivo que no es una base válida **falla** (`invalid database`). No
  borra el archivo ni lo pisa: un manifiesto corrupto no se convierte en un manifiesto
  vacío en silencio. Pero como no hay checksum de datos, un manifiesto *parcialmente*
  corrupto sí se abre: en ese caso el fallo aparece después, al leer el valor.

O sea: **no existe el "corte a mitad" que deje al manifiesto mismo sin poder
prunear.** La base queda siempre en el último commit completo.

Ojo con el alcance: eso garantiza la consistencia **del manifiesto**, no del par
manifiesto + Qdrant. El `Put` del manifiesto va **después** del upsert a
Qdrant, así que un corte entre los dos deja puntos en Qdrant que el manifiesto
todavía no nombra — y sin ese nombre no hay forma de borrarlos. Es un problema
de **orden**, no de atomicidad, y su cierre es **PROPUESTO** porque la solución
correcta es transaccional y vive en `internal/ingest`. Ver [`bugs.md`](bugs.md), BUG-12.

El otro modo de falla real es peor: perder el archivo entero (ver abajo).

### Concurrencia

- **Entrada:** llamadas concurrentes a `Put` sobre la misma `*Manifest`, y un segundo `Open` del
  mismo path desde otro proceso.
- **Salida:** las escrituras se serializan: varias goroutines pueden llamar `Put` en paralelo sin
  corromper nada. Un solo proceso puede tener el manifiesto abierto a la vez.
- **Errores:** el segundo `Open` **espera 5 segundos** (`Timeout: 5 * time.Second`) y después
  falla con `timeout`, y ese mensaje es el único que dice que otro proceso puede tener el
  manifiesto abierto. Un `Open` que falla por otro motivo (el archivo no es una base, no hay
  permiso) sale con el mensaje pelado, sin culpar a un proceso que no existe.

- bbolt serializa las transacciones de escritura: varias goroutines pueden llamar `Put` en
  paralelo sobre la misma `*Manifest` sin corromper nada.
- **Un proceso a la vez por archivo.** bbolt toma un `flock` sobre el archivo. Un segundo
  `Open` del mismo path **espera 5 segundos** (`Timeout: 5 * time.Second`,
  `manifest.go:64`) y después falla con `timeout`. Ese error dice que **otro proceso puede
  tener el manifiesto abierto** (BUG-6) — y solo ese error lo dice: un `Open` que falla
  por otro motivo (el archivo no es una base, no hay permiso) sale con el mensaje pelado,
  sin culpar a un proceso que no existe (BUG-11).

### El contrato de los ids de chunks

- **Entrada:** un `FileState` con su lista de `Chunks` (cada `ChunkRef` con su `ID` y su `Hash`),
  y la lista de ids que el chunking actual produjo para el mismo archivo.
- **Salida:** los ids que hay que borrar en Qdrant: los ids guardados que ya no están en la lista
  nueva (`stale`) y los ids de un archivo que desapareció del disco. Son la **única** fuente de
  esos ids.
- **Errores:** ninguno: el módulo no borra nada, solo guarda y devuelve el estado. El riesgo es
  de omisión, no de excepción: sin manifiesto no hay prune, y perder la lista de ids de un
  archivo deja puntos huérfanos aunque el manifiesto sobreviva.

Este es el punto más importante del módulo.

`internal/ingest` borra los puntos viejos de dos maneras y **las dos dependen del manifiesto**:

| Situación | Qué borra | De dónde salen los ids |
|---|---|---|
| El archivo **cambió** | `DeleteByIDs(collection, stale)` | `prev.Chunks[].ID` — la lista de ids del manifiesto |
| El archivo **desapareció** del disco | `DeleteByIDs(collection, ids)` (o `DeleteByPayload(collection, "path", rel)` si la entrada no tiene ids) | `st.Chunks[].ID` — la lista de ids del manifiesto |

`ingest.go:230-241` calcula `stale` comparando los ids guardados contra los ids deseados
del chunking actual. **No hay otra fuente de esos ids.** Qdrant no sabe qué puntos
pertenecen a qué archivo más allá del payload, y el payload del hash de contenido cambia
cuando el archivo cambia: por eso los chunks viejos de un archivo *modificado* no se pueden
borrar por payload, solo por id.

Consecuencias, que hay que tratar como contrato:

1. **Sin manifiesto no hay prune.** Si el archivo `manifest.db` se pierde, los puntos de
   los archivos que desaparecieron quedan en Qdrant **para siempre**: `prune` recorre
   `man.All()` y si no hay manifiesto, no hay lista de archivos ausentes que borrar.
2. **Perder la lista de ids de un archivo deja puntos huérfanos** aunque el manifiesto
   sobreviva: sin `Chunks` no hay `DeleteByIDs` posible.
3. **Los ids son deterministas** (`internal/chunk/chunk.go:142-144`: UUID v5 sobre
   `rel#hash#occurrence`), pero eso solo permite *reconstruir* los ids de un archivo que
   **sigue existiendo y no cambió**. No permite recuperar los ids de un archivo borrado:
   su contenido ya no está y el hash de contenido tampoco se puede adivinar.
4. Por eso `internal/ingest` **nunca borra antes de escribir**: el upsert va primero
   (`ingest.go:296`), el `DeleteByIDs` después (`ingest.go:312`), y el `Put` del manifiesto
   al final (`ingest.go:337`). Al revés, un fallo del upsert dejaría el archivo sin
   contenido.

### Por qué `Hash` y `Chunks` están juntos

- **Entrada:** nada propio: son tres campos que el `FileState` ya traía del indexador.
- **Salida:** tres datos con tres usos distintos que el manifiesto guarda juntos: el hash del
  archivo completo (para el prune por payload), el hash de cada chunk (para saber si se puede
  reusar sin re-embeber) y el id del punto en Qdrant (para borrar).
- **Errores:** ninguno. La separación es de propósito, no una consecuencia: si el indexador
  guardara solo el hash del archivo, no podría borrar los puntos de un archivo modificado.

`FileState.Hash` (hash del archivo completo) sirve para el prune por payload.
`FileState.Chunks[].Hash` (hash de cada chunk) sirve para saber si un chunk se puede
reusar sin re-embedder. `FileState.Chunks[].ID` es el id del punto en Qdrant. Son tres
cosas distintas y el manifiesto guarda las tres.

### Relación con `internal/ingest`

- **Entrada:** el `rel` de cada archivo que el indexador encontró, y el `FileState` con el estado
  nuevo del archivo.
- **Salida:** la decisión que el indexador toma con lo que devuelve el manifiesto: saltar, reusar
  o reindexar; y, al final de la corrida, la lista de archivos ausentes para el prune.
- **Errores:** un registro ilegible **no** tumba la corrida: `Get` lo trata como ausente, así que
  el archivo se indexa como nuevo y el `Put` de esa corrida repara la entrada. Lo que sí se acumula
  en los errores de la corrida es un **fallo de la base**, marcado con `ErrDatabase`.

`internal/ingest` usa el manifiesto así:

```
man.Get(rel)      → decide skip / reuso / updated
man.Put(state)    → guarda el estado nuevo (con la lista de ids)
man.All()         → prune: encuentra archivos que ya no están en disco
man.Delete(rel)   → prune: se desregistra el archivo ya borrado
```

Un registro ilegible **no** tumba la corrida entera ni mata al archivo. `Get` lo trata
como **ausente** (sin error), así que `internal/ingest` lo indexa como si fuera nuevo y el
`Put` de esa corrida **repara** la entrada: el archivo deja de estar muerto y sus puntos
vuelven a tener handle para el prune (BUG-7, BUG-10). Lo que sí se acumula en los errores de
la corrida es un **fallo de la base**, y eso termina con `"%d archivos fallaron"` en
`argosctl index`.

Ver [`bugs.md`](bugs.md), BUG-7.

## Cómo lo consume otro módulo

```go
// Abre (o crea) el manifiesto en path.
func Open(path string) (*Manifest, error)

// Cierra la base.
func (m *Manifest) Close() error

// Devuelve el estado de un archivo.
func (m *Manifest) Get(rel string) (FileState, bool, error)

// Guarda el estado de un archivo.
func (m *Manifest) Put(st FileState) error

// Borra el registro de un archivo.
func (m *Manifest) Delete(rel string) error

// Todos los registros legibles.
func (m *Manifest) All() ([]FileState, error)

// Todos los registros legibles, más las claves que no se pudieron leer.
func (m *Manifest) AllWithCorrupt() ([]FileState, []string, error)
```

- **Qué recibe y qué devuelve.** `Get` devuelve el estado, un booleano que dice si el
  registro existe y es legible, y un error. `All` devuelve los estados legibles; `AllWithCorrupt`
  devuelve además las claves de los que no se pudieron leer. `Put` recibe un `FileState` y no
  devuelve nada: o entra entero o falla.
- **Qué errores puede devolver y cuándo.** `Open` falla si el padre no se puede crear, si el
  archivo no es una base válida, o si otro proceso lo tiene abierto (el error del lock lo dice
  explícitamente; los otros no culpan a un proceso fantasma). `Get`, `Put` y `Delete` fallan
  con `ErrDatabase` cuando la base falla. `Get` **no** falla por un valor dañado: lo trata
  como ausente. `Put` falla, antes de tocar la base, si el estado no describe un archivo.
  `Delete` de algo que no existe no es error.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Sí: un archivo bbolt, el
  `manifest.db` de la colección. Vive bajo `<home>/data/<coleccion>/` o bajo el directorio de
  la base administrada.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `internal/ingest` | `Get` para decidir el skip y el reuso, `Put` para guardar el estado con la lista de ids, `All` para el prune y `Delete` para desregistrar el archivo borrado |
| `cmd/argosctl` | `Open` sobre la ruta de la base administrada, `All` para contar los chunks y las entradas de los comandos de estadísticas y de documentos, y `Close` al terminar |

El contrato con `internal/ingest` es el `rel` como clave: es la ruta relativa del archivo al
vault, y es también la identidad del chunk (el id del chunk se deriva de ella).

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `manifest.go` | 245 | Abre y mantiene la base bbolt del manifiesto: guarda, lee, borra y lista el estado de cada archivo indexado, y distingue los datos dañados de los fallos de la base | `ChunkRef`, `FileState`, `Manifest`, `ErrCorruptValue`, `ErrDatabase`, `Open`, `Close`, `Get`, `Put`, `Delete`, `All`, `AllWithCorrupt` | — (solo biblioteca estándar + `go.etcd.io/bbolt`) |

## Decisiones

### El manifiesto es una base bbolt, no un JSON

- **Por qué:** el estado de cada archivo es un registro que se lee, se sobreescribe y se
  borra individualmente, y un JSON entero habría que reescribir completo en cada `Put`. bbolt
  además da **atomicidad de commit**: el proceso puede morir a mitad y la base queda en el
  último commit completo.
- **Alternativa descartada:** un archivo JSON con un objeto por archivo. Se descartó porque no
  hay escritura parcial: un corte a mitad dejaba el archivo truncado y el manifiesto entero
  ilegible.
- **Costo:** el archivo no se puede editar a mano ni leer con `cat`. Y bbolt no hashea las
  páginas de datos, así que la corrupción silenciosa de un valor sigue siendo posible
  (BUG-4, limitación aceptada).

### Un registro ilegible se trata como ausente, no como error

- **Por qué:** un valor dañado no debe dejar al archivo muerto para siempre. Si `Get` lo
  devuelve como ausente, el indexador lo reprocesa y el `Put` de esa corrida **repara** la
  entrada (BUG-7, BUG-10).
- **Alternativa descartada:** que `Get` fallara con un error. Se descartó porque el archivo
  que no se puede leer queda sin indexar y sus puntos quedan sin id: nunca más se podría
  prunear.
- **Costo:** un registro dañado no se distinguishe de un archivo nuevo en el camino normal.
  `AllWithCorrupt` existe para que el operador pueda verlo.

### Un fallo de la base no se marca como dato dañado

- **Por qué:** son dos clases de daño opuestas. Un valor dañado es reparable (se borra esa
  entrada); una base caída **no** vuelve dañadas a las entradas, y el llamador no debe
  borrarlas por eso (BUG-8).
- **Alternativa descartada:** un solo centinela para todo. Se descartó porque el llamador no
  podía decidir si debía reparar o esperar.
- **Costo:** dos centinelas que el llamador tiene que conocer. `Get` y `All` nunca devuelven
  `ErrCorruptValue`: esa clase se reporta con el booleano de `AllWithCorrupt`.

### `Put` no puede escribir un registro que no describe un archivo

- **Por qué:** un registro que decodifica pero no dice qué archivo es ni qué tiene es
  ilegible de nuevo en la siguiente lectura: el módulo se contradiría (BUG-10).
- **Alternativa descartada:** escribirlo y dejarlo para que `Get` lo trate como ausente. Se
  descartó porque el manifiesto admitiría entradas que nunca va a poder usar.
- **Costo:** el llamador tiene que construir un estado con hash o con ids. Un archivo que no
  produjo chunks tiene su hash igual, así que el caso real está cubierto.

### `Put` reemplaza el registro entero

- **Por qué:** el estado de un archivo es un todo: hash, modelo, mtime y la lista de ids.
  Fusionar dejaría ids viejos pegados a un archivo nuevo.
- **Alternativa descartada:** un `Put` parcial que sólo actualizara el hash. Se descartó
  porque el llamador tendría que saber qué campos cambian, y el forgets de un campo deja el
  registro mintiendo.
- **Costo:** `Put` sin `Chunks` **borra** la lista de ids (BUG-1). Es el contrato del llamador:
  si va a prunear, tiene que pasar la lista completa.

### La lista de ids de chunk es obligatoria para podar

- **Por qué:** es la única fuente de los ids de los puntos de un archivo. Qdrant no sabe a
  qué archivo pertenece un punto más allá del payload, y el payload del hash de contenido
  cambia cuando el archivo cambia.
- **Alternativa descartada:** borrar por payload (hash de contenido o ruta). Se descartó
  porque dos archivos con contenido idéntico comparten hash y podar uno se llevaba los puntos
  del otro (BUG-5, HIGH).
- **Costo:** el manifiesto guarda una lista por archivo, y esa lista tiene que sobrevivir a la
  corrida. Perderla deja puntos huérfanos aunque el manifiesto sobreviva.

### El prune es del indexador, no del manifiesto

- **Por qué:** el manifiesto no sabe qué archivos hay ahora en el vault: sólo sabe qué se
  indexó la última vez. La comparación entre "lo que hay" y "lo que había" es la diferencia
  entre el vault y el manifiesto, y eso es del indexador.
- **Alternativa descartada:** que el manifiesto expusiera un método de poda propio. Se descartó
  porque metería la política de borrado en el registro y rompería la separación entre
  "recuerdo" y "decisión".
- **Costo:** `internal/ingest` tiene que mantener la lista de archivos presentes para poder
  comparar, y por eso tiene que saber si esa lista es completa.

### El bucket se llama `files` y la clave es el `rel`

- **Por qué:** el `rel` es la ruta relativa del archivo al vault: única, estable y la misma
  identidad que usa el chunk. Con eso, el manifiesto no necesita un campo "nombre" aparte
  que pueda desincronizarse de la clave.
- **Alternativa descartada:** una clave sintética (un hash del path) con el `rel` adentro del
  valor. Se descartó porque la clave es la identidad: si el valor y la clave discrepan, hay
  que elegir uno, y la clave gana (`recordRel`, `manifest.go:240`).
- **Costo:** si el vault se mueve o cambia de raíz, los `rel` cambian y el manifiesto deja de
  describir los mismos archivos. Un manifiesto está atado a un vault.
