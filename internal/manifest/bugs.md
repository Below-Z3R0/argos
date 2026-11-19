# Bugs y refactors — `internal/manifest`

Encontrados leyendo el código y verificados con tests o con sondas sobre el
archivo bbolt real. Cada uno dice **por qué importa**: un bug sin impacto explicado no es un bug.

Fecha de verificación: 2026-11-18. Entorno: Go 1.27.3, bbolt v1.5.0, Linux.

El módulo tiene 117 líneas y no habla con nadie más que `ingest`. Los bugs que
importan no están en las 117 líneas: están en **el contrato** entre el manifiesto
y `ingest`, y en lo que el manifiesto **no** garantiza. Por eso la mitad de los
bugs de esta lista están en `internal/ingest`.

---

## BUG-1 — Un `Put` sin `Chunks` borra la única lista que permite prunear

**Severidad:** HIGH
**Archivos:** `internal/manifest/manifest.go:83-91` (`Put`), disparado por
`internal/ingest/ingest.go:188-195`
**Estado:** ⚠️ **degradado a contrato del llamador** — `ingest` ya borra los ids antes del `Put` (`0a5cbfb`). El manifiesto no puede rechazar un `Chunks` vacío sin romper ese camino: la entrada vieja se conservaría y volvería BUG-7. Queda documentado como obligación del llamador.

`Put` **reemplaza** el registro entero. No fusiona:

```go
func (m *Manifest) Put(st FileState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte(st.Rel), raw)
	})
}
```

Y `ingest` hace exactamente eso cuando un archivo deja de producir chunks:

```go
chunksList := splitter.Split(doc)
if len(chunksList) == 0 {
	// Record the file so the next run skips it instead of parsing it again.
	if !opts.DryRun {
		_ = man.Put(manifest.FileState{Rel: file.Rel, Hash: hash, MTime: file.MTime, Size: file.Size, Model: opts.Model, Indexed: time.Now().UTC()})
	}
	return "skipped", 0, 0, 0, nil
}
```

Ese `FileState` **no tiene `Chunks`**. Si el archivo tenía 5 chunks la corrida
anterior y ahora produce 0, el manifiesto queda con la lista de ids **vacía**.

**Por qué importa:** los ids de chunks son la **única** forma de borrar los
puntos viejos de Qdrant (`ingest.go:203-208` los usa para calcular `stale`, y
`ingest.go:265-269` los pasa a `DeleteByIDs`). Peor: el `return` de la línea 194
es **anterior** al cálculo de `stale`, así que en esa corrida los ids viejos
**tampoco se borran**. Resultado: los 5 puntos quedan en Qdrant para siempre y
el manifiesto ya no tiene forma de nombrarlos. La próxima corrida ve la lista
vacía y no borra nada. Huérfanos permanentes.

Además el error del `Put` se descarta con `_ =`, así que si el manifiesto está
roto el indexado "pasa" igual y el archivo queda sin registrar.

**Verificado:** el comportamiento de reemplazo, con
`TestPutReplacesTheWholeRecord` (`manifest_contract_test.go`). El efecto
extremo en `ingest` está leído, no corrido end-to-end.

**Arreglo:** en `ingest.go:192`, conservar los `prev.Chunks` cuando el archivo
deja de producir chunks, o no escribir el registro hasta haber borrado los
puntos viejos. Alternativamente, `Put` podría recibir el estado viejo y
mergearlo, pero eso esconde el bug en vez de arreglarlo: el default seguro es
**no perder ids**.

---

## BUG-2 — Un solo valor corrupto bloquea el prune entero, y no hay reparación

**Severidad:** HIGH
**Archivo:** `internal/manifest/manifest.go:101-116` (`All`), `manifest.go:65-80` (`Get`),
consecuencia en `internal/ingest/ingest.go:137` y `internal/ingest/ingest.go:323`
**Estado:** ✅ **arreglado** — `All()` saltea y loguea los valores ilegibles; `AllWithCorrupt()` devuelve además qué claves no pudo leer. Un error de la base sigue fallando (son cosas distintas, con `ErrCorruptValue` para distinguirlas).

`All` aborta en el primer valor que no sea JSON válido:

```go
return tx.Bucket(bucket).ForEach(func(_, v []byte) error {
	var st FileState
	if err := json.Unmarshal(v, &st); err != nil {
		return err
	}
	...
})
```

El error sube y `All` devuelve `nil, err`. No hay forma de obtener "los registros
que sí están bien": o todos o nada.

**Por qué importa:** `ingest.Run` llama `prune` **después** de indexar
(`ingest.go:137`), y `prune` arranca con `man.All()`
(`ingest.go:323`). Un `All` que falla aborta la corrida entera con
`manifest: all: invalid character …` — después de haber upsertado puntos
nuevos. El `prune` no corre, así que **los archivos que ya no están en disco no
se borran de Qdrant**. Un byte corrupto en una fila del manifiesto produce
exactamente el estado que el manifiesto dice evitar: puntos huérfanos.

Y no hay camino de reparación: `Open` sobre el archivo corrupto falla con
`invalid database`, así que **borrar el manifiesto es la única salida** — y
borrarlo tira por la borda **todos** los ids de chunks de todos los archivos, no
solo el del registro dañado.

**Verificado:** `TestAllFailsOnCorruptValue` (un valor corrupto tumba el `All`
completo aunque haya un registro sano al lado) y
`TestOpenFailsOnGarbageFileAndKeepsIt` (el archivo no se pisa: un manifiesto
corrupto no se convierte en uno vacío en silencio).

**Arreglo:** `All` debería saltear los registros ilegibles y devolverlos
aparte, o `ingest` debería poder hacer prune con lo que hay. Una alternativa
barata: `Get` y `All` deberían distinguir "registro corrupto" de "error de la
base", y `ingest` debería reportar el registro corrupto por `rel` para que el
operador sepa **qué** borrar.

---

## BUG-3 — Renombrar un archivo borra su contenido del índice

**Severidad:** HIGH
**Archivos:** `internal/ingest/ingest.go:333` (`DeleteByPayload` en `prune`),
`internal/ingest/ingest.go:245` (payload `file_hash`),
`internal/chunk/chunk.go:110` (el id depende del `rel`)
**Estado:** ✅ **cerrado en `ingest`** — `f602c2a`: el prune borra por id de chunk, no por `file_hash`.

El payload de cada punto lleva el **hash del contenido** del archivo:

```go
"file_hash": hash,
```

y el prune borra por ese campo:

```go
if err := store.DeleteByPayload(ctx, opts.Collection, "file_hash", st.Hash); err != nil {
```

El `hash` es el del **contenido** (`internal/vault/vault.go:177`): renombrar un
archivo **no cambia su hash**.

Mientras tanto, el id de cada chunk sí depende del `rel`
(`internal/chunk/chunk.go:110`: `seed := fmt.Sprintf("%s#%s#%d", rel, chunks[i].Hash, occurrence)`),
así que al renombrar los ids son todos nuevos y el archivo se reindexa entero.

**Por qué importa:** renombrar `a.md` a `b.md` con el mismo contenido produce
esta secuencia:

1. `b.md` no está en el manifiesto → se indexa → se upsertan puntos con
   `file_hash = H` y **ids nuevos**.
2. Termina el loop de archivos.
3. `prune` corre (`ingest.go:137`): `a.md` está en el manifiesto y no está
   `present` → `DeleteByPayload(collection, "file_hash", H)`.
4. Ese filtro borra **todos** los puntos con `file_hash = H`, **incluidos los
   que se acababan de upsertar para `b.md`**.

El contenido desaparece de Qdrant. Y el manifiesto **no** se corrige: `b.md`
queda registrado con su `Hash`, su `MTime` y su `Size`, así que la corrida
siguiente lo salta (`ingest.go:162-164`) y **nunca lo vuelve a indexar**. El
archivo queda indexado en el manifiesto y ausente del índice de verdad, de forma
permanente y silenciosa.

**Arreglo:** el prune por payload debería filtrar por una clave que identifique
al archivo, no por su contenido. Lo natural es borrar por `path` (el payload ya
lo tiene, `ingest.go:243`), o por un id de punto derivado del `rel` y no solo
del contenido. Cualquiera de las dos rompe el acoplamiento entre "el archivo
cambió de nombre" y "el contenido se borró".

---

## BUG-4 — Las páginas de datos no tienen checksum: la corrupción es silenciosa

**Severidad:** MEDIUM
**Archivo:** `internal/manifest/manifest.go:46` (el `bolt.Open`), que es donde
se decide en qué se confía
**Estado:** ⚠️ **limitación aceptada** — bbolt solo hashea las páginas `meta`. Cerrarlo exige otro motor; queda documentado con la sonda que lo demuestra.

La garantía de atomicidad de bbolt es real, pero es **más angosta** de lo que
parece: bbolt **no** hashea las páginas de datos. Solo las dos páginas `meta`
tienen checksum (`bbolt/errors.go:30`: *"ErrChecksum is returned when a checksum
mismatch occurs on either of the two meta pages"*).

**Verificado** con una sonda: se escribió un manifiesto con un chunk de id
`chunkid1`, se cambió **un byte** de ese id dentro del archivo y se reabrió:

```
open err=<nil>
get ok=true err=<nil> chunks=[{ID:chuXkid1 Hash:chash1}]
all n=1 err=<nil>
```

El manifiesto devuelve un id de chunk **corrupto** y **no dice nada**. Ni error,
ni aviso, ni checksum.

**Por qué importa:** el `Put` es atómico y el corte a mitad no deja el
manifiesto a medias — eso es cierto y está bien. Pero lo que **no** cubre
bbolt es la corrupción del medio: bit rot, un filesystem que miente, un snapshot
restaurado a medias. Con esa corrupción:

- El id del chunk queda mal. `ingest` manda ese id a `DeleteByIDs`
  (`ingest.go:266`): no borra nada (no existe tal punto) y el punto viejo real
  queda **huérfano para siempre**.
- Peor: si el `rel` de la clave se corrompe, el archivo deja de estar en el
  manifiesto → el prune lo trata como borrado → **borra sus puntos de Qdrant**
  y el archivo desaparece del índice.

O sea: la corrupción silenciosa del manifiesto puede producir exactamente los
dos estados que el manifiesto existe para evitar.

**Arreglo:** el manifiesto no puede arreglar bbolt, pero puede **detectar** la
corrupción: guardar un checksum propio del valor (por ejemplo el hash del
contenido del `FileState` junto al estado) y compararlo al leer. Con eso, un
valor corrupto da error en vez de un id inventado. Y `ingest` debería validar
que el `rel` del registro coincide con la clave con la que se leyó.

---

## BUG-5 — `Put` y `Delete` devuelven errores de bbolt sin el prefijo `manifest:`

**Severidad:** LOW
**Archivo:** `internal/manifest/manifest.go:88-90` (`Put`), `manifest.go:95-97` (`Delete`)
**Estado:** ✅ **arreglado** — `Put`, `Delete` y `Open` envuelven con `manifest:`.

`Get` y `All` envuelven sus errores:

```go
return FileState{}, false, fmt.Errorf("manifest: get %s: %w", rel, err)
return nil, fmt.Errorf("manifest: all: %w", err)
```

`Put` y `Delete` devuelven el error de bbolt **crudo**. El resultado observable:

```
Put → key required
Delete → <bbolt directo>
Get → manifest: get a.md: <bbolt>
```

**Por qué importa:** menor, pero rompe el contrato que el resto del módulo
ofrece y hace más difícil filtrar logs por `manifest:`. El error de `Put` con
`Rel` vacío (`key required`) es el que más se va a ver: es la forma más fácil
de que un llamador nuevo rompa el módulo, y el mensaje no dice qué campo está
mal.

**Verificado:** `TestPutRejectsEmptyRel` — el error crudo dice `key required`
y no menciona el `rel`.

**Arreglo:** envolver los dos errores con `fmt.Errorf("manifest: put %s: %w", …)`
y `fmt.Errorf("manifest: delete %s: %w", …)`.

---

## BUG-6 — El lock de 5 segundos no dice que hay otro proceso

**Severidad:** LOW
**Archivo:** `internal/manifest/manifest.go:46`
**Estado:** ✅ **arreglado** — el error de `Open` dice que otro proceso puede tener el manifiesto.

```go
db, err := bolt.Open(path, 0o644, &bolt.Options{Timeout: 5 * time.Second})
```

Un segundo `Open` del mismo path **espera 5 segundos** y después falla con:

```
manifest: open /…/manifest.db: timeout
```

**Por qué importa:** el mensaje `timeout` no dice "otro proceso tiene el
manifiesto abierto". Un operador que lance dos `argosctl index` a la vez ve un
error que parece de disco lento, cuando en realidad es el lock de bbolt. Peor,
los 5 segundos son de espera **silenciosa**: no hay log, no hay aviso.

El riesgo real de este diseño no es el error, es que **nadie está avisado**:
`argosctl index` y `argosctl prune` sobre la misma colección no se coordinan
por ningún otro medio que el `flock` implícito.

**Verificado:** `TestSecondOpenOfTheSameFileTimesOut`.

**Arreglo:** bajar el timeout a algo razonable (1 s) y envolver el error con un
mensaje que diga que el manifiesto está en uso, o usar `bolt.Options{Timeout: 0}`
para fallar de inmediato y que el llamador decida.

---

## Resumen

| # | Severidad | Dónde | Qué pasa |
|---|---|---|---|
| BUG-1 | HIGH | `ingest.go:192` + `manifest.go:83` | Un `Put` sin `Chunks` borra los ids → puntos huérfanos para siempre |
| BUG-2 | HIGH | `manifest.go:101` | Un valor corrupto tumba `All` → se aborta el prune, y no hay reparación |
| BUG-3 | HIGH | `ingest.go:333` | Renombrar un archivo borra su contenido del índice |
| BUG-4 | MEDIUM | `manifest.go:46` | Las páginas de datos no tienen checksum: la corrupción es silenciosa |
| BUG-5 | LOW | `manifest.go:88` | `Put`/`Delete` devuelven errores sin el prefijo `manifest:` |
| BUG-6 | LOW | `manifest.go:46` | El lock de 5 s falla con `timeout`, sin decir que hay otro proceso |

**Los tres HIGH tienen la misma raíz:** el manifiesto es la única fuente de los
ids de chunks, y todo lo que lo degrade —un `Put` incompleto, un byte corrupto,
un rename— produce puntos huérfanos en Qdrant que nadie puede borrar después.

## Refactors que no se hicieron

- **`manifest` no necesita su propia capa de errores.** Los tres envoltores
  (`get`, `all`, y los dos que faltan) son ruido. Un `fmt.Errorf` con el
  prefijo del módulo alcanza.
- **`All` no debería devolver `[]FileState` aplanado.** Con una key por `rel` y
  el `rel` dentro del valor, el `rel` está duplicado. Con el tiempo va a hacer
  falta un iterador o un `AllByHash` para el prune.
- **Falta una forma de verificar contra Qdrant.** El manifiesto no puede saber
  si los ids que guarda siguen existiendo. Un `Verify` que compare el manifiesto
  contra la colección detectaría los BUG-1 y BUG-4 antes de que hagan daño.
