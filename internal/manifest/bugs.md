# Bugs y refactors — `internal/manifest`

Encontrados leyendo el código y verificados con tests o con sondas sobre el
archivo bbolt real. Cada uno dice **por qué importa**: un bug sin impacto explicado no es un bug.

Fecha de verificación: 2026-11-18. Entorno: Go 1.27.3, bbolt v1.5.0, Linux.

El módulo tiene 117 líneas y no habla con nadie más que `ingest`. Los bugs que
importan no están en las 117 líneas: están en **el contrato** entre el manifiesto
y `ingest`, y en lo que el manifiesto **no** garantiza. Por eso la mitad de los
bugs de esta lista están en `internal/ingest`.

---

## Revisión 2026-11-19 (contexto cero)

Pasada de regresión sobre `internal/manifest` partiendo de cero: se leyó el
README, el `bugs.md` y el código, y se revisaron los commits que tocaron el
módulo (`37d7d26` el original, `665fbaf` la documentación y `7767617` el arreglo
de BUG-2). Los hallazgos de abajo son **nuevos**: no están en la lista previa.

Contexto del módulo al momento de la revisión: `manifest.go` tiene 153 líneas
(era 117 antes de `7767617`). Ese commit cambió el contrato de `All()`: pasó de
"todo o error" a "saltea lo ilegible y lo reporta aparte". La revisión se
concentró en **ese cambio**, porque un contrato nuevo es donde se cuelan los
bugs nuevos.

Los ids de chunks son la única forma de borrar puntos de Qdrant, así que la
pregunta que se hizo de cada hallazgo es siempre la misma: **¿qué pasa con los
ids de ese archivo?**

| # | Severidad | Dónde | Qué pasa | Estado al cierre |
|---|---|---|---|---|
| BUG-7 | HIGH | `manifest.go:135` + `ingest.go:155` | Un registro ilegible deja al archivo **muerto para siempre**: no se reindexa ni se puede prunear | ✅ `4f7779b` |
| BUG-8 | MEDIUM | `manifest.go:91` | `Get` marca los errores de **base** como `ErrCorruptValue`: la distinción que promete el tipo se pierde | ✅ `4d9ff33` |
| BUG-9 | HIGH | `manifest.go:145` + `ingest.go:343-370` | `All` devuelve el `rel` del **valor**, no la clave: el prune borra el archivo equivocado y deja al real vivo | ✅ `ca4e546` |
| BUG-10 | MEDIUM | `manifest.go:141` | Un valor JSON válido pero vacío (`null`, `{}`) pasa como **registro sano** con `rel` vacío, y no se puede borrar | ✅ `2ef4e55` |
| BUG-11 | LOW | `manifest.go:58` | El mensaje de `Open` culpa a "otro proceso" incluso cuando el archivo no es una base válida | ✅ `a6f8f8b` |
| BUG-12 | MEDIUM | `ingest.go:272-299` | Corte entre el upsert a Qdrant y el `Put`: puntos que el manifiesto nunca nombra | 📌 **PROPUESTO** (journal transaccional en `ingest`) |
| BUG-13 | LOW | `README.md` | El README describe el contrato anterior a `7767617` | ✅ este commit |

**Los cinco HIGH/MEDIUM nuevos tienen la misma raíz que los viejos:** el
manifiesto es la única fuente de los ids de chunks, y todo lo que degrade esa
fuente —un valor ilegible, un `rel` que no es la clave, un valor sin `rel`, un
`Put` que no llegó— produce puntos huérfanos en Qdrant que **nadie puede borrar
después**, porque los ids que los nombraban ya no están en ningún lado.

BUG-13 es de otra clase: no ejecuta nada, pero es el que más engaña, porque el
README es donde un lector va a buscar el contrato.

### Lo que se revisó y **no** está roto

Para que quede constancia, y porque el encargo pedía mirar:

- **Atomicidad de bbolt.** Confirmado: un `Put` es una sola clave/valor en una
  transacción, y bbolt commitea con copia sobre escritura y una sola página
  `meta`. Si el proceso muere, la base queda en el último commit completo. El
  README dice exactamente esto y es cierto.
- **Corte a mitad de una escritura por lotes.** Verificado con una sonda que
  reproduce la muerte del proceso entre el upsert a Qdrant y el `Put` del
  manifiesto: la base queda consistente, pero los puntos nuevos de Qdrant no
  están en el manifiesto (ver BUG-12, abajo, que es un problema de **orden**,
  no de atomicidad).
- **`Put`/`Delete` son consistentes entre sí.** `Put` escribe bajo la clave
  `st.Rel` y `Delete(rel)` borra esa misma clave. La asimetría real no está
  entre `Put` y `Delete`, sino entre la **clave** y el `rel` del valor (BUG-9).
- **Concurrencia.** `TestConcurrentPutsAreSerialized` pasa: bbolt serializa las
  transacciones de escritura y varias goroutines pueden hacer `Put` en paralelo
  sobre la misma `*Manifest` sin corromper nada.
- **`Open` con un bucket que ya existe pero de otro tipo.** Verificado:
  `CreateBucketIfNotExists` (`manifest.go:61`) falla con `incompatible value`
  y `Open` devuelve el error **sin pisar el archivo**. Hay un test que lo cubre
  (`TestOpenFailsWhenBucketNameIsTaken`). Este camino está bien.

---

## Resumen de esta revisión

| # | Severidad | Dónde | Qué pasa | Estado al cierre |
|---|---|---|---|---|
| BUG-7 | HIGH | `manifest.go:135` + `ingest.go:155` | Un registro ilegible deja al archivo muerto: no se reindexa ni se puede prunear | ✅ `4f7779b` |
| BUG-8 | MEDIUM | `manifest.go:91` | `Get` marca los errores de **base** como `ErrCorruptValue` | ✅ `4d9ff33` |
| BUG-9 | HIGH | `manifest.go:145` + `ingest.go:343` | `All` devuelve el `rel` del valor, no la clave: el prune borra el archivo equivocado | ✅ `ca4e546` |
| BUG-10 | MEDIUM | `manifest.go:141` | Un valor JSON vacío (`null`, `{}`) pasa como registro sano y no se puede borrar | ✅ `2ef4e55` |
| BUG-11 | LOW | `manifest.go:58` | El mensaje de `Open` culpa a "otro proceso" en errores que no son del lock | ✅ `a6f8f8b` |
| BUG-12 | MEDIUM | `ingest.go:272-299` | Corte entre el upsert y el `Put`: puntos en Qdrant que el manifiesto nunca nombra | 📌 **PROPUESTO** |

**Los cinco de severidad alta/media (BUG-7 a BUG-12) tienen la misma raíz:** el
manifiesto es la única fuente de los ids de chunks, y todo lo que degrade esa
fuente —un valor ilegible, un `rel` que no es la clave, un valor sin `rel`, un
`Put` que no llegó— produce puntos huérfanos en Qdrant que nadie puede borrar
después.

BUG-13 es de otra clase: no ejecuta nada, pero es el que más engaña, porque el
README es donde un lector va a buscar el contrato.

**BUG-9 y BUG-10 son el mismo defecto de fondo:** `All` confía en el `rel` del
valor sin compararlo con la clave y sin verificar que el registro describa
algún archivo. Arreglando esas dos verificaciones de una vez, los dos bugs
caen.

**Nota sobre el estado de BUG-2:** el arreglo `7767617` está bien hecho en lo
que dice hacer —`All()` ya no tumba el prune— pero la entrada de BUG-2 lo marca
como "✅ arreglado" y no lo estaba: BUG-7 es el mismo problema de fondo (un valor
ilegible deja puntos huérfanos) que sobrevivió al arreglo, ahora acotado a un
archivo en vez de a todo el índice. Por eso el estado de BUG-2 fue "⚠️
parcialmente arreglado", con BUG-7 como el resto que quedaba. **Con BUG-7
cerrado (este commit), BUG-2 queda ✅ arreglado**: un valor ilegible ya no
tumba el prune ni deja el archivo muerto.

---

## BUG-1 — Un `Put` sin `Chunks` borra la única lista que permite prunear

**Severidad:** HIGH
**Archivos:** `internal/manifest/manifest.go:83-91` (`Put`), disparado por
`internal/ingest/ingest.go:188-195`
**Estado:** ⚠️ **degradado a contrato del llamador** — `ingest` ya borra los ids antes del `Put` (`0a5cbfb`). El manifiesto no puede rechazar un `Chunks` vacío sin romper ese camino: la entrada vieja se conservaría y volvería BUG-7. Queda documentado como obligación del llamador.

**Decisión del usuario (2026-11-26): se acepta y se cierra.** Es una obligación escrita del llamador (`ingest` borra antes del `Put`); fusionar en el manifiesto rompería el caso legítimo «este archivo ya no tiene chunks».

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
**Estado:** ✅ **arreglado** — `7767617` `fix(manifest): All saltea los valores ilegibles en vez de bloquear el prune`, y `4f7779b` cierra el resto (BUG-7). `All()` saltea y loguea los valores ilegibles; `AllWithCorrupt()` devuelve además qué claves no pudo leer. Un error de la base sigue fallando (son cosas distintas). Lo que quedaba era **BUG-7**: el archivo cuyo registro estaba corrupto quedaba **muerto** (`Get()` fallaba en él, así que no se reindexaba nunca más, y el prune no lo podía borrar). Cerrado en este commit: `Get` trata el registro ilegible como ausente y el `Put` de la corrida siguiente repara la entrada. La distinción de errores que `ErrCorruptValue` promete no se cumple en `Get`: ver **BUG-8** (cerrado en `4d9ff33`: un fallo de la base se marca con `ErrDatabase`).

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

**Verificado:** `TestAllSkipsCorruptValue` (un valor corrupto ya **no** tumba el
`All` completo: se saltea y el resto se devuelve — el test original
`TestAllFailsOnCorruptValue` fue invertido por el arreglo `7767617`) y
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

**Decisión del usuario (2026-11-26): se acepta y se cierra.** bbolt sólo hashea las páginas `meta`; cerrarlo exige otro motor, y la sonda que lo demuestra queda documentada.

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

## BUG-7 — Un registro ilegible deja al archivo muerto para siempre

**Severidad:** HIGH
**Archivos:** `internal/manifest/manifest.go:135-153` (`AllWithCorrupt`),
`internal/manifest/manifest.go:79-94` (`Get`),
`internal/ingest/ingest.go:155-158` (`indexFile`), `internal/ingest/ingest.go:338` (`prune`)
**Estado:** ✅ **arreglado** — `4f7779b` `fix(manifest): un registro ilegible se
trata como ausente (BUG-7)`. El arreglo de BUG-2 (`7767617`) evitó que un valor
corrupto tumbara el prune entero, pero creaba un archivo **zombi**: ahora `Get`
lo trata como ausente y el `Put` de la corrida siguiente repara la entrada.

`7767617` arregló BUG-2 haciendo que `All()` salte los valores ilegibles en vez
de abortar. La mitad del problema estaba resuelta: el prune ya no se cae. Pero
**la otra mitad no**, y es la que importa: el archivo cuyo registro está
corrupto queda atascado en las dos puntas.

### La punta 1: el archivo nunca más se indexa

`ingest.indexFile` arranca con el manifiesto:

```go
prev, known, err := man.Get(file.Rel)
if err != nil {
    return "", 0, 0, 0, err
}
```

Y `Get` sigue fallando en un valor ilegible (esto **no** cambió en `7767617`):

```go
err := m.db.View(func(tx *bolt.Tx) error {
    raw := tx.Bucket(bucket).Get([]byte(rel))
    if raw == nil {
        return nil
    }
    found = true
    return json.Unmarshal(raw, &st)
})
if err != nil {
    return FileState{}, false, fmt.Errorf("manifest: get %s: %w: %w", rel, ErrCorruptValue, err)
}
```

O sea: `All()` dice "este registro no lo puedo leer, lo salto" y `Get()` dice
"este registro no lo puedo leer, error". El mismo dato, dos veredictos
opuestos. Como `indexFile` aborta en el error de `Get`, **el archivo no se
indexa ni se reindexa nunca más**. El error se acumula en `stats.Errors` y
`argosctl index` termina con `"%d archivos fallaron"` — cada corrida, para
siempre, sin que nada cambie.

Y no es un error que se Ignore: `Run` lo acumula y sigue con los demás
archivos. El archivo queda con su contenido viejo en Qdrant (o sin contenido,
si era la primera indexación) y el manifiesto insiste en que está roto.

### La punta 2: sus puntos no se pueden borrar nunca

El prune recorre `man.All()`, y `All()` **omite** el registro corrupto. O sea:
el prune nunca ve ese archivo, nunca llama a `DeleteByIDs` con sus ids, y
nunca lo da de baja. Los ids de los chunks de ese archivo están en el valor
corrupto: **no se pueden leer en ningún lado**.

El resultado, reproducido end-to-end contra `ingest` (con un `fakeStore` que
registra los puntos):

```
puntos antes: map[a.md:1]
errores por archivo: [a.md: manifest: get a.md: corrupt value: invalid character 'n' ...]
2a corrida: removed=0 errores=[]
puntos tras borrar a.md del disco: map[a.md:1]
```

Nótese la última línea: **borré `a.md` del disco y sus puntos siguen en
Qdrant.** El prune corrió (`removed=0` porque `All()` no devolvió el registro),
no encontró nada que borrar, y el archivo se fue de disco con su contenido
indexado todavía adentro. Es el BUG-2 original, pero ahora **por archivo** en
vez de para todo el índice.

### Por qué importa

El módulo se define a sí mismo como el plano de control del prune: *"Sin
manifiesto no hay prune"*. Con un registro corrupto pasa lo contrario: hay
manifiesto, y el archivo **no se puede ni reindexar ni borrar**. Queda
colgado en Qdrant y el operador no tiene forma de limpiarlo salvo borrar el
manifiesto entero — lo que tira por la borda los ids de **todos** los demás
archivos (el problema que BUG-2 quería evitar).

`AllWithCorrupt` reporta las claves ilegibles, y eso está bien como diagnóstico.
Pero **no hay camino de reparación**: `Delete(rel)` sobre un registro corrupto
**sí** funciona (borra por clave, sin mirar el valor) — verificado con
`TestDeleteRepairsACorruptRecord` — pero ningún comando del producto lo llama.
`argosctl` no tiene `manifest repair`; `db rm` borra la base entera.

**Verificado:** con un valor inyectado crudo (`{not json`) bajo la clave
`a.md`, la corrida de `ingest` acumula el error de `Get`, no reindexa el
archivo, y tras borrarlo del disco sus puntos quedan en el store. La
reparación por `Delete` está verificada por test.

**Arreglo:** `Get` y `All` tienen que dar el **mismo** veredicto sobre un
valor ilegible. Se implementó la **opción 1** de las dos de abajo.

### Lo que se hizo

`Get` ya no falla con un valor ilegible: lo trata como **ausente**.

```go
func (m *Manifest) Get(rel string) (FileState, bool, error) {
	var st FileState
	found := false
	damaged := false
	err := m.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucket).Get([]byte(rel))
		if raw == nil {
			return nil
		}
		if uerr := json.Unmarshal(raw, &st); uerr != nil {
			damaged = true
			return nil
		}
		found = true
		return nil
	})
	if err != nil {
		return FileState{}, false, fmt.Errorf("manifest: get %s: %w: %w", rel, ErrCorruptValue, err)
	}
	if damaged {
		// Un registro danado existe pero no es usable: Get lo trata como
		// ausente para que el archivo se reindexe (BUG-7). AllWithCorrupt
		// sigue nombrando la clave para que el operador lo vea.
		return FileState{}, false, nil
	}
	if found {
		st.Rel = recordRel(rel, st)
	}
	return st, found, nil
}
```

Qué cambia, en concreto:

- **El archivo se reindexa.** `ingest.indexFile` llama a `man.Get(file.Rel)` y
  aborta si hay error. Con `found == false` y `err == nil`, el archivo se indexa
  como si fuera nuevo y el `Put` de esa corrida **pisa el registro dañado**: la
  entrada queda sana sin intervención del operador.
- **El prune vuelve a tener el handle de sus puntos.** El `Put` deja anotados
  otra vez los ids de chunk (el id depende del contenido y del `rel`), así que
  el prune puede volver a borrar sus puntos en Qdrant.
- **El operador lo sigue viendo.** `AllWithCorrupt` no cambió: sigue nombrando
  la clave ilegible, y `All()` la loguea con `slog.Warn`.
- **Lo que sigue siendo error:** la falla de la base (`m.db.View`), que no es
  un dato del usuario. `ErrCorruptValue` sigue existiendo para esa ruta (ver
  BUG-8, que está abierto).

**Verificado:** `TestGetTreatsADamagedRecordAsAbsent` (`Get` no falla,
`found == false`, estado cero, y la clave sigue en la lista de corruptos) y
`TestCorruptRecordIsTreatedAsAbsentByGetAndRepairedByPut` (además, el `Put`
siguiente repara el registro y la entrada vuelve a `All()`).

---

## BUG-8 — `Get` marca los errores de base como `ErrCorruptValue`

**Severidad:** MEDIUM
**Archivo:** `internal/manifest/manifest.go:91` (`Get`), el tipo en `manifest.go:20-24`
**Estado:** ✅ **arreglado** — `fix(manifest): el error de la base no es un valor
corrupto (BUG-8)`. Un fallo real de bbolt se marca con `ErrDatabase`; el marcador
`ErrCorruptValue` queda solo para el dato dañado, y ningún verbo del módulo lo
devuelve ya.

`7767617` agregó `ErrCorruptValue` con esta promesa escrita en el propio tipo:

> ErrCorruptValue marks a record whose stored value cannot be decoded. It is
> not a database failure: the database is fine, that one value is damaged.
> The distinction matters because the first is repairable (delete that entry)
> and the second is not.

Y el comentario de `Get` prometía lo mismo: *"that record is damaged, but the
database is fine. The caller can tell the two apart with errors.Is."*

El problema: `Get` envolvía **toda** falla del `View` con `ErrCorruptValue`,
no solo la falla de `json.Unmarshal`:

```go
err := m.db.View(func(tx *bolt.Tx) error { ... })
if err != nil {
    return FileState{}, false, fmt.Errorf("manifest: get %s: %w: %w", rel, ErrCorruptValue, err)
}
```

El `err` de arriba puede ser un error de la base (base cerrada, disco lleno,
archivo corrupto a nivel de página) y no un JSON inválido. En ese caso el
error queda marcado como "el valor está corrupto, borrá la entrada", que es
**justo la acción equivocada**: si la base está caída, la entrada está sanísima.

Verificado sobre una base cerrada:

```
Get: err=manifest: get a.md: corrupt value: database not open | Is(ErrCorruptValue)=true
All: err=manifest: all: database not open                   | Is(ErrCorruptValue)=false
```

`All` (que delega en `AllWithCorrupt`) **no** marca el error de base, solo el
de valor. Los dos verbos del módulo dan respuestas distintas sobre la misma
taxonomía, y el que tiene el comentario más fuerte es el que miente.

**Por qué importa:** un llamador que use `errors.Is(err, ErrCorruptValue)`
para decidir "esta entrada se puede borrar y seguir" — que es
exactamente el uso que el tipo anuncia — va a **borrar una entrada sana** si
lo que falló fue la base. Un `delete` de esa clase, con la base caída, es
precisamente la operación que no se debería poder hacer.

**Verificado:** `TestGetMarksDatabaseErrorsAsCorruptValue` (nuevo, en
`manifest_regresion_test.go`): sobre una base cerrada, `Get` devuelve un error
con `ErrCorruptValue`, mientras `All` devuelve el mismo error de base **sin**
esa marca.

### Lo que se hizo

La taxonomía ahora es explícita y los dos verbos la usan igual:

- **`ErrDatabase`** (nuevo) marca un fallo **de la base**: está cerrada, el
  disco falló, el archivo no es una base usable. `Get` y `All` lo envuelven con
  esa marca. El llamador sabe que **no** debe borrar la entrada.
- **`ErrCorruptValue`** queda con el significado que su propio tipo anuncia:
  "el dato está dañado, el resto de la base está sana". Después de `4f7779b`
  (BUG-7) ningún verbo lo devuelve como error: un valor ilegible es un registro
  **ausente** para `Get` y una clave nombrada en `AllWithCorrupt`. El marcador
  se conserva para los llamadores que clasifican daño por su cuenta, y sobre
  todo para que la diferencia sea explícita en el código.

```go
var ErrCorruptValue = errors.New("corrupt value")
var ErrDatabase = errors.New("database failure")
```

Y el error de `Get` cambió de marca:

```go
if err != nil {
    // The store failed. That is not a damaged value: the entry may be
    // perfectly healthy and the caller must not treat it as repairable.
    return FileState{}, false, fmt.Errorf("manifest: get %s: %w: %w", rel, ErrDatabase, err)
}
```

`All` (vía `AllWithCorrupt`) envuelve con la misma marca, así que los dos
verbos dan el mismo veredicto sobre la misma taxonomía.

**Lo que NO cambió (a propósito):** `Get` **no** empieza a fallar con un valor
ilegible. `4f7779b` (BUG-7) fijó esa semántica — un valor ilegible es un
registro **ausente**, no un error — y este arreglo no la toca. El cambio es
**de clasificación de errores**, no de comportamiento: el valor ilegible sigue
siendo ausente, y el error que sí existe (el de la base) deja de mentir sobre
la salud del dato.

**Verificado:** `TestGetDoesNotMarkDatabaseErrorsAsCorruptValue` (era
`TestGetMarksDatabaseErrorsAsCorruptValue`, aserción invertida): sobre una base
cerrada, `Get` **no** devuelve `ErrCorruptValue`, **sí** devuelve `ErrDatabase`,
y `All` devuelve el mismo error de base con la misma marca.

**Nota sobre el detalle que BUG-8 señalaba y que ya no aplica:** el comentario
original proposes que `Get` devolviera `found=true` para un registro que
existe pero está roto ("está, pero no lo puedo leer"). Con la semántica de
BUG-7 eso quedó obsoleto: un registro ilegible **es** ausente para `Get`, y
`AllWithCorrupt` es quien nombra la clave para que el operador la vea.

---

## BUG-9 — `All` devuelve el `rel` del valor, no la clave: el prune borra el archivo equivocado

**Severidad:** HIGH
**Archivos:** `internal/manifest/manifest.go:145` (`AllWithCorrupt`),
`internal/ingest/ingest.go:343-370` (`prune`)
**Estado:** ✅ **arreglado** — `ca4e546` `fix(manifest): la clave del bucket es la
identidad del registro (BUG-9)`. La clave es la identidad: `All` y `Get`
devuelven el `rel` de la **clave**, y la divergencia con el `rel` del valor se
reporta con `slog.Warn` en vez de pasar en silencio.

El manifiesto guarda el `rel` **dos veces**: en la clave del bucket y dentro
del valor JSON. `Get` y `Delete` usan la **clave** (correcto: la clave es la
identidad). Pero `AllWithCorrupt` devuelve el `rel` del **valor**:

```go
return tx.Bucket(bucket).ForEach(func(k, v []byte) error {
    var st FileState
    if err := json.Unmarshal(v, &st); err != nil {
        corrupt = append(corrupt, string(k))
        return nil
    }
    out = append(out, st)   // <- st.Rel viene del VALOR, k se descarta
    return nil
})
```

La clave `k` se usa solo para el camino de error. En el camino sano, la clave
**se tira**. Y el `prune` de `ingest` usa ese `rel` devuelto para las dos
decisiones que importan:

```go
for _, st := range all {
    if present[st.Rel] {      // ¿está el archivo en disco?
        continue
    }
    ids := ...st.Chunks...    // ids a borrar de Qdrant
    store.DeleteByIDs(ctx, opts.Collection, ids)
    man.Delete(st.Rel)        // clave a borrar del manifiesto
}
```

Si el `rel` del **valor** no coincide con la **clave**, el prune razona sobre
el archivo equivocado en las dos operaciones.

### Escenario verificado

Con `a.md` en disco y su registro sano (key `a.md`, valor `rel: "a.md"`), se
corrompe **solo el `rel` dentro del valor**, dejando intactos el hash, el
mtime, el size, el modelo y los ids. Es exactamente lo que hace un bit rot
dentro de una página de datos — el escenario de BUG-4.

```
registro sano: rel="a.md" mtime=1795120844 size=25 model="m" ids=1
2a corrida: removed=1 errors=[]
puntos despues: map[]
=> a.md sigue en disco; sus puntos en el indice: 0
3a corrida: removed=1 errors=[] puntos=map[]
la entrada de a.md sigue viva con rel="z.md" known=true
```

Qué pasó, corrida por corrida:

1. `indexFile` hace `man.Get("a.md")` → lo encuentra (la clave está bien) →
   mtime, size y modelo coinciden → **lo salta**. No lo reindexa.
2. `prune` recibe `st.Rel == "z.md"`. `present["z.md"]` es falso (ese archivo
   no existe) → cree que `z.md` fue borrado → llama a `DeleteByIDs` con los
   ids de **`a.md`** → **borra del índice el contenido de un archivo que sigue
   en disco**.
3. `man.Delete("z.md")` no borra nada: la clave real es `a.md`. La entrada
   sobrevive con el `rel` equivocado.

Y la corrida 3 repite exactamente lo mismo: `removed=1`, puntos `map[]`. El
contenido de `a.md` está **irrecuperablemente fuera del índice** y el
manifiesto sigue diciendo que `a.md` está indexado y sano.

### Por qué importa

Es la misma clase de daño que BUG-3 (renombrar un archivo borra su contenido
del índice), pero **no lo detecta nadie**: BUG-3 lo arregló `ingest` borrando
por id de chunk en vez de por `file_hash`. Este lo reintroduce por otro lado,
y el síntoma es peor — en BUG-3 el archivo renombrado se reindexaba con ids
nuevos; acá el archivo **no se reindexa nunca más**, porque el `Get` por clave
sigue devolviendo el registro sano y el `skip` por mtime/size/modelo lo deja
fuera para siempre.

Y es silencioso: `stats.Errors` está vacío, `removed` dice 1 (un archivo
"borrado" que en realidad sigue ahí), y la corrida termina con código 0.

**Verificado:** end-to-end contra `ingest` con `fakeStore`, inyectando el `rel`
corrupto por la vía cruda (el mismo mecanismo que el BUG-4 documenta). El
contenido de `a.md` desaparece del índice y no vuelve.

**Arreglo:** `All` tiene que devolver la **clave**, que es la identidad, no el
`rel` duplicado del valor. La opción mínima y de menor riesgo: en
`AllWithCorrupt`, sobreescribir `st.Rel = string(k)` antes de agregarla a
`out`. Con eso, el `rel` que ve el prune es siempre el que dice la clave, y la
divergencia entre los dos se vuelve detectable en vez de silenciosa.

Si además se quiere que la corrupción sea **visible** en vez de solo
inofensiva: `AllWithCorrupt` podría reportar como "corrupt" (o como una
categoría nueva, "divergente") los registros cuyo `st.Rel` del valor no
coincide con la clave. Eso convierte un bug de datos en una advertencia.

### Lo que se hizo

La clave del bucket **es** la identidad del registro. `AllWithCorrupt` ahora
hace `st.Rel = string(k)` y `Get` hace lo mismo con el `rel` pedido: los dos
verbos devuelven la misma identidad, y el `rel` que el prune usa para decidir
(`present[st.Rel]`) y para borrar (`man.Delete(st.Rel)`) es siempre el de la
clave.

La divergencia entre la clave y el `rel` del valor **no se pierde**: se
reporta con `slog.Warn("manifest: the rel in the value does not match the key")`,
con la clave y el `rel` que el valor decía. Un registro que nombra un archivo
que no es el suyo es datos dañados, y ahora quedan nombrados en el log en vez
de pasar en silencio.

Un cambio de segundo orden, pero del mismo bug: `Get` devolvía el `rel` del
**valor** y ahora devuelve el de la **clave**. Sin eso, el arreglo de `All`
habría dejado las dos apis con veredictos distintos sobre la misma identidad.

**Verificado:**
- `TestAllReturnsTheRelOfTheKeyNotTheValue` (era `TestAllReturnsTheRelFromTheValueNotTheKey`):
  con la clave `clave.md` y el valor diciendo `otro.md`, `All` devuelve
  `clave.md`, la lista de chunks sobrevive, `Delete(st.Rel)` borra la entrada
  real, y el log nombra la divergencia.
- `TestGetReturnsTheRelOfTheKeyNotTheValue`: `Get("clave.md")` devuelve
  `Rel == "clave.md"` aunque el valor diga `otro.md`.

**Efecto colateral favorable:** BUG-10 perdía su worst case (el registro
fantasma no se podía borrar con la API, porque `Delete("")` es un no-op). Con la
identidad por clave, `Delete` recibe una clave que existe y lo borra. El resto
de BUG-10 sigue abierto y se cierra aparte.

---

## BUG-10 — Un valor JSON válido pero vacío pasa como registro sano

**Severidad:** MEDIUM
**Archivo:** `internal/manifest/manifest.go:149` (`describesFile`),
`internal/manifest/manifest.go:166` (`Put`)
**Estado:** ✅ **arreglado** — `2ef4e55` `fix(manifest): un registro que decodifica
pero no describe un archivo es danado (BUG-10)`. El módulo tiene un predicado
único, `describesFile`, que decide si un registro describe un archivo: tiene
que traer el `hash` del contenido **o** la lista de ids de chunks. Un valor
que decodifica pero no describe nada es **dañado**, igual que un valor
ilegible: `Get` lo trata como ausente, `AllWithCorrupt` lo nombra y `Put` lo
rechaza.

`AllWithCorrupt` considera corrupto a un valor que **no decodifica**. Pero hay
valores que decodifican sin error y **no describen ningún archivo**:

- `null` → `json.Unmarshal` lo acepta y deja el `FileState` en su valor cero.
- `{}` → lo acepta, y deja todo en cero.
- `{"rel":"a.md"}` → decodifica, pero sin `hash` ni `chunks`.

El caso `null` es el más interesante: es **JSON válido**, así que cualquier
validador de JSON lo acepta, y `json.Unmarshal([]byte("null"), &st)` no da
error. El resultado es un `FileState` completamente vacío con `Rel == ""`.

Verificado:

```
AllWithCorrupt -> n=1 corrupt=[] err=<nil>
  entrada sana con Rel="" Chunks=0 Hash=""
```

### Por qué importa

Un registro sano con `rel` vacío es un **fantasma**: no corresponde a ningún
archivo, pero el prune lo trata como un archivo que fue borrado.

Lo que hace el prune con él (`ingest.go:343-370`):

- `present[""]` es falso → lo toma como "este archivo ya no está".
- `st.Chunks` está vacío → cae al fallback `DeleteByPayload(collection, "file_hash", st.Hash)` con `st.Hash == ""` → **un filtro de Qdrant por `file_hash == ""`**. No borra nada útil y es una consulta con un valor vacío que no debería mandarse nunca.
- `man.Delete("")` → **no borra nada**. En bbolt, `Delete` con clave vacía hace un `seek` y el `bytes.Equal(key, k)` falla → sale `nil` sin borrar. Verificado: el registro fantasma sigue vivo después de `Delete("")`.

O sea: el fantasma **no se puede borrar con la API**, porque la API borra por
clave y la clave no la conoce nadie — `All` devolvió un `Rel` vacío, y el
`ForEach` de `AllWithCorrupt` no lo expone.

Y el `removed` del prune lo cuenta como borrado **en cada corrida**, para
siempre. Reproducido:

```
corrida 1: removed=1 (phantom incluidos) puntos=1
corrida 2: removed=1 (phantom incluidos) puntos=1
corrida 3: removed=1 (phantom incluidos) puntos=1
=> la entrada fantasma sigue viva: true
```

Un `removed=1` fantasma en cada corrida: el operador ve "1 borrado" en cada
`argosctl index` y no hay forma de saber qué es ni de hacerlo desaparecer.

**Verificado:** `TestEmptyJSONValueIsReportedAsAHealthyRecord` (nuevo, en
`manifest_regresion_test.go`) para la parte del manifiesto; la del prune
(`removed` inflado en cada corrida) con una sonda end-to-end contra `ingest`.

### Lo que se hizo

Un predicado único, `describesFile`, decide si un registro describe un
archivo indexado:

```go
func describesFile(st FileState) bool {
	return st.Hash != "" || len(st.Chunks) > 0
}
```

El registro tiene que traer la **identidad del contenido**: el `hash` del
archivo o la lista de ids de chunks. Sin una de las dos no hay nada con qué
comparar el hash nuevo para saber si el archivo cambió, ni nada que borrar
por id cuando el archivo sale del vault.

Los tres verbos usan el mismo predicado, así que dan el mismo veredicto:

- **`Get`** trata el registro que no describe nada como **ausente** (misma
  regla que un valor ilegible, BUG-7), así que el archivo se reindexa y el
  `Put` de la corrida siguiente repara la entrada.
- **`AllWithCorrupt`** lo nombra en la lista de corruptos, con su **clave**,
  que sí se conoce: el prune lo ignora y el operador lo ve, y `Delete(clave)`
  sí lo puede borrar (el `Delete("")` del caso viejo no borraba nada).
- **`Put`** lo rechaza: `manifest: put <rel>: the state describes no file`. El
  que escribe y el que lee tienen que hablar del mismo registro.

**Lo que NO cambió:** un archivo que produjo **cero chunks** sigue siendo un
archivo válido: tiene su `hash` y solo le falta la lista de ids. Eso es
BUG-1, no BUG-10, y el predicado no lo confunde
(`TestRecordWithHashAndNoChunksIsHealthy`).

**Verificado:**
- `TestEmptyJSONValueIsReportedAsACorruptRecord` (era
  `TestEmptyJSONValueIsReportedAsAHealthyRecord`, aserción invertida): un
  `null` no es un registro sano, `Get` lo da como ausente y `AllWithCorrupt`
  lo nombra con su clave.
- `TestRecordWithoutHashNorChunksIsReportedAsACorruptRecord`: un
  `{"rel":"ghost.md"}` tampoco describe un archivo.
- `TestRecordWithHashAndNoChunksIsHealthy`: el archivo sin chunks **sí** es
  sano.
- `TestPutRejectsAStateThatDescribesNoFile`: `Put` no puede dejar un
  registro que el módulo no va a poder leer después.

---

## BUG-11 — El mensaje de `Open` culpa a "otro proceso" cuando el archivo no es una base

**Severidad:** LOW
**Archivo:** `internal/manifest/manifest.go:58`
**Estado:** ✅ **arreglado** — `fix(manifest): el mensaje de Open solo culpa a
otro proceso cuando el error es el del lock (BUG-11)`. El sufijo
"(otro proceso puede tenerlo abierto)" se agrega **solo** cuando el error de
bbolt es `bolt.ErrTimeout` (el lock). Los demás fallos —el archivo no es una
base, no hay permiso— salen con el mensaje pelado, sin culpar a nadie.

`7767617` cambió el mensaje de `Open`:

```go
return nil, fmt.Errorf("manifest: open %s: %w (otro proceso puede tenerlo abierto)", path, err)
```

El sufijo se agregaba **a cualquier error**, no solo al `timeout` del lock. Con
un archivo que no es una base bbolt:

```
manifest: open /…/manifest.db: invalid database (otro proceso puede tenerlo abierto)
```

El mensaje decía dos cosas y las dos eran falsas: el archivo no lo tiene ningún
proceso abierto —está corrupto— y "otro proceso puede tenerlo abierto"
invitaba al operador a buscar un proceso fantasma que no existe. Lo mismo con un
archivo de solo lectura:

```
manifest: open /…/manifest.db: open /…: permission denied (otro proceso puede tenerlo abierto)
```

Ahí el sufijo era directamente engañoso: el problema es el permiso, no el lock.

**Verificado:** `TestOpenDoesNotBlameAnotherProcessWhenTheFileIsNotADatabase`
(era `TestOpenBlamesAnotherProcessOnEveryError`, aserción invertida): un
archivo basura produce un error que contiene "invalid database" y **no**
contiene "otro proceso". El caso del lock sigue diciendo lo que tiene que
decir: `TestOpenSaysWhenAnotherProcessHoldsTheManifest` sigue en verde.

### Lo que se hizo

El sufijo se decide por el **error**, no por el hecho de que `Open` falle:

```go
if errors.Is(err, bolt.ErrTimeout) {
    return nil, fmt.Errorf("manifest: open %s: %w (otro proceso puede tenerlo abierto)", path, err)
}
return nil, fmt.Errorf("manifest: open %s: %w", path, err)
```

`bolt.ErrTimeout` es el error que bbolt devuelve cuando no consigue el
`flock` dentro del `Timeout` (`bbolt/bolt_unix.go:41`), así que la
distinción es exacta: el sufijo aparece cuando el manifiesto **realmente** lo
tiene otro proceso, y no cuando el archivo está dañado o no se puede abrir.

El mensaje del lock no cambia: sigue diciendo "otro proceso puede tenerlo
abierto", que es lo que BUG-6 quería y lo que el operador necesita para
saber que hay dos `argosctl index` corriendo.

**Verificado:** `TestOpenDoesNotBlameAnotherProcessWhenTheFileIsNotADatabase`
y `TestOpenSaysWhenAnotherProcessHoldsTheManifest` (el del lock, que espera
5 s).

---

## BUG-12 — Puntos en Qdrant que el manifiesto nunca nombra (orden, no atomicidad)

**Severidad:** MEDIUM
**Archivos:** `internal/ingest/ingest.go:296` (upsert), `internal/ingest/ingest.go:312` (`DeleteByIDs`), `internal/ingest/ingest.go:337` (`man.Put`),
`internal/manifest/manifest.go:166` (`Put`)
**Estado:** 📌 **PROPUESTO** — la solución correcta es **transaccional** y vive en
`ingest`, así que este módulo no la puede cerrar solo. La verificación está
hecha (con números, más abajo) y el escenario está reproducido end-to-end.

Este no es un bug de `internal/manifest` propiamente dicho, pero es el
contrato que el módulo tiene con `ingest`, así que va acá.

El pipeline indexa en este orden:

1. `upsertBatches` → los puntos nuevos están en Qdrant.
2. `DeleteByIDs(stale)` → los viejos se borran.
3. `man.Put(state)` → el manifiesto registra los ids nuevos.

Si el proceso muere entre el 1 y el 3, Qdrant tiene los puntos nuevos y el
manifiesto tiene los ids viejos. El `Put` es atómico (una transacción de
bbolt), pero **el par de operaciones no lo es**, y no puede serlo: son dos
sistemas distintos.

### Lo que el módulo ya no tiene

El `ingest` de hoy **sí** sabe君王 el caso de error: cuando el upsert, el
`DeleteByIDs` o el `Put` **devuelven un error**, `rollbackUntracked`
(`ingest.go:301`, `ingest.go:317`, `ingest.go:341`) borra los puntos que
ningún registro del manifiesto conoce. Eso está verificado por
`TestAManifestPutErrorLeavesNoUntrackedPoints` (en `internal/ingest`).

Lo que **no** cubre ese rollback es la **muerte del proceso**: si el proceso
desaparece entre el upsert y el `Put`, no hay ningún código que corra. Esa
es la ventana de este bug.

### Verificado (sonda end-to-end, 2026-11-24)

Sonda contra `ingest` real con un store en disco y un `os.Exit` dentro de
`UpsertWithWait` (la muerte del proceso en el momento exacto):

```
v1 (contenido A):   puntos=2   manifiesto=1 entrada   huerfanos=0
v2 (contenido B):   el proceso muere en la ventana (upsert hecho, Put no)
                    puntos=6   manifiesto=1 entrada   huerfanos=4
el archivo sigue en disco, corrida siguiente:
                    puntos=4   manifiesto=1 entrada   huerfanos=0   <- se cura solo
el archivo se borra del disco antes de la corrida siguiente:
                    prune removed=1
                    puntos=4   manifiesto=0 entradas  huerfanos=4   <- permanentes
```

Dos hechos que **corrigen** la entrada anterior de este bug:

1. **Se cura solo si el archivo sigue en disco.** Los ids de chunk son
   deterministas (UUID v5 sobre `rel#hash#occurrence`,
   `internal/chunk/chunk.go:142-144`), así que la corrida siguiente
   reindexa el archivo, regenera **los mismos ids** y el `Put` los nombra.
   Los 4 huérfanos desaparecen solos.
2. **Los huérfanos son permanentes cuando el archivo desaparece (o cambia)
   antes de la corrida siguiente.** Ahí el prune solo puede borrar los ids
   que el manifiesto nombra (los de la versión vieja, que ya no están), y los
   4 puntos de la versión nueva quedan en Qdrant **sin nombre**: no hay
   handle para borrarlos nunca más.

El caso 2 es el que importa, y es más estrecho de lo que parecía: no hace
falta corrupción ni un evento raro, solo un `SIGKILL` en la ventana y que el
archivo cambie o desaparezca antes de que corra el índice de nuevo.

### Por qué el "arreglo" que proponía esta entrada no cierra la ventana

La entrada original proponía: "el `Put` del manifiesto debería ir **antes**
del `DeleteByIDs`, y el `DeleteByIDs` debería ser el último paso". Eso
**reordena** las operaciones, pero no cierra la ventana: la ventana está
entre el **upsert** y el `Put`, y los dos siguen siendo pasos separados.
Peor: con ese orden, un corte entre el `Put` y el `DeleteByIDs` deja los
puntos **viejos** sin nombre en vez de los nuevos. Se cambia qué puntos se
quedan huérfanos, no cuántos.

Reordenar tampoco puede ser la solución: los dos sistemas no comparten una
transacción. No hay un orden de escrituras que haga que "en cualquier corte
el manifiesto conoce al menos tantos ids como hay en Qdrant".

### Lo que sí lo cerraría (propuesta)

Un **journal** en el manifiesto, con un commit de dos fases:

1. `ingest` escribe primero un registro **pendiente** con los ids de chunk
   nuevos (un `Put` a una clave de estado `pending`, o un bucket aparte), y
   **después** hace el upsert.
2. Si el upsert termina bien, el `Put` normal **commitea**: borra el
   pendiente y deja el registro definitivo.
3. Al arrancar, `ingest` **reconcilia** los pendientes: si el archivo ya no
   está, o si el pendiente corresponde a una versión que ya se commiteó, se
   borran esos ids de Qdrant.

Con ese protocolo, en cualquier corte el manifiesto conoce **al menos** los
ids que hay en Qdrant, y el prune tiene siempre handle. Es un protocolo
transaccional, no un reordenamiento.

**Por qué es PROPUESTO y no un arreglo:** los tres pasos están en `ingest`
(`ingest.go:296-345`) y uno de ellos necesita un verbo **nuevo** del
manifiesto (escribir y confirmar un pendiente). Cambiar la firma pública de
`internal/manifest` y el orden del pipeline de `ingest` excede el alcance de
esta rama (`internal/manifest` y sus docs) y es un cambio de contrato, no un
detalle de implementación.

**Lo que cuesta:** un registro más por archivo en la base y una reconciliación
al arrancar. **Lo que compra:** ningún punto huérfano permanente por un
`SIGKILL`, que es la única clase de daño que el rollback de errores no
cubre.

**Alternativa más barata, con su límite:** aceptar la ventana y agregar un
`argosctl manifest verify` que compare el manifiesto contra la colección y
liste los puntos que el manifiesto no nombra. No previene el huérfano: lo
**hace visible** y da una forma de limpiarlo. Es lo que sugiere el
"Refactor que no se hizo" final de este archivo ("falta una forma de
verificar contra Qdrant").

**Estado en el código hoy:** nada de esto está implementado. El módulo
`internal/manifest` sigue como estaba y el corte sigue existiendo en
`ingest`. Lo que sí queda cerrado con este commit es la **descripción**: la
entrada decía "puntos huérfanos permanentes" sin distinguir el caso que se
cura solo, y proponía un reordenamiento que no cerraba la ventana.

---
## BUG-13 — El README describe un contrato que el código ya no tiene

**Severidad:** LOW (documentación, no ejecución)
**Archivo:** `internal/manifest/README.md`
**Estado:** ✅ **arreglado** — el README se **reescribió** con el contrato que el
código tiene hoy. No se le agregó una sección de corrección: el README es la
documentación del contrato, y un README con dos contratos no es un README.

El README de este módulo ya había sido corregido a medias por `4d9ff33` (el
punto 3 de los "cuatro detalles") y por el arreglo de BUG-7, pero seguía
describiendo el contrato anterior a `7767617` en el resto del cuerpo.

El README del módulo es la documentación de su contrato. Después de `7767617`
ese contrato **cambió** y el README quedó describiendo el anterior. Son tres
afirmaciones que hoy son falsas y una lista de referencias que ya no apuntan
donde dicen.

### Afirmaciones falsas

1. **Línea 68** — la tabla de la API dice:

   > `All()` | Todos los registros, **ordenados por clave** (byte a byte)

   Hoy `All()` devuelve **todos los registros legibles**: los ilegibles se
   saltean y se loguean. "Todos" ya no es cierto, y es justo el cambio que
   unsettle todo lo demás de esta revisión.

2. **Líneas 76-77** — la lista de "Cuatro detalles que no son obvios" dice:

   > 3. **`Get` y `All` devuelven error** si el valor guardado no es JSON
   >    válido, envuelto como `manifest: get <rel>: …` y `manifest: all: …`.

   Hoy **`All` no devuelve ese error**: lo saltea y lo reporta en
   `AllWithCorrupt`. Y `Get` sí falla, pero con un error **distinto**: el de
   la base y el del valor no se distinguen (BUG-8). El README describe el
   contrato viejo en las dos puntas.

3. **Líneas 166-167** — dice:

   > `ingest.Run` **falla entero** si `man.Get` o `man.All` devuelven error.
   > Un solo valor corrupto en el bucket hace que el indexado entero no pueda
   > arrancar: ver BUG-2.

   Ninguna de las dos partes es cierta hoy. `All` no falla (se saltea). Y un
   error de `Get` **no** hace fallar la corrida entera: `ingest.Run` lo acumula
   en `stats.Errors` y sigue con los demás archivos; lo que sale con código
   ≠ 0 es el `argosctl index`, al final, con `"%d archivos fallaron"`. La
   consecuencia real de un valor corrupto es la de BUG-7: **un** archivo
   muerto, no el indexado entero.

### Referencias de línea desfasadas

`7767617` agregó 36 líneas a `manifest.go` (117 → 153). Todas las referencias
`manifest.go:N` del README quedaron corridas:

| README dice | Real | Qué es |
|---|---|---|
| `manifest.go:43` (línea 56) | `manifest.go:51` | `os.MkdirAll` en `Open` |
| `manifest.go:41` (línea 63) | `manifest.go:49` | `Open` |
| `manifest.go:62` (línea 64) | `manifest.go:72` | `Close` |
| `manifest.go:65` (línea 65) | `manifest.go:79` | `Get` |
| `manifest.go:83` (línea 66) | `manifest.go:97` | `Put` |
| `manifest.go:94` (línea 67) | `manifest.go:111` | `Delete` |
| `manifest.go:101` (línea 68) | `manifest.go:121` | `All` |
| `manifest.go:46` (línea 113) | `manifest.go:54` | `bolt.Open` |

Además, la línea 7 dice que `manifest.go` tiene **117 líneas**: tiene 153.

### La lista de "Bugs conocidos" numera distinto que el `bugs.md`

Las líneas 179-183 del README dicen:

> Los relevantes: BUG-1 (renombrar un archivo borra su contenido del índice),
> BUG-2 (un valor corrupto rompe todo el indexado), BUG-3 (un `Put` sin
> `Chunks` borra la lista de ids y deja puntos huérfanos).

En el `bugs.md`, el **BUG-1** es el `Put` sin `Chunks`, el **BUG-2** es el valor
corrupto y el **BUG-3** es el rename. El README y el `bugs.md` numeran los
bugs distinto, así que "BUG-1" significa dos cosas diferentes según el archivo
donde se lea.

**Verificado:** por lectura del código y contraste con los números de línea
reales de `manifest.go` (245 líneas) y con el comportamiento medido en los
tests de esta revisión.

### Lo que se hizo

El README se reescribió entero con el contrato que el código tiene hoy. Lo
que cambió, punto por punto:

1. **La fila de `All()` en la tabla de la API** ahora dice "Todos los
   registros **legibles**", y la nota al pie aclara que los ilegibles se
   saltean, se loguean y `AllWithCorrupt()` los devuelve aparte. Se agregó
   `AllWithCorrupt()` a la tabla, que faltaba.
2. **El punto 3 de los "cuatro detalles"** ya no promete que `Get` y `All`
   fallen con un valor ilegible: dice que los dos lo tratan como **ausente**
   y que lo único que falla es la base, marcada con `ErrDatabase` (BUG-8).
3. **El punto 2** ahora dice las dos cosas que `Put` rechaza: el `Rel` vacío
   (`key required` de bbolt) y el estado que no describe ningún archivo
   (BUG-10), que es la defensa de fondo que `2ef4e55` agregó.
4. **El párrafo de la relación con `ingest`** ya no dice que un valor
   ilegible tumba la corrida entera ni que deja al archivo muerto: dice lo
   que pasa de verdad — `Get` lo trata como ausente, `ingest` lo indexa como
   nuevo y el `Put` de esa corrida **repara** la entrada (BUG-7, BUG-10).
   También aclara que lo que sí se acumula en `stats.Errors` es un **fallo de
   la base**, que es lo único que `Get` sigue rechazando.
5. **La sección de concurrencia** ya no dice "el error no dice 'ya hay otro
   proceso'": dice que ese error **sí** lo dice (BUG-6) y que solo lo dice
   cuando el error es el del lock (BUG-11).
6. **Las referencias `manifest.go:N`** están corridas: `Open` 59, `Close` 88,
   `Get` 105, `Put` 166, `Delete` 183, `All` 193, `AllWithCorrupt` 208,
   `MkdirAll` 61, `bolt.Open` 64. El conteo de líneas del encabezado pasó de
   153 a **245**.
7. **Las referencias a otros módulos** también estaban corridas y se
   corrigieron: `cmd/argosctl/main.go:1476` → `1505`, `internal/db/db.go:40`
   → `42`, `internal/chunk/chunk.go:103-111` → `142-144`, y las de `ingest.go`
   (`203-208` → `235-241`, `257-269` → `296`/`312`/`337`).
8. **La tabla de "Bugs conocidos"** ahora usa la numeración de este archivo
   (que antes no coincidía) y da el **estado** de cada uno, con su commit.
   Antes listaba solo cuatro bugs como "relevantes" y dejaba entender que
   seguían abiertos.
9. **La tabla de la API** refleja el `DeleteByPayload(collection, "path",
   rel)` del prune: el README afirmaba que el prune del archivo desaparecido
   usaba `file_hash`, y desde `f602c2a` (BUG-3) borra por id de chunk.
10. **El párrafo de "los ids son deterministas"** decía "UUID v5 sobre
    `rel#hash#occurrence`" con la referencia corrida; ahora apunta a
    `internal/chunk/chunk.go:142-144`.

**Verificado:** el README se comparó contra el código, línea por línea, con
los números reales de `manifest.go` (245 líneas) y de los módulos que
menciona. La cobertura sigue en **100.0%** y la suite en verde.

---

## Commits de arreglo

| Commit | Bug | Qué hizo |
|---|---|---|
| `7767617` | BUG-2 | `All` saltea los valores ilegibles en vez de bloquear el prune entero. `AllWithCorrupt` devuelve aparte las claves que no pudo leer. |
| `ca4e546` | BUG-9 | La clave del bucket es la identidad: `All` y `Get` devuelven el `rel` de la clave, y la divergencia con el valor se reporta con `slog.Warn`. |
| `4f7779b` | BUG-7 | `Get` trata un registro ilegible como **ausente** (`found == false`, sin error), así que el archivo se reindexa y el `Put` siguiente repara la entrada. `AllWithCorrupt` sigue nombrando la clave. |
| `4d9ff33` | BUG-8 | Un fallo real de bbolt se marca con `ErrDatabase` (nuevo); `ErrCorruptValue` queda para el dato dañado y ningún verbo lo devuelve como error. |
| `2ef4e55` | BUG-10 | Un valor que decodifica pero no describe un archivo (`null`, `{}`, un `rel` solo) es **dañado**: `Get` lo trata como ausente, `AllWithCorrupt` lo nombra y `Put` lo rechaza. |
| `a6f8f8b` | BUG-11 | El sufijo "(otro proceso puede tenerlo abierto)" sale **solo** con `bolt.ErrTimeout` (el lock). Un archivo que no es una base sale sin culpar a nadie. |
| este commit | BUG-13 | El README se reescribió con el contrato que el código tiene hoy (tres afirmaciones falsas, las referencias corridas y la numeración de bugs equivocada). |
| este commit | BUG-12 | **PROPUESTO**: la solución es un journal transaccional en `ingest`, no un reordenamiento. El escenario quedó reproducido end-to-end con números. |

## Resumen

| # | Severidad | Dónde | Qué pasa | Estado |
|---|---|---|---|---|
| BUG-1 | HIGH | `ingest.go:223` + `manifest.go:166` | Un `Put` sin `Chunks` borra los ids → puntos huérfanos para siempre | contrato del llamador |
| BUG-2 | HIGH | `manifest.go:208` | Un valor corrupto tumba `All` → se aborta el prune, y no hay reparación | ✅ `7767617` + `4f7779b` |
| BUG-3 | HIGH | `ingest.go:443` | Renombrar un archivo borra su contenido del índice | ✅ `f602c2a` (en `ingest`) |
| BUG-4 | MEDIUM | `manifest.go:64` | Las páginas de datos no tienen checksum: la corrupción es silenciosa | ⚠️ limitación aceptada |
| BUG-5 | LOW | `manifest.go:166` | `Put`/`Delete` devuelven errores sin el prefijo `manifest:` | ✅ |
| BUG-6 | LOW | `manifest.go:64` | El lock de 5 s falla con `timeout`, sin decir que hay otro proceso | ✅ |
| BUG-7 | HIGH | `manifest.go:105` + `ingest.go:167` | Un registro ilegible deja al archivo muerto: no se reindexa ni se puede prunear | ✅ `4f7779b` |
| BUG-8 | MEDIUM | `manifest.go:124` | `Get` marca los errores de **base** como `ErrCorruptValue` | ✅ `4d9ff33` |
| BUG-9 | HIGH | `manifest.go:208` + `ingest.go:418` | `All` devuelve el `rel` del valor, no la clave: el prune borra el equivocado | ✅ `ca4e546` |
| BUG-10 | MEDIUM | `manifest.go:149` | Un valor JSON vacío (`null`, `{}`) pasa como registro sano y no se puede borrar | ✅ `2ef4e55` |
| BUG-11 | LOW | `manifest.go:64` | El mensaje de `Open` culpa a "otro proceso" en errores que no son del lock | ✅ `a6f8f8b` |
| BUG-12 | MEDIUM | `ingest.go:296-345` | Corte entre el upsert y el `Put`: puntos que el manifiesto nunca nombra | 📌 **PROPUESTO** (journal transaccional en `ingest`) |
| BUG-13 | LOW | `README.md` | El README describe el contrato anterior a `7767617`: tres afirmaciones falsas y las referencias de línea corridas | ✅ este commit |

**Los HIGH tienen la misma raíz:** el manifiesto es la única fuente de los
ids de chunks, y todo lo que lo degrade —un `Put` incompleto, un byte corrupto,
un rename, un registro ilegible, un `rel` que no es la clave— produce puntos
huérfanos en Qdrant que nadie puede borrar después.

**La lista abierta es cero.** Once entradas están **cerradas** (arregladas,
aceptadas o degradadas a contrato) y una queda **PROPUESTO**: BUG-12, que por
su naturaleza no se puede cerrar desde `internal/manifest` — su solución es un
protocolo transaccional que vive en `ingest` y que cambia el contrato del
manifiesto (un verbo nuevo para escribir y confirmar un pendiente).

BUG-1 a BUG-6 son de la revisión del 2026-11-18. BUG-7 a BUG-13 son de la
**revisión de regresión del 2026-11-19**, más arriba.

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


---

## Tanda adversarial `mod/test-documento` (2026-11-26)

Se atacó la base del manifiesto con lo que el encargo pedía: `manifest.db`
corrupto, una entrada con el hash que no coincide, la base borrada a mano y
dos procesos escribiendo a la vez. Los tests viven en `adversarial_test.go`.

| ID | `archivo:línea` | Sev. | Qué se rompe |
|---|---|---|---|
| BUG-14 | `manifest.go:166-190` | **media** | `Put` y `Delete` no marcan la falla de la base con `ErrDatabase`: el error sale pelado |
| BUG-15 | `manifest.go:59-87` | **media** | el manifiesto no se da cuenta de que su archivo fue borrado o reemplazado: las escrituras siguientes van a un inode sin nombre |

### BUG-14 · `manifest.go:166-190` · `Put` y `Delete` no marcan `ErrDatabase` · **media**

**Dónde:** `internal/manifest/manifest.go:166-180` (`Put`) y `:183-189`
(`Delete`), contra `manifest.go:130` (`Get`) y `:230` (`AllWithCorrupt`).

**Qué se rompe:** el módulo define `ErrDatabase` para distinguir "la base se
cayó" de "el dato está dañado", y `Get` y `All` lo usan. `Put` y `Delete`
no: su error es el de bbolt pelado (`database not open`).

**Cómo se reproduce:** `TestPutOnAClosedManifestIsNotADatabaseError` y
`TestDeleteOnAClosedManifestIsNotADatabaseError` — con el manifiesto
cerrado, `errors.Is(err, ErrDatabase)` da `false`.

**Impacto:** el llamador no puede distinguir "la base se cayó" de "el estado
era inválido", que es justo la distinción que el tipo existe para hacer. En
`ingest`, un `Put` que falla porque la base se cayó y un `Put` que falla
porque el estado no describe ningún archivo llevan al mismo camino, y el
mensaje que ve el operador no dice qué pasó.

### BUG-15 · `manifest.go:59-87` · el manifiesto no ve que su archivo fue reemplazado · **media**

**Dónde:** `internal/manifest/manifest.go:59-87`, `Open`.

**Qué se reproduce:** `TestTheManifestDoesNotNoticeThatItsFileWasReplaced`.

**Qué se rompe:** bbolt tiene el archivo abierto por descriptor. Si el
archivo se borra (o se reemplaza) mientras el proceso lo tiene abierto, las
escrituras siguientes van al inode viejo, que ya no tiene nombre: el
manifiesto acepta las escrituras **sin error** y el estado desaparece.

**Cómo se reproduce:** se abre el manifiesto, se borra el archivo, se hace un
`Put` (sale bien), se cierra y se abre de nuevo: el manifiesto nuevo está
**vacío**.

**Impacto:** el caso real es el operador que borra `manifest.db` para
empezar de cero con el indexador corriendo: el indexador sigue escribiendo
en el archivo viejo y el manifiesto nuevo queda vacío. La próxima corrida
cree que no hay nada indexado y reindexa el vault entero, sin que ningún
error diga qué pasó. La segunda mitad del daño es que el manifiesto viejo
sigue en memoria: el prune de esa corrida razona sobre un estado que ya no
existe en el disco.

### Lo que NO se rompió

- **`manifest.db` corrupto:** `Open` falla con `invalid database` y **no
  pisa el archivo** (`TestOpenFailsOnGarbageFileAndKeepsIt`, preexistente).
- **Una entrada con el hash que no coincide:** `Get` devuelve el estado
  guardado y el `rel` de la clave (preexistente).
- **Dos procesos escribiendo a la vez:** bbolt serializa con el lock del
  archivo y el segundo `Open` dice que otro proceso lo tiene
  (`TestSecondOpenOfTheSameFileTimesOut`,
  `TestOpenSaysWhenAnotherProcessHoldsTheManifest`, preexistentes).
- **`Open` sobre un directorio** (`TestOpenOnADirectoryFailsWithAClearError`)
  y **sobre un padre que es un archivo**
  (`TestOpenOnAPathWhoseParentIsAFileFails`): el error dice qué pasó.
