# `internal/manifest`

Registro por archivo del estado del indexado. Es el **plano de control** del indexado
incremental: no guarda vectores, guarda *qué se indexó y con qué ids*.

```
internal/manifest/manifest.go   153 líneas
internal/manifest/manifest_test.go
internal/manifest/manifest_contract_test.go
internal/manifest/manifest_regresion_test.go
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
| `argosctl index` | `<home>/data/<coleccion>/manifest.db` (`cmd/argosctl/main.go:1476`, con `safeName()` sobre el nombre de la colección) |
| Bases administradas | `<dir de la base>/manifest.db` (`internal/db/db.go:40`, `Manager.ManifestPath`) |

`Open` crea el directorio padre si no existe (`os.MkdirAll`, `manifest.go:51`), así que el
primer index sobre una colección nueva no necesita que nadie prepare `data/`.

## Contrato de la API

| Método | Garantía | Detalle |
|---|---|---|
| `Open(path)` | Devuelve un manifiesto usable o error. Crea el archivo y el bucket `files` | `manifest.go:49` |
| `Close()` | Cierra la base | `manifest.go:72` |
| `Get(rel)` | `(FileState{}, false, nil)` si no existe **o si el valor guardado está corrupto**; `(estado, true, nil)` si existe y es legible | `manifest.go:86` |
| `Put(st)` | Escribe el registro de `st.Rel` **completo** | `manifest.go:97` |
| `Delete(rel)` | Borra el registro. **Borrar algo que no existe no es error** | `manifest.go:111` |
| `All()` | Todos los registros **legibles**, **ordenados por clave** (byte a byte). Los ilegibles se saltean y se loguean | `manifest.go:121` |

Cuatro detalles que no son obvios:

1. **`Put` reemplaza, no fusiona.** El registro entero se sobreescribe. Si llamás con un
   `FileState` sin `Chunks`, **borrás la lista de ids del archivo**. Esto no es un detalle:
   ver [El contrato de los ids](#el-contrato-de-los-ids-de-chunks) y BUG-1.
2. **`Put` con `Rel` vacío falla** con `key required` de bbolt: la clave es el `rel`.
3. **`Get` y `All` tratan igual un valor ilegible.** `Get` **no falla**: un
   registro cuyo valor no es JSON válido se devuelve como **ausente**
   (`(FileState{}, false, nil)`), para que el archivo se reindexe y el `Put` de
   la corrida siguiente repare la entrada (BUG-7). `All` tampoco falla: saltea
   el registro ilegible, lo loguea con `slog.Warn` y devuelve el resto, y
   `AllWithCorrupt` lo nombra aparte. Lo que **sí** falla es la base, y ese
   error sale marcado con `ErrCorruptValue` — aunque hoy esa marca también
   aparece en los errores **de la base**, no solo en los del valor (BUG-8).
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
de **orden**, no de atomicidad. Ver [`bugs.md`](bugs.md), BUG-12.

El otro modo de falla real es peor: perder el archivo entero (ver abajo).

### Concurrencia

- bbolt serializa las transacciones de escritura: varias goroutines pueden llamar `Put` en
  paralelo sobre la misma `*Manifest` sin corromper nada.
- **Un proceso a la vez por archivo.** bbolt toma un `flock` sobre el archivo. Un segundo
  `Open` del mismo path **espera 5 segundos** (`Timeout: 5 * time.Second`,
  `manifest.go:54`) y después falla con `timeout`. El error no dice "ya hay otro proceso",
  dice "timeout": ver BUG-4.

## El contrato de los ids de chunks

Este es el punto más importante del módulo.

`ingest` borra los puntos viejos de dos maneras y **las dos dependen del manifiesto**:

| Situación | Qué borra | De dónde salen los ids |
|---|---|---|
| El archivo **cambió** | `DeleteByIDs(collection, stale)` | `prev.Chunks[].ID` — la lista de ids del manifiesto |
| El archivo **desapareció** del disco | `DeleteByPayload(collection, "file_hash", hash)` | `st.Hash` — el hash del archivo en el manifiesto |

`ingest.go:203-208` calcula `stale` comparando los ids guardados contra los ids deseados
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
3. **Los ids son deterministas** (`internal/chunk/chunk.go:103-111`: UUID v5 sobre
   `rel#hash#occurrence`), pero eso solo permite *reconstruir* los ids de un archivo que
   **sigue existiendo y no cambió**. No permite recuperar los ids de un archivo borrado:
   su contenido ya no está y `file_hash` tampoco se puede adivinar.
4. Por eso `ingest` **nunca borra antes de escribir**: el upsert va primero, el
   `DeleteByIDs` después (`ingest.go:257-269`). Al revés, un fallo del upsert dejaría el
   archivo sin contenido.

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

Un valor ilegible **no** tumba la corrida entera: `ingest.Run` acumula el error
de ese archivo en `stats.Errors` y sigue con los demás, y `argosctl index`
termina con `"%d archivos fallaron"`.

Pero ese archivo queda **muerto**: `Get` sigue fallando en él, así que no se
reindexa nunca más, y `All` lo saltea, así que el prune tampoco lo puede
borrar. Sus puntos quedan en Qdrant sin handle para borrarlos. Ver
[`bugs.md`](bugs.md), BUG-7.

## Qué NO garantiza este módulo

- **No es una base de verdad**: no valida que el `hash` corresponda al archivo, ni que los
  ids existan en Qdrant. Es un registro de lo que *se dijo* que se indexó.
- **No repara nada**: no regenera ids, no verifica contra Qdrant, no detecta drift entre
  el manifiesto y la colección.
- **No versiona**: `Put` sobreescribe y `Delete` borra. No hay historial.
- **No es multi-proceso**: un `Open` por archivo, en un proceso.
- **No es portable entre versiones de bbolt**: el formato de página es interno de bbolt.

## Bugs conocidos

Ver [`bugs.md`](bugs.md). La numeración es la de ese archivo. Los relevantes:
BUG-1 (un `Put` sin `Chunks` borra la lista de ids y deja puntos huérfanos),
BUG-2 (un valor corrupto bloqueaba el prune entero — **parcialmente arreglado**,
lo que queda es BUG-7), BUG-3 (renombrar un archivo borra su contenido del
índice), BUG-7 (un registro ilegible deja al archivo muerto para siempre) y
BUG-9 (un `rel` que no coincide con la clave hace que el prune borre el archivo
equivocado).

## Tests

Ver [`tests.md`](tests.md).
