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
info, err := s.client.GetCollectionsClient().Get(...)
if err != nil {
    return 0, err
}
return int(...GetMap()["dense"].GetSize()), nil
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

**Qué falta:** comparar el código gRPC (`codes.AlreadyExists`) en vez del string.

---

## MEDIUM — La collection `AlwaysRam` puede no ser sustainable en máquinas chicas

**Archivo:** `store.go:100-107`

La cuantización int8 se crea con `always_ram: true`. Qdrant mantiene **todo** el vector
cuantizado en RAM para poder cuantizar contra él. Con 512 dims y ~115.000 chunks el vector
cuantizado es del orden de los 100-200 MB, pero el impacto real depende de cómo Qdrant lo
contabilice.

En una máquina de 7 GB con el corpus completo, esto compite con el modelo de embeddings (1.6 GB) y
el reranker (800 MB). El `checkRAM` de `internal/service` mide la RAM disponible del host, pero no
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

## Resumen

| Severidad | Cantidad | ¿Bloquea el reindex? |
|---|---|---|
| CRITICAL | 0 | — |
| HIGH | 2 | No, pero el prune puede perder documentos |
| MEDIUM | 3 | No |
| LOW | 2 | No |

Ninguno bloquea el reindex. El HIGH del prune sí puede perder chunks de un archivo duplicado, y
conviene revisarlo antes de indexar el vault completo.
