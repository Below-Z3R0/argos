# BUGS — internal/store/qdrant

Hallazgos de la auditoría. Ninguno fue arreglado en esta pasada: la regla del proyecto es que un
módulo sin bugs documentados no está auditado.

Severidad: **CRITICAL** (rompe el uso normal) · **HIGH** (puede fallar en producción) ·
**MEDIUM** (degradación o trampa futura) · **LOW** (higiene).

---

## Estado de esta tanda (2026-11-23)

Las 13 entradas abiertas de la lista MED/LOW quedaron cerradas. Ninguna se cerró "sin tocar": cada
una dice **ARREGLADO** (con el commit y el test que la fijan), **ACEPTADO** (con el motivo) o
**PROPUESTA** (con la opción).

| # | Severidad | Hallazgo | Estado | Commit |
|---|---|---|---|---|
| 1 | MEDIUM | `EnsurePayloadIndexes` trata "already exists" por substring | ARREGLADO | `4bc05cd` |
| 2 | MEDIUM | La colección `AlwaysRam` puede no ser sostenible en máquinas chicas | PROPUESTA | — |
| 3 | MEDIUM | `SearchHybrid` no aplica el filtro al `Query` de fusión | ARREGLADO | `ff26e70` |
| 4 | MEDIUM | `CollectionDim` confunde "existe con otro nombre de vector" con "no existe" | ARREGLADO | `c748162` |
| 5 | MEDIUM | `Upsert` hace panic con un tipo de payload que Qdrant no sabe codificar | ARREGLADO | `080e16b` |
| 6 | MEDIUM | `filterFor` sólo expresa keyword, así que `mtime` nunca matchea | ARREGLADO | `4b28b5d` |
| 7 | MEDIUM | `EnsureCollection` no verifica la métrica de distancia | ARREGLADO | `00b7058` |
| 8 | MEDIUM | El falso en proceso acepta ids de punto que el Qdrant real rechaza | ARREGLADO | `2a2e2ca` |
| 9 | LOW | `fake_test.go` no implementa el RPC de `QueryBatch` | ACEPTADO | `036b3a6` |
| 10 | LOW | `Health` no verifica nada del store | ARREGLADO | `b04b68a` |
| 11 | LOW | `EnsureCollection` diagnostica mal una colección con vector nombrado distinto | ARREGLADO | `082c5b6` |
| 12 | LOW | `payloadOf` descarta los elementos de lista que no son strings | ARREGLADO | `17679f3` |
| 13 | LOW | `EnsureCollection` acepta una colección cuyo dense reporta dimensión 0 | ARREGLADO | `4029c94` |

Todos los hechos de esta tabla se comprobaron contra **Qdrant v1.20.0 real** (`argos-qdrant`,
127.0.0.1:6333/6334), no sólo contra el falso en proceso. Los commits de test (`70b96f5`, `036b3a6`)
cierran las dos afirmaciones que sólo el servidor real puede responder.

---

## HIGH — El prune puede borrar más de lo que debería si el payload `file_hash` se repite

**Estado:** ✅ **cerrado en `ingest`** — `f602c2a`: el prune borra por id de chunk y ya no usa
`DeleteByPayload` sobre `file_hash`.

**Archivo:** `store.go:324-338` (`DeleteByPayload`)

`DeleteByPayload` borra **todos** los puntos cuyo `file_hash` coincida. El indexer la usa en el
prune para eliminar los chunks de un archivo que desapareció del disco.

Si dos archivos distintos compartieran `file_hash` (mismo contenido, copiado en dos rutas), el
prune de uno borra los chunks del otro. Con un vault que tiene copias y plantillas, esto no es
hipotético: dos `.md` con el mismo contenido son frecuentes en vaults con `templates/`.

**Mitigación actual:** el indexer borra por `file_hash`, no por `path`. Un archivo reindexado
cambia de path pero conserva hash → se regenera el vector en el path nuevo y el viejo queda
huérfano hasta el prune.

**Cómo se verifica:** dos archivos con contenido idéntico en rutas distintas, indexar, cambiar
uno, reindexar. El otro pierde sus chunks.

**Qué falta:** el prune debería borrar por la combinación `file_hash` **y** `path`, o el payload
debería llevar un id derivado del path.

---

## HIGH — `CollectionDim` devuelve 0 en vez de fallar cuando la colección no existe

**Estado:** ✅ **arreglado** — devuelve `ErrCollectionNotFound` para una colección ausente, error
para el esquema sin nombre y para una dimensión 0. Cubierto por
`TestCollectionDimMissingCollectionIsAnError`, `TestCollectionDimRejectsUnnamedSchema` y
`TestCollectionDimZeroDimensionIsAnError`.

**Archivo:** `store.go:173-193`

```go
info, err := s.client.GetCollectionsClient().Get(ctx, &qdrant.GetCollectionInfoRequest{CollectionName: name})
if err != nil {
    return 0, err
}
return int(info.GetResult().GetConfig().GetParams().GetVectorsConfig().GetParamsMap().GetMap()["dense"].GetSize()), nil
```

Si la colección existe pero **no** tiene vector `dense` (esquema unnamed), `GetMap()["dense"]` es
nil y `.GetSize()` sobre nil devuelve 0 sin panic. `CollectionDim` devuelve 0 como si la colección
tuviera dimensión cero.

Un 0 es un valor que parece válido: el caller no puede distinguir "colección vacía" de
"colección con esquema equivocado". `EnsureCollection` sí distingue los dos casos (falla
claramente, `store.go:72-125`); `CollectionDim` no.

**Cómo se verifica:** `CollectionDim` sobre una colección con esquema unnamed.

**Qué falta:** devolver error explícito cuando el mapa no tiene "dense", igual que hace
`EnsureCollection`.

---

## MEDIUM — `EnsurePayloadIndexes` trata "already exists" por substring

**Estado:** ✅ **arreglado** — `4bc05cd`. La idempotencia se decide por el **código gRPC**
(`codes.AlreadyExists`), no por el texto del error. Test:
`TestEnsurePayloadIndexesOnlyToleratesAlreadyExists` (`store_bugfix_test.go`).

**Archivo:** `store.go:197-213`

```go
if err != nil && !strings.Contains(err.Error(), "already exists") {
    return fmt.Errorf(...)
}
```

El chequeo de idempotencia depende del texto en inglés del error de Qdrant. Si el server cambia
el mensaje, o si el error real es otro que contiene esa frase, el chequeo pasa un error
legítimo o falla uno benigno.

Lo segundo es el caso grave: `EnsurePayloadIndexes` devolvería error en un reindex que funcionaba.

**Nota de la revisión 2026-11-19:** contra Qdrant v1.20.0 el servidor **no devuelve error** al
recrear un índice de payload que ya existe (verificado: la segunda llamada a
`EnsurePayloadIndexes` devuelve `nil`). La rama nunca se ejecuta contra esa versión; el único que
la ejercita es el falso de `fake_test.go`, que fabrica el error a propósito. El riesgo sigue
vigente para otras versiones, pero el chequeo por substring no está probando lo que dice probar.

**Verificado otra vez (2026-11-23):** contra el mismo v1.20.0, la segunda llamada a
`CreateFieldIndex` por gRPC devuelve `err=<nil> code=OK` — el servidor acepta el índice repetido
sin error. El texto de "already exists" sigue sin ser un contrato.

**Qué falta:** ~~comparar el código gRPC (`codes.AlreadyExists`) en vez del string.~~ **Hecho.**

---

## MEDIUM — La collection `AlwaysRam` puede no ser sostenible en máquinas chicas

**Estado:** 📌 **PROPUESTA** — no se arregla acá porque la decisión no es de este módulo.

**Archivo:** `store.go:132-140`

La cuantización int8 se crea con `always_ram: true`. Qdrant mantiene **todo** el vector
cuantizado en RAM para poder cuantizar contra él.

**Lo que se midió (2026-11-23, contra el Qdrant v1.20.0 vivo, 200 000 vectores de 512 dims,
int8, cuantil 0.99):**

| Configuración | RSS del contenedor con la colección | RSS tras borrarla |
|---|---|---|
| `always_ram: true` | 668,4 MiB | 468,6 MiB |
| `always_ram: false` | 669,0 MiB | 405,6 MiB |

El pico es el mismo en los dos casos: con la colección viva manda el f32 original (200 000 ×
512 × 4 B ≈ 390 MiB), no el cuantizado. Lo que cambia es **lo que queda resident** después de
borrar la colección: ~63 MiB más con `always_ram: true`, del orden del corpus cuantizado
(200 000 × 512 × 1 B ≈ 98 MiB, la diferencia medida es menor porque el corpus también se
libera).

**Lo que NO se midió:** el corpus real (~115 000 chunks) ni una máquina de 7 GB con el modelo de
embeddings (1,6 GB) y el reranker (800 MB) cargados. La cifra de "100-200 MB" del hallazgo
original no se reproduce a esta escala.

**Opción propuesta (una de dos, a decidir por quien tiene el presupuesto de RAM):**

1. **Un valor de cuantización nuevo.** `internal/config` valida hoy `index.quantization ∈
   {none, int8}` (`internal/config/config.go:229`). Agregar `int8-lowram` que cree la colección
   con `always_ram: false` no cambia la firma de `EnsureCollection` —el `quantization` ya viaja
   como string— pero sí toca `internal/config` y el `Store` de `internal/ingest`, que son otros
   módulos. Costo: búsquedas más lentas (Qdrant cuantiza en cada lectura) a cambio de RAM.
2. **Que el guard de RAM de `internal/service` (``checkRAM``) discount lo que Qdrant ya usa.**
   Hoy `ramHeadroomMB = 256` es una constante fija (`internal/service/engine.go:40`) y mira el
   host, no el contenedor de Qdrant. Con `always_ram: true` y el corpus completo, ese número no
   alcanza. Es un cambio de `internal/service`, no de este módulo.

**Qué se pierde al no hacer nada:** en una máquina chica, el corpus cuantizado (del orden de
60-100 MB con el corpus completo) queda resident sin que nadie lo sepa. No es un bug de
correctitud: Qdrant sigue contestando bien.

---

## MEDIUM — `SearchHybrid` no aplica el filtro al `Query` de fusión

**Estado:** ✅ **arreglado** — `ff26e70`. El filtro queda **fijado por un test** en las tres patas
y el código explica por qué está en las tres.

**Archivo:** `store.go:288-321`

El filtro se aplica en los dos `Prefetch` y **también** en el `Query` de fusión:

```go
Prefetch: []*qdrant.PrefetchQuery{ {..., Filter: flt}, {..., Filter: flt} },
Query:    qdrant.NewQueryFusion(qdrant.Fusion_RRF),
Filter:   flt,
```

Esto está bien hoy, pero es redundante y frágil: si alguien quita el filtro de uno de los
prefetches creyendo que el del `Query` basta, el resultado cambia sin aviso (el `Query` de fusión
filtra **después** de la fusión, no antes).

**Nota de la revisión 2026-11-19:** contra Qdrant v1.20.0 el filtro de nivel superior **se
propaga solo a los prefetches** (verificado: un filtro solo en el `Query` de fusión devuelve los
mismos 2 hits que el camino del Store). O sea que la duplicación es redundante pero no dañina;
lo que recuerda la nota es que el filtro de la fusión se aplica **antes** de la fusión, no
después.

**Verificado otra vez (2026-11-23)** contra v1.20.0, con el filtro construido por el store:

| Consulta | Hits |
|---|---|
| hybrid, filtro `lang=es` | 1 |
| hybrid, filtro `mtime=1700000000` (campo entero) | 1 |
| hybrid, filtro `tokens=42` (campo sin índice) | 1 |
| hybrid, filtro `lang=zz` (no matchea) | 0 |

**Qué faltaba:** ~~un test que fije que el filtro está en los tres lugares, o un comentario que
explique por qué está en los tres.~~ **Hecho:** `TestSearchHybridFiltersEveryLegAndTheFusion`
falla si se quita el filtro de cualquiera de las tres patas, y el código lleva el comentario que
explica que el filtro de la fusión se aplica **antes** de la fusión.

---

## MEDIUM — `CollectionDim` confunde "la colección existe con otro nombre de vector" con "no existe"

**Estado:** ✅ **arreglado** — `c748162`. Ahora hay un sentinel aparte, `ErrCollectionSchema`, para
"la colección existe pero su esquema no es el esperado". `ErrCollectionNotFound` queda para lo
único que dice: no existe.

**Archivo:** `store.go:173-193` (rama de `store.go:185-188`)

**Estado:** regresión introducida por `5208ca3` ("CollectionDim falla cuando la coleccion no
existe"), que es justamente el arreglo que añadió `ErrCollectionNotFound`.

El sentinel está documentado así:

```go
// ErrCollectionNotFound marks a collection that does not exist. It is separate
// from a transport error: the store is fine, the collection is not there.
var ErrCollectionNotFound = errors.New("collection not found")
```

Pero el código lo devuelve en **dos** casos distintos:

```go
if status.Code(err) == codes.NotFound {
    return 0, fmt.Errorf("%w: %s", ErrCollectionNotFound, name)   // no existe
}
...
dense := cfg.GetParamsMap().GetMap()["dense"]
if dense == nil {
    return 0, fmt.Errorf("%w: %s has no dense vector", ErrCollectionNotFound, name)  // EXISTE
}
```

La segunda rama es una colección **que existe** y cuyo vector se llama distinto de `"dense"`. El
sentinel dice "no está" y el mensaje dice "no tiene dense vector": el mismo error afirma las dos
cosas.

**Consecuencia:** el contrato del sentinel exportado es falso. `errors.Is(err,
ErrCollectionNotFound)` es `true` para una colección que sí está. Un caller que quiera
distinguir "no indexé todavía" de "la colección está pero con otro esquema" —que es exactamente
para lo que se creó el sentinel— no puede.

**Impacto hoy:** `cmd/argosctl/main.go:870` (`argosctl doctor`) trata cualquier error de
`CollectionDim` como "la colección todavía no existe" e imprime:

```
qdrant   · 127.0.0.1:6334: colección argos todavía no existe
```

para una colección que existe con el vector mal nombrado, y sin marcar `ok = false`. El
diagnóstico apunta a la causa equivocada. Los otros dos callers (`main.go:1204` y `main.go:1563`)
solo comparan dims cuando `err == nil`, así que ahí el error se pierde en silencio.

**Cómo se verifica:** contra Qdrant real, crear una colección cuyo vector se llama `text` y
llamar `CollectionDim`:

```
CollectionDim -> err=collection not found: regr_othername has no dense vector
errors.Is(err, ErrCollectionNotFound) -> true      // la colección EXISTE
```

**Qué falta:** ~~un sentinel aparte para "existe pero el esquema no es el esperado" (o un error
sin `ErrCollectionNotFound` para el caso "no tiene dense vector"), y que `doctor` distinga "no
indexada" de "indexada con otro esquema".~~ **Hecho la parte del store** (`ErrCollectionSchema`,
`store.go:168`): `errors.Is(err, ErrCollectionNotFound)` es `false` para una colección que
existe con otro vector, y `errors.Is(err, ErrCollectionSchema)` es `true`. El caller de
`argosctl doctor` sigue sin distinguir los dos casos: es un cambio en `cmd/argosctl`, fuera del
alcance de este módulo, y queda anotado acá para que no se pierda.

---

## MEDIUM — `Upsert` hace panic con un tipo de payload que Qdrant no sabe codificar

**Estado:** ✅ **arreglado** — `080e16b`. `Upsert`/`UpsertWithWait` usan `qdrant.TryValueMap` y
devuelven el error. Test: `TestUpsertReturnsErrorOnUnsupportedPayloadType`.

**Archivo:** `store.go:237-243` (`qdrant.TryValueMap(p.Payload)`)

`qdrant.NewValueMap` es el helper **que hace panic** del cliente: llama a `TryValueMap` y, si la
conversión falla, ejecuta `panic(err)`. El que devuelve error es `TryValueMap`.

El `Store` promete error en todos sus métodos, y `Upsert`/`UpsertWithWait` son los dos que
aceptan un `map[string]any` abierto (`runtime.Point.Payload`). Un tipo que Qdrant no sabe
codificar —un `time.Time`, un struct, un tipo propio— tumba el proceso entero en vez de devolver
un error que el indexer pueda atribuir a un archivo.

**Verificado por ejecución:**

```
Upsert con payload {"when": struct{ Y int }{2026}}
-> panic: invalid type: struct { Y int }
```

**Alcance:** el pipeline de `internal/ingest` hoy escribe solo tipos soportados (`string`,
`int`, `int64`, `[]string`), así que el camino de producción **no lo dispara hoy**. Es una
trampa para el próximo que agregue un campo al payload: el campo `mtime` es `int64` y funciona;
un `time.Time` tumba el daemon.

**Cómo se verifica:** `TestUpsertPanicsOnUnsupportedPayloadType` (falso en proceso).

**Qué falta:** ~~usar `qdrant.TryValueMap` y devolver el error.~~ **Hecho.**

---

## MEDIUM — `filterFor` solo puede expresar keyword, así que el campo `mtime` (índice entero) nunca matchea

**Estado:** ✅ **arreglado** — `4b28b5d`. `filterFor` conoce el esquema de payload: un campo
indexado como entero se compara con un **match entero**, y un valor que no es entero es un
**error**, no un filtro que no matchea nada. Un campo que el store no indexa se busca como
keyword **y** como entero.

**Archivo:** `store.go:450-463` (`filterFor`) contra `store.go:410` (`mtime` como `FieldType_Integer`)

`EnsurePayloadIndexes` registra `mtime` como **entero**:

```go
{"mtime", qdrant.FieldType_FieldTypeInteger},
```

pero el único constructor de filtros del módulo arma siempre un match de **keyword**:

```go
must = append(must, qdrant.NewMatch(k, v))   // qdrant.NewMatch == NewMatchKeyword
```

Un `Match` de keyword contra un payload entero (y contra un índice entero) no matchea: Qdrant
compara el valor como string y el payload es `int64`. El filtro devuelve **cero resultados, sin
error**.

**Verificado contra Qdrant v1.20.0 real**, con un punto cuyo payload es `{"mtime": int64(1700000000), "lang": "es"}`:

```
count sin filtro                      -> 1
count con filtro mtime=1700000000     -> 0     <-- el punto existe, el filtro no matchea
count con filtro lang=es              -> 1
search con filtro mtime=1700000000    -> 0 hits, err=nil
```

Y con la corrección, contra el mismo servidor:

```
count con filtro mtime=1700000000     -> 1     <-- ahora matchea
count con filtro mtime=abc            -> error: filter on mtime: "abc" is not an integer
```

**Impacto:** `--filter mtime=...` (flag genérico de `argosctl search`, `cmd/argosctl/main.go:1933`)
y el campo `filter` de la API del servicio aceptan cualquier clave y la devuelven en silencio.
Un filtro por fecha devuelve vacío y el usuario no tiene forma de saber que el filtro está mal
escrito en vez de que no haya coincidencias.

**Cómo se verifica:** `TestFilterForCannotExpressIntegerFields` (falso en proceso: fija que el
match es de keyword). El "0 en vez de 1" está verificado contra el servidor real.

**Qué falta:** ~~o `filterFor` recibe el tipo del campo y arma `NewMatchInt` cuando corresponde,
o `mtime` se registra como keyword (lo que costaría el rango por fecha), o el store valida que
todo filtro apunte a un campo keyword y falla con un mensaje claro.~~ **Hecho la primera:** el
store conoce el esquema que él mismo indexa (`payloadIndexFields`), así que `filterFor` arma
`NewMatchInt` para `mtime` y falla con un mensaje claro cuando el valor no es un entero. Para
los campos que el store **no** indexa (`tokens`, `chunk_index`) el tipo es desconocido, así que
el filtro se arma como un grupo de alternativas (keyword **o** entero), que es lo que Qdrant
acepta y lo que el server vivo confirmó.

---

## MEDIUM — `EnsureCollection` no verifica la métrica de distancia: acepta una colección Euclid como compatible

**Estado:** ✅ **arreglado** — `00b7058`. Se comparan la métrica del dense (`Distance_Cosine`) y el
modifier del sparse (`Modifier_Idf`), y el error dice **qué** se encontró. Tests:
`TestEnsureCollectionRejectsAnotherDistanceMetric`,
`TestEnsureCollectionRejectsASparseVectorWithoutIDF` y
`TestEnsureCollectionRejectsAnotherMetricAgainstTheRealServer` (servidor real).

**Archivo:** `store.go:72-145`

`EnsureCollection` verifica, contra una colección que ya existe:

- que exista el vector `dense` (`store.go:77-87`),
- que el tamaño coincida (`store.go:92-98`),
- que la métrica sea coseno (`store.go:104-106`),
- que exista el vector `sparse` (`store.go:107-110`),
- que el sparse traiga el modifier IDF (`store.go:114-116`).

**No** verifica la **métrica de distancia** ni el **modifier** del sparse. Una colección creada
con `Distance_Euclid` y 512 dims pasa todos los chequeos y el Store la declara compatible
(`created=false, err=nil`).

**Verificado contra Qdrant v1.20.0 real:**

```
EnsureCollection sobre una colección dense=512 Distance_Euclid -> created=false err=<nil>
CollectionDim sobre la misma                                 -> dim=512 err=<nil>
```

**Impacto:** todo el pipeline asume coseno —los scores de `Search` se comparan contra
`--min-score`, el `RRF` de `SearchHybrid` fusiona scores de coseno, y los embeddings están
entrenados para coseno—. Con una colección Euclid, cada score es otra cosa y los resultados
silenciosamente no tienen sentido, sin un solo error. Lo mismo con el `Modifier` del sparse
(`Idf` vs. sin modifier): el README dice "sparse: IDF modifier" y el Store no lo comprueba.

**Alcance:** Argos siempre crea la colección con `Distance_Cosine`, así que hace falta apuntar
`index.collection` a una colección hecha por otra herramienta para tropezar con esto.

**Cómo se verifica:** crear la colección a mano con otra métrica y llamar `EnsureCollection`.

**Qué falta:** ~~comparar `dense.GetDistance()` con `qdrant.Distance_Cosine` y
`sparse.GetModifier()` con `qdrant.Modifier_Idf`, y fallar con un mensaje que diga qué se
encontró.~~ **Hecho.** Verificado además contra el servidor real que una colección creada sin
modifier sparse reporta `Modifier_None` (no `Idf`), o sea que el chequeo tiene información
real para discriminar.

---

## MEDIUM — El falso en proceso acepta ids de punto que el Qdrant real rechaza

**Estado:** ✅ **arreglado** — `2a2e2ca`. El falso valida los ids de punto como el servidor: un id
que no es UUID (ni un entero) se rechaza con `InvalidArgument` y el mismo texto. Los ids de los
tests de contrato pasaron a ser UUIDs reales. Tests:
`TestTheFakeRejectsThePointIDsTheServerRejects` y `TestTheFakeAcceptsUUIDPointIDs`.

**Archivo:** `fake_test.go:191-204` (upsert) y `store_contract_test.go` (ids usados)

El `fake_test.go` guarda los puntos por `p.GetId().GetUuid()` sin validar nada, así que acepta
cualquier string como id. El Qdrant real, en cambio, exige que el id sea un UUID válido o un
entero:

```
Upsert con id "id-1"
-> rpc error: code = InvalidArgument desc = Unable to parse UUID: id-1
Delete con id "not-a-uuid"
-> rpc error: code = InvalidArgument desc = Unable to parse UUID: not-a-uuid
```

**Verificado otra vez (2026-11-23) contra el servidor vivo**, mismo error y mismo código.

Y los tests de contrato usan exactamente esos ids: `id-1`, `id-2`, `id-3`, `a`, `b`, `c`
(`store_contract_test.go:224-225`, `store_contract_test.go:424-436`). Esos puntos **no se
podrían guardar en un Qdrant real**.

**Por qué importa:** el `README.md` del módulo se proudly de que el falso "es un servidor gRPC
real, no un doble de interfaz... Un doble escrito a mano podría aceptar algo que el servidor real
rechazaría". Acá el doble acepta justo eso. Los 29 tests de contrato pasarían en verde con una
generación de ids que no sea UUID, y en producción cada upsert y cada delete fallarían con
`InvalidArgument`. El bug que produce `chunk.ID` (`internal/chunk/chunk.go:110`,
`uuid.NewSHA1`) hoy produce UUIDs válidos, así que **no hay bug en producción hoy**: el problema
es que la suite no lo detectaría.

**Cómo se verifica:** `go test` contra Qdrant real con los ids de `store_contract_test.go`; o
simplemente `Upsert` con id `"id-1"` contra el servidor.

**Qué falta:** ~~que el falso rechace ids que no son UUID, como hace el servidor.~~ **Hecho.**

---

## LOW — El `fake_test.go` no implementa el RPC de `QueryBatch`

**Estado:** ✅ **aceptado** — no es un bug: es la decisión documentada del falso. Se refuerza el
guard con un test para que nadie lo cierre por accidente.

**Archivo:** `fake_test.go:253-265`

El falso implementa `Query` pero no `QueryBatch`. Si el Store empezara a usar batch queries, el
test fallaría con `Unimplemented` — que es el comportamiento correcto y el que el archivo
documenta. No es un bug; queda anotado para que nadie lo "arregle" agregando el RPC sin pensar.

**Qué se acepta y por qué:** el falso implementa **a propósito** sólo los RPC que el Store usa
(`fake_test.go:5-9`: "It implements only the RPCs the Store uses. Everything else stays
Unimplemented on purpose: if production code starts calling a new RPC, the test fails loudly
instead of silently passing against a stub"). Implementar `QueryBatch` sin que el Store lo use
sería un stub sin destino: si mañana el Store lo adoptara, el falso volvería a tener que
implementarlo, y el test seguiría sin avisar.

**Qué se pierde:** nada hoy. El riesgo real era que alguien "arreglara" el falso agregando el RPC
por simetría y **desactivara** la alarma sin querer. Eso quedó cerrado con `036b3a6`:
`TestTheFakeLeavesQueryBatchUnimplementedOnPurpose` falla si el RPC alguna vez deja de responder
`Unimplemented`.

---

## LOW — `Health` no verifica nada del store

**Estado:** ✅ **arreglado** — `b04b68a`. `Health` le pide al servidor la lista de colecciones en
vez de preguntar por una colección que no existe. Tests: `TestHealthReportsTheServerFailure` y
`TestHealthIsGreenOnALiveServer`.

**Archivo:** `store.go:151-156`

```go
func (s *Store) Health(ctx context.Context) error {
    _, err := s.client.CollectionExists(ctx, "__argos_health")
    return err
}
```

Solo verifica que el servidor responde. El nombre `__argos_health` sugiere una colección de
prueba que no existe ni se crea nunca. Funciona, pero engaña: el nombre parece un recurso.

**Qué falta:** ~~renombrar la constante o documentar que es un nombre arbitrario que solo busca
un 404 (que Qdrant responde rápido).~~ **Hecho, y mejor:** `Health` ahora llama a
`ListCollections`, o sea que la comprobación pasa por el servicio de colecciones del servidor y
un fallo real del servidor llega al caller. `internal/service/engine.go:471` usa
`e.store.Health(ctx) == nil` para el readiness: antes un servidor con la API de colecciones
rota pasaba por sano.

---

## LOW — `EnsureCollection` diagnostica mal una colección con vector nombrado distinto

**Estado:** ✅ **arreglado** — `082c5b6`. El mensaje distingue el esquema unnamed del vector
nombrado que no es `dense`, y **nombra el vector real**. Test:
`TestEnsureCollectionWithOtherVectorNameNamesTheRealVector`.

**Archivo:** `store.go:77-87`

```go
dense, ok := vectors["dense"]
if !ok {
    return false, fmt.Errorf("qdrant: collection %s uses the old unnamed schema; drop it or use another collection (index.collection)", name)
}
```

La rama cubre dos estados distintos: el esquema **unnamed** (el pre-Argos) y el esquema nombrado
con **otro** nombre de vector. En el segundo caso el mensaje dice "old unnamed schema", que es
falso, y manda a dropear una colección que no tiene nada de viejo.

**Verificado contra Qdrant v1.20.0 real**, con una colección cuyo vector se llama `text`:

```
EnsureCollection -> qdrant: collection regr_othername uses the old unnamed schema;
                    drop it or use another collection (index.collection)
```

El consejo ("drop it o usá otra") sigue siendo razonable; el diagnóstico no.

**Cómo se verifica:** `TestEnsureCollectionWithOtherVectorNameNamesTheRealVector` (falso en
proceso).

**Qué falta:** ~~distinguir "sin vectores con nombre" de "con nombre pero no es `dense`", y en el
segundo caso decir cuál es el nombre real.~~ **Hecho.** Contra el servidor real, una colección con
vector `text` ahora reporta el nombre `text` en el error.

---

## LOW — `payloadOf` descarta los elementos de lista que no son strings

**Estado:** ✅ **arreglado** — `17679f3`. Cada elemento de una lista conserva su tipo, y un
`Struct` se devuelve como mapa. Test: `TestPayloadOfKeepsNonStringListItems`.

**Archivo:** `store.go:491-499`

```go
case *qdrant.Value_ListValue:
    items := make([]any, 0, len(kind.ListValue.GetValues()))
    for _, item := range kind.ListValue.GetValues() {
        if item != nil && item.GetStringValue() != "" {
            items = append(items, item.GetStringValue())
        }
    }
    out[k] = items
```

Una lista de números vuelve **vacía**: `GetStringValue()` de un entero es `""`, así que el
elemento se descarta. Lo mismo con un string vacío, que se pierde sin dejar rastro. Y las clases
de valor que el switch no cubre (`DatetimeValue`, `BytesValue`, `StructValue`) desaparecen del
mapa sin avisar.

**Impacto:** hoy el único payload con lista es `tags` (`[]string`), así que no hay efecto en
producción. Pero el invariante 4 del README —"el payload conserva los tipos"— no se cumple para
las listas, y `payloadOf` es el que decide qué ve el servicio de los hits.

**Cómo se verifica:** `TestPayloadOfDropsNonStringListItems` (falso en proceso).

**Qué falta:** ~~conservar el tipo de cada elemento de la lista, no solo los strings no vacíos.~~
**Hecho:** hay un único conversor (`valueToAny`) que se usa para los valores sueltos y para los
elementos de las listas, así que un entero sigue siendo entero y un string vacío sigue siendo un
string vacío.

---

## LOW — `EnsureCollection` acepta una colección cuyo dense reporta dimensión 0, que `CollectionDim` rejects

**Estado:** ✅ **arreglado** — `4029c94`. `EnsureCollection` rechaza la dimensión 0 con el mismo
motivo que usa `CollectionDim`. Test: `TestEnsureCollectionRejectsADimensionOfZero`.

**Archivo:** `store.go:92-95` contra `store.go:189-191`

```go
// EnsureCollection
if size := int(dense.GetSize()); size != 0 && size != dim {   // el 0 pasa el chequeo

// CollectionDim
if dense.GetSize() == 0 {
    return 0, fmt.Errorf("collection %s reports dimension 0", name)   // el 0 es error
}
```

Los dos métodos chocan sobre la misma colección: `EnsureCollection` la da por buena y
`CollectionDim` dice que no tiene dimensión usable. Qdrant real no deja crear una colección con
`size = 0`, así que es un caso límite; queda anotado para que no se divergan más.

**Qué falta:** ~~que los dos métodos digan lo mismo sobre la dimensión 0.~~ **Hecho.**

---


---

## Tanda adversarial (2026-11-26) — la suite nueva

Cuatro hallazgos, fijados por tests que afirman el comportamiento actual (llevan el comentario
`// BUG:` con la inversión pendiente). Ningún código de producción se tocó. Tres son **MEDIUM** y
uno **LOW**: el `Store` es la frontera con Qdrant y sus entradas están validadas aguas arriba en
`internal/config` (`index.quantization ∈ {none, int8}`) y en `internal/service` (el `K` se
normaliza a 20 antes de calcular el pool), así que el catálogo no puede dispararlos hoy. Lo que
queda es la trampa para el próximo que llame al `Store` directo.

## MEDIUM — Una cuantización desconocida crea la colección **sin** cuantizar y sin error

**Dónde:** `internal/store/qdrant/store.go:132-140` (`EnsureCollection`).

```go
if quantization == "int8" {
	create.QuantizationConfig = &qdrant.QuantizationConfig{...}
}
```

**Qué se rompe:** sólo la cadena exacta `"int8"` enciende la cuantización. Cualquier otra --
`"INT8"`, `"int8 "` (con espacio), `"none"`, `"fp16"`, `""`-- crea la colección **sin**
cuantización y **sin** error. El caller cree que pidió int8 y el índice tiene el doble de memoria.

**Impacto:** hoy `internal/config` valida `index.quantization ∈ {none, int8}`
(`internal/config/config.go:304`), así que el camino del catálogo no lo dispara. Pero el `Store` es
una API pública: un typo en el `Quantization` de un `ingest` nuevo, o un `"int8"` con mayúscula
viniendo de otro módulo, produce un índice sin cuantizar **sin una sola línea de log**.

**Test:** `TestEnsureCollectionWithAnUnknownQuantizationIsCreatedWithoutIt`
(`internal/store/qdrant/adversarial_test.go`). El test exige que la colección se cree **sin**
`QuantizationConfig` para cinco valores de cuantización: eso es lo que pasa hoy. Cuando se
arregle, invertirlo: una cuantización desconocida tiene que ser un error.

**Fix propuesto:** `EnsureCollection` valida el valor y falla con los que no conoce; `"none"`
debería ser explícito y no "cualquier cosa que no sea int8".

---

## MEDIUM — La dimensión se castea a `uint64` sin validar: una negativa llega al servidor como 18446744073709551615

**Dónde:** `internal/store/qdrant/store.go:126` (`EnsureCollection`).

```go
"dense": {Size: uint64(dim), Distance: qdrant.Distance_Cosine},
```

**Qué se rompe:** `dim` es un `int` y se castea a `uint64` sin una comprobación previa. Un `dim`
negativo --o cero-- llega al servidor como un número enorme (o como cero) en lugar de un error.

**Impacto:** el `Store` promete error en todos sus métodos, y éste es el que valida la dimensión de
la colección. Contra el Qdrant real el servidor rechaza el valor, así que hoy no se crea nada
basura; pero el `Store` no es quien dice que el valor no tiene sentido, y el mensaje de error del
servidor habla de la dimensión del vector, no de "me pasaste un -1".

**Test:** `TestEnsureCollectionWithANegativeDimension`
(`internal/store/qdrant/adversarial_test.go`). El test exige que la creación **no** falle y que la
dimensión llegue envuelta al servidor: eso es lo que pasa hoy. Cuando se arregle, invertirlo: el
`Store` tiene que rechazar `dim <= 0`.

**Fix propuesto:** `if dim <= 0 { return false, fmt.Errorf("qdrant: collection %s: invalid dimension %d", name, dim) }`.

---

## MEDIUM — El límite de la búsqueda se castea a `uint64` sin validar: un límite negativo pide 18446744073709551615 puntos

**Dónde:** `internal/store/qdrant/store.go:267` (`Search`) y `:299-303` (`SearchHybrid`).

```go
Limit: ptr(uint64(limit)),
```

**Qué se rompe:** lo mismo que la dimensión. Un `limit` negativo llega al servidor como el número
máximo de `uint64`. Un `limit` de cero pide cero puntos: la respuesta es una lista vacía que el
caller lee como "no encontré nada", no como "no me diste un límite".

**Impacto:** hoy `internal/service` calcula `pool := req.K * 3` con un `K` ya normalizado a 20
(`internal/service/engine.go:265-286`), así que el pool nunca es 0 ni negativo. Pero el `Store` es
la API pública y `Search`/`SearchHybrid` no validan lo que reciben. El detalle del híbrido es peor:
el límite va en **tres** lugares (los dos prefetch y la fusión), así que un `limit` de 0 deja la
consulta entera sin límite en la fusión.

**Test:** `TestSearchWithALimitOfZeroOrNegative` y `TestSearchHybridWithALimitOfZeroOrNegative`
(`internal/store/qdrant/adversarial_test.go`). El test exige que el límite negativo **llegue
envuelto** al servidor: eso es lo que pasa hoy. Cuando se arregle, invertirlo: un límite de cero o
menos tiene que ser un error del `Store`.

**Fix propuesto:** `if limit <= 0 { return nil, fmt.Errorf("qdrant: invalid limit %d", limit) }` en
los dos métodos.

---

## LOW — Un valor de payload de un tipo que el `Store` no sabe representar se pierde en silencio

**Dónde:** `internal/store/qdrant/store.go:491-538` (`payloadOf` y `valueToAny`).

**Qué se rompe:** `valueToAny` devuelve `false` para los tipos que no puede representar (`null`,
`datetime`, `bytes`) y `payloadOf` **no los pone en el mapa**. La clave desaparece del hit y el
caller ve un hit con menos campos, sin error en ninguna parte.

**Impacto:** es el comportamiento que el código documenta ("It returns false for the kinds the store
cannot represent"), pero el efecto de un `datetime` en el payload es que el campo desaparece y
nadie se entera. Un `mtime` escrito como `time.Time` en vez de `int64` deja de filtrar en silencio:
`filterFor` no matchea y la búsqueda devuelve vacío.

**Test:** `TestPayloadOfDropsTheKindsTheStoreCannotRepresent` y
`TestPayloadOfDropsTheUnsupportedValuesInsideAList`
(`internal/store/qdrant/adversarial_test.go`). Los tests exigen que la clave desaparezca: eso es lo
que pasa hoy.

**Nota:** hay una entrada previa en esta lista ("LOW — `payloadOf` descarta los elementos de lista
que no son strings", ARREGLADO en `17679f3`) que es otra cosa: aquella era sobre el **tipo** de los
elementos de una lista, ésta es sobre el **tipo del valor** de una clave.

---

## LOW — El falso en proceso se comía un límite enorme y cortaba el slice en negativo

**Dónde:** `internal/store/qdrant/fake_test.go`, el `Query` del `fakePoints`.

**Qué se rompe:** el falso comparaba el límite con `int(lim) < len(out)`. Con un límite que llega
envuelto (un `uint64` enorme) la conversión a `int` da un número negativo, la comparación es cierta
y `out[:lim]` corta el slice con un índice negativo: **panic** en el servidor del falso, que se
manifesta como un error de gRPC sin explicación.

**Estado:** ✅ **arreglado en esta tanda** (es código de test, no de producción): la comparación
pasa a ser `lim < uint64(len(out))`, que es la cuenta unsigned que el protocolo usa.

**Por qué importa igual:** el falso es el que da verde a los tests de contrato del `Store`. Un
falso que entra en panic con una entrada válida esconde el bug de producción detrás de un error
confuso. Lo encontró la suite adversarial, con un límite negativo.

## Notas (no son bugs)

- **`DeleteByIDs` con lista vacía o con ids inexistentes:** sin bug. La lista vacía no genera
  petición (`store.go:342-344`, fijado por `TestDeleteByIDsEmptyIsNoop`) y borrar un id que no
  existe devuelve `nil` contra Qdrant real (verificado: `Delete` de un UUID ausente → `err=<nil>`).
  Lo que sí falla es un id **no UUID**, y eso está en el hallazgo del falso más arriba.
- **`UpsertWithWait` y la semántica de `wait`:** sin bug. Contra Qdrant v1.20.0, un upsert con
  `wait=false` ya es visible para `Count` y `Search` de inmediato (verificado: `count` → 1 y
  `search` → 1 hit justo después del upsert). El `wait=true` de `Upsert` no aporta visibilidad
  extra a esa escala.
- **`SearchHybrid` cuando la colección no tiene vector `sparse`:** sin bug alcanzable. Si la
  colección existe sin `sparse`, el prefetch falla con `InvalidArgument: Not existing vector name
  error: sparse` (verificado) en vez de degradar a dense. Pero `EnsureCollection` **rechaza** una
  colección sin sparse (`store.go:107-110`), así que toda colección que Argos use la tiene. La
  degradación a dense del `store.go:289-291` es por el **sparse de la consulta** vacío, que es
  justo lo que el README dice.
- **Filtro de la fusión y los prefetches:** contra Qdrant v1.20.0 el filtro de nivel superior se
  propaga solo a los prefetches, así que la duplicación de `store.go:298-310` es redundante pero
  no dañina. Verificado: un filtro solo en el `Query` de fusión devuelve los mismos 2 hits que el
  camino del Store.
- **`Health` con un servidor lento:** `ListCollections` devuelve la lista completa de colecciones.
  Con una colección es una llamada trivial; con cientos es una respuesta más grande que un 404.
  Aceptado: el readiness se chequea cada pocos segundos y el número de colecciones de un vault
  es de una a tres.
- **`SetPayload` y el overwrite:** sin bug, y a propósito. La operación **reemplaza** el payload
  del punto en vez de mezclarlo. La mezcla dejaría pegado un tag que se sacó del frontmatter
  (el índice seguiría mintiendo), así que el indexador tiene que mandar el payload **completo**
  y no una parte. El vector no se toca: es lo que hace posible actualizar la metadata de un
  chunk reusado sin re-embeberlo.

---

## Resumen

| Severidad | Cantidad | ¿Bloquea el reindex? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 2 | No, pero el prune puede perder documentos |
| MEDIUM | 8 + 3 (tanda adversarial) | No |
| LOW | 5 + 1 (tanda adversarial) | No |

Las tres MEDIUM y la LOW de la tanda adversarial (2026-11-26) son las entradas de la sección
"Tanda adversarial" de más arriba: la cuantización desconocida, la dimensión negativa, el límite
negativo y el valor de payload que se pierde en silencio. Ninguna la dispara el camino del
catálogo; las tres primeras son trampas para quien llame al `Store` directo.

Ninguno bloquea el reindex. El HIGH del prune sí puede perder chunks de un archivo duplicado, y
conviene revisarlo antes de indexar el vault completo.

De los 8 MEDIUM y 5 LOW de esta pasada, **6 son trampas para el próximo que edite el módulo**
(el sentinel que miente, el panic del payload, el filtro de keyword contra un campo entero, la
métrica sin verificar, el falso que acepta ids inválidos, el diagnóstico del esquema) y 2 son
inconsistencias internas. Los MEDIUM de mayor riesgo operativo son el sentinel de
`CollectionDim` —que ya rompió un caller de `argosctl doctor`— y el filtro de `mtime`, que
devuelve vacío sin error en vez de fallar.

**Estado de esta tanda (2026-11-23):** las 13 entradas quedaron cerradas — 11 ARREGLADO, 1
ACEPTADO, 1 PROPUESTA. Los hechos que el servidor real puede responder (métrica, modifier,
match entero, `already exists`, ids no-UUID) se comprobaron contra Qdrant v1.20.0 vivo; los que
sólo el diseño decide (el presupuesto de RAM de `always_ram`) quedan como PROPUESTA con la opción
escrita.
