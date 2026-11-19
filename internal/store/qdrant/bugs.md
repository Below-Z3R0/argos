# BUGS — internal/store/qdrant

Hallazgos de la auditoría. Ninguno fue arreglado en esta pasada: la regla del proyecto es que un
módulo sin bugs documentados no está auditado.

Severidad: **CRITICAL** (rompe el uso normal) · **HIGH** (puede fallar en producción) ·
**MEDIUM** (degradación o trampa futura) · **LOW** (higiene).

---

## HIGH — El prune puede borrar más de lo que debería si el payload `file_hash` se repite

**Estado:** ✅ **cerrado en `ingest`** — `f602c2a`: el prune borra por id de chunk y ya no usa
`DeleteByPayload` sobre `file_hash`.

**Archivo:** `store.go:252-262` (`DeleteByPayload`)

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

**Archivo:** `store.go:121-129`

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
claramente, `store.go:75-86`); `CollectionDim` no.

**Cómo se verifica:** `CollectionDim` sobre una colección con esquema unnamed.

**Qué falta:** devolver error explícito cuando el mapa no tiene "dense", igual que hace
`EnsureCollection`.

---

## MEDIUM — `EnsurePayloadIndexes` trata "already exists" por substring

**Archivo:** `store.go:148-152`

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

**Qué falta:** comparar el código gRPC (`codes.AlreadyExists`) en vez del string.

---

## MEDIUM — La collection `AlwaysRam` puede no ser sustainable en máquinas chicas

**Archivo:** `store.go:100-107`

La cuantización int8 se crea con `always_ram: true`. Qdrant mantiene **todo** el vector
cuantizado en RAM para poder cuantizar contra él. Con 512 dims y ~115.000 chunks el vector
cuantizado es del orden de los 100-200 MB, pero el impacto real depende de cómo Qdrant lo
contabilice.

En una máquina de 7 GB con el corpus completo, esto compite con el modelo de embeddings (1.6 GB)
y el reranker (800 MB). El `checkRAM` de `internal/service` mide la RAM disponible del host, pero no
sabe que Qdrant ya está usando una parte.

**Cómo se verifica:** indexar el corpus completo y observar el consumo de `argos-qdrant` frente al
presupuesto de RAM del host.

**Qué falta:** un presupuesto que considere la RAM ya tomada por Qdrant, o `always_ram: false` con
cuantización bajo demanda.

---

## MEDIUM — `SearchHybrid` no aplica el filtro al `Query` de fusión

**Archivo:** `store.go:221-249`

El filtro se aplica en los dos `Prefetch` y **también** en el `Query` de fusión:

```go
Prefetch: []*qdrant.PrefetchQuery{ {..., Filter: flt}, {..., Filter: flt} },
Query:    qdrant.NewQueryFusion(qdrant.Fusion_RRF),
Filter:   flt,
```

Esto está bien hoy, pero es redundante y frágil: si alguien quita el filtro de uno de los
prefetches creyendo que el del `Query` basta, el resultado cambia sin aviso (el `Query` de fusión
filtra **después** de la fusión, no antes).

No es un bug actual. Es una trampa para el próximo que edite esto.

**Nota de la revisión 2026-11-19:** contra Qdrant v1.20.0 el filtro de nivel superior **se
propaga solo a los prefetches** (verificado: un filtro solo en el `Query` de fusión devuelve los
mismos 2 hits que el camino del Store). O sea que la duplicación es redundante pero no dañina;
lo que recuerda la nota es que el filtro de la fusión se aplica **antes** de la fusión, no
después. Un comentario en el código evitaría la confusion.

**Qué falta:** un test que fije que el filtro está en los tres lugares, o un comentario que
explique por qué está en los tres.

---

## LOW — El `fake_test.go` no implementa el RPC de `QueryBatch`

**Archivo:** `fake_test.go:253-265`

El falso implementa `Query` pero no `QueryBatch`. Si el Store empezara a usar batch queries, el
test fallaría con `Unimplemented` — que es el comportamiento correcto y el que el archivo
documenta. No es un bug; queda anotado para que nadie lo "arregle" agregando el RPC sin pensar.

---

## LOW — `Health` no verifica nada del store

**Archivo:** `store.go:115-119`

```go
func (s *Store) Health(ctx context.Context) error {
    _, err := s.client.CollectionExists(ctx, "__argos_health")
    return err
}
```

Solo verifica que el servidor responde. El nombre `__argos_health` sugiere una colección de
prueba que no existe ni se crea nunca. Funciona, pero engaña: el nombre parece un recurso.

**Qué falta:** renombrar la constante o documentar que es un nombre arbitrario que solo busca
un 404 (que Qdrant responde rápido).

---

# Revisión 2026-11-19 (contexto cero)

Pasada de regresión sobre `internal/store/qdrant` sin saber qué se había tocado. Se leyó el
historial (`git log -p -- internal/store/`), se auditó `store.go`, `snapshots.go` y `fake_test.go`,
y se reprodujeron los hallazgos contra **Qdrant v1.20.0 real** (había un contenedor
`argos-qdrant` en `127.0.0.1:6333/6334`), no solo contra el falso en proceso. Los tests que se
agregan (`store_regresion_test.go`) documentan el comportamiento **actual** de cada bug: cuando el
bug se arregle, ese test tiene que cambiar.

---

## MEDIUM — `CollectionDim` confunde "la colección existe con otro nombre de vector" con "no existe"

**Archivo:** `store.go:129-149` (rama de `store.go:141-144`)

**Estado:** regresión introducida por `5208ca3` ("CollectionDim falla cuando la colección no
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

Test que lo fija: `TestCollectionDimExistingCollectionWithOtherVectorNameIsNotFound` (falso en
proceso). Contra el servidor real se reproduce con el mismo escenario.

**Qué falta:** un sentinel aparte para "existe pero el esquema no es el esperado" (o un error sin
`ErrCollectionNotFound` para el caso "no tiene dense vector"), y que `doctor` distinga "no
indexada" de "indexada con otro esquema".

---

## MEDIUM — `Upsert` hace panic con un tipo de payload que Qdrant no sabe codificar

**Archivo:** `store.go:204` (`qdrant.NewValueMap(p.Payload)`)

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

**Qué falta:** usar `qdrant.TryValueMap` y devolver el error.

---

## MEDIUM — `filterFor` solo puede expresar keyword, así que el campo `mtime` (índice entero) nunca matchea

**Archivo:** `store.go:343-349` (`filterFor`) contra `store.go:161` (`mtime` como `FieldType_Integer`)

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

**Impacto:** `--filter mtime=...` (flag genérico de `argosctl search`, `cmd/argosctl/main.go:1933`)
y el campo `filter` de la API del servicio aceptan cualquier clave y la devuelven en silencio.
Un filtro por fecha devuelve vacío y el usuario no tiene forma de saber que el filtro está mal
escrito en vez de que no haya coincidencias.

**Cómo se verifica:** `TestFilterForCannotExpressIntegerFields` (falso en proceso: fija que el
match es de keyword). El "0 en vez de 1" está verificado contra el servidor real.

**Qué falta:** o `filterFor` recibe el tipo del campo y arma `NewMatchInt` cuando corresponde, o
`mtime` se registra como keyword (lo que costaría el rango por fecha), o el store valida que
todo filtro apunte a un campo keyword y falla con un mensaje claro.

---

## MEDIUM — `EnsureCollection` no verifica la métrica de distancia: acepta una colección Euclid como compatible

**Archivo:** `store.go:70-113`

`EnsureCollection` verifica, contra una colección que ya existe:

- que exista el vector `dense` (`store.go:75-78`),
- que el tamaño coincida (`store.go:79-81`),
- que exista el vector `sparse` (`store.go:82-84`).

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

**Qué falta:** comparar `dense.GetDistance()` con `qdrant.Distance_Cosine` y `sparse.GetModifier()`
con `qdrant.Modifier_Idf`, y fallar con un mensaje que diga qué se encontró.

---

## MEDIUM — El falso en proceso acepta ids de punto que el Qdrant real rechaza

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

**Qué falta:** que el falso rechace ids que no son UUID, como hace el servidor.

---

## LOW — `EnsureCollection` diagnostica mal una colección con vector nombrado distinto

**Archivo:** `store.go:75-78`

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

**Qué falta:** distinguir "sin vectores con nombre" de "con nombre pero no es `dense`", y en el
segundo caso decir cuál es el nombre real.

---

## LOW — `payloadOf` descarta los elementos de lista que no son strings

**Archivo:** `store.go:368-376`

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

**Qué falta:** conservar el tipo de cada elemento de la lista, no solo los strings no vacíos.

---

## LOW — `EnsureCollection` acepta una colección cuyo dense reporta dimensión 0, que `CollectionDim` rejects

**Archivo:** `store.go:79-81` contra `store.go:145-147`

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

---

## Notas (no son bugs)

- **`DeleteByIDs` con lista vacía o con ids inexistentes:** sin bug. La lista vacía no genera
  petición (`store.go:288-290`, fijado por `TestDeleteByIDsEmptyIsNoop`) y borrar un id que no
  existe devuelve `nil` contra Qdrant real (verificado: `Delete` de un UUID ausente → `err=<nil>`).
  Lo que sí falla es un id **no UUID**, y eso está en el hallazgo del falso más arriba.
- **`UpsertWithWait` y la semántica de `wait`:** sin bug. Contra Qdrant v1.20.0, un upsert con
  `wait=false` ya es visible para `Count` y `Search` de inmediato (verificado: `count` → 1 y
  `search` → 1 hit justo después del upsert). El `wait=true` de `Upsert` no aporta visibilidad
  extra a esa escala.
- **`SearchHybrid` cuando la colección no tiene vector `sparse`:** sin bug alcanzable. Si la
  colección existe sin `sparse`, el prefetch falla con `InvalidArgument: Not existing vector name
  error: sparse` (verificado) en vez de degradar a dense. Pero `EnsureCollection` **rechaza** una
  colección sin sparse (`store.go:82-84`), así que toda colección que Argos use la tiene. La
  degradación a dense del `store.go:244-246` es por el **sparse de la consulta** vacío, que es
  justo lo que el README dice.
- **Filtro de la fusión y los prefetches:** contra Qdrant v1.20.0 el filtro de nivel superior se
  propaga solo a los prefetches, así que la duplicación de `store.go:253-260` es redundante pero
  no dañina. Verificado: un filtro solo en el `Query` de fusión devuelve los mismos 2 hits que el
  camino del Store.

---

## Resumen

| Severidad | Cantidad | ¿Bloquea el reindex? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 2 | No, pero el prune puede perder documentos |
| MEDIUM | 8 | No |
| LOW | 5 | No |

Ninguno bloquea el reindex. El HIGH del prune sí puede perder chunks de un archivo duplicado, y
conviene revisarlo antes de indexar el vault completo.

De los 8 MEDIUM y 5 LOW de esta pasada, **6 son trampas para el próximo que edite el módulo**
(el sentinel que miente, el panic del payload, el filtro de keyword contra un campo entero, la
métrica sin verificar, el falso que acepta ids inválidos, el diagnóstico del esquema) y 2 son
inconsistencias internas. Los MEDIUM de mayor riesgo operativo son el sentinel de
`CollectionDim` —que ya rompió un caller de `argosctl doctor`— y el filtro de `mtime`, que
devuelve vacío sin error en vez de fallar.
