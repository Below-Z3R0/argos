# `internal/manifest`

Registro por archivo del estado del indexado. Es el **plano de control** del indexado
incremental: no guarda vectores, guarda *qué se indexó y con qué ids*.

```
internal/manifest/manifest.go   117 líneas
internal/manifest/manifest_test.go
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

`Open` crea el directorio padre si no existe (`os.MkdirAll`, `manifest.go:43`), así que el
primer index sobre una colección nueva no necesita que nadie prepare `data/`.

## Contrato de la API

| Método | Garantía | Detalle |
|---|---|---|
| `Open(path)` | Devuelve un manifiesto usable o error. Crea el archivo y el bucket `files` | `manifest.go:41` |
| `Close()` | Cierra la base | `manifest.go:62` |
| `Get(rel)` | `(FileState{}, false, nil)` si no existe; `(estado, true, nil)` si existe | `manifest.go:65` |
| `Put(st)` | Escribe el registro de `st.Rel` **completo** | `manifest.go:83` |
| `Delete(rel)` | Borra el registro. **Borrar algo que no existe no es error** | `manifest.go:94` |
| `All()` | Todos los registros, **ordenados por clave** (byte a byte) | `manifest.go:101` |

Cuatro detalles que no son obvios:

1. **`Put` reemplaza, no fusiona.** El registro entero se sobreescribe. Si llamás con un
   `FileState` sin `Chunks`, **borrás la lista de ids del archivo**. Esto no es un detalle:
   ver [El contrato de los ids](#el-contrato-de-los-ids-de-chunks) y BUG-3.
2. **`Put` con `Rel` vacío falla** con `key required` de bbolt: la clave es el `rel`.
3. **`Get` y `All` devuelven error** si el valor guardado no es JSON válido, envuelto como
   `manifest: get <rel>: …` y `manifest: all: …`.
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

O sea: **no existe el "corte a mitad" que deja el manifiesto sin poder prunear.** El modo
de falla real es otro, y es peor: perder el archivo entero (ver abajo).

### Concurrencia

- bbolt serializa las transacciones de escritura: varias goroutines pueden llamar `Put` en
  paralelo sobre la misma `*Manifest` sin corromper nada.
- **Un proceso a la vez por archivo.** bbolt toma un `flock` sobre el archivo. Un segundo
  `Open` del mismo path **espera 5 segundos** (`Timeout: 5 * time.Second`,
  `manifest.go:46`) y después falla con `timeout`. El error no dice "ya hay otro proceso",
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

`ingest.Run` **falla entero** si `man.Get` o `man.All` devuelven error. Un solo valor
corrupto en el bucket hace que el indexado entero no pueda arrancar: ver BUG-2.

## Qué NO garantiza este módulo

- **No es una base de verdad**: no valida que el `hash` corresponda al archivo, ni que los
  ids existan en Qdrant. Es un registro de lo que *se dijo* que se indexó.
- **No repara nada**: no regenera ids, no verifica contra Qdrant, no detecta drift entre
  el manifiesto y la colección.
- **No versiona**: `Put` sobreescribe y `Delete` borra. No hay historial.
- **No es multi-proceso**: un `Open` por archivo, en un proceso.
- **No es portable entre versiones de bbolt**: el formato de página es interno de bbolt.

## Bugs conocidos

Ver [`bugs.md`](bugs.md). Los relevantes: BUG-1 (renombrar un archivo borra su contenido
del índice), BUG-2 (un valor corrupto rompe todo el indexado), BUG-3 (un `Put` sin
`Chunks` borra la lista de ids y deja puntos huérfanos).

## Tests

Ver [`tests.md`](tests.md).
