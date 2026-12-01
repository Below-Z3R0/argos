# bugs — `internal/registry`

Defectos verificados leyendo el código y ejecutando el módulo. Cada entrada lleva
`archivo:línea`, qué se rompe y por qué importa.

Severidades: **alta** = deja al usuario sin catálogo o corrompe el índice; **media** = el
comportamiento es razonable pero silencioso o engañoso; **baja** = cosmético o acotado.

Todos los valores citados salen de `internal/registry/catalog.yaml` (183 líneas, 6 modelos)
y de `internal/registry/catalog.go` (300 líneas). No hay nada inventado.

---

## BUG-1 — Un `models.yaml` corrupto deja a `argosctl` sin catálogo (alta)

**Estado:** ✅ **arreglado** — `loadUserFile` cae al catálogo embebido con warnings cuando el `models.yaml` del usuario no parsea. Cubierto por `TestLoadFileCorruptUserFileKeepsEmbedded` y `TestLoadFileInvalidUserEntryKeepsEmbedded`.
**`internal/registry/catalog.go:141-143`** + **`cmd/argosctl/main.go:144-153`**

`LoadFile` devuelve el error de parseo tal cual, envuelto con la ruta:

```go
if err := yaml.Unmarshal(data, &user); err != nil {
    return nil, fmt.Errorf("parse %s: %w", path, err)
}
```

Y `openCatalog` (el código de la época; hoy es `registry.LoadEffective`) no cae al catálogo
embebido cuando `LoadFile` falla:

```go
if _, err := os.Stat(user); err == nil {
    return registry.LoadFile(user)   // si el archivo existe pero está roto, error duro
}
return registry.Load()
```

**Qué se rompe:** un typo de YAML (una tabulación, un `:` de más) en
`$ARGOS_HOME/models.yaml` hace que **todos** los subcomandos que abren el catálogo fallen
—`models list`, `models show`, `models install`, `models sync`—, aunque el catálogo embebido
siga siendo perfectamente válido. El usuario no tiene forma de "volver atrás" desde la CLI:
no existe `argosctl models reset` (los subcomandos de `models` son `list`, `show`,
`install` y `sync`), y `argosctl config reset` (`main.go:1016-1020`) sólo borra claves del
`config.yaml`, no el `models.yaml`. La salida es borrar el archivo a mano.

**Por qué importa:** el catálogo embebido es la fuente de verdad que por diseño nunca puede
fallar (`//go:embed`, `catalog.go:21-22`). La capa del usuario es opcional y debería
heredarse de esa misma garantía: si está rota, se ignora con un aviso, no se corta todo.
Hoy el override es opcional sólo cuando no existe, y es mortal cuando existe pero está roto.

**Cómo se ve:** `parse /home/<user>/Services/argos/models.yaml: yaml: line 12: mapping
values are not allowed in this context`.

---

## BUG-2 — El override del usuario no puede cambiar nada del metadata de un modelo existente (media)

**Estado:** ✅ **arreglado** — el archivo del usuario tiene **dos secciones** con trabajos
distintos: `models:` (entradas nuevas y pines, como antes) y `overrides:` (cambios de
metadata sobre modelos que ya existen). Un `override:` llega al `Model` completo; un
`models:` sobre un id existente sigue tomando sólo los pines, y ahora **avisa** qué campo
descartó en vez de descartarlo en silencio.
**`internal/registry/override.go`** (nuevo) + **`internal/registry/user.go`**

El comentario del código declara la intención ("una copia obsoleta del catálogo no debe
resucitar tiers antiguos"), y la implementación la cumple al pie de la letra: para un `id`
que ya existe, `Merge` recorre `m.Files` y **sólo** copia `SHA256` y `SizeBytes` de los
archivos cuyo `Dest` coincide.

```go
base := &c.Models[idx]
for _, f := range m.Files {
    for j := range base.Files {
        if base.Files[j].Dest != f.Dest { continue }
        if f.SHA256 != ""   { base.Files[j].SHA256 = f.SHA256 }
        if f.SizeBytes != 0 { base.Files[j].SizeBytes = f.SizeBytes }
    }
}
```

**Qué se rompía:** el usuario editaba a mano `ram_mb`, `default_dims`, `tier`, `default: true`,
`task`, `prefixes` o `query_instruction` de un modelo que ya existe. **El cambio se
descartaba en silencio**: no había error, no había aviso, el modelo volvía con los valores
embebidos.

**Por qué importa:** el único ajuste que la herramienta oficial hace (`argosctl models
sync`, `cmd/argosctl/main.go:717-761`) es escribir un `models.yaml` con el catálogo
**completo** — nombre, task, tier, specs, files — cuando en realidad de ese archivo sólo
se van a leer los pines. El archivo que escribe la herramienta no es un catálogo, es un
"archivo de pines con forma de catálogo". Y `cmd/argosctl/main.go:757` lo confirma: el
mensaje al usuario es `pins escritos en <ruta>`.

**Qué se hizo (sin romper los catálogos que ya cargan):**

1. **Sección nueva `overrides:`** (`internal/registry/override.go`). Cada entrada es un
   `override`: un `id` más los campos que el usuario quiere cambiar, todos como punteros
   (`*string`, `*int`, `*bool`). El puntero es lo que distingue "no lo escribí" de "lo
   escribí en cero": un campo ausente deja el valor del catálogo, uno presente lo pisa
   aunque valga cero. Se aplican `name`, `task`, `tier`, `default`, `family`, `license`,
   `homepage`, `notes`, `query_instruction`, `rerank_format`, `prefixes` y `specs` (campo
   por campo). Los `files` de un override siguen siendo **sólo pines**: las URLs las decide
   el catálogo.
2. **Un `id` que el catálogo no tiene es un error**, no un override vacío: el archivo se
   ignora con un aviso que nombra el modelo y el catálogo embebido sigue sirviendo.
3. **`models:` no cambia de semántica.** Sigue siendo la sección de las entradas y los
   pines, y un `models:` sobre un id existente sigue tomando **sólo** los pines: una copia
   obsoleta del catálogo no puede resucitar tiers viejos ni presupuestos de RAM. Los
   catálogos de usuario que cargan hoy siguen cargando igual.
4. **El descarte ya no es silencioso.** Si un `models:` define metadata de un modelo que
   ya existe, el archivo avisa qué campo se descartó y que la sección para eso es
   `overrides:`. El aviso nombra el archivo, el modelo y los campos.

**Por qué una sección nueva y no un merge profundo:** un merge profundo (que tome todos los
campos del `models:`) arreglaría el síntoma y rompería la garantía que el propio comentario
del código defendía: `argosctl models sync` escribe el catálogo **completo** en
`models.yaml`, así que un merge profundo dejaría que ese archivo reescribiera la metadata
del catálogo embebido con valores viejos. Con dos secciones las dos intenciones quedan
explícitas: `models:` es lo que escribe la herramienta, `overrides:` es lo que escribe el
usuario.

**Migración para quien ya editaba `models:` a mano:** mover el cambio al bloque `overrides:`
del mismo archivo. El formato es:

```yaml
overrides:
  - id: qwen3-embed-0.6b
    tier: quality
    specs:
      default_dims: 256
      ram_mb: 3000
```

Los `models:` que ya existían siguen siendo válidos y se leen igual.

---

## BUG-3 — Un `id` repetido se colapsa en silencio: gana el primero (media)

**Estado:** ✅ **arreglado** — la primera entrada gana **completa** (metadata y pines) y el
id repetido se reporta como aviso, con el archivo y el id en el mensaje. Cubierto por
`TestLoadFileDuplicateNewIDKeepsTheFirstEntry` y
`TestLoadFileDuplicateExistingIDKeepsTheFirstEntry`.

**`internal/registry/catalog.go:160-188`** (`Merge`) + **`internal/registry/catalog.go:197-199`**
(`Validate`)

`Merge` busca el `id` en `c.Models` con un `for` que corta en la primera coincidencia
(`catalog.go:163-168`). Para un `id` **nuevo**, la primera entrada se agrega
(`catalog.go:169-171`) y la segunda vuelta la **encuentra** —porque ya está ahí— y entra por
la rama de los pines.

**Qué se rompía:** un `models.yaml` con el mismo `id` dos veces **no daba error**. Verificado:

| Campo | Resultado |
|---|---|
| `id`, `name`, `task`, `tier`, `specs` | **Gana la primera entrada** |
| `files` (URL, `dest`) | **Gana la primera entrada** |
| `sha256` / `size_bytes` del `dest` coincidente | **Gana la última entrada** |

Es decir, el resultado era una mezcla: metadata de la primera, pines de la última. Y el
catálogo quedaba con **una sola** entrada de ese `id`, no con dos.

**Por qué importa:** el usuario copia-pega una entrada para cambiarle un parámetro, se le
olvida borrar la original, y el archivo se carga sin ningún aviso. El resultado es un
modelo con la metadata de una entrada y el hash de otra — el peor de los dos mundos, y
silencioso. Si el `id` duplicado fuera de un modelo embebido, el mismo colapso aplica
(`Merge` encuentra la entrada base y sólo toma los pines).

**Consecuencia sobre `Validate`:** el chequeo `duplicate model id` de `catalog.go:197-199`
**era inalcanzable a través de `LoadFile`** — `Merge` colapsaba los duplicados antes de que
`Validate` los viera. Sólo se dispara sobre el catálogo embebido (ver
`catalog_test.go:65`), donde un duplicado sí es un bug de build.

**Qué se hizo (sin romper los catálogos que ya cargan):**

1. `parseUserFile` (`internal/registry/user.go`) deduplica la lista `models:` del archivo del
   usuario: **gana la primera entrada completa** y cada repetición se reporta como aviso
   (`id duplicado %q: se conserva la primera entrada`), con la ruta del archivo delante.
   El archivo **sigue cargando**: no hay error y no se pierde el resto del catálogo.
2. `Merge` (`internal/registry/catalog.go`) saltea la segunda entrada de un `id` repetido en
   lugar de aplicarle los pines encima de la primera. Así el módulo es determinista aunque
   se llame `Merge` directamente, sin pasar por el parser del archivo.

**Por qué no es un error:** un `models.yaml` con un `id` repetido **carga hoy** y hay al
menos un catálogo escrito por `argosctl models sync` que puede llegar a esa forma. Turning
it into an error would leave the user without their pins and without a catalogue; the
warning names the file and the id, so the fix is one line in the user's YAML. La decisión
de **conservar la primera entrada** y no la última mantiene el criterio que el bug ya
describía ("gana el primero") y elimina la mezcla.

**Detalle fino (resuelto):** como la rama de los pines sólo pinea `Dest` coincidentes, si la
segunda entrada del par tenía un `dest` distinto, su pin se descartaba y el resultado era
exactamente la primera entrada. Ahora la segunda entrada se ignora entera.

---

## BUG-4 — El README documenta una API que no existe (alta)

**Estado:** ✅ **cerrado** en `46e9043` — el README se reescribió con la API real.
**`internal/registry/README.md`** vs **`internal/registry/catalog.go`**

El README describe un módulo con otra API. Discrepancias verificadas:

| README | Realidad (`catalog.go`) |
|---|---|
| `Catalog.Get(id) (Model, bool)` | `Get(id) (Model, error)` — `catalog.go:226` |
| `Catalog.List() []string` | **no existe**. Lo más cercano: `Tasks()` (`catalog.go:267`) y `ByTask()` (`catalog.go:246`) |
| `UserCatalogPath() string` | `UserCatalogPath() (string, error)` — `catalog.go:294` |
| `Load()` carga embebido **y** mergea el del usuario | `Load()` sólo carga el embebido (`catalog.go:123`); el merge lo hace `LoadFile()` (`catalog.go:135`), que además sólo toma pines |
| "el catálogo del usuario **pisa** al embebido por `id`" | Falso para ids existentes: sólo se toman pines (ver BUG-2). Para ids **nuevos** sí se agrega la entrada completa (`catalog.go:169-171`) |
| `catalog.yaml` tiene "30 líneas, 2 modelos" | 183 líneas, 6 modelos |
| `Files []string` | `Files []File` — `catalog.go:59`, `catalog.go:97-103` |
| `DefaultDims` es campo de `Model` | Está dentro de `Specs` — `catalog.go:75` |
| `qwen3-embed-0.6b` con `ram_mb: 12288` | `ram_mb: 1600` (`catalog.yaml:25`) |
| `bge-m3` "sin `default_dims`" | `default_dims: 1024` (`catalog.yaml:85`) |
| El usuario escribe `models:` como **mapa** | El código espera una **lista** (`catalog.go:38`, `catalog.yaml:8`) → ver BUG-5 |
| `catalog.go:84-113`, `catalog.go:101-108`, `catalog.go:66-72`, `catalog.go:23-39` | Esas líneas no corresponden al código citado |

**Por qué importa:** el README es la puerta de entrada al módulo. Quien lo lea para
integrar `registry` en otro binario escribirá código que no compila (`Get` con dos
valores, `List()` inexistente) y, peor, implementará la política de precedencia al revés
—creyendo que su `models.yaml` pisa al embebido, cuando para ids existentes sólo se toman
pines—. BUG-5 es la consecuencia directa de seguir el README.

**Nota:** la sección "Corrección de API" agregada al final del README documenta las firmas
reales. Esta entrada queda como registro de la divergencia.

---

## BUG-5 — El formato documentado para `models.yaml` (mapa) no parsea (media)

**Estado:** ✅ **arreglado** — `parseUserFile` acepta el formato documentado; `TestLoadFileValidUserFileIsMerged`.
**`internal/registry/catalog.go:38`** (`Models []Model`) + **`internal/registry/catalog.yaml:8`**

El tipo Go exige una **lista** de entradas:

```go
type Catalog struct {
    Version int     `yaml:"version"`
    Updated string  `yaml:"updated"`
    Models  []Model `yaml:"models"`   // lista, no mapa
}
```

y el embebido lo confirma (`catalog.yaml:8-9`):

```yaml
models:
  - id: qwen3-embed-0.6b
```

**Qué se rompe:** un `models.yaml` escrito como mapa —`models:` seguido de `id:` como
clave— da error de deserialización:

```
parse /…/models.yaml: yaml: unmarshal errors:
  line 3: cannot unmarshal !!map into []registry.Model
```

**Por qué importa:** es exactamente el formato que el README documenta (README.md:64-82).
El usuario que sigue la documentación al pie de la letra no puede crear su primer
`models.yaml` — y el error que recibe no sugiere que el problema es la forma del documento.

---

## BUG-6 — Los campos mal escritos en `models.yaml` se ignoran en silencio (media)

**Estado:** ✅ **arreglado** — los campos inválidos se reportan como warnings en vez de ignorarse en silencio; `TestLoadFileWarnsWhenTheUserFileIsIgnored`.
**`internal/registry/catalog.go:141`** (`yaml.Unmarshal`, sin `KnownFields`)

`yaml.Unmarshal` acepta cualquier clave desconocida y la descarta. No hay
`Decoder.KnownFields(true)` en ningún lado del módulo.

**Qué se rompe:** `default_dimss: 512`, `ram: 1600` o `defualt: true` pasan la carga sin
error y sin efecto. Para un `id` nuevo la entrada se agrega tal cual (`catalog.go:169-171`)
y queda con `default_dims` en cero, así que `EffectiveDims()` devuelve las dims nativas
(`catalog.go:89-94`) — el modelo se indexa al tamaño nativo sin que nadie lo haya pedido.

**Por qué importa:** el usuario cree que redefinió algo; no cambió nada. Un error tipográfico
en un YAML de configuración debería ser ruidoso, porque el síntoma (dims unexpectedly
1024, o el default que no cambia) aparece a kilómetros de la causa.

---

## BUG-7 — `DefaultDims` no se valida contra las dims nativas (media)

**Estado:** ✅ **arreglado** — `Validate` rechaza una entrada cuyo `default_dims` sea negativo o
mayor que sus `dims`, y el mensaje nombra el modelo y los dos números. El archivo del usuario no
se cae entero: la entrada que no sirve se avisa y se descarta, y el resto sigue funcionando.
**Commit:** `fix(registry): default_dims no puede pasar de las dims nativas (BUG-7)` (rama
`mod/registry-bug7`).
**`internal/registry/catalog.go`** (`Validate`, `defaultDimsReason`) + **`internal/registry/user.go`**
(`dropUnusableModels`) + **`internal/registry/override.go`** (`mergeOverrides`)

`Validate` comprobaba id, id duplicado, task, name, files, tier, URL https y `Dest` no
vacío. **No** comprobaba la relación entre `Specs.DefaultDims` y `Specs.Dims`, ni que
`Dims > 0` en un modelo de embedding.

**Qué se rompía:** el usuario agrega un modelo nuevo con `default_dims: 4096` y `dims: 1024`
(el caso "más dims es mejor"). La entrada era aceptada. `EffectiveDims()` devolvía **4096**
(`catalog.go` no aplicaba ningún tope), que es lo que se usa como dimensión de la
colección Qdrant y como sufijo de la clave del cache (`embed:<model>/4096`), contra un
encoder que emite 1024. El error aflloraba en el embedder, no en la validación.

**Por qué importa:** el módulo validaba siete cosas y dejaba pasar la única que produce
vectores de dimensión incorrecta. Una entrada inválida es barata de rechazar en el
`Validate` y cara de diagnosticar más adelante.

**Qué se hizo:**

1. **`defaultDimsReason(m)`** (`catalog.go`) es la regla única: `default_dims` negativo es un
   error de tipeo, `default_dims` mayor que `dims` es imposible (el modelo no produce más
   dimensiones de las que declara). `default_dims` **menor** que `dims` sigue siendo legal: es
   el truncado MRL, un subespacio que el modelo fue entrenado a soportar. Por eso la
   comparación es `>` y no `!=`.
2. **`Validate`** la aplica a cada entrada y nombra el modelo y los dos números:
   `model "too-wide": default_dims (4096) no puede superar dims (1024)`.
3. **El archivo del usuario no se cae entero.** Una entrada nueva con `default_dims` inválido se
   avisa y se descarta (`dropUnusableModels`), igual que una entrada de embedding sin dims: el
   resto de los pines del usuario siguen sirviendo.
4. **Un override tampoco puede romperlo.** Un `override:` que dejaría al modelo pidiendo más
   dimensiones de las que produce se descarta con aviso (`mergeOverrides`) y el catálogo
   conserva su `default_dims`.

**Por qué `>` y no `!=`:** `default_dims` menor que `dims` es una elección legítima (usar un
subespacio del modelo); mayor es imposible, porque el modelo no produce más dimensiones de las
que declara.

**Nota:** el catálogo embebido sí era consistente — `catalog_test.go` lo comprueba para cuatro
modelos—, pero esa consistencia era un accidente del dato, no una garantía del código. Ahora
`t.Validate` la garantiza: `TestEmbeddedCatalogHasNoDefaultDimsAboveItsNative` recorre el
catálogo embebido y falla si alguna entrada declara un `default_dims` por encima de sus dims.

**Cubierto por:** `TestValidateRejectsDefaultDimsBiggerThanTheNativeDims`,
`TestValidateRejectsNegativeDefaultDims`, `TestValidateAcceptsDefaultDimsZero`,
`TestValidateAcceptsDefaultDimsBelowTheNativeDims`,
`TestEmbeddedCatalogHasNoDefaultDimsAboveItsNative`,
`TestLoadFileDropsAnEntryWithDefaultDimsAboveTheNativeDims` y
`TestLoadFileRejectsAnOverrideWithDefaultDimsAboveTheNativeDims`
(`internal/registry/default_dims_test.go`).

**Fixture corregido:** `TestLoadFileDefaultDimsAreNotValidated` (`catalog_extra_test.go`) era un
test de caracterización que **fijaba la ausencia de validación**: afirmaba que un
`default_dims: 4096` con `dims: 1024` se aceptaba y que `EffectiveDims()` devolvía 4096. Su
fixture declaraba un `default_dims` inválido, así que se corrigió: ahora se llama
`TestLoadFileDropsAnEntryWithDefaultDimsAboveTheNativeDims` y afirma que la entrada se
descarta con aviso.

---

## BUG-8 — `UserCatalogPath()` depende de un env leído en vivo, no del `Config` ya cargado (baja)

**Estado:** ✅ **arreglado** — `UserCatalogPath()` resuelve la raíz del estado desde la
**configuración cargada** (`paths.home`), no desde un `ARGOS_HOME` leído en cada llamada. Un
catálogo que quedó en la ubicación anterior sigue encontrándose. `UserCatalogPathIn(root)` es
la variante pura, sin entorno ni disco.
**`internal/registry/path.go`** (nuevo) + **`internal/registry/catalog.go`**

`UserCatalogPath()` llamaba a `config.Home()`, que es una **función viva**: `defaultHome()`
lee `ARGOS_HOME` en cada llamada. En cambio, `config.Load()` congela el valor en el struct:

```go
Home: defaultHome(),   // config.go:123 — congelado al cargar
```

**Qué se rompía:** si el entorno cambia entre `config.Load()` y la llamada a
`UserCatalogPath()`, las dos rutas divergen — la config se lee de un directorio y el
catálogo del usuario se busca en otro. `config.FilePath()` (`config.go:161-173`) usa
`defaultHome()` directamente, así que tampoco sigue al `Config`.

El caso real y frecuente no es un entorno que cambia: es una `config.yaml` con
`paths.home` propio. `config.Load()` la respeta y **todo** el estado (el store de modelos,
las bases, el runtime) vive ahí, pero el catálogo del usuario se buscaba en
`config.Home()/models.yaml` — el home del entorno. Los pines acababan en un directorio y
los modelos en otro.

**Qué se hizo:**

1. `stateRoot()` (`path.go`) resuelve la raíz desde la configuración **cargada**: lee
   `config.FilePath()` y usa `cfg.Paths.Home`. Si no hay configuración legible, cae al
   `config.Home()` de siempre — el comportamiento de hoy, sin regresión.
2. `UserCatalogPathIn(root)` es la forma pura: recibe la raíz resuelta y no lee ni el
   entorno ni el disco. Un consumidor que ya tiene un `Config` en la mano la usa con
   `cfg.Paths.Home` y el resultado no depende de cuándo se llama.
3. **El catálogo que quedó atrás no se pierde.** Si la configuración movió la raíz del
   estado y el catálogo sigue en la ubicación anterior (la del entorno), `UserCatalogPath()`
   lo devuelve igual mientras el nuevo sitio no tenga uno. Los pines son hashes de
   contenido, no rutas: siguen valiendo. Sin esto, un `config.yaml` con `paths.home` nuevo
   perdería en silencio los overrides del usuario.

**Lo que no se cambió:** `config.FilePath()` sigue usando `defaultHome()`, porque el
problema no es de dónde se lee la config sino de dónde se busca el catálogo. Y
`config.Home()` sigue siendo una función viva para los que la usan como "el home del
entorno": el módulo ya no depende de ella para decidir dónde vive el catálogo.

**Verificación:** `TestUserCatalogPathFollowsTheConfigHome`,
`TestUserCatalogPathKeepsTheOldLocationWhenTheCatalogueIsThere` y
`TestUserCatalogPathInIsPure` (`internal/registry/path_test.go`). Los tests previos que
comprobaban que la ruta sigue a `ARGOS_HOME` siguen verdes: sin configuración, la raíz
sigue siendo la del entorno.

---

## BUG-9 — `Load()` no lee el catálogo del usuario, y el nombre engaña (media)

**Estado:** ✅ **arreglado** — el parseo del catálogo del usuario vive en `user.go` y `LoadFile` es el único que lo mergea; `Load()` ya no promete lo que no hace.
**`internal/registry/catalog.go:123-132`** vs **`cmd/argosctl/main.go:144-153`**

`Load()` parsea **sólo** el YAML embebido. Quien decide si el override entra es el
cliente, que hace `os.Stat` + `LoadFile`. La API tiene dos funciones con nombres casi
idénticos y semánticas distintas, y la que parece la principal (`Load`) es la que **no**
incluye las entradas del usuario.

**Por qué importa:** cualquier consumidor nuevo que llame a `Load()` verá un catálogo sin
las entradas del usuario y no va a tener forma de saber por qué — el README además le dice
que `Load()` sí las mergea (ver BUG-4). El merge real vive en `LoadFile`, que además
*revalida* el catálogo entero después de mergear (`catalog.go:149-151`).

Efecto secundario: `Load()` re-parsea el YAML embebido en cada llamada. Es barato y
deliberado (el usuario puede editar el catálogo entre llamadas), pero multiplicado por la
carga del catálogo en cada subcomando es trabajo innecesario.

---

## BUG-10 — No hay default por tarea garantizado, y el del usuario es letra muerta (baja)

**Estado:** ✅ **arreglado** — hay **exactamente un default por tarea** y el del usuario
mueve el del embebido. `Validate` rechaza cero y rechaza dos; el merge arbitra las
reclamaciones (`internal/registry/defaults.go`, nuevo).
**`internal/registry/catalog.go:236-243`** (`Default`) + **`internal/registry/catalog.go:169-171`** (`Merge`)

`Default(task)` devuelve el **primer** `m.Task == task && m.Default` en orden de slice.
`Validate` no garantiza que exista exactamente uno, ni que exista alguno.

**Qué se rompe:** el usuario agrega un modelo nuevo con `task: embedding` y `default: true`.
`Merge` lo **agrega al final** de `c.Models` (`catalog.go:169-171`), así que el primer
match sigue siendo el embebido (`qwen3-embed-0.6b`, `catalog.yaml:9-13`). El
`default: true` del usuario no produce ningún efecto observable, y como `Default` devuelve
un `Model` y no un índice, el llamador no tiene forma de notar que hubo dos.

**Por qué importa:** el default de una tarea es la decisión que más se nota cuando falla
(el usuario indexa con el modelo que no quería). Cambiarlo exige editar el YAML embebido
y recompilar, que es justo lo que el override del usuario promete evitar.

**Qué se hizo (sin romper los catálogos que ya cargan):**

1. **El arbitraje vive en `defaults.go`.** El merge registra las reclamaciones de default
   del archivo del usuario y decide una sola por tarea. La sección `overrides:` gana sobre
   la sección `models:`: `models:` es lo que escribe `argosctl models sync` (una copia del
   catálogo) y `overrides:` es lo que escribe el usuario.
2. **Una reclamación mueve el default.** El modelo que lo tenía deja de serlo, así que
   no pueden quedar dos. Un `id` nuevo con `default: true` en `models:` deja de ser letra
   muerta: `Default(TaskEmbedding)` devuelve el modelo del usuario.
3. **Dentro de una sección gana la primera reclamación.** La segunda se avisa nombrando los
   dos modelos (`el modelo %q no queda como default de la tarea %q: lo reclama %q`).
4. **`models:` no mueve el default de un `id` que el catálogo ya tiene.** Esa sección es
   una copia del catálogo: una copia que quedó de una versión vieja no debe resucitar un
   default que el catálogo ya no tiene. El `default: true` descartado se avisa como el
   resto de los campos de metadata que `models:` no puede cambiar (ver BUG-2).
5. **Una demotion sin sustituto se rechaza.** Poner `default: false` al único default de
   una tarea la dejaría sin default, y el catálogo garantiza uno: se avisa (`el modelo %q
   no puede dejar de ser el default de la tarea %q sin que otro modelo lo sea`) y el default
   no cambia.
6. **`Validate` garantiza la invariante.** Cero defaults en una tarea es un error (`task
   %q has no default model`) y dos son un error (`task %q has %d default models`).
   `Default(task)` tiene que tener una respuesta y tiene que ser inequívoca.

**Lo que no cambió:** la firma de `Default`, `Merge` ni `Validate`. `Merge` sigue siendo
`Merge(other Catalog)` y sigue dejando los pines como tomaba antes.

**Verificación:** `TestLoadFileUserDefaultReplacesTheEmbeddedOne`,
`TestLoadFileUserOverrideDefaultReplacesTheEmbeddedOne`,
`TestLoadFileFirstDefaultClaimWins`, `TestValidateRejectsATaskWithoutADefault`,
`TestValidateRejectsTwoDefaultsForATask` y `TestEmbeddedCatalogHasOneDefaultPerTask`
(`internal/registry/defaults_test.go`).

---

## BUG-11 — `EffectiveDims()` devuelve 0 para los rerankers (baja)

**Estado:** ✅ **arreglado** — el `0` ya no significa dos cosas. Con BUG-12 cerrado, un
modelo de embedding **siempre** declara sus dims, así que `EffectiveDims() == 0` significa
exactamente una cosa: *este modelo no produce vectores*. Y hay una pregunta explícita para
eso: `Model.ProducesVectors()`.
**`internal/registry/catalog.go`** (`EffectiveDims`, `ProducesVectors`)

Ni `bge-reranker-v2-m3-int8` ni `qwen3-reranker-0.6b` declaran `dims` ni `default_dims`
en `specs`, así que `EffectiveDims()` devuelve **0** para los dos.

**Qué se rompía:** `cmd/argosctl/main.go:401` arma el tamaño mostrado con
`fmt.Sprintf("%dx%d", m.EffectiveDims(), m.Specs.MaxTokens)` → `0x8192` en vez de
`0x0` con sentido. Hoy es cosmético porque un reranker no produce vectores.

**Por qué importa:** `0` es un valor peligroso por defecto en cualquier consumidor futuro
que use `EffectiveDims()` para decidir una dimensión de colección. Un `if dims > 0` en
medio del camino es más barato que un `0` silencioso.

**Lo que ya no está (verificado en este commit):** el `0x8192` de `argosctl` **no existe
más**. `cmd/argosctl/main.go:403-407` ya special-casea los rerankeros:
`size = fmt.Sprintf("%d capas", m.Specs.DecoderLayers)`. Ese cambio es de `cmd/`, fuera del
alcance de este encargo, y ya está en `main`.

**Qué se hizo (en `internal/registry`, el alcance de este encargo):**

1. **El `0` dejó de ser ambiguo.** Con BUG-12 (`Validate` rechaza un modelo de embedding
   sin `specs.dims`), un `0` en un catálogo válido **sólo** puede ser un reranker. El
   `0` pasó de "no lo sé" a "no produce vectores".
2. **`Model.ProducesVectors()` responde la pregunta sin parsear el `0`.** Es la forma
   explícita de lo que el `0` significaba a medias: un reranker puntúa pares y no emite
   vectores; un modelo de embedding siempre tiene dims. Un consumidor que tiene que
   decidir una dimensión de colección pregunta esto.
3. **La firma de `EffectiveDims()` no cambió.** Sigue siendo `EffectiveDims() int` y sigue
   devolviendo `0` para un reranker: eso es la verdad, no un dato que falta. Lo que cambió
   es que el `0` ya no puede significar dos cosas distintas.

**Lo que se pierde:** nada. Un reranker sigue reportando `0` y sus consumidores siguen
usando `m.Specs.DecoderLayers` para mostrarlo.

**Verificación:** `TestEveryEmbeddingModelHasDims`, `TestRerankersReportNoVectorDims`,
`TestZeroDimsMeansNoVectors`, `TestAValidatedCatalogueHasNoAmbiguousZero`,
`TestProducesVectorsIsTheExplicitQuestion` y `TestProducesVectorsOnAHandBuiltModel`
(`internal/registry/effective_dims_test.go`).

---

## BUG-12 — `Validate` acepta entradas sin `dims` en un modelo de embedding (baja)

**Estado:** ✅ **arreglado** — un modelo de embedding tiene que declarar sus
dims. `Validate` lo rechaza y el archivo del usuario no se cae entero: la
entrada que no sirve se avisa y se descarta, y el resto del archivo sigue
funcionando.
**`internal/registry/catalog.go`** (`Validate`, `checkModel`, `missingDims`) +
**`internal/registry/user.go`** (`dropUnusableModels`)

No hay ninguna comprobación de que `Specs.Dims > 0` para `task: embedding`. Una entrada
nueva del usuario sin `dims` (o con `dims: 0`) pasa la validación con
`EffectiveDims() == 0`.

**Por qué importa:** es la otra mitad de BUG-7. Un modelo de embedding sin dims no
puede indexar nada, y el módulo no es el lugar que avise.

**Qué se hizo (sin romper los catálogos que ya cargan):**

1. **`Validate` rechaza la entrada sin dims**: `model %q has no dims: an embedding
   model must declare specs.dims`. El chequeo va **después** del resto, para que un
   `id` duplicado —que es un error más grave— se reporte primero.
2. **Un reranker sin dims es una entrada válida**: no produce vectores, así que no
   tiene dims que declarar. La regla es sólo para `task: embedding`.
3. **El archivo del usuario no se cae entero.** Una entrada nueva sin dims se
   **descarta con un aviso** que nombra el modelo y el campo
   (`el modelo %q no declara specs.dims y no se puede agregar`), y el resto del
   archivo sigue sirviendo: los pines de los otros modelos no se pierden. Una
   entrada con **otro** error (sin nombre, task desconocida) sigue invalando el
   archivo entero, como antes.
4. **Un `override:` que dejaría al modelo sin dims se descarta con un aviso**
   (`el override del modelo %q lo dejaría sin dims: se descarta`) y el catálogo
   conserva sus dims. El override se aplica a una copia: si el resultado no
   sirve, no se toca el original.

**Verificación:** `TestValidateRejectsAnEmbeddingModelWithoutDims`,
`TestValidateAcceptsAnEmbeddingModelWithDims`,
`TestValidateAcceptsARerankerWithoutDims`,
`TestLoadFileDropsAnEmbeddingEntryWithoutDims`,
`TestLoadFileKeepsTheGoodEntriesWhenOneHasNoDims`,
`TestLoadFileRejectsAnOverrideThatRemovesTheDims` y
`TestLoadFileAcceptsARerankerWithoutDims`
(`internal/registry/dims_test.go`).

---

## Lo que NO es bug

- **`Merge` no deduplica ids nuevos**: es correcto según el diseño (deduplicar y
  rechazar son la misma decisión, y `Validate` rechaza). El problema es BUG-3: que el
  rechazo no diga de qué archivo vino.
- **`Load()` no cachea**: es intencional, el usuario puede editar el catálogo entre
  llamadas. Está anotado en el README.
- **El YAML embebido no parsea → `Load()` devuelve error** (`catalog.go:125-127`): es
  correcto y no puede ocurrir en runtime. `//go:embed` (`catalog.go:21-22`) hace que el
  archivo falte → **error de compilación**, no un error de arranque; y que esté corrupto →
  un bug de build que se manifiesta en el primer arranque. El error existe y está
  envuelto con `parse embedded catalogue`, que es lo que debe.
- **`catalog.yaml` embebido con `sha256: ""`** en cinco entradas (`catalog.yaml:63`, `:67`,
  `:71`, `:95`, `:99`): es el estado esperado — los hashes se completan con
  `argosctl models sync`, que los escribe al `models.yaml` del usuario.
  `Merge` los pinea contra el embebido, que es exactamente el diseño de BUG-2.
- **`Validate` rechaza URLs `http://`** (`catalog.go:214-216`): correcto, y ya está
  cubierto por `catalog_test.go:69`.
- **`Validate` rechaza entradas sin `id` y sin `name`** (`catalog.go:194-196` y
  `catalog.go:204-206`): correcto, y ahora cubierto por los tests agregados.
- **`Get` devuelve una copia** del `Model` (es un `value receiver`, `catalog.go:226`):
  correcto, el llamador no puede corromper el catálogo.
- **`Default` devuelve el primer match** (`catalog.go:237-240`): correcto dado que el
  orden de `c.Models` es estable. El problema real es que no se garantiza que exista
  exactamente uno (BUG-10), no el criterio de selección.
