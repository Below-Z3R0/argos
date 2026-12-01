# `internal/chunk` — bugs y refactors

Bugs **verificados** con los tests de este módulo (`go test ./internal/chunk/... -cover -count=1`).
Cada entrada dice cómo reproducirla. Los que empiezan con `TestCharacterization_`
en `chunk_edge_test.go` son tests de caracterización: **afirman el comportamiento
actual**, no el deseado, así que fallan cuando alguien corrige el bug.

Nada de esto se arregló acá: `chunk.go` es código de producción y el encargo era
no tocarlo. Los bugs son de `chunk`, salvo donde se indica.

## Índice

| ID | Severidad | Qué | Estado |
|---|---|---|---|
| B-1 | media | La frase se parte en las abreviaturas | ✅ ARREGLADO |
| B-2 | media | El presupuesto de tokens se estima por palabras: el error es de un solo lado | 🟠 ACEPTADA |
| B-3 | alta | Un chunk puede superar el tope duro `MaxTokens` | ⚠️ parcial (documentado) |
| B-4 | baja | El título se duplica en el encabezado del chunk | 🟡 PROPUESTA |
| B-5 | baja | Rama muerta: el recorte `budget > MaxTokens` | 🟠 ACEPTADA |
| B-6 | media | El `Heading` del chunk fusionado queda desactualizado | ✅ ARREGLADO |
| B-7 | media | Cambiar la configuración de corte cambia todos los IDs | 🟡 PROPUESTA |
| B-8 | baja | Un heading sin cuerpo no genera chunk: su texto no se indexa | 🟠 ACEPTADA |
| B-9 | baja | El contador de repeticiones depende de la posición del duplicado | 🟡 PROPUESTA |
| B-10 | baja | El overlap es a nivel de pieza: o repite un párrafo entero o no repite nada | 🟡 PROPUESTA |
| **B-11** | **alta** | **El overlap se suma al presupuesto ya gastado: el chunk excede `MaxTokens`** | **✅ ARREGLADO** |
| **B-12** | **media** | **El chunk fusionado excede `MaxTokens` y lleva dos encabezados** | **✅ ARREGLADO** |
| **B-13** | **media** | **Los separadores `\n\n` entre piezas no están en el presupuesto** | **✅ ARREGLADO** |
| **B-14** | **media** | **`cutRunes` parte un cluster de grafemas: el emoji queda roto** | **✅ ARREGLADO** |
| **B-15** | **media** | **Con `MaxTokens < 20` el encabezado no se descuenta del presupuesto** | **✅ ARREGLADO** |
| **B-16** | **baja** | **La rama `budget > MaxTokens` no es rama muerta** | **🟠 ACEPTADA** |

## Resumen de la segunda ola (2026-11-24)

Las 13 entradas que quedaban abiertas en `internal/chunk`, con su estado
final, el commit que las cierra y el test que las cubre.

| ID | Estado | Commit | Test |
|---|---|---|---|
| B-1 | ✅ ARREGLADO | `d68bcb2` | `TestAbbreviationsDoNotSplitTheSentence` |
| B-2 | 🟠 ACEPTADA | `771e622` | `TestCharacterization_CJKWithoutSpacesCountsAsOneToken` |
| B-4 | 🟡 PROPUESTA | `e74b7e7` | `TestSplitKeepsNestedHeadingBreadcrumb` |
| B-5 | 🟠 ACEPTADA | `5d954f0` | `TestPackClampsBudgetAboveMaxTokens` |
| B-7 | 🟡 PROPUESTA | `61d6445` | `TestChunkIDsChangeWithTheCutConfiguration` |
| B-8 | 🟠 ACEPTADA | `02c0858` | `TestSplitDocumentWithOnlyHeadingsProducesNoChunks` |
| B-9 | 🟡 PROPUESTA | `6e90c15` | `TestChunkIDsAreStableAcrossRuns` |
| B-10 | 🟡 PROPUESTA | `bdc58dc` | `TestOverlapIsDroppedWhenTheLastPieceDoesNotFit` |
| B-12 | ✅ ARREGLADO | `ca96cc8` | `TestMergedChunkFitsTheBudgetWithASingleHeader` |
| B-13 | ✅ ARREGLADO | `4af3a73` | `TestSeparatorsAreBudgeted` |
| B-14 | ✅ ARREGLADO | `1240358` | `TestCutRunesKeepsGraphemeClustersIntact` |
| B-15 | ✅ ARREGLADO | `4daaace` | `TestSmallMaxTokensStillDiscountsTheHeader` |
| B-16 | 🟠 ACEPTADA | `1d90d94` | `TestBudgetClampIsUnreachableWithANormalCounter` |

**Lo que cambió en el texto de los chunks** (y por lo tanto en sus `ID`): el
chunk fusionado lleva **un** encabezado en vez de dos (B-12) y el presupuesto
cuenta los separadores `\n\n` (B-13). Los chunks que no se fusionan no
cambian de texto: sus `ID` son los mismos.

---

# Revisión 2026-11-19 — regresión con contexto cero

Pasada por el módulo sin saber qué se había arreglado. El historial
(`git log --oneline -- internal/chunk/`) muestra cuatro commits: el de la
funcionalidad (`37d7d26`), el de documentación (`447c298`), el de tests
(`0894a89`) y **`1c10505 fix(chunk): el empaquetado ya no supera MaxTokens`**.

Ese último commit es el que cambió `chunk.go` (51 líneas) y es el que se
revisó con más lupa: el mensaje afirma que "el empaquetado ya no supera
MaxTokens", y el `bugs.md` de arriba (B-3) ya marca ese punto como
"✅ arreglado". **No lo está.** El arreglo de `splitWords` (`chunk.go:242-275`)
cerró *una* de las cuatro vías por las que un chunk puede pasar el tope; las
otras tres siguen abiertas y ninguna estaba en `bugs.md`.

Los seis hallazgos de abajo están **verificados** con tests de caracterización
nuevos en `chunk_regresion_test.go`, que afirman el comportamiento **actual**
y fallarán a propósito cuando se corrija el bug. Ningún test existente se
tocó.

| ID | Sev | Vía por la que el chunk pasa `MaxTokens` |
|---|---|---|
| B-11 | alta | El overlap se reinyecta después de la comparación, sin volver a contrastarlo |
| B-12 | media | `mergeShort` compara la suma de dos conteos, pero concatena con un separador |
| B-13 | media | El presupuesto es la suma de las piezas; el texto real lleva los `\n\n` encima |
| B-15 | media | El piso de 20 del presupuesto borra el descuento del encabezado |

---

## B-11 — El overlap se suma al presupuesto ya gastado: el chunk excede `MaxTokens`

**Estado:** ✅ **ARREGLADO** (2026-11-23) · **Test (invertido):**
`TestOverlapNeverPushesTheChunkOverMaxTokens`,
`TestOverlapNeverPushesTheChunkOverMaxTokensWithProdDefaults` ·
**Arreglo:** el overlap reinyectado se recorta contra el espacio que queda en
el presupuesto del chunk que lo recibe (`room = budget - tokens(pieza)`), así
que nunca empuja el total por encima de `MaxTokens`. ·
**Severidad:** alta · **Archivo:** `chunk.go:152-164` (`pack`) ·
**Consecuencia de:** `1c10505` (arregló `splitWords` pero no esta vía) ·
**Reproducir (antes):** `TestCharacterization_OverlapPushesChunkOverMaxTokens`,
`TestCharacterization_OverlapPushesChunkOverMaxTokensWithProdDefaults`

`pack` arma los chunks de a una pieza. Cuando una pieza no entra, hace flush
y arranca el chunk siguiente con el **overlap**:

```go
for _, piece := range pieces {
    n := s.Counter(piece)
    if used > 0 && used+n > budget {
        flush()
        current = overlapTail(current, s.Overlap, s.Counter)   // <-- reinyecta
        used = 0
        for _, p := range current {
            used += s.Counter(p)                                 // <-- recalcula "used"
        }
    }
    current = append(current, piece)
    used += n
}
```

El `used` recalculado **sí** incluye el overlap. El problema es el orden: la
comparación `used+n > budget` de la **iteración siguiente** parte de un `used`
que ya trae el overlap encima, pero la pieza que **provocó** el flush se
agregó **después** del overlap y sin ninguna comparación nueva. En concreto,
en el ciclo que llena el chunk N+1:

1. se hace flush del chunk N;
2. se reinyecta el overlap (`used` = tokens del overlap);
3. se agrega la pieza que excedía el presupuesto, sin compararla contra el
   presupuesto que quedó después del overlap.

El resultado: el chunk N+1 mide `overlap + pieza`, y como el overlap se
elige **completo** (son "las últimas piezas que entran en el presupuesto de
overlap"), el chunk puede medir `Overlap + budget`, muy por encima de
`MaxTokens`.

**Verificado:**

```go
// MaxTokens = 100, Overlap = 40
// cuerpo: párrafo de 20 palabras + párrafo de 20 palabras + párrafo de 80
chunks[0].Tokens == 41
chunks[1].Tokens == 121   // <-- 21 tokens por encima de MaxTokens
```

Y con los **defaults de producción** (`internal/config/config.go:135`:
`MaxTokens: 800, MinTokens: 500, Overlap: 120`):

```go
// cuerpo: 60 palabras + 60 palabras + 700 palabras
chunks[0].Tokens == 121
chunks[1].Tokens == 821   // <-- 21 tokens por encima de MaxTokens
```

El desborde es de `Overlap + 1` tokens: el overlap entra entero y la pieza
que lo disparó entra sin restricción.

**Por qué importa:** es exactamente el bug que `1c10505` dijo cerrar, y
sigue abierto por otro camino. `internal/embed` trunca en silencio lo que
pasa el límite del modelo (`internal/embed/ort.go:506`: `ids = ids[:o.opts.MaxTokens]`),
así que la cola del chunk —justo la parte que el overlap repitió— se pierde en
el embedding sin que nada avise. `Chunk.Tokens` sí lo reporta (121 > 100),
pero nadie lo mira.

**Nota:** el texto repetido es inherente al overlap (B-10), pero acá el
problema no es la repetición sino que **la repetición no se descuenta del
presupuesto del chunk que la recibe**.

**Refactor sugerido:** después de reinyectar el overlap, la comparación
tiene que volver a hacerse contra el presupuesto *restante*, no contra el
presupuesto completo. Algo como: calcular `restante = budget - tokens(overlap)`
y descartar (o recortar) la overlap si no entra.

---

## B-12 — El chunk fusionado excede `MaxTokens` y lleva dos encabezados

**Estado:** ✅ **ARREGLADO** (2026-11-24) · **Test (invertido):**
`TestMergedChunkFitsTheBudgetWithASingleHeader` · **Arreglo:** el chunk se arma
sin encabezado (`rawChunk`: cuerpo + ruta) y el encabezado de contexto se
agrega **una sola vez**, al final. El texto fusionado lleva un único
encabezado —el del camino común, que es el mismo que el `Heading` del
metadato— y la comparación contra `MaxTokens` se hace contra el **conteo real
del texto concatenado**, no contra la suma de dos conteos separados. ·
**Qué se pierde:** los nombres de las secciones fusionadas (`S1`, `S2`) ya no
aparecen en el texto del chunk: quedan solo en el camino común del `Heading`.
Es el precio de no meter dos encabezados en el texto que se indexa. ·
**Severidad:** media · **Archivo:** `chunk.go:75-93` (`mergeShort`) ·
**Relacionado con:** B-6 (el `Heading` desactualizado) ·
**Reproducir (antes):** `TestCharacterization_MergedChunkExceedsMaxTokens`

`mergeShort` fusiona un chunk corto con el siguiente si el resultado "queda
dentro":

```go
if curTokens < s.MinTokens && curTokens+nextTokens <= s.MaxTokens {
    cur.Text += "\n\n" + next.Text
    curTokens += nextTokens
    continue
}
```

La comparación usa `curTokens + nextTokens`: **la suma de dos conteos
separados**. Pero el texto que se arma es `cur.Text + "\n\n" + next.Text`, y
ese texto tiene (a) un separador `\n\n` que no está en ninguno de los dos
conteos, y (b) **los dos encabezados**, porque cada `Chunk.Text` ya viene
con su prefijo (`chunk.go:64`: `prefix + "\n\n" + text`).

Con un contador no aditivo (runas, o un BPE real) la suma de los conteos no
es el conteo de la concatenación, y el chunk fusionado queda por encima del
tope.

**Verificado** (contador de runas, `MaxTokens = 100`, `MinTokens = 60`, dos
secciones de 47 caracteres):

```go
chunks[0].Tokens == 102      // > MaxTokens
strings.Count(chunks[0].Text, "A\n\n") == 2   // dos encabezados en el texto
```

El texto indexado queda así:

```
A > A > S1

<cuerpo de S1>

A > A > S2

<cuerpo de S2>
```

**Por qué importa:** el embedding de ese chunk mezcla dos migas de pan
diferentes en el medio del texto: el modelo lee el segundo encabezado como
si fuera parte del cuerpo. Y el chunk pasa el tope que `MinTokens`/`MaxTokens`
prometían. B-6 ya documenta que el `Heading` del chunk fusionado queda viejo;
esto agrega el otro lado del mismo defecto: el **texto** también queda mal.

**Refactor sugerido:** comparar contra el conteo real del texto concatenado
(`s.Counter(cur.Text + "\n\n" + next.Text)`) en vez de la suma de los dos, y
quitar el encabezado del chunk que se va a fusionar (o usar solo el primero).

---

## B-13 — Los separadores `\n\n` entre piezas no están en el presupuesto

**Estado:** ✅ **ARREGLADO** (2026-11-24) · **Test (invertido):**
`TestSeparatorsAreBudgeted` · **Arreglo:** el presupuesto se lleva la cuenta
como el costo del texto **unido**: cada separador `\n\n` entre piezas suma
(`sep = Counter("\n\n")`), tanto en el `used` del chunk como en el overlap que
se reinyecta. · **Severidad:** media · **Archivo:** `chunk.go:131` (presupuesto),
`chunk.go:149` (unión de piezas), `chunk.go:158-160` (`used` recalculado)

El presupuesto se calcula como `MaxTokens - Counter(prefix + "\n\n")`: se
descuenta el encabezado **y un** `\n\n`. Pero `pack` une las piezas con
`"\n\n"` (`chunk.go:149`: `strings.Join(current, "\n\n")`), y cada unión
agrega un separador más. El `used` que se lleva la cuenta es la **suma de
los conteos por pieza** (`chunk.go:158-160`), sin los separadores.

O sea: el presupuesto descuenta **un** `\n\n` y el chunk real lleva **N-1**
separadores, donde N es la cantidad de piezas.

**Verificado** (contador de runas, `MaxTokens = 60`, diez párrafos de cinco
palabras):

```go
chunks[0].Tokens == 67   // 7 por encima: 6 separadores de 2 runas
```

**Por qué importa:** el error es de un solo lado y sistemático: **siempre**
falta. Un documento con muchos párrafos cortos produce chunks con más
párrafos, y por lo tanto más separadores, y por lo tanto más desborde. Con
el conteo de palabras el separador no cuesta nada (las palabras no se parten
por el `\n`), pero con un tokenizador real el `\n\n` **sí** se tokeniza: son
1-2 tokens por unión. Con el default de 800 tokens y 20 párrafos por chunk,
son ~20-40 tokens de desborde silencioso.

**Refactor sugerido:** descontar el costo de los separadores del presupuesto,
o comparar `used` contra `budget` incluyendo lo que cuesta unirlos.

---

## B-14 — `cutRunes` parte un cluster de grafemas: el emoji queda roto

**Estado:** ✅ **ARREGLADO** (2026-11-24) · **Test (invertido):**
`TestCutRunesKeepsGraphemeClustersIntact` (y `TestCutRunesKeepsTheFlagIntact`
nuevo) · **Arreglo:** `cutRunes` corta por **clusters de grafemas**, no por
runas: `graphemeClusters` agrupa la base con sus marcas combinantes, el ZWJ con
su vecino, los modificadores de tono de piel y los indicadores regionales de a
dos. Sin dependencias: es una aproximación de UAX #29 que cubre lo que un
corte puede romper a la vista. · **Qué se pierde:** no es UAX #29 completo
(no agrupa los Indicadores de escritura, ni las secuencias keycap, ni el
`Indicador de Emoji` de texto); un cluster puede exceder el presupuesto cuando
el cluster entero ya no entra, porque partirlo sería peor. ·
**Severidad:** media · **Archivo:** `chunk.go:280-295` (`cutRunes`) ·
**Reproducir (antes):** `TestCharacterization_CutRunesSplitsGraphemeCluster`

`cutRunes` corta por **runas**, no por **grafemas**. Una runa es una unidad
de código; un grafema es lo que el usuario ve: un emoji con ZWJ (👨‍👩‍👧
son 5 runas y **un** emoji), una bandera (🇦🇷 son 2 runas y **una** bandera),
un emoji con modificador de tono de piel, un acento combinante.

Cuando el corte cae dentro del cluster, el texto indexado queda partido:

```go
// MaxTokens = 4, cuerpo = familia de emojis + "xxxx..."
chunks[0].Text == "\n\n👨\u200d👩\u200d"   // ZWJ colgando al final
chunks[1].Text == "\n\n👧xxx"              // empieza por el resto del emoji
```

Ninguno de los dos chunks contiene el emoji. El texto sigue siendo UTF-8
válido (no hay bytes rotos: `[]rune` no parte un code point), así que
`TestSplitMultibyteUnicodeIsNotCorrupted` sigue pasando — pero el **emoji
como lo ve el usuario ya no existe en ningún lado del índice**.

**Por qué importa:** el texto que se indexa no es el texto que estaba en el
documento. Un search por "👨‍👩‍👧" no encuentra nada, y el embedding
recibe basura. Es el mismo género de defecto que B-12 ("el emoji partido por
la mitad" es exactamente lo que produjo `1c10505` al agregar `cutRunes`).

**Refactor sugerido:** cortar por **grafemas**, no por runas. El estándar es
UAX #29; en Go hay paquetes que lo implementan, o se puede al menos evitar
cortar entre un ZWJ y su vecino, y entre dos indicadores regionales.

---

## B-15 — Con `MaxTokens < 20` el encabezado no se descuenta del presupuesto

**Estado:** ✅ **ARREGLADO** (2026-11-24) · **Test (invertido):**
`TestSmallMaxTokensStillDiscountsTheHeader` y
`TestLongHeaderNeverPushesTheChunkOverMaxTokens` (este último era
`TestCharacterization_LongHeaderCanPushTheChunkOverMaxTokens`, la vía (a) de
B-3) · **Arreglo:** el piso absoluto de 20 desapareció. El presupuesto es
`MaxTokens - Counter(encabezado)` con un piso de **1** token, y el recorte
(`budget > MaxTokens`) va **antes** del piso: el encabezado se descuenta
siempre, con cualquier `MaxTokens`. ·
**Qué se pierde:** si el heading path es más largo que `MaxTokens`, el
presupuesto del cuerpo queda en 1 token: el chunk sigue excediendo el tope
(la limitación de B-3 que queda abierta) y sale en más chunks, muy chicos.
Es preferible a lo de antes, que se comía el tope entero. ·
**Severidad:** media · **Archivo:** `chunk.go:131-139` (`pack`) ·
**Relacionado con:** B-3(a) (el piso de 20 ignora el descuento del
encabezado) y B-16 ·
**Reproducir (antes):** `TestCharacterization_SmallMaxTokensIgnoresTheHeader`

`pack` calcula el presupuesto y después lo recorta dos veces, **en el orden
equivocado**:

```go
budget := s.MaxTokens - s.Counter(prefix+"\n\n")   // descuenta el encabezado
if budget < 20 {
    budget = 20                                  // (1) piso: olvida el descuento
}
if budget > s.MaxTokens {
    budget = s.MaxTokens                          // (2) recorte: deja el tope
}
```

Con `MaxTokens >= 20`, (1) no se dispara y el presupuesto es correcto. Con
`MaxTokens < 20` se disparan **las dos**: (1) sube el presupuesto a 20
perdiendo el descuento del encabezado, y (2) lo baja a `MaxTokens` — con lo
que el resultado final es que **el presupuesto del cuerpo es `MaxTokens`
completo, sin descontar el encabezado**. El descuento del encabezado
queda completamente perdido.

**Verificado** (contador de palabras, `MaxTokens = 10`, encabezado de 2
palabras):

```go
chunks[0].Tokens == 12   // > MaxTokens = 10
```

Con encabezado de 3 palabras, los chunks miden 13 con `MaxTokens = 10`.

**Por qué importa:** `MaxTokens` se documenta como "tope duro por chunk", y
aca se lo pasa en 20-30%. `internal/config/config.go:247-253` valida
`min_tokens` y `overlap` contra `max_tokens` pero **no pone un piso a
`max_tokens`**, así que `max_tokens: 10` es una configuración legal. El
caso es raro en la práctica (los defaults son 800), pero el defecto es
estructural: el orden de las dos guardas hace que el descuento del
encabezado se pierda justo en el rango donde el presupuesto es chico.

**Refactor sugerido:** aplicar el recorte (`budget > MaxTokens`) **antes**
del piso, y hacer el piso relativo al espacio que queda después del
encabezado, no a 20 absoluto.

---

## B-16 — La rama `budget > MaxTokens` no es rama muerta

**Estado:** 🟠 **ACEPTADA** (2026-11-24) — **decidida, no arreglada.** El
camino con **contador normal** que llega a esta rama (el piso de 20 con
`MaxTokens < 20`) **desapareció** al arreglar B-15: con el encabezado siempre
descontado, el presupuesto del cuerpo nunca pasa el tope con un contador que
devuelva un número ≥ 0. La guarda queda alcanzable **solo** con un `Counter`
patológico (negativo), que ningún tokenizer real produce. ·
**Decisión:** se conserva la guarda. Son una línea y una comparación por chunk
y defienden contra un `Counter` inyectado que se comporte mal;
`TestPackClampsBudgetAboveMaxTokens` la sigue cubriendo con un contador de
−100. ·
**Test (invertido):** `TestBudgetClampIsUnreachableWithANormalCounter` (era
`TestCharacterization_BudgetClampIsReachableWithANormalCounter`). ·
**Qué se pierde:** una comparación por chunk. Nada más. ·
**Severidad:** baja · **Archivo:** `chunk.go:137-139` ·
**Corrige a:** B-5 (que la daba por muerta) ·
**Reproducir (antes):** `TestCharacterization_BudgetClampIsReachableWithANormalCounter`

B-5 afirma:

> `budget` sale de `MaxTokens - Counter(...)`. Con cualquier contador sensato
> (`Counter >= 0`) `budget <= MaxTokens` siempre, así que la rama no se
> alcanza. Solo un `Counter` que devuelva un número negativo la dispara.

Eso **no es cierto** tal como está escrito, y el motivo importa porque
justamente el orden de las guardas la hace alcanzable. La desigualdad
`budget <= MaxTokens` solo se cumple **si no se dispara el piso de 20**.
Cuando `MaxTokens < 20`, el piso deja `budget = 20 > MaxTokens` y el recorte
se ejecuta **siempre**, con un contador perfectamente normal.

```go
// MaxTokens = 10, contador de palabras normal
chunks[0].Tokens == 11   // el cuerpo se llevó los 10 tokens completos
```

**Por qué importa:** B-5 recomienda borrar la guarda como "defensiva que no
hace falta". Borrarla sin corregir antes el orden (B-15) cambia el
comportamiento: el presupuesto del cuerpo pasaría a ser 20 en vez de
`MaxTokens`, con un chunk 2× el tope. La guarda no es ruido: es lo que hoy
impide que el desborde sea peor. Si se arregla B-15, la guarda puede
desaparecer; si se arregla B-16 sin B-15, se empeora el bug.

**Nota:** el `bugs.md` original atribuía la guarda a un `Counter` negativo y
usaba un contador de `-100` para cubrirla (`TestPackClampsBudgetAboveMaxTokens`).
El test sigue siendo válido, pero **no es el único camino** a esa rama.

---

## B-1 — La frase se parte en las abreviaturas

**Estado:** ✅ **ARREGLADO** (2026-11-24) · **Test (invertido):**
`TestAbbreviationsDoNotSplitTheSentence` · **Arreglo:** `splitSentences` ya no
corta después de una abreviatura conocida (`Sr.`, `Dr.`, `etc.`, `p.ej.`, …):
la lista está en `abbreviations` y, para las abreviaturas con punto interno,
una letra suelta seguida de palabra en minúscula tampoco corta. ·
**Qué se pierde:** la lista es cerrada: una abreviatura que no esté en ella
se parte igual, y una frase que *termine* en abreviatura (`etc.`) queda junta
con lo que venga después. ·
**Severidad:** media · **Archivo:** `chunk.go:222-240` (regla en `chunk.go:231`)

`splitSentences` corta en **cualquier** `.`, `!` o `?` seguido de un espacio o
salto de línea. No mira qué viene antes. Una abreviatura corriente parte la frase
por la mitad:

```go
splitSentences("El Sr. Garcia dijo que si.")
// → ["El Sr.", "Garcia dijo que si."]
```

**Reproducir:** `TestCharacterization_AbbreviationsSplitTheSentence`.

**Por qué importa:** la frontera del chunk cae en medio de la frase. La segunda
mitad ("Garcia dijo que si.") no dice quién habla: chunk y embedding pierden el
sujeto. Con `Overlap = 0` las dos mitades son chunks sin relación, y con overlap
el overlap es de piezas completas, así que no rescata la frase partida.

**Agravante (mismo sitio):** las piezas se unen con `"\n\n"` (`chunk.go:149`), así
que una oración partida se presenta en el texto indexado como **salto de
párrafo**. El modelo ve un párrafo que en el original no existe. El texto no
pierde caracteres (verificado: las 200 palabras del test de párrafo largo se
conservan en orden), pero la estructura del documento queda deformada.

**Refactor sugerido:** no partir por abreviaturas exige un lista de terminadores
seguidos de letra minúscula ("Sr.", "p.ej.", "etc.") o un corte por oración más
conservador. Con el corte actual, el costo es que el embedding de la segunda
mitad es peor, no que se pierda texto.

## B-2 — El presupuesto de tokens se estima por palabras

**Estado:** 🟠 **ACEPTADA** (2026-11-24) — **decidida, no arreglada acá.**
`chunk` no tokeniza: cuenta lo que le pasa `Counter`. El error es de un solo
lado (el contador de palabras nunca sobreestima) y el culpable del camino
silencioso es `cmd/argosctl/main.go:1451-1456`, que cae a palabras **sin
avisar** cuando el tokenizer falla. Arreglarlo en este módulo es imposible
(no tiene tokenizer) y tocar `argosctl` está fuera del alcance del encargo.
**Decisión:** se acepta el comportamiento y queda escrito: (1) el fallback de
palabras debe **avisar** en `argosctl` (es bug de `argosctl`, no de `chunk`);
(2) mientras `Counter` no sea un tokenizer real, `Chunk.Tokens` es una **cota
inferior** del consumo del modelo, no el consumo.
**Qué se pierde:** con CJK (texto sin espacios) el presupuesto es una cota
muy baja: 50 runas de CJK cuentan como 1 token. El riesgo es que el embedding
trunque en silencio, no que el chunk pase el tope.

**Severidad:** media · **Archivo:** `chunk.go:47` (fallback), `chunk.go:131`
(presupuesto) · **Consumidor:** `cmd/argosctl/main.go:1451-1456`,
`internal/embed/ort.go:313-321`

El módulo no tokeniza: cuenta lo que le pasa `Counter`. Cuando nadie inyecta un
tokenizer, `Counter` es `len(strings.Fields(t))` (`chunk.go:47`). Y el fallback de
`argosctl` hace exactamente eso: `embed.CountTokens` devuelve `0` si el tokenizer
falla (`ort.go:316-319`) y ahí `argosctl` cae a palabras **sin avisar**.

**Verificado, caso extremo:** 50 runas de CJK sin espacios son **1** token para el
contador de palabras, así que el cuerpo entero entra en un solo chunk con
`MaxTokens = 20`.

```go
// TestCharacterization_CJKWithoutSpacesCountsAsOneToken
body := strings.Repeat("日本語のテキスト", 5) // 50 runas, 1 "token"
chunks[0].Tokens == 2 // "U" + el cuerpo
```

**Reproducir:** `TestCharacterization_CJKWithoutSpacesCountsAsOneToken`.

**Por qué importa:** el error es **de un solo lado**: el contador de palabras
nunca sobreestima. `Chunk.Tokens` es una cota inferior del consumo real del
modelo, y el presupuesto `budget = MaxTokens - Counter(prefix)` es
correspondientemente holgado. Con el tokenizer real (`argosctl` lo inyecta si
`CountTokens` responde) el número es exacto; el problema es el camino de
fallback, que es silencioso y se activa cada vez que el tokenizer falla.

El factor "~1.3× para español" que dice el `README.md` es una **estimación**, no
una medición de este módulo: acá no hay tokenizer disponible y no se midió. Lo
que sí está verificado es la dirección del error y el caso CJK.

**Refactor sugerido:** `Split` no puede arreglarlo sola (no tokeniza), pero
`argosctl` debería **avisar** cuando cae al fallback, y `chunk` debería marcar
los chunks cuyo `Tokens` no viene de un tokenizer real.

## B-3 — Un chunk puede superar el tope duro `MaxTokens`

**Estado:** ⚠️ **parcialmente arreglado** — `splitWords` chequeaba el presupuesto
**después** de agregar la palabra (`>=`), así que cada pieza salía con una
palabra de más; y un token suelto más largo que el presupuesto (una URL, un
base64) pasaba entero. Ahora el chequeo va antes de agregar y el token
desmedido se corta por clusters de grafemas (`cutRunes`). Tests: `TestChunkNeverExceedsMaxTokensWithARealisticCounter` y `TestSingleHugeTokenIsCutToFit`.

**Decisión del usuario (2026-11-26): se acepta y se cierra.** El contrato del paquete es el corte por palabras; un tokenizer real acoplaría `chunk` al modelo y la ganancia medida es marginal para el cambio de modelo.

✅ **Las cuatro vías de la revisión 2026-11-19 están cerradas** (2026-11-24):
**B-11** (el overlap se reinyectaba sin volver a contrastarlo — 821 tokens con
los defaults de producción), **B-12** (el chunk fusionado excedía el tope y
llevaba dos encabezados), **B-13** (los separadores `\n\n` no estaban en el
presupuesto) y **B-15** (con `MaxTokens < 20` el encabezado no se
descontaba). Ver el resumen de la segunda ola, arriba.

⚠️ **Limitación que queda:** si el *heading path* (el prefijo) solo ya supera
`MaxTokens`, el chunk lo supera igual: el presupuesto se calcula como
`MaxTokens - prefijo` y su piso es de **1** token. Cerrarlo exigiría truncar
el contexto del heading, que es peor que el desborde. Documentado, no
arreglado.
**Severidad:** alta · **Archivo:** `chunk.go:131-139` (piso del presupuesto),
`chunk.go:154` (chequeo), `chunk.go:247` (corte por palabras)

`MaxTokens` se documenta como "tope duro por chunk". No lo es. Hay dos caminos:

### (a) El piso de 20 ignora los tokens del encabezado

`budget = MaxTokens - Counter(prefix+"\n\n")` (`chunk.go:131`) descuenta el
encabezado del presupuesto, pero después el piso `if budget < 20 { budget = 20 }`
(`chunk.go:134`) **olvida ese descuento**: con un encabezado de 12 palabras y
`MaxTokens = 25`, `budget` vale 13, se lo sube a 20 y el chunk queda con 12 + 20
= 32 tokens.

```go
// TestCharacterization_LongHeaderCanPushTheChunkOverMaxTokens
chunks[0].Tokens == 32   // MaxTokens = 25
```

### (b) La primera pieza nunca se contrasta contra el presupuesto

En `pack`, el corte por desborde es `if used > 0 && used+n > budget`
(`chunk.go:154`): la condición `used > 0` exime a la **primera** pieza de la
comparación. Si esa pieza ya excede el presupuesto, se la acepta igual. Y la
pieza puede excederlo: `splitWords` acumula palabras y corta **después** de
agregar la que cruza el umbral (`chunk.go:247`: `if count(join(words)) >= budget`),
así que con un contador que no es aditivo (un tokenizer BPE real, o un conteo
de runas) la pieza se pasa.

```go
// TestCharacterization_ChunkCanExceedMaxTokensWithARealisticCounter
// Counter = número de runas, MaxTokens = 60
chunks[0].Tokens == 67   // > 60
```

**Reproducir:** los dos tests de arriba.

**Por qué importa:** el modelo recibe un pasaje más largo de lo que el
configurador pidió. Dependiendo del embedder eso es truncar en silencio o
rechazar el pasaje (`internal/embed` rechaza los que tokenizan a vacío). El
error es invisible porque `Chunk.Tokens` miente: dice 67, y el tope era 60.

## B-4 — El título se duplica en el encabezado del chunk

**Estado:** 🟡 **PROPUESTA** (2026-11-24) — **no se implementa.** El arreglo
es de una línea en `header()`: si la ruta de sección ya empieza con el
título, quitar el prefijo (`"A > A > B"` → `"A > B"`).
**Por qué no se implementa:** el encabezado va **dentro** del texto indexado,
así que cambiarlo cambia el sha256 del chunk y con él su `ID`: **todos** los
IDs del vault cambian y hay que re-embeber y recrear todos los puntos. Es un
cambio de contrato del texto indexado, no un bug local: lo decide quien
manda sobre el índice (mismo argumento que B-7 y B-9).
**Qué se gana:** cada chunk deja de gastar presupuesto en el título repetido
y el embedding deja de ver el mismo contexto dos veces.
**Qué se pierde:** con el arreglo, el encabezado del texto ya no dice en qué
sección está el pasaje (solo el padre) — el `heading` del payload lo sigue
diciendo — y hay que reindexar el vault entero.

**Severidad:** baja · **Archivo:** `chunk.go:116-127` · **Origen del path:**
`internal/parse/markdown.go:121-125`

`header(title, path)` arma `title + " > " + path` cuando el path no es igual al
título. Pero el path de sección **ya empieza con el título**: `parse` construye
la miga de pan a partir de los headings, y el primer heading es el H1 que
`parse` usa como título cuando no hay frontmatter (`markdown.go:72-74`).

```go
// TestSplitKeepsNestedHeadingBreadcrumb
chunks[1].Text  // "A > A > B\n\n..."
```

**Reproducir:** `TestSplitKeepsNestedHeadingBreadcrumb`.

**Por qué importa:** cada chunk de cada sección que no sea la primera lleva el
título dos veces. Gasta presupuesto (y el presupuesto es el que decide cuántas
palabras entran), y mete el mismo contexto dos veces en el texto que se embebe.
No rompe nada, pero infla el payload y sesga un poco el embedding.

**Refactor sugerido:** `header` debería quitar el prefijo del título cuando el
path ya lo empieza, o `parse` debería entregar el path sin el H1.

## B-5 — Rama muerta: el recorte `budget > MaxTokens`

**Estado:** 🟠 **ACEPTADA** (2026-11-24) — **decidida, no borrada.** B-5 daba
la guarda por rama muerta («con cualquier contador sensato `budget <=
MaxTokens` siempre»). Con el orden de guardas que había, eso era falso (lo
corrigió B-16) y al arreglar B-15 el camino con **contador normal**
desapareció: hoy la guarda solo se alcanza con un `Counter` que devuelva un
número negativo.
**Decisión:** se conserva la guarda y su test
(`TestPackClampsBudgetAboveMaxTokens`, con un contador de −100): es una línea
de defensa contra un `Counter` inyectado que se comporte mal, y borrarla no
cambia ningún resultado observable.
**Qué se pierde:** una comparación por chunk (lo mismo que dice B-16) y nada
más.

**Severidad:** baja · **Archivo:** `chunk.go:137-139`

```go
if budget > s.MaxTokens {
    budget = s.MaxTokens
}
```

`budget` sale de `MaxTokens - Counter(...)`. Con cualquier contador sensato
(`Counter >= 0`) `budget <= MaxTokens` siempre, así que la rama no se alcanza.
Solo un `Counter` que devuelva un número negativo la dispara.

**Reproducir:** `TestPackClampsBudgetAboveMaxTokens` (usa un contador que
devuelve `-100` a propósito).

**Por qué importa:** es una guarda defensiva que no hace falta y que el
cobertura obliga a cubrir con un contador absurdo. Si `Counter` fuera a
reemplazarse por algo externo, la guarda no protege de nada: `Counter` no puede
dar negativo en un tokenizer real.

## B-6 — El `Heading` del chunk fusionado queda desactualizado

**Estado:** ✅ **ARREGLADO** (2026-11-23) · **Test (invertido):**
`TestMergedChunkHeadingIsTheCommonPath` · **Arreglo:** al fusionar, el `Heading`
del chunk pasa a ser el camino comun de las dos secciones (`commonPath`); si no
hay camino comun se conserva el primero. ·
**Severidad:** media · **Archivo:** `chunk.go:75-93` (conCATenación en
`chunk.go:85`) · **Consumidor:** `internal/ingest/ingest.go:242-254` (payload)

`mergeShort` une el texto del chunk siguiente al actual (`cur.Text += "\n\n" +
next.Text`) pero **nunca actualiza `cur.Heading`**: el chunk fusionado queda
con el `Heading` de la primera sección y con el texto de la segunda.

```go
// TestCharacterization_MergedChunkKeepsTheFirstHeading
chunks[0].Heading == "A > S1"   // pero el texto contiene "A > S2"
```

**Reproducir:** `TestCharacterization_MergedChunkKeepsTheFirstHeading`.

**Por qué importa:** el payload de Qdrant manda `heading` (`ingest.go`), así que
filtrar por heading deja afuera el contenido de la segunda sección. Además el
chunk **cruza una frontera de sección**, que es justo lo que el `README.md`
promete que no pasa ("dos secciones nunca quedan en el mismo chunk"). La promesa
es del `Split` sin `MinTokens`; con `MinTokens > 0` ya no se cumple.

**Refactor sugerido:** al fusionar, `Heading` debería ser la ruta común o la
del último, y el texto debería llevar solo un encabezado.

## B-7 — Cambiar la configuración de corte cambia todos los IDs

**Estado:** 🟡 **PROPUESTA** (2026-11-24) — **no se implementa.** Es
consecuencia del diseño: el `ID` es identidad de **contenido** (uuid5 sobre
`rel#hash#occurrence`) y el contenido depende de cómo se corta. `MaxTokens`,
`MinTokens`, `Overlap` y el `Counter` no entran en la fórmula, pero cambian el
texto, y con él el hash y el `ID`.
**Opción (la que se propone):** dejar el `ID` como está y tratar la
configuración de corte como **parte del contrato de identidad**: cambiarla
obliga a reindexar el vault entero, y eso tiene que estar escrito en el
`README` y en la configuración, no escondido en un bug. La alternativa
(semilla que mezcle la configuración) cambia el **formato** del `ID` y rompe
el reuso por `ID` del manifiesto (`manifest.ChunkRef{ID, Hash}`): el manifiesto
queda desactualizado y `ingest` no puede saber qué reusar.
**Qué se pierde:** la libertad de tocar la configuración de corte sin
reindexar. Es un precio conocido y aceptado: `ingest` reusa por `ID`, así que el
`ID` tiene que seguir siendo identidad de contenido.

**Severidad:** media · **Archivo:** `chunk.go:100-113` (el seed),
`chunk.go:130-167` (el corte)

El `ID` sale del **texto** del chunk, y el texto sale de cómo se corta. Aunque
`MaxTokens`, `MinTokens`, `Overlap` y `Counter` no entren en la fórmula del
seed, cambian el texto, y con él el hash y el `ID`.

```go
// TestChunkIDsChangeWithTheCutConfiguration
wide[0].ID != narrow[0].ID   // mismo documento, distinto corte
```

**Reproducir:** `TestChunkIDsChangeWithTheCutConfiguration`.

**Por qué importa:** es consecuencia del diseño (identidad de contenido, no de
vector), pero conviene dejarlo escrito: `MaxTokens` y `Overlap` no son perillas
de rendimiento, son **parte del contrato de identidad**. Subirlos obliga a
`ingest` a re-embeber todo el vault y a borrar/recrear los puntos, porque
`ingest` reutiliza por `ID` (`ingest.go:215`).

## B-8 — Un heading sin cuerpo no genera chunk: su texto no se indexa

**Estado:** 🟠 **ACEPTADA** (2026-11-24) — **decidida, no arreglada.** Una
sección sin cuerpo se salta, así que su título no llega al índice.
**Decisión:** se acepta: un chunk sin texto no es indexable, y emitirlo
llenaría el índice de chunks de una sola línea (ruido para el embedding).
**Qué se pierde:** el título de una sección vacía no se puede buscar. Un
documento que es solo un índice (muchas secciones vacías) no produce ningún
chunk: es el caso peor y es real (un índice de notas en el vault).
**Opción, si algún día importa:** que `parse` entregue el heading como
contenido de la sección (`internal/parse/markdown.go`), no que `chunk` lo
invente: el título es texto del documento, no contexto.

**Severidad:** baja · **Archivo:** `chunk.go:59-62`

Una sección sin cuerpo se salta (`body == "" → continue`). Como el texto del
heading vive **fuera** del cuerpo (`parse` excluye la línea del heading), el
título de esa sección no llega al índice.

```go
// TestSplitDocumentWithOnlyHeadingsProducesNoChunks
len(chunks) == 0
```

**Reproducir:** `TestSplitDocumentWithOnlyHeadingsProducesNoChunks`.

**Por qué importa:** un documento que es solo un índice (muchas secciones vacías)
no produce ningún chunk. También el último heading de un documento, si no tiene
contenido, desaparece. Es una decisión defendible (un chunk sin texto no es
indexable), pero significa que el **título de la sección no está indexado**,
solo su contenido.

## B-9 — El contador de repeticiones depende de la posición del duplicado

**Estado:** 🟡 **PROPUESTA** (2026-11-24) — **no se implementa.** El
`occurrence` es ordinal: cuenta cuántas veces apareció el texto antes. Insertar
un duplicado antes desplaza los números de los siguientes y cambia sus `ID`
aunque su texto no haya cambiado.
**Opción (la que se propone):** cambiar la semilla a algo que no dependa del
orden — `rel#hash` solo, dejando que el manifiesto resuelva el duplicado con
el `Hash` que ya guarda, o `rel#hash#seccion` en vez de `#occurrence` — y
migrar el manifiesto y los puntos del vault.
**Por qué no se implementa:** las dos opciones cambian el **formato** del
`ID`, que es un contrato con el manifiesto (`manifest.ChunkRef{ID, Hash}`) y
con `ingest`, que reusa por `ID` (`ingest.go:215`). Cambiarlo no es un
arreglo local: es una migración.
**Qué se pierde:** hasta que se decida, una edición innocuousa en una parte
del documento puede cambiar los `ID` de otra.

**Severidad:** baja · **Archivo:** `chunk.go:101-111`

El `occurrence` (`chunk.go:107-108`) cuenta cuántas veces apareció ese texto
**antes**, en el orden del documento. El seed es `rel#hash#occurrence`
(`chunk.go:109`).

**Por qué importa:** dos chunks con texto idéntico se separan por su número de
repetición. Si se inserta un duplicado **antes** de ellos, los números se
corren y **los IDs de los siguientes cambian** aunque su texto no haya cambiado.
Con un documento que tenga secciones repetidas (plantillas, notas copiadas),
una edición innocuousa en una parte del documento puede cambiar IDs en otra.
Verificado por el test de IDs dorados: los dos chunks con el mismo texto reciben
`occurrence` 0 y 1.

## B-10 — El overlap es a nivel de pieza: o repite un párrafo entero o no repite nada

**Estado:** 🟡 **PROPUESTA** (2026-11-24) — **no se implementa.** `overlapTail`
mete las últimas piezas **completas** que entran en el presupuesto de overlap:
con `Overlap = 10` y párrafos de 10 palabras repite el párrafo entero; con
párrafos de 50 no repite nada. El overlap no es una cantidad de texto
predecible.
**Opción (la que se propone):** cortar el overlap a nivel de palabra (el
corte por palabra ya existe, `splitWords`) para que la cantidad de texto
repetido sea exactamente `Overlap`, en vez de «una pieza o nada».
**Por qué no se implementa:** cambia el texto de los chunks (y con él todos
los `ID` del vault) y toca el mecanismo que B-11 acaba de dejar con el
presupuesto bajo control: un overlap parcial tiene que entrar en el
presupuesto del chunk que lo recibe, y eso es código nuevo en el camino
crítico del corte.
**Qué se pierde:** hasta que se decida, el overlap no garantiza nada: es el
bug de fondo detrás de B-1 (la frase de la frontera se puede perder).

**Severidad:** baja · **Archivo:** `chunk.go:170-188`

`overlapTail` mete las últimas piezas **completas** que entran en el presupuesto
de overlap. Si la última pieza sola ya excede ese presupuesto, no hay overlap
(`chunk.go:185`).

```go
// TestOverlapIsDroppedWhenTheLastPieceDoesNotFit
// Overlap = 2 tokens, piezas de 10 palabras → chunks[1] no repite nada
```

**Reproducir:** `TestOverlapIsDroppedWhenTheLastPieceDoesNotFit`.

**Por qué importa:** el overlap no es una cantidad de texto predictable: con
`Overlap = 10` tokens y párrafos de 10 palabras repite el párrafo entero; con
párrafos de 50 palabras no repite nada. Es el mecanismo que debería evitar
perder la frase de la frontera, y no garantiza nada. Es el bug de fondo detrás
de B-1.

---

## Resumen: qué depende exactamente del `ID`

Verificado con los tests de este módulo (`TestChunkIDsAreStableAcrossRuns`,
`TestChunkIDsChangeWithTheCutConfiguration`, `TestChunkIDsDependOnTheNamespace`):

| Entrada | ¿Cambia el `ID`? | Por qué |
|---|---|---|
| `s.Namespace` | **Sí, todos** | Es la mitad izquierda del UUID v5 (`chunk.go:110`). |
| `rel` (ruta del documento) | **Sí, todos** | Entra en el seed (`chunk.go:109`). |
| El texto del chunk | **Sí, ese chunk** | Entra por el sha256 (`chunk.go:103`). |
| La posición del duplicado | **Sí, los que le siguen** | El contador de repetición es ordinal (`chunk.go:107`). |
| `MaxTokens` / `MinTokens` / `Overlap` | **Sí, de forma indirecta** | Cambian el texto → cambia el hash (B-7). |
| El `Counter` (tokenizer) | **Sí, de forma indirecta** | Idem: cambia dónde se corta. |
| El modelo de embedding | **No** | El `ID` no ve vectores ni modelos: es identidad de contenido. |
| La dimensión del vector | **No** | Idem. |
| `Chunk.Index` | **No** | Se asigna después del `ID` (`chunk.go:105`). |
| La marca de tiempo / el tamaño del archivo | **No** | No entran en el seed. |

El `ID` es **estable entre corridas** (mismo texto, misma configuración, mismo
namespace → mismo `ID`; los UUID esperados están fijados a mano en el test y
salen del `uuid5` estándar) y **no** es estable frente a un cambio de
configuración de corte.

---

## Lo que NO se verificó

- La relación exacta tokens/palabras en español o inglés: no hay tokenizer en
  este módulo y no se midió. El "~1.3×" del `README.md` es una estimación.
- Cómo trunca el modelo un pasaje que excede su límite: es del `internal/embed`,
  no de acá.
- El reuso por `ID` en `ingest` y el índice mixto ante cambio de modelo: es bug
  de `ingest` (documentado en `internal/ingest/bugs.md`), no de `chunk`.


---

## Tanda adversarial `mod/test-documento` (2026-11-26)

Se atacó el corte con los bordes que el encargo pedía: texto más corto que
`min_tokens`, heading vacío, `overlap` mayor que `max_tokens`, documento sin
headings y un bloque de 100 k tokens. Los tests viven en
`adversarial_test.go` y **afirman el comportamiento actual**: cuando se
arregle, hay que invertir el test.

| ID | `archivo:línea` | Sev. | Qué se rompe |
|---|---|---|---|
| B-17 | `chunk.go:89-109` | **media** | la fusión cruza el límite de la sección: el chunk lleva el texto de B con el `Heading` de A |
| B-18 | `chunk.go:114-121` | **media** | la fusión con el preámbulo deja el `Heading` del chunk VACÍO: el payload queda sin `heading` |
| B-19 | `chunk.go:157-171` | **media** | la miga usa `" > "` y un heading que lo contiene genera un `Heading` que no es ninguna sección |

### B-17 · `chunk.go:89-109` · la fusión cruza el límite de la sección · **media**

**Dónde:** `internal/chunk/chunk.go:89-109`, `mergeShort`.

**Qué se rompe:** `mergeShort` trabaja sobre la lista de chunkscrudos, sin
saber de qué sección vino cada uno. Cuando el chunk de la sección A queda
por debajo de `MinTokens`, se fusiona con el **primer** chunk de la sección
B, aunque no tengan ninguna relación. El chunk fusionado hereda el `path` de
A.

**Cómo se reproduce:** `TestMergedChunkAcrossUnrelatedSectionsCarriesOnlyTheFirstPath`
— dos secciones de nivel 1 (`A` y `B`) con tres y dos palabras, `MinTokens`
100: sale **un** chunk cuyo `Heading` es `"A"` y cuyo texto incluye
`"cuatro cinco"`, que es de B.

**Impacto:** el campo `heading` del payload de Qdrant dice `"A"` para un
texto que es de B. Un filtro por heading (el payload los tiene para
filtrar) deja de encontrar el contenido de B, y el modelo recibe dos
secciones metidas en un vector.

**Nota:** es la contrapartida de B-6, que arregló el `Heading` del chunk
fusionado para que fuera "el camino común de las secciones". Cuando las
secciones no tienen camino común (son hermanas de nivel 1), el "camino
común" es el de A y el resultado miente.

### B-18 · `chunk.go:114-121` · la fusión con el preámbulo deja el `Heading` vacío · **media**

**Dónde:** `internal/chunk/chunk.go:114-121`, `concat` y `commonPath`.

**Qué se rompe:** el preámbulo (nivel 0) tiene `Path` vacío. Si el chunk
del preámbulo se fusiona con el de la primera sección, `commonPath("", "B")`
devuelve `""` y el `path` del chunk fusionado queda vacío.

**Cómo se reproduce:** `TestAMergedChunkFromThePreambleLosesThePathOfTheSection`
— el chunk sale con `Heading` `""` y su texto incluye el cuerpo de `"B"`.

**Impacto:** el payload del chunk no tiene `heading`. Un filtro por heading
no lo encuentra nunca, y el texto de la sección `"B"` ya no dice de dónde
salió: el chunk dice que es del documento entero.

### B-19 · `chunk.go:157-171` · la miga `" > "` es ambigua con el texto del heading · **media**

**Dónde:** `internal/chunk/chunk.go:157-171`, `commonPath`, y
`internal/parse/markdown.go:161-171`, `start()`.

**Qué se rompe:** la miga de una sección es `path := stack[last].Path + " > " + heading`.
Si el autor puso un `" > "` **dentro** del texto de un heading, la miga y
el texto se confunden: `"A > B"` como heading de nivel 1 produce la misma
miga que un `"A"` de nivel 1 con un `"B"` de nivel 2 adentro.

**Cómo se reproduce:** `TestAHeadingWithTheBreadcrumbSeparatorIsAmbiguous`
— dos secciones de nivel 1 con los headings `"A > B"` y `"A > C"` se
fusionan y el `Heading` del chunk sale `"A"`: **una sección que no existe
en el documento**. El texto del chunk arranca con `"Doc > A"`.

**Impacto:** el encabezado del chunk nombra una sección inexistente, así que
el `heading` del payload no corresponde a nada del documento. Y al
fusionarse, el contenido de `"A > B"` y el de `"A > C"` quedan en un vector
con un encabezado que no describe a ninguno de los dos.

### Lo que NO se rompió

- **`overlap` mayor que `max_tokens`** (`TestAnOverlapBiggerThanTheBudgetDoesNotOverflowTheChunk`):
  el overlap se recorta al espacio que queda y ningún chunk pasa el tope.
- **Un bloque de 100 k tokens** (`TestAHundredThousandTokenBlockIsCutWithoutLosingAWord`):
  sale en 1031 chunks, todos de 100 tokens, y no se pierde ni una de las
  100 000 palabras.
- **Una fusión que no entra en el tope** (`TestAMergeThatWouldExceedMaxTokensDoesNotHappen`):
  no fusiona.
