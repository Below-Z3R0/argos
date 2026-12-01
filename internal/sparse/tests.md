# TESTS — `internal/sparse`

```bash
go test ./internal/sparse/ -cover -count=1
# ok  	github.com/Below-Z3R0/argos/internal/sparse	coverage: 100.0% of statements
```

**4 tests, 46 líneas, 100% de cobertura de statements.** No hay tests que skipeen, ni tests que
dependan de un Qdrant vivo, ni fixtures externos. El módulo es puro: los tests corren en
milisegundos y en cualquier máquina.

## Qué cubre cada test

| Test | Qué verifica | Decisión de diseño que fija |
|---|---|---|
| `TestEncodeIsDeterministic` | Dos llamadas con el mismo texto dan los mismos `Indices` **y** los mismos `Values`, elemento por elemento | **El vocabulario es global y determinista.** El mismo término produce el mismo índice siempre, en cualquier documento. Es la propiedad que hace que query y documento se crucen, y la que impide que el orden de iteración de un map de Go se filtre a la salida |
| `TestStopwordsAndShortTokensIgnored` | `Encode("de la el un a x")` devuelve 0 índices | **Las stopwords y los tokens de 1 carácter se descartan.** `de`, `la`, `el`, `un`, `a` son stopwords; `x` cae por el filtro de longitud (run < 2). Fijado: un texto sin términos útiles produce un vector **vacío**, no un error |
| `TestRepeatedTermWeighsMore` | `Encode("docker docker")` pesa más que `Encode("docker")`, y ambos comparten el mismo índice | **El TF es sublineal y saturado** (`1 + ln(count)`): repetir importa, pero no linealmente. Y **el hash no depende de la frecuencia**: la misma palabra cae en el mismo índice |
| `TestIndicesSorted` | Los índices salen estrictamente ascendentes (`indices[i-1] < indices[i]`) | **El formato sparse transporta `indices` + `values` emparejados por posición**, y el módulo garantiza el orden con `sort.Slice` en vez de confiar en el orden de salida del map |

## Qué NO cubren los tests (huecos reales)

La cobertura es del 100% de *statements*, que no es lo mismo que cobertura de *comportamiento*.
Estos huecos existen y ninguno lo detecta la suite:

### ALTA — No hay ningún test que fije el **valor** de un hash

Los 4 tests comprueban relaciones (igual, mayor, ordenado), **nunca un número concreto**. Consecuencia
directa: cambiar la constante de FNV, la lista de stopwords o el criterio de tokenización **no
rompe la suite**. El test de determinismo sigue pasando (el hash nuevo es igual a sí mismo).

Esto es lo que hace peligroso a L-4 de `bugs.md`: un cambio de taxonomía es invisible para los
tests y destructivo para el índice. Un solo golden value lo delata:

```go
// would fail today, would catch a taxonomy change
if got := Encode("docker").Indices[0]; got != 199450061 {
    t.Fatalf("docker hash changed: %d", got)
}
```

### MEDIA — No hay test de las invariantes del contrato con Qdrant

Lo que el store necesita de un vector sparse y que nadie verifica:

- `len(Values) == len(Indices)` — hoy vale por construcción del bucle, pero nadie lo comprueba.
- Todos los valores `> 0` (Qdrant rechaza negativos; `1 + ln(count)` los garantiza).
- `Indices` sin duplicados (lo garantiza el `map`).

### MEDIA — No hay test del **vector vacío** como tal

`TestStopwordsAndShortTokensIgnored` comprueba que el largo es 0, pero no que `Indices` y `Values`
sean slices **no-nil** (`[]` y no `nil`). Para Qdrant la diferencia importa: un `nil` marshalea
distinto que un slice vacío. Hoy `Encode` los construye con `make(...)`, así que son no-nil, pero
nada lo fija.

### MEDIA — No hay test de los **casos de borde del español**

Las limitaciones L-1 (acentos) y L-7 (stopwords sin tilde) no tienen ningún test, y por eso
pueden cambiar sin que nadie se entere:

- `Encode("árbol")` vs `Encode("arbol")` → índices distintos (comportamiento actual, no intencionado).
- `Encode("cómo")` → 1 término (porque `"cómo"` no está en la lista de stopwords, que está escrita
  sin tildes).

Si en algún momento se decide arreglar la normalización de acentos, **estos dos casos son los que
deben cambiar**, y el test que los fija es el que avisa del reindex necesario.

### BAJA — No hay test de límites numéricos

- TF con 10.000 repeticiones: da `10.2103405` (= `1 + ln(10000)`). Verificado a mano, sin test.
- Tokens numéricos (`2024` → índice 1109999801) y tokens no-ASCII (`ñandu`, emoji): sin test.

### BAJA — No hay test de concurrencia

`Encode` es sin estado y se puede llamar en paralelo; el engine la llama desde el path de
búsqueda. No hay test con `-race` que lo demuestre. `go test -race ./internal/sparse/` pasa
(vacío), pero no prueba nada sobre este punto.

## Qué NO hay que testear acá (está en otro lado)

El módulo no se encarga de nada de esto, y no tiene sentido duplicar esos tests:

| Comportamiento | Dónde vive | Qué test lo cubre |
|---|---|---|
| Que el point lleve `indices` + `values` a Qdrant | `internal/store/qdrant` | `TestUpsertWritesPointsAndPayload` |
| Que la colección declare el vector sparse con `Modifier: Idf` | `internal/store/qdrant` | `TestEnsureCollectionCreatesWhenMissing` |
| Que una colección sin sparse se rechace | `internal/store/qdrant` | `TestEnsureCollectionRejectsMissingSparseVector` |
| Que la búsqueda mande los dos prefetches con fusión RRF | `internal/store/qdrant` | `TestSearchHybridPrefetchesBothVectors` |
| Que sin sparse la búsqueda caiga a dense | `internal/store/qdrant` | `TestSearchHybridWithoutSparseFallsBackToDense` |
| Que la query y el chunk usen la misma tokenización | `internal/service` + `internal/ingest` | (integración) |

Ojo con el alcance real: el test de RRF del store verifica que la **petición** dice RRF, no que la
**fusión** funcione — el fake devuelve los hits predefinidos. Ver `internal/store/qdrant/tests.md`.

## Por qué no se agregaron tests nuevos

El encargo dice que no hace falta escribir tests si la cobertura ya es 100%, y es el caso: los 4
tests existentes cubren el 100% de los statements del módulo.

Se podría agregar un golden test de hash (el hueco ALTA de arriba) **sin tocar `sparse.go`**, y es
la mejora de mayor valor si se quiere. No se hizo en esta pasada porque:
1. el encargo marca el trabajo como documentación;
2. un golden value congela la taxonomía y **obliga a un reindex** en el futuro si alguien cambia el
   tokenizador — decisión que no corresponde tomar sin consultar (regla 5 del `.hermes.md`).

Lo que sí queda es el registro: el hueco está anotado arriba, con el test exacto que lo cerraría.
