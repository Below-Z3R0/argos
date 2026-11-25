# `internal/manifest`

Registro por archivo del estado del indexado. Es el **plano de control** del indexado
incremental: no guarda vectores, guarda *qué se indexó y con qué ids*.

```
internal/manifest/manifest.go   245 líneas
internal/manifest/manifest_test.go
internal/manifest/manifest_contract_test.go
internal/manifest/manifest_regresion_test.go
internal/manifest/bugs.md
internal/manifest/tests.md
```

## Lo primero: no es un JSON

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
| ¿Es atómico? | **Sí**, a nivel de commit de bbolt. **No** ante corrupción de datos (ver [Atomicidad](#atomicidad)) |

**Lo que el archivo NO tiene:** checksum de datos. bbolt solo hashea las dos páginas
`meta`, no las de datos: un byte alterado dentro de un valor se acepta en silencio.
Ver [Atomicidad](#atomicidad) y `bugs.md`, BUG-4.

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

`ChunkRef` es solo `{id, hash}`: el **id** es el id del punto en Qdrant y el **hash** es el
hash del texto del chunk. El `id` es lo que permite borrar; el `hash` sirve para detectar
reuso.

## Dónde vive

| Productor | Ruta |
|---|---|
| `argosctl index` | `<home>/data/<coleccion>/manifest.db` (`cmd/argosctl/main.go:1505`, con `safeName()` sobre el nombre de la colección) |
| Bases administradas | `<dir de la base>/manifest.db` (`internal/db/db.go:42`, `Manager.ManifestPath`) |

`Open` crea el directorio padre si no existe (`os.MkdirAll`, `manifest.go:61`), así que el
primer index sobre una colección nueva no necesita que nadie prepare `data/`.

## Contrato de la API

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
   ver [El contrato de los ids](#el-contrato-de-los-ids-de-chunks) y BUG-1.
2. **`Put` con `Rel` vacío falla** con `key required` de bbolt: la clave es el `rel`.
   Y `Put` con un estado que **no describe ningún archivo** (ni `hash` ni ids de chunks)
   falla antes de tocar la base, con `manifest: put <rel>: the state describes no file`:
   ese registro no se podría leer después (BUG-10).
3. **`Get` y `All` tratan igual un registro dañado.** `Get` **no falla**: un registro
   ilegible —o uno que decodifica pero no describe un archivo— se devuelve como
   **ausente** (`(FileState{}, false, nil)`), para que el archivo se reindexe y el `Put` de
   la corrida siguiente repare la entrada (BUG-7, BUG-10). `All` tampoco falla: saltea el
   registro, lo loguea con `slog.Warn` y devuelve el resto, y `AllWithCorrupt` lo nombra
   aparte. Lo que **sí** falla es la base, y ese error sale marcado con `ErrDatabase` —
   **nunca** con `ErrCorruptValue`: un fallo de la base no vuelve dañado al dato (BUG-8).
4. **`All` no es un snapshot ordenado por tiempo**: es el orden de clave de bbolt, o sea
   lexicográfico por `rel`. No confíes en el orden de `All` para nada temporal.

### `Put` y el error de serialización

`FileState` se serializa con `json.Marshal` antes de escribir. El único campo que puede
fallar es `Indexed time.Time`: `time.Time.MarshalJSON` rechaza años fuera de `[0,9999]`.
Un `Indexed` con año 10000 hace fallar el `Put` **antes** de tocar la base.

## Atomicidad

La pregunta del encargo —"¿qué pasa si el proceso muere escribiendo?"— tiene respuesta
distinta a la de un JSON, y es mejor:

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
correcta es transaccional y vive en `ingest`. Ver [`bugs.md`](bugs.md), BUG-12.

El otro modo de falla real es peor: perder el archivo entero (ver abajo).

### Concurrencia

- bbolt serializa las transacciones de escritura: varias goroutines pueden llamar `Put` en
  paralelo sobre la misma `*Manifest` sin corromper nada.
- **Un proceso a la vez por archivo.** bbolt toma un `flock` sobre el archivo. Un segundo
  `Open` del mismo path **espera 5 segundos** (`Timeout: 5 * time.Second`,
  `manifest.go:64`) y después falla con `timeout`. Ese error dice que **otro proceso puede
  tener el manifiesto abierto** (BUG-6) — y solo ese error lo dice: un `Open` que falla
  por otro motivo (el archivo no es una base, no hay permiso) sale con el mensaje pelado,
  sin culpar a un proceso que no existe (BUG-11).

## El contrato de los ids de chunks

Este es el punto más importante del módulo.

`ingest` borra los puntos viejos de dos maneras y **las dos dependen del manifiesto**:

| Situación | Qué borra | De dónde salen los ids |
|---|---|---|
| El archivo **cambió** | `DeleteByIDs(collection, stale)` | `prev.Chunks[].ID` — la lista de ids del manifiesto |
| El archivo **desapareció** del disco | `DeleteByIDs(collection, ids)` (o `DeleteByPayload(collection, "path", rel)` si la entrada no tiene ids) | `st.Chunks[].ID` — la lista de ids del manifiesto |

`ingest.go:235-241` calcula `stale` comparando los ids guardados contra los ids deseados
del chunking actual. **No hay otra fuente de esos ids.** Qdrant no sabe qué puntos
pertenecen a qué archivo más allá del payload, y el payload `file_hash` cambia cuando el
archivo cambia: por eso los chunks viejos de un archivo *modificado* no se pueden borrar
por payload, solo por id.

Consecuencias, que hay que tratar como contrato:

1. **Sin manifiesto no hay prune.** Si el archivo `manifest.db` se pierde, los puntos de
   los archivos que desaparecieron quedan en Qdrant **para siempre**: `prune` recorre
   `man.All()` y si no hay manifiesto, no hay lista de archivos ausentes que borrar.
2. **Perder la lista de ids de un archivo deja puntos huérfanos** aunque el manifiesto
   sobreviva: sin `Chunks` no hay `DeleteByIDs` posible.
3. **Los ids son deterministas** (`internal/chunk/chunk.go:142-144`: UUID v5 sobre
   `rel#hash#occurrence`), pero eso solo permite *reconstruir* los ids de un archivo que
   **sigue existiendo y no cambió**. No permite recuperar los ids de un archivo borrado:
   su contenido ya no está y `file_hash` tampoco se puede adivinar.
4. Por eso `ingest` **nunca borra antes de escribir**: el upsert va primero
   (`ingest.go:296`), el `DeleteByIDs` después (`ingest.go:312`), y el `Put` del manifiesto
   al final (`ingest.go:337`). Al revés, un fallo del upsert dejaría el archivo sin
   contenido.

### Por qué `Hash` y `Chunks` están juntos

`FileState.Hash` (hash del archivo completo) sirve para el prune por payload.
`FileState.Chunks[].Hash` (hash de cada chunk) sirve para saber si un chunk se puede
reusar sin re-embedder. `FileState.Chunks[].ID` es el id del punto en Qdrant. Son tres
cosas distintas y el manifiesto guarda las tres.

## Relación con `ingest`

`ingest` usa el manifiesto así:

```
man.Get(rel)      → decide skip / reuso / updated
man.Put(state)    → guarda el estado nuevo (con la lista de ids)
man.All()         → prune: encuentra archivos que ya no están en disco
man.Delete(rel)   → prune: se desregistra el archivo ya borrado
```

Un registro ilegible **no** tumba la corrida entera ni mata al archivo. `Get` lo trata
como **ausente** (sin error), así que `ingest` lo indexa como si fuera nuevo y el `Put` de
esa corrida **repara** la entrada: el archivo deja de estar muerto y sus puntos vuelven a
tener handle para el prune (BUG-7, BUG-10). Lo que sí se acumula en `stats.Errors` es un
**fallo de la base**, y eso termina con `"%d archivos fallaron"` en `argosctl index`.

Ver [`bugs.md`](bugs.md), BUG-7.

## Qué NO garantiza este módulo

- **No es una base de verdad**: no valida que el `hash` corresponda al archivo, ni que los
  ids existan en Qdrant. Es un registro de lo que *se dijo* que se indexó.
- **No repara nada**: no regenera ids, no verifica contra Qdrant, no detecta drift entre
  el manifiesto y la colección.
- **No versiona**: `Put` sobreescribe y `Delete` borra. No hay historial.
- **No es multi-proceso**: un `Open` por archivo, en un proceso.
- **No es portable entre versiones de bbolt**: el formato de página es interno de bbolt.

## Bugs conocidos

Ver [`bugs.md`](bugs.md). La numeración es la de ese archivo, y cada entrada dice si está
**arreglada** (con su commit), **aceptada** (con el motivo) o **propuesta** (con el cambio
de contrato que haría falta).

Estado actual:

| # | Sev | Qué es | Estado |
|---|---|---|---|
| BUG-1 | HIGH | Un `Put` sin `Chunks` borra la lista de ids → puntos huérfanos | contrato del llamador (`ingest` ya borra antes del `Put`) |
| BUG-2 | HIGH | Un valor ilegible tumbaba `All` → se abortaba el prune | arreglado (`7767617`, `4f7779b`) |
| BUG-3 | HIGH | Renombrar un archivo borra su contenido del índice | arreglado en `ingest` (`f602c2a`) |
| BUG-4 | MEDIUM | Las páginas de datos no tienen checksum | limitación aceptada (es de bbolt) |
| BUG-5 | LOW | `Put`/`Delete` sin el prefijo `manifest:` | arreglado |
| BUG-6 | LOW | El lock de 5 s no decía que hay otro proceso | arreglado |
| BUG-7 | HIGH | Un registro ilegible dejaba al archivo muerto | arreglado (`4f7779b`) |
| BUG-8 | MEDIUM | `Get` marcaba los errores de base como `ErrCorruptValue` | arreglado (`4d9ff33`) |
| BUG-9 | HIGH | `All` devolvía el `rel` del valor, no el de la clave | arreglado (`ca4e546`) |
| BUG-10 | MEDIUM | Un valor JSON vacío (`null`, `{}`) pasaba como registro sano | arreglado (`2ef4e55`) |
| BUG-11 | LOW | El mensaje de `Open` culpaba a "otro proceso" en cualquier error | arreglado |
| BUG-12 | MEDIUM | Corte entre el upsert y el `Put`: puntos que el manifiesto nunca nombra | **PROPUESTO** (la solución es transaccional y toca `ingest`) |
| BUG-13 | LOW | Este README describía el contrato anterior a `7767617` | arreglado (este commit) |

## Tests

Ver [`tests.md`](tests.md).
