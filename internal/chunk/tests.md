# `internal/chunk` — tests

Qué prueba cada test y qué quedó afuera.

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/chunk
go test ./internal/chunk/... -cover -count=1
go vet ./internal/chunk/... && gofmt -l internal/chunk/
```

| | |
|---|---|
| Cobertura antes (2026-11-17) | **82.4%** (8 tests, 63/81 statements) |
| Cobertura después de la primera ola | **100.0%** (31 tests, 81/81 statements) |
| Cobertura después de la segunda ola (2026-11-24) | **95.9%** (40 tests) |
| Tests | 40, todos verdes, deterministas, sin red y sin modelo |
| `go vet` | limpio |
| `gofmt -l internal/chunk/` | sin salida |

El `Counter` de todos los tests es un conteo de palabras (`words` en
`chunk_test.go`, reusado por `chunk_edge_test.go`): mismo paquete, sin
dependencias. No hay tokenizer, no hay modelo, no hay red.

## Archivos

| Archivo | Tests | Qué cubre |
|---|---|---|
| `chunk_test.go` | 8 | El camino feliz del módulo: encabezado, límite, overlap, fusión, IDs. |
| `chunk_edge_test.go` | 25 | Bordes, defaults, unicode, IDs estables y los bugs de `bugs.md`. |
| `chunk_regresion_test.go` | 7 | El presupuesto, el overlap y el corte: B-11 a B-16. |

---

## `chunk_test.go` — lo que ya cubría

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestChunksCarryTitleAndHeading` | El chunk lleva el título y la miga de pan, y el `Heading` es la ruta de la sección | Documento de 2 secciones | Primer chunk arranca con el título; el último contiene "Redes" y `Heading == "Notas de Docker > Redes"` |
| `TestRespectsMaxTokens` | Ningún chunk pasa el tope | 60 oraciones, `MaxTokens = 40` | `Tokens <= 40` en todos |
| `TestOverlapRepeatsTheTail` | El overlap repite la cola del chunk anterior | 6 párrafos de 10 palabras, `Overlap = 10` | El chunk 2 arranca con el texto del párrafo 1 |
| `TestIDsAreDeterministic` | Dos corridas dan los mismos IDs y hashes | Mismo documento dos veces | `ID` y `Hash` idénticos chunk a chunk |
| `TestEmptySectionIsSkipped` | Una sección sin cuerpo no genera chunk | Cuerpo `"  "` | 0 chunks |
| `TestMergeShortJoinsSmallSections` | `MinTokens` fusiona secciones cortas | 2 secciones de 10 palabras, `MinTokens = 30` | 1 chunk con los dos cuerpos y **un solo** encabezado (B-12) |
| `TestMergeNeverExceedsMaxTokens` | La fusión respeta el tope | 6 secciones de 10 palabras, `MinTokens = 30`, `MaxTokens = 40` | `Tokens <= 40` en todos |
| `TestDuplicateSectionsGetDifferentIDs` | Dos secciones con el mismo cuerpo no comparten punto | Mismo cuerpo en 2 secciones | 2 chunks con `ID` distinto |

**Lo que le faltaba:** los defaults del `Splitter` (sin `Counter`, sin
`MaxTokens`, `Overlap` negativo), las ramas de `header` que no se ejecutaban,
`splitWords` (0% de cobertura), los caminos `nil` de `overlapTail`, el piso de 20
del presupuesto y el recorte `budget > MaxTokens`.

---

## `chunk_edge_test.go` — lo nuevo

### Documentos degenerados

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestSplitEmptyDocumentProducesNoChunks` | Documento sin secciones | `parse.Document{Rel: "vacio.md"}` | 0 chunks |
| `TestSplitDocumentWithOnlyHeadingsProducesNoChunks` | Headings sin cuerpo no se indexan (B-8) | 2 secciones sin `Lines` | 0 chunks |
| `TestSplitSingleCharacterDocument` | Un cuerpo de un solo carácter | `"a"` | 1 chunk, `Text == "X\n\na"`, `Tokens == 2` |
| `TestSplitSingleBlankDocumentProducesNoChunks` | Un cuerpo de un solo espacio se recorta | `" "` | 0 chunks |
| `TestHeaderIsEmptyWhenTitleAndPathAreEmpty` | Sin título y sin path no hay encabezado | Sección con `Path: ""` | El chunk arranca con `"\n\n"` y conserva el cuerpo |

### Headings anidados

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestSplitKeepsNestedHeadingBreadcrumb` | Un chunk por sección, con su miga de pan completa | 3 secciones de nivel 1, 2 y 3 | 3 chunks; `Heading` = `"A"`, `"A > B"`, `"A > B > C"`; cada uno con su cuerpo; el encabezado repetido `"A > A > B"` (B-4) |

### Párrafo más largo que el límite

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestSplitLongParagraphKeepsEveryWordInOrder` | Al partir por palabras no se pierde ni se reordena texto | 200 palabras sin terminador, `MaxTokens = 60` | ≥4 chunks; las 200 palabras están, en orden, sin repetir ni perder |
| `TestChunkNeverExceedsMaxTokensWithARealisticCounter` | Con un contador no aditivo el chunk no se pasa del tope (B-3b) | Contador = nº de runas, `MaxTokens = 60` | Ningún chunk pasa los 60 tokens |

### Unicode multibyte

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestSplitMultibyteUnicodeIsNotCorrupted` | Emoji y CJK no se rompen | `"😀 emoji y 中文 テスト"` | 1 chunk con el texto exacto, sin `�`, `Tokens == 6` |
| `TestCharacterization_CJKWithoutSpacesCountsAsOneToken` | 50 runas de CJK valen 1 token para el contador de palabras (B-2) | `"日本語のテキスト"` × 5, `MaxTokens = 20` | 1 chunk, `Tokens == 2`, cuerpo íntegro |

### IDs estables entre corridas

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestChunkIDsAreStableAcrossRuns` | Los UUID están fijados a mano y no cambian entre corridas | 2 párrafos idénticos, `MaxTokens = 5` | 2 corridas → los mismos UUID (`e7d4b9f6-…`, `f0393f0f-…`), mismo `Hash`, `ID` distintos |
| `TestChunkIDsChangeWithTheCutConfiguration` | Cambiar el corte cambia los IDs (B-7) | Mismo documento, `MaxTokens = 100` y `MaxTokens = 4` | El chunk ancho da 1 chunk, el angosto varios, y los `ID` del primero difieren |
| `TestChunkIDsDependOnTheNamespace` | El namespace es parte del seed | Mismo documento, `NameSpaceURL` y `NameSpaceDNS` | `ID` distintos |
| `TestDefaultCounterCountsWords` | Sin `Counter` se cuentan palabras | `Splitter` sin `Counter` | `Tokens == len(strings.Fields(Text))` |

Los UUID esperados del test de IDs se calcularon **a mano** con `uuid5`
(`uuid` de Python, `rel#sha256#repetición`) y no con el código del módulo: si
alguien cambia la fórmula del `ID`, el test falla.

### Defaults y rutas no ejecutadas

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestDefaultMaxTokensIs480` | `MaxTokens = 0` → 480 | 1000 palabras | ≥2 chunks, ninguno con más de 480 tokens |
| `TestNegativeOverlapBehavesLikeZero` | `Overlap < 0` se trata como 0 | `Overlap = -5`, 3 párrafos | 2 chunks y el segundo **no** repite texto |
| `TestMergeShortWithNothingToMerge` | `mergeShort` con lista vacía | Sección vacía, `MinTokens = 10` | 0 chunks |
| `TestOverlapIsDroppedWhenTheLastPieceDoesNotFit` | Si la última pieza no entra en el overlap, no hay overlap (B-10) | `Overlap = 2`, piezas de 10 palabras | El chunk 2 no repite el párrafo |
| `TestPackWithEmptyBodyProducesNoPieces` | `pack` con cuerpo vacío no arma piezas | `s.pack("A", "")` | 0 piezas |
| `TestPackClampsBudgetAboveMaxTokens` | La guarda `budget > MaxTokens` (B-5) | `Counter` que devuelve `-100` | 1 chunk, sin panic |

### Bugs caracterizados

Después de la segunda ola (2026-11-24) queda **uno** que sigue afirmando el
comportamiento actual, no el deseado: cuando alguien corrija el bug, el test
falla a propósito.

| Test | Bug | Qué afirma |
|---|---|---|
| `TestCharacterization_CJKWithoutSpacesCountsAsOneToken` | B-2 | 50 runas de CJK = 1 token |

### Tests que se invirtieron (2026-11-24)

Los tests de caracterización que afirmaban el bug viejo se **invirtieron** y
se renombraron (perdieron el prefijo `TestCharacterization_`): ahora afirman
el comportamiento correcto. **Ningún test se borró.**

| Test nuevo (invertido) | Bug | Qué afirma ahora |
|---|---|---|
| `TestAbbreviationsDoNotSplitTheSentence` | B-1 | `splitSentences("El Sr. Garcia dijo que si.")` → una sola frase |
| `TestLongHeaderNeverPushesTheChunkOverMaxTokens` | B-3a | Encabezado de 12 palabras y `MaxTokens = 25` → ningún chunk pasa los 25 |
| `TestMergedChunkHeadingIsTheCommonPath` | B-6 | El chunk fusionado dice `Heading == "A"` y su texto trae los dos cuerpos |
| `TestMergedChunkFitsTheBudgetWithASingleHeader` | B-12 | El chunk fusionado entra en `MaxTokens` y lleva **un** encabezado |
| `TestSeparatorsAreBudgeted` | B-13 | Con `MaxTokens = 60` y diez párrafos, ningún chunk pasa los 60 y no se pierde texto |
| `TestCutRunesKeepsGraphemeClustersIntact` | B-14 | El emoji con ZWJ aparece entero en algún chunk y ninguno queda con ZWJ suelto |
| `TestSmallMaxTokensStillDiscountsTheHeader` | B-15 | Con `MaxTokens: 10` y encabezado de 2 palabras, el chunk mide 10 |
| `TestBudgetClampIsUnreachableWithANormalCounter` | B-16 | Con `MaxTokens = 10` y un contador normal, el chunk mide 10 |

Y un test nuevo: `TestCutRunesKeepsTheFlagIntact` (B-14): un par de
indicadores regionales es una bandera y no se parte por la mitad.

---

## Cobertura por función

| Función | Antes | Primera ola | Segunda ola |
|---|---|---|---|
| `Split` | 77.8% | 100% | 100% |
| `mergeShort` | 92.9% | 100% | 100% |
| `finalize` | 100% | 100% | 100% |
| `header` | 80.0% | 100% | 100% |
| `pack` | 88.0% | 100% | 94.1% |
| `overlapTail` | 84.6% | 100% | 100% |
| `splitPieces` | 90.9% | 100% | 100% |
| `splitParagraphs` | 100% | 100% | 100% |
| `splitSentences` | 100% | 100% | 100% |
| `splitWords` | **0.0%** | 100% | 95.0% |
| `concat` (nueva) | — | — | 100% |
| `countChunk` (nueva) | — | — | 100% |
| `commonPath` | 92.9% | 100% | 88.9% |
| `isAbbreviation` (nueva) | — | — | 100% |
| `trailingWord` (nueva) | — | — | 100% |
| `cutRunes` | 84.6% | 100% | 92.3% |
| `graphemeClusters` (nueva) | — | — | 87.9% |

Lo que estaba en 0% (`splitWords`) era el único agujero grande: sin un párrafo
más largo que el límite, el corte por palabras nunca se ejecutaba.

---

## Tests de la revisión de regresión 2026-11-19

Archivo: **`chunk_regresion_test.go`**. Empezó con seis tests de
caracterización (`TestCharacterization_`) que afirmaban el comportamiento
actual de los bugs B-11 a B-16. Con la segunda ola (2026-11-24) todos se
invirtieron: ahora afirman el comportamiento correcto, y el archivo tiene 7
tests.

| Test | Qué afirma | Bug |
|---|---|---|
| `TestOverlapNeverPushesTheChunkOverMaxTokens` | Con `MaxTokens: 100, Overlap: 40`, ningún chunk pasa los 100 | B-11 |
| `TestOverlapNeverPushesTheChunkOverMaxTokensWithProdDefaults` | Con los defaults de producción (800/500/120), ningún chunk pasa los 800 | B-11 |
| `TestMergedChunkFitsTheBudgetWithASingleHeader` | El chunk fusionado entra en `MaxTokens` y lleva **un** encabezado | B-12 |
| `TestSeparatorsAreBudgeted` | Con `MaxTokens: 60` y diez párrafos, ningún chunk pasa los 60 | B-13 |
| `TestCutRunesKeepsGraphemeClustersIntact` | El emoji con ZWJ no se parte y no queda ZWJ suelto | B-14 |
| `TestSmallMaxTokensStillDiscountsTheHeader` | Con `MaxTokens: 10` y encabezado de 2 palabras, el chunk mide 10 | B-15 |
| `TestBudgetClampIsUnreachableWithANormalCounter` | Con `MaxTokens = 10` y un contador normal, el chunk mide 10 | B-16 |

Los siete pasan hoy (`go test ./internal/chunk/... -count=1` → `ok`).

**Lo que estos tests NO cubren:** el desborde real depende del `Counter` que
inyecte el indexador. Con el conteo de palabras de los tests, el separador
`\n\n` no cuesta nada (B-13 no se ve con ese contador: el test de B-13 usa uno
de runas) y el overlap sí. Con un tokenizer BPE real, B-13 y B-12 crecen. Los
tests usan contadores sintéticos (runas) para hacer el efecto visible y
determinista, no el tokenizer del modelo: eso es de `internal/embed`.

---

## Lo que NO está cubierto

- **Integración con `internal/parse`.** Los tests construyen `parse.Document` a
  mano. Nadie comprueba que un Markdown real (fences de código, frontmatter,
  `Path` con `>` anidados) produzca los chunks esperados. Requiere fixtures de
  Markdown real.
- **El camino del tokenizer real.** Todos los tests usan un conteo de palabras.
  Que `Counter` sea el tokenizer del modelo (`internal/embed.CountTokens`) y que
  el modelo trunque un pasaje largo no se prueba acá: es del `internal/embed`.
- **El consumo por `ingest`.** Que `ingest` reutilice por `ID` y borre lo que
  desapareció es de `internal/ingest`.
- **Propiedades.** No hay test de propiedad ( fuzzing ni tabla al azar): los casos
  de entrada son fijos y enumerados. Con `go test -fuzz` sobre `Split` se
  podrían encontrar otras formas de pasarse del tope.

## Reglas que siguen los tests

- Deterministas: sin red, sin modelo, sin reloj, sin `rand`.
- Sin `t.Parallel`: comparten el `Counter` y algunos asumen orden de lectura.
- Los helpers son locales al paquete (`words`, `doc`): no se exportan.
- Nada toca producción: los tests leen `chunk.go` y no lo modifican.


---

## `adversarial_test.go` (nuevo, `mod/test-documento`)

Ataque al corte con los bordes del encargo. Los tests con `BUG` en el
comentario afirman el comportamiento **defectuoso** de hoy.

| Test | Qué afirma |
|---|---|
| `TestMergedChunkAcrossUnrelatedSectionsCarriesOnlyTheFirstPath` | **B-17**: la fusión cruza el límite de la sección; el chunk lleva el texto de B con el `Heading` de A |
| `TestAMergedChunkFromThePreambleLosesThePathOfTheSection` | **B-18**: la fusión con el preámbulo deja el `Heading` del chunk vacío |
| `TestAHeadingWithTheBreadcrumbSeparatorIsAmbiguous` | **B-19**: dos headings que contienen `" > "` se confunden con dos niveles y el `Heading` del chunk es una sección inexistente |
| `TestAnOverlapBiggerThanTheBudgetDoesNotOverflowTheChunk` | un `overlap` de 1000 con `MaxTokens` 20 no desborda ningún chunk |
| `TestAHundredThousandTokenBlockIsCutWithoutLosingAWord` | un bloque de 100 k tokens sale en 1031 chunks, todos dentro del tope, sin perder una palabra |
| `TestAMergeThatWouldExceedMaxTokensDoesNotHappen` | una fusión cuyo resultado no entra en `MaxTokens` no se hace |

Cobertura del paquete: **95,9 %** (mismo piso que antes de la tanda).
