# `internal/chunk` — tests

Qué prueba cada test y qué quedó afuera.

```bash
cd /home/b3low-z3r0/Documents/Github/Argos/branches/chunk
go test ./internal/chunk/... -cover -count=1
go vet ./internal/chunk/... && gofmt -l internal/chunk/
```

| | |
|---|---|
| Cobertura antes | **82.4%** (8 tests, 63/81 statements) |
| Cobertura después | **100.0%** (31 tests, 81/81 statements) |
| Tests | 31, todos verdes, deterministas, sin red y sin modelo |
| `go vet` | limpio |
| `gofmt -l internal/chunk/` | sin salida |

El `Counter` de todos los tests es un conteo de palabras (`words` en
`chunk_test.go`, reusado por `chunk_edge_test.go`): mismo paquete, sin
dependencias. No hay tokenizer, no hay modelo, no hay red.

## Archivos

| Archivo | Tests | Qué cubre |
|---|---|---|
| `chunk_test.go` | 8 | El camino feliz del módulo: encabezado, límite, overlap, fusión, IDs. |
| `chunk_edge_test.go` | 23 | Bordes, defaults, unicode, IDs estables y los bugs de `bugs.md`. |

---

## `chunk_test.go` — lo que ya cubría

| Test | Qué prueba | Entrada | Salida esperada |
|---|---|---|---|
| `TestChunksCarryTitleAndHeading` | El chunk lleva el título y la miga de pan, y el `Heading` es la ruta de la sección | Documento de 2 secciones | Primer chunk arranca con el título; el último contiene "Redes" y `Heading == "Notas de Docker > Redes"` |
| `TestRespectsMaxTokens` | Ningún chunk pasa el tope | 60 oraciones, `MaxTokens = 40` | `Tokens <= 40` en todos |
| `TestOverlapRepeatsTheTail` | El overlap repite la cola del chunk anterior | 6 párrafos de 10 palabras, `Overlap = 10` | El chunk 2 arranca con el texto del párrafo 1 |
| `TestIDsAreDeterministic` | Dos corridas dan los mismos IDs y hashes | Mismo documento dos veces | `ID` y `Hash` idénticos chunk a chunk |
| `TestEmptySectionIsSkipped` | Una sección sin cuerpo no genera chunk | Cuerpo `"  "` | 0 chunks |
| `TestMergeShortJoinsSmallSections` | `MinTokens` fusiona secciones cortas | 2 secciones de 10 palabras, `MinTokens = 30` | 1 chunk con las dos secciones |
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
| `TestCharacterization_ChunkCanExceedMaxTokensWithARealisticCounter` | Con un contador no aditivo el chunk se pasa del tope (B-3b) | Contador = nº de runas, `MaxTokens = 60` | El primer chunk tiene **más** de 60 tokens (67) |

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

Estos **afirman el comportamiento actual**, no el deseado: cuando alguien
corrija el bug, el test falla a propósito.

| Test | Bug | Qué afirma |
|---|---|---|
| `TestCharacterization_AbbreviationsSplitTheSentence` | B-1 | `splitSentences("El Sr. Garcia dijo que si.")` → `["El Sr.", "Garcia dijo que si."]` |
| `TestCharacterization_CJKWithoutSpacesCountsAsOneToken` | B-2 | 50 runas de CJK = 1 token |
| `TestCharacterization_LongHeaderCanPushTheChunkOverMaxTokens` | B-3a | Encabezado de 12 palabras y `MaxTokens = 25` → chunk de 32 tokens |
| `TestCharacterization_ChunkCanExceedMaxTokensWithARealisticCounter` | B-3b | Contador por runas → chunk de 67 tokens con tope de 60 |
| `TestCharacterization_MergedChunkKeepsTheFirstHeading` | B-6 | El chunk fusionado dice `Heading == "A > S1"` y su texto contiene "A > S2" |

---

## Cobertura por función

| Función | Antes | Ahora |
|---|---|---|
| `Split` | 77.8% | 100% |
| `mergeShort` | 92.9% | 100% |
| `finalize` | 100% | 100% |
| `header` | 80.0% | 100% |
| `pack` | 88.0% | 100% |
| `overlapTail` | 84.6% | 100% |
| `splitPieces` | 90.9% | 100% |
| `splitParagraphs` | 100% | 100% |
| `splitSentences` | 100% | 100% |
| `splitWords` | **0.0%** | 100% |

Lo que estaba en 0% (`splitWords`) era el único agujero grande: sin un párrafo
más largo que el límite, el corte por palabras nunca se ejecutaba.

---

## Tests de la revisión de regresión 2026-11-19

Archivo nuevo: **`chunk_regresion_test.go`**. Seis tests, todos de
caracterización (`TestCharacterization_`): **afirman el comportamiento actual**
de los bugs B-11 a B-16 de `bugs.md`, así que van a fallar a propósito cuando
alguien los arregle. Ningún test existente se modificó.

| Test | Qué afirma | Bug |
|---|---|---|
| `TestCharacterization_OverlapPushesChunkOverMaxTokens` | Con `MaxTokens: 100, Overlap: 40`, el segundo chunk mide **121** tokens | B-11 |
| `TestCharacterization_OverlapPushesChunkOverMaxTokensWithProdDefaults` | Con los defaults de producción (800/500/120), el segundo chunk mide **821** tokens | B-11 |
| `TestCharacterization_MergedChunkExceedsMaxTokens` | El chunk fusionado mide **102** tokens con `MaxTokens: 100` y lleva **dos** encabezados | B-12 |
| `TestCharacterization_SeparatorsAreNotBudgeted` | Con `MaxTokens: 60` y diez párrafos, el primer chunk mide **67** tokens | B-13 |
| `TestCharacterization_CutRunesSplitsGraphemeCluster` | El corte deja un **ZWJ colgando** y el emoji original no aparece en ningún chunk | B-14 |
| `TestCharacterization_SmallMaxTokensIgnoresTheHeader` | Con `MaxTokens: 10` y encabezado de 2 palabras, el chunk mide **12** tokens | B-15 |
| `TestCharacterization_BudgetClampIsReachableWithANormalCounter` | Con `MaxTokens: 10` y un contador normal, el chunk mide **11** tokens: la rama `budget > MaxTokens` se ejecuta siempre | B-16 |

Los seis pasan hoy (`go test ./internal/chunk/... -count=1` → `ok`).

**Lo que estos tests NO cubren:** el desborde real depende del `Counter` que
inyecte el indexador. Con el conteo de palabras de los tests, el separador
`\n\n` no cuesta nada (B-13 no se ve) y el overlap sí (B-11 sí se ve). Con un
tokenizer BPE real, B-13 y B-12 crecen. Los tests usan contadores sintéticos
(runas) para hacer el efecto visible y determinista, no el tokenizer del
modelo: eso es de `internal/embed`.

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
