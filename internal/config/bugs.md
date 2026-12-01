# Bugs — `internal/config`

Todos verificados contra el código de la rama `mod/config`. `archivo:línea` apunta al
worktree `/home/b3low-z3r0/Documents/Github/Argos/branches/config`.

Severidades: **HIGH** = el sistema falla hoy o falla al hacer algo que el usuario pidió.
**MEDIUM** = funciona pero engaña o rompe un caso real. **LOW** = deuda, configuración muerta
o ergonomicidad.

---

## BUG-3 — `paths.compose` apunta a una ruta que no existe

**Severidad: HIGH**
**`internal/config/config.go:317`** (helper en `config.go:309-318`)

**Estado: ARREGLADO** — commits `4a50706` y `19dc40f`.

**Qué cambió.** `defaultCompose()` ya no devuelve una ruta fija: busca el primer
checkout que **exista y tenga un `compose.yaml`** (`~/Documents/Github/Argos/argos`,
después `~/Documents/Github/argos`) y devuelve `""` si no hay ninguno. El `.env` tiene
que vivir junto al `compose.yaml` que lo consume, así que el criterio es ese archivo y
no el directorio. Con `""`, `argosctl init` salta el compose, que es lo que ya sabe
manejar (`cmd/argosctl/main.go:209`).

**Test.** `TestDefaultComposePointsAtAnExistingCheckout` (el que pineaba el literal roto
se invirtió) y `TestDefaultComposeEnvOverride`.

**Excepción a la precedencia.** La precedencia es `env > archivo > default`, así que un
`compose: ""` guardado en el archivo congelaría el compose en "no hay checkout" para
siempre — y el default detectado nunca volvería a ganarle. Por eso `compose` vacío
**no se escribe** (`yaml:"compose,omitempty"`) y un compose vacío en el archivo se
interpreta como "no está puesto": manda el default detectado. Es la única clave con esa
excepción, y sólo porque su default es un valor *detectado* y no una constante.

**Tests.** `TestSaveDoesNotPersistAnEmptyCompose` y
`TestLoadKeepsTheDetectedComposeWhenTheFileHasNone`.

**Fuera de alcance (otro módulo).** Que `argosctl init` distinga "el usuario pidió
`--no-compose`" de "el directorio no existe" y avise en vez de tragarse el `ErrNotExist`
(`cmd/argosctl/main.go:211`).

**Pendiente en las máquinas que ya tienen un `config.yaml`.** El archivo gana sobre el
default, así que un `paths.compose:` guardado con el valor viejo sigue apuntando a la
ruta que no existe: el default nuevo no lo corrige, hay que corregir el archivo. En esta
máquina, `~/Services/argos/config.yaml` tiene `compose: ~/Documents/Github/argos` (el
valor roto de antes). Se arregla con `argosctl config set paths.compose
~/Documents/Github/Argos/argos` o borrando la clave: con la clave ausente, el default
detectado manda.

```go
return filepath.Join(home, "Documents", "Github", "argos")
```

El default de `Paths.Compose` es `~/Documents/Github/argos`. **Esa ruta no existe**: el repo
se movió a `~/Documents/Github/Argos/argos` (verificado: `ls -d ~/Documents/Github/argos` →
`No such file or directory`; `ls -d ~/Documents/Github/Argos/argos` → existe).

**Qué se rompe.** `argosctl init` (`cmd/argosctl/main.go:208-216`) usa `cfg.Paths.Compose`
para escribir el `.env` del stack, a través de `writeEnv` (`main.go:220-240`):

```go
if _, err := os.Stat(cfg.Paths.Compose); err != nil {   // main.go:221
    return err
}
tmp, err := os.CreateTemp(cfg.Paths.Compose, ".env-*")  // main.go:227
```

Con el default roto, `os.Stat` da `ErrNotExist` y `writeEnv` devuelve el error. El caller
**lo descarta sin avisar**:

```go
if err := writeEnv(cfg); err != nil {
    if !errors.Is(err, os.ErrNotExist) {                 // main.go:210
        fmt.Fprintf(os.Stderr, "aviso: no se pudo escribir el .env: %v\n", err)
    }
}
```

El filtro `!errors.Is(err, os.ErrNotExist)` existe para no quejar cuando el usuario pasó
`--no-compose`; pero el default roto produce exactamente el mismo `ErrNotExist`. Resultado:
**`argosctl init` termina con exit 0, no escribe el `.env` y no imprime una sola línea
sobre el `.env`.** El único síntoma es que después `docker compose up` no encuentra el
`.env` y arranca con `ARGOS_HOME`/`VAULT_PATH` expandidos por el propio compose
(`compose.yaml:56-57`: `${ARGOS_HOME:-${HOME}/Services/argos}`), o sea, con el home del
host en vez del que el usuario eligió.

**Por qué importa.** `paths.compose` es lo que une el CLI con el stack de Docker. Un
default que no existe + un error silenciado convierte `init` en un no-op para la parte más
importante del setup, sin ninguna señal.

**Fix.** Tres cambios, en orden de utilidad:
1. Corregir el default a `~/Documents/Github/Argos/argos`, o derivarlo del repo (el `.env`
   tiene que vivir junto al `compose.yaml` que lo consume, y ese archivo vive en el
   checkout). La alternativa mínima: `defaultCompose()` debería verificar que el directorio
   existe y, si no, devolver `""` — que `init` ya sabe manejar (`main.go:208` omite el
   compose si `cfg.Paths.Compose == ""`).
2. Distinguir "el usuario pidió no-compose" de "el directorio no existe": el aviso de
   `main.go:211` debería salir en ambos casos cuando el `.env` era esperado.
3. `argosctl init` debería avisar si `paths.compose` no existe **antes** de escribir
   cualquier otra cosa.

**Test que lo fija (antes).** `TestDefaultComposePointsAtTheOldRepoPath` pineaba el
literal roto; hoy es `TestDefaultComposePointsAtAnExistingCheckout` y exige un checkout
real.

---

## BUG-2 — `index.collection` por defecto no corresponde a ninguna base

**Severidad: MEDIUM**
**`internal/config/config.go:175`** (consumo en `internal/service/engine.go:207`)

**Estado: ARREGLADO** — commit `9ae8c11` (`feat(config): index.collection es configurable
y la primera base lo deja`). El default es `""`, `Validate()` no lo exige, `db create`
lo setea si está vacío y `config set index.collection <nombre>` lo cambia siempre.

**Motivo técnico.** El default `argos_vault` y la derivación `"argos_" + meta.Name`
(`internal/db/db.go:114-116`) son dos fuentes de verdad para el mismo nombre. La
corrección que lo resuelve de verdad —que la colección salga siempre de la base
(`meta.Collection`) y que `Resolve("")` (`internal/service/engine.go:179`) dé un error
claro cuando no hay base por defecto— toca `internal/service`, `internal/db` y
`cmd/argosctl`: tres paquetes que este encargo no puede tocar. La alternativa de dejar
el campo pero cambiar el default a `""` también es un cambio de contrato: `Validate()`
exige `index.collection` no vacío y `cmd/argosctl` lo usa como destino del indexado sin
`--db`.

**Lo que se hizo (opción 2 de abajo).** El campo queda, pero el default es `""`:
- `Validate()` ya no exige la colección: una config sin colección es legal.
- `db create` deja la colección de la base nueva como `index.collection` **sólo si está
  vacío**, e informa que lo hizo. Una colección ya configurada es la elección del
  usuario y no se toca.
- `argosctl config set index.collection <nombre>` la cambia siempre.
- `Engine.Resolve("")` con la colección vacía falla con `ErrInvalidRequest` y un mensaje
  que dice qué configurar, en vez de apuntar a una colección que no existe.
- `argosctl index` y `argosctl snapshot` sin base y sin colección fallan con un error
  que dice qué hacer, en vez de escribir en una colección llamada "".
- Si la colección configurada no existe en Qdrant, el preflight de `internal/service`
  responde `ErrCollectionNotFound` (404), no "RAM insuficiente".

**Opción escrita.** (1) *La colección viene de la base*: sacar `Index.Collection` del
modelo de config; `Resolve("")` resuelve la base activa y, si no hay ninguna, falla con
"no hay base por defecto: pasá --db". (2) *El default es explícito*: dejar el campo,
documentar que `index.collection` es **la colección del indexado sin `--db`** (no el
nombre de una base) y hacer que la búsqueda sin `--db` avise cuando esa colección no
existe.

**Qué se pierde mientras tanto.** Una búsqueda sin `--db` puede pegarle a una colección
que no existe: el error de Qdrant ("collection not found") llega al usuario como si el
store estuviera vacío, y en el camino del MCP se traduce a "RAM insuficiente" — el
síntoma ya reportado en `docs/phase1-bugs.md`.

```go
Index: Index{Collection: "", Dims: 0, Quantization: "int8"},
```

Ninguna base del sistema se llama `argos_vault`. El sistema de bases deriva el nombre de la
colección así:

**`internal/db/db.go:114-116`**
```go
if meta.Collection == "" {
    meta.Collection = "argos_" + meta.Name
}
```

O sea: la colección real de una base llamada `knowledge` es `argos_knowledge`, y la de una
base llamada `vault` es `argos_vault`. El default de la config coincide con el **patrón**,
no con una colección existente.

**Qué se rompe.** `Engine.Resolve("")` — la ruta de "buscar sin especificar base" —
devuelve `Collection: e.cfg.Index.Collection` (`internal/service/engine.go:169`). Si el
usuario no pasa `db`, la búsqueda va a `argos_vault`, que no existe: Qdrant responde
"collection not found" y el error llega como si el store estuviera vacío.

Es el modo de fallo exacto que ya está reportado en `docs/phase1-bugs.md`: `search` descarta
el error del daemon, cae al CLI local, y el mensaje que ve el usuario es "RAM insuficiente"
cuando la causa real es "la colección no existe".

**Por qué importa.** El default y la derivación son dos fuentes de verdad para el mismo
nombre. Cualquier base creada por `argosctl db add` va a existir con el prefijo `argos_`
y el default no la va a alcanzar nunca. El default no es "una base de ejemplo": es un
nombre que el sistema nunca produce.

**Fix.** Dos opciones coherentes:
1. Sacar `Index.Collection` del modelo: la colección siempre viene de la base
   (`meta.Collection`), y `Resolve("")` deja de existir o exige una base explícita.
2. Mantenerlo pero cambiar el default a `""` y validar que, si está vacío, el usuario
   tenga que pasar `db`.

**Test que lo fijaba.** El nombre derivado se documenta en `README.md` y en `bugs.md`; el
default actual está pineado por `TestDefaultIsValid` (heredado). La comprobación de que
la colección por defecto exista en Qdrant es de `cmd/argosctl`, no de este paquete.

---

## BUG-4 — `resources.pause_at_pct` es configuración muerta

**Severidad: LOW**
**`internal/config/config.go:109`** (default en `config.go:141`, validación en `config.go:255`)

**Estado: ✅ ARREGLADO** — `88409cc` `feat(ingest): el guardián de RSS frena la admisión de archivos`.

El guardián de RSS vive en `internal/ingest` (`guardian.go`): mide el RSS del proceso antes de
cada archivo, deja de admitir archivos cuando pasa el porcentaje, avisa al operador, espera 2 s y
reintenta; a los 5 minutos aborta la corrida diciendo el porcentaje, el RSS, el total y cuántos
archivos quedaron sin procesar. `argosctl index` lo activa con el flag `--pause-at-pct` (`-1`
usa la config, `0` desactiva, `1..100` fija el umbral de esa corrida). El default de 90 se
mantiene y la validación 0–100 no se toca.

**Lo que queda de este bug.** Nada: la clave tiene efecto y su consumidor es `internal/ingest`.

**Motivo técnico.** Las dos salidas son (a) implementar el guardián de RSS donde puede
medirse —`cmd/argosd`/`cmd/argosctl index`, leyendo `VmRSS`— o (b) sacar el campo del
modelo. (a) es trabajo de otro módulo; (b) es un cambio de contrato: `pause_at_pct` es
una clave pública del archivo de configuración y **sacarla rompe los `config.yaml` que ya
la tienen** (este equipo tiene uno: `~/Services/argos/config.yaml`), que con la
decodificación estricta de BUG-8 pasarían a fallar al cargarse.

**Opción escrita.** (1) Implementar el guardián en el indexador: medir `VmRSS` cada
500 ms y frenar la admisión de archivos al pasar el porcentaje (el `docs/plan.md:231-239`
ya lo describe así). Mientras tanto, el valor queda documentado como **reservado, sin
efecto**. (2) Retirar el campo en una versión mayor, con una migración que acepte el
`pause_at_pct` viejo y lo ignore.

**Qué se pierde mientras tanto.** Nada funcional (hoy el valor es inerte); el riesgo es
de confianza: un usuario que configura `pause_at_pct` espera que frene la indexación y
no frena nada, así que su salida real es bajar `threads` o `batch` a mano.

```go
PauseAtPct int `yaml:"pause_at_pct"`
```

Se parsea, tiene default (90) y se valida (0–100). **Nadie lo lee.** Verificado:

```
rg -rn 'PauseAtPct|pause_at_pct' --glob '*.go' | grep -v internal/config
→ 0 resultados
```

El único código que lo nombra está dentro de `internal/config` mismo. `cmd/argosd` lee
`cfg.Resources.Threads`, `cfg.Resources.Batch` y `cfg.Resources.Devices`
(`cmd/argosd/main.go:87-89`) — pero nunca `PauseAtPct`.

**Qué se rompe.** Nada por ahora: el valor es inerte. El riesgo es de confianza: el
`docs/plan.md:232-238` describe el guardián de RSS ("cada 500 ms y, al pasar
`pause_at_pct`, frena la admisión de archivos") como una función del sistema. Un usuario
que lo configure espera que frene el indexado, y no frena nada.

**Por qué importa.** Configuración que parece activa y no lo es es peor que una opción
ausente: el usuario deja de tener una salida (bajar `threads`, bajar `batch`) porque cree que
`pause_at_pct` lo cubre.

**Fix.** Dos caminos: implementar el guardián en `argosd`/`argosctl index` (medir RSS cada
500 ms y frenar la admisión al superar el porcentaje), o sacarlo del modelo hasta que
exista. Mientras tanto, documentarlo como "reservado, sin efecto" en el `README.md` del
módulo.

**Nota relacionada.** `resources.mode` (`config.go:105`) tiene el mismo problema, más
leve: sólo lo leen `argosctl config get`/`set` (`cmd/argosctl/main.go:1060` y `1171`).
Ningún consumidor usa `Mode` para decidir el dispositivo de ejecución — para eso está
`resources.devices.embed` / `.rerank`. `mode` y `devices` se solapan y sólo uno manda.

---

## BUG-5 — La precedencia real era `archivo > env > default`, no al revés

**Severidad: MEDIUM**
**`internal/config/config.go:160-176`**

**Estado: ARREGLADO** — commits `f636f9f` (precedencia), `c95ebb9` (aviso de `config set`)
y `ffba67a` (el entorno no queda congelado en el archivo).

**Qué cambió.** La precedencia es ahora **env > archivo > default**. `Default()` dejó de leer el
entorno: son los valores del binario y nada más. El archivo se decodifica sobre esos defaults y
**después** se aplica el entorno con `applyEnv()`, así que una variable pisa lo que dice el
archivo. Siete claves tienen override: `ARGOS_QDRANT_URL` (`qdrant.url`), `ARGOS_SERVICE_URL`
(`service.url`), `ARGOS_LAYOUT_URL` (`layout.url`), `ARGOS_LAYOUT` (`layout.mode`), `ARGOS_HOME`
(`paths.home`), `ARGOS_VAULT` (`paths.vault`) y `ARGOS_COMPOSE_DIR` (`paths.compose`). Una
variable en blanco no está puesta: no pisa nada.

**Las excepciones que se mantienen.** `ARGOS_CONFIG` sigue eligiendo **qué archivo** se lee y
`ARGOS_HOME` sigue decidiendo dónde vive el archivo por defecto. Eso ocurre **antes** de leer, no
es un override de campo: por eso `ARGOS_CONFIG` no está en la tabla.

**El costo, y cómo se paga.** `config set` sobre una clave que una variable pisa escribe el
archivo sin efecto mientras la variable esté exportada. El comando avisa a stderr:

```
aviso: ARGOS_HOME pisa paths.home en este entorno; el archivo no tendrá efecto hasta que la variable no esté
```

No bloquea la escritura. Para que el archivo no congele el valor del despliegue, `config set`
escribe desde `LoadStored` (el archivo y los defaults, **sin** entorno): lo que el usuario escribió
es lo que queda en el archivo.

**El archivo tampoco se congela.** Guardar la configuración efectiva metía el valor del
despliegue en el `config.yaml`: `init` escribía `qdrant.url: qdrant:6334` aunque el archivo
dijera `127.0.0.1:6334`, y lo mismo `db create` y `models use`. Los tres guardan ahora la
vista guardada (`LoadStored`: el archivo y los defaults, sin entorno) más lo que el comando
cambió (`ffba67a`).

**Tests.** `TestLoadEnvironmentOverridesFile` (el que afirmaba la precedencia vieja se invirtió y
renombró), `TestLoadEnvironmentOverridesEachKey` (las 7 claves), `TestArgosConfigStillChoosesTheFile`,
`TestLoadKeepsEnvironmentWhenFileOmitsTheKey`, `TestLoadIgnoresABlankEnvironment`,
`TestLoadStoredIgnoresTheEnvironment`, `TestDefaultIgnoresTheEnvironment`,
`TestComposeDefaultIgnoresTheEnvironment` y `TestVaultDefaultIgnoresTheEnvironment` (los tres
últimos son los invertidos de los que fijaban que `Default()` leía el env).
Del lado del CLI: `TestConfigSetWarnsWhenTheEnvironmentPinsTheKey`,
`TestConfigSetDoesNotWarnWhenNoVariablePinsTheKey` y
`TestConfigSetDoesNotFreezeTheEnvironmentInTheFile`.

**Motivo técnico.** Invertir la precedencia es cambiar la semántica de `Load()`, que es
API pública: hoy `argosctl config set paths.home X` escribe el archivo y el archivo
gana; con `env > archivo`, esa escritura quedaría sin efecto siempre que `ARGOS_HOME`
esté exportada en el shell. El cambio además tiene que coordinarse con `cmd/argosctl`,
`cmd/argosd` y `compose.yaml`, que hoy cuentan con el orden actual.

**Opción escrita.** Re-derivar el env **después** del unmarshal (env > archivo >
default), dejando el env como override de despliegue y el archivo como estado
persistido. Eso exige una decisión explícita sobre `config set` (¿avisa que hay un env
que pisa?) y una pasada por `docs/cli.md`.

**Estado de la documentación.** La precedencia está escrita en el `README.md` de este módulo (§1)
y en `docs/cli.md`: **env > archivo > default**.

```go
func Load(path string) (Config, error) {
    cfg := Default()                              // 161: el env ya se leyó acá
    data, err := os.ReadFile(path)
    ...
    if err := yaml.Unmarshal(data, &cfg); err != nil {  // 169: el archivo pisa encima
```

`Default()` consulta el env (`ARGOS_QDRANT_URL`, `ARGOS_SERVICE_URL`, `ARGOS_LAYOUT_URL`,
`ARGOS_LAYOUT`, `ARGOS_HOME`, `ARGOS_VAULT`, `ARGOS_COMPOSE_DIR`) y arma el struct. Después
`yaml.Unmarshal` **escribe sobre ese mismo struct**: las claves presentes en el documento
reemplazan el valor que venía del env; las ausentes lo conservan.

Resultado (estado anterior): **el archivo ganaba al env**. Consecuencia concreta y fácil de
surprising:

```bash
export ARGOS_QDRANT_URL=http://qdrant:6334
# config.yaml contiene:  qdrant: {url: 127.0.0.1:6334}
# → cfg.Qdrant.URL == "127.0.0.1:6334"  (el archivo, no el env)
```

Lo mismo con `paths.home`: `ARGOS_HOME=/mnt/datos/argos` + `paths.home: /srv/argos` en el
archivo → `cfg.Paths.Home == "/srv/argos"`, **aunque** el archivo se haya leído desde
`/mnt/datos/argos/config.yaml`. El home del estado y el home desde el que se leyó la
config son distintos.

**Hoy (después de `f636f9f`)** ese ejemplo da `cfg.Qdrant.URL == "qdrant:6334"` y
`cfg.Paths.Home == "/mnt/datos/argos"`: la variable manda.

**Por qué importa.** La convención habitual (y la que el resto del stack asume) es que el
env pisa al archivo, para que el despliegue pueda sobreescribir la config sin editar el
disco. Acá es al revés: en Docker, `compose.yaml` setea `ARGOS_HOME` y `ARGOS_VAULT`
(`compose.yaml:56-57`, `91-94`) precisamente para que ganen sobre lo que haya en el
`config.yaml` montado — y no ganan.

La **única** excepción donde el env sí pisa al archivo es la *ruta* del archivo:
`ARGOS_CONFIG` (`config.go:149`) decide cuál se lee, y `ARGOS_HOME` decide dónde vive por
default (`config.go:152`).

**Por qué era un bug de contrato:** el código era coherente consigo mismo y no había test que
afirmara lo contrario; faltaba la documentación. Como el dueño decidió que el entorno gane,
el contrato cambió: `f636f9f` invierte la precedencia y coordina `argosctl`, `argosd` y el
compose.

**Fix.** Re-derivar el env **después** del unmarshal (hecho: `f636f9f`), con la tabla
`envOverrides` y `applyEnv()`. `config set` avisa cuando una variable pisa la clave escrita
(`c95ebb9`).

**Tests que lo fijan.** `TestLoadEnvironmentOverridesFile` y
`TestLoadEnvironmentOverridesEachKey` (`internal/config/config_paths_test.go`): el entorno gana
sobre el archivo, clave por clave.

---

## BUG-6 — `paths.vault` no se valida

**Severidad: LOW**
**`internal/config/config.go:206-259`** (la ausencia de un check)

**Estado: ARREGLADO** — commit `ceadb28`.

**Qué cambió.** `Validate()` ahora exige `paths.vault` no vacío y absoluto, con los
mismos mensajes que la home (`paths.vault is required`, `paths.vault must be absolute,
got %q`). `paths.compose` también: un valor **no vacío** tiene que ser absoluto (un
compose relativo escribiría el `.env` en un directorio que no existe). El compose
**vacío** sigue siendo legal: significa "no hay checkout" y `argosctl init` salta ese
paso.

**Tests.** `TestValidateRejectsEveryBadValue` (casos `empty vault`, `relative vault`,
`relative compose`) y `TestValidateAcceptsAnAbsoluteVaultAndAnEmptyCompose`.

`Validate()` comprueba que `Paths.Home` sea absoluta, pero `Paths.Vault` no se chequea: puede
ser relativa, vacía, o un archivo. `Paths.Compose` tampoco.

**Qué se rompe.** Un `paths.vault: ~/Knowledge` en el archivo no se expande (no hay
expansión de `~` — ver más abajo) y queda como la cadena literal `~/Knowledge`. La
configuración valida, `argosctl index` proceeds, y el error aparece tres capas más abajo,
cuando el indexer intenta listar el directorio y no lo encuentra.

`paths.home` da un error claro y temprano; `paths.vault` da un error tarde y confuso. La
asimetría no es intencional: `Validate()` no la menciona.

**Por qué importa.** El corpus es la entrada del sistema. Una ruta de vault mal escrita
debería ser rechazada en el mismo lugar y con el mismo rigor que el home.

**Fix.** Agregar a `Validate()`: `paths.vault` no vacío y absoluto, con el mismo mensaje
que `paths.home`.

---

## BUG-7 — `Load()` con archivo inexistente no valida los defaults

**Severidad: LOW**
**`internal/config/config.go:163-165`**

**Estado: ARREGLADO** — commit `02eb9f3`.

**Qué cambió.** `Load()` valida los defaults también en la rama de "archivo
inexistente": el config devuelto es válido siempre, y un `ARGOS_HOME` relativo falla
ahí y no tres capas más abajo. El mensaje es el de siempre (`paths.home must be
absolute, got %q`).

**Test.** `TestLoadMissingFileValidatesTheDefaults` (el que documentaba el
comportamiento viejo se invirtió). De paso, `TestDefaultIsValid` y
`TestLoadMissingReturnsDefaults` fijan `HOME` y limpian el env: antes dependían del
shell del desarrollador.

```go
if errors.Is(err, os.ErrNotExist) {
    return cfg, nil        // vuelve antes de cfg.Validate()
}
```

`Load` salta `Validate()` cuando el archivo no existe. Los defaults son válidos *casi*
siempre, pero no siempre: con `ARGOS_HOME=relative/path`, `Default()` produce un `Paths.Home`
relativo, `Load` lo devuelve sin quejarse, y el mismo config falla en `Save`
(`config.go:180`) o en `Validate()`.

**Qué se rompe.** El mismo config es "válido" cuando se lee y "inválido" cuando se
escribe. Depende de si el archivo existe.

**Por qué importa.** `argosctl init` llama `Load` y después `Save` (`cmd/argosctl/main.go:177-203`):
con `ARGOS_HOME` relativo, `init` lee los defaults sin error, muta, y falla en el `Save` con
un mensaje que no dice de dónde salió el valor malo.

**Fix.** Validar también en la rama de "no existe" (o devolver el error de `Validate()`
como envoltura). Nota: el default con `Paths.Home == ""` (sin `$HOME`) también es inválido
hoy — `Validate()` lo rechazaría con `paths.home is required`, lo cual es correcto.

**Test que lo fijaba (antes).** `TestLoadMissingFileSkipsValidation` documentaba el
comportamiento viejo; hoy es `TestLoadMissingFileValidatesTheDefaults` y exige el error
de validación.

---

## BUG-8 — Las claves YAML desconocidas se ignoran en silencio

**Severidad: LOW**
**`internal/config/config.go:169`**

**Estado: ARREGLADO** — commit `3c74cb5`.

**Qué cambió.** `Load()` decodifica con `KnownFields(true)`: una clave desconocida
falla el parseo, con el mensaje de siempre (`parse config <ruta>: ...`) que ya decia el
nombre del archivo y el error de yaml. Un archivo **vacío** sigue valiendo (se queda con
los defaults) y un archivo con **dos documentos** YAML ahora es un error en vez de que
se ignorara el segundo.

**Tests.** `TestLoadRejectsUnknownKeys` (el que documentaba el comportamiento viejo se
invirtió), `TestLoadAcceptsAnEmptyFile` y `TestLoadRejectsTwoDocuments`.

```go
if err := yaml.Unmarshal(data, &cfg); err != nil {
```

`yaml.Unmarshal` sin `decoder.KnownFields(true)` ignora las claves que no conoce. Una
errata (`chuncking:` en vez de `chunking:`) no da error: la sección queda con su default y
el usuario cree que la configuró.

**Qué se rompe.** Configuración que no se aplica, sin señal. Es la peor clase de bug de
config: el usuario leyó su archivo, creyó que estaba bien y el sistema hace otra cosa.

**Por qué importa.** `config.yaml` es un archivo que el usuario escribe a mano. La
vulnerabilidad a erratas es alta y el costo de detectarlas es cero: `yaml.Decoder` con
`KnownFields(true)` devuelve un error en el parseo, y el mensaje de `Load` ya está
preparado para eso (`parse config %s: %w`).

**Fix.** Usar `yaml.NewDecoder(bytes.NewReader(data))` + `dec.KnownFields(true)` +
`dec.Decode(&cfg)`.

**Test que lo fijaba (antes).** `TestLoadIgnoresUnknownKeys` documentaba el
comportamiento viejo; hoy es `TestLoadRejectsUnknownKeys` y exige el error de parseo.

---

## BUG-9 — No hay expansión de `~`

**Severidad: LOW**
**`internal/config/config.go`** (todo el archivo: 0 ocurrencias de handling de `~`)

**Estado: ARREGLADO** — commit `8864648`.

**Qué cambió.** `expandTilde()` convierte un `~` inicial en el home del usuario, en los
tres paths (`home`, `vault`, `compose`) y en los overrides por env (`ARGOS_HOME`,
`ARGOS_VAULT`, `ARGOS_COMPOSE_DIR`). La expansión ocurre **antes** de `Validate()`, así
que la ruta validada y la ruta usada son la misma. Sólo se expande `~` o `~/...`:
`~user/x` no se toca y sigue siendo relativo (y `Validate()` lo rechaza, como antes).

**Tests.** `TestLoadExpandsTildeInThePathFields`, `TestDefaultHomeExpandsATilde`,
`TestExpandTildeLeavesTheOtherPathsAlone` y `TestExpandTildeKeepsThePathWhenTheHomeIsUnknown`.
`Validate()` por sí solo sigue sin expandir (recibe un `Config` ya construido): el test
que exigía que `~/Services/argos` no validara sigue en pie, con el comentario aclarado.

Verificado: `rg '"~"' --type go` sobre el repo → 0 resultados fuera de este módulo. No
existe ninguna función de expansión.

**Qué se rompe.** Un `paths.home: ~/Services/argos` en el archivo es rechazado por
`Validate()` con `paths.home must be absolute, got "~/Services/argos"`
(`config.go:210-212`). El mensaje es correcto pero no explica la causa: el usuario puso
una `~` y el error le habla de "absoluta" sin mencionar la `~`.

Los defaults no necesitan expansión: se construyen con `os.UserHomeDir()` +
`filepath.Join`, así que ya son absolutos.

**Por qué importa.** Es una aspereza, no una rotura. La `~` es la forma natural de escribir
una ruta en un archivo de configuración, y el error no es autoexplicativo.

**Fix.** Una de dos: (a) expandir `~` al principio de `Load` para los campos de ruta;
(b) mejorar el mensaje: `paths.home must be absolute (a leading "~" is not expanded), got %q`.

**Test que lo fijaba (antes).** `TestValidateAcceptsATildePathOnlyAsNonAbsolute` sigue en
pie (la expansión es de `Load()`, no de `Validate()`); la expansión nueva la fijan
`TestLoadExpandsTildeInThePathFields` y `TestDefaultHomeExpandsATilde`.

---

## BUG-10 — `ARGOS_HOME` relativo pasa `defaultHome()` y rompe `FilePath()`

**Severidad: LOW**
**`internal/config/config.go:268-276`**

**Estado: ARREGLADO** — commit `1dbdb87`.

**Qué cambió.** `FilePath()` falla con `the home directory must be absolute, got %q` si
la raíz no es absoluta, y `Home()` devuelve `""` en ese caso (como ya hacía cuando no se
puede resolver el home). Un `ARGOS_HOME` relativo ya no produce ninguna ruta que dependa
del directorio de trabajo.

**Tests.** `TestFilePathRejectsARelativeArgosHome` y `TestHomeIsEmptyWithARelativeArgosHome`.
El valor crudo sigue llegando a `Validate()` por `Default()`, así que el error del
config sigue siendo preciso (`paths.home must be absolute`).

```go
func defaultHome() string {
    if dir := os.Getenv("ARGOS_HOME"); dir != "" {
        return dir              // sin verificar que sea absoluta
    }
    ...
}
```

`ARGOS_HOME=relative/dir` se devuelve tal cual. `Home()` lo propaga sin error, y
`FilePath()` construye `relative/dir/config.yaml` — una ruta **relativa al CWD**, que
depende de dónde se corrió el binario.

**Qué se rompe.** El mismo `ARGOS_HOME` produce rutas distintas según el directorio de
trabajo. `argosctl` y `argosd` arrancados desde directorios distintos no comparten estado
— que es exactamente lo que `ARGOS_HOME` promete evitar.

`Validate()` sí rechaza un `paths.home` relativo (`config.go:210`), pero esa validación
**no corre** en la rama de "archivo inexistente" (BUG-7), así que el valor relativo se
propaga hasta el `Save`, donde el error dice "paths.home must be absolute" sin mencionar
que vino del env.

**Por qué importa.** `ARGOS_HOME` es la variable que el compose define
(`compose.yaml:56-57`) y la que el usuario exporta para mover el estado a otro disco. Un
valor relativo no es un error de tipeo raro: es lo que pasa si alguien copia un comando
de la documentación que usa `~/` sin expandirse.

**Fix.** `defaultHome()` debería devolver `""` (o el error) si `ARGOS_HOME` no es
absoluta, para que el fallo aparezca en `FilePath()` — donde ya hay un mensaje
("cannot resolve the home directory") — y no tres capas más abajo.

**Test que lo fija.** `TestLoadMissingFileSkipsValidation` documenta la propagación
actual; `TestValidateRejectsEveryBadValues` (subtest "relative home") cubre el rechazo.

---

## BUG-11 — `index.dims` acepta valores que ningún modelo del catálogo puede producir

**Severidad: LOW**
**`internal/config/config.go:237-239`**

**Estado: ARREGLADO** — commit `d5e84c1`.

**Qué cambió.** El techo de `index.dims` es 1024, que es la dimensión más grande que
produce cualquier modelo del catálogo (`internal/registry/catalog.yaml`: `qwen3-embed-0.6b`
→ 1024, `bge-m3` → 1024, los otros 768). El mensaje anterior afirmaba una verdad falsa
(`8192` no aparece en ninguna parte del catálogo) y el validador aceptaba valores que
sólo podían fallar después, en `EnsureCollection`, con un error de Qdrant.

El catálogo no se puede importar desde acá (`internal/registry` importa
`internal/config`: sería un ciclo de imports), así que el techo vive como constante
`maxCatalogDims` y un test en el **paquete externo** (`catalog_bounds_test.go`) lee el
catálogo real y verifica que el techo coincide: si el catálogo crece, el test falla y
obliga a actualizar la constante.

**Tests.** `TestValidateRejectsDimsAboveTheCatalogMax` (externo) y
`TestValidateAcceptsTheBoundaries` (el que fijaba 8192 como valor válido se invirtió:
1024 se acepta, 1025 no).

**Lo que queda fuera.** Validar `cfg.Index.Dims` contra el modelo **elegido**
(`catalog.Get(cfg.Defaults.Embedding).Specs.Dims`) es de `cmd/argosctl`, que ya tiene el
catálogo a mano: ahí corresponde.

```go
if c.Index.Dims > 8192 {
    return fmt.Errorf("index.dims is larger than any catalog model (%d)", c.Index.Dims)
}
```

El mensaje afirma que 8192 es el techo de cualquier modelo del catálogo. **No lo es**: el
modelo más grande del catálogo tiene 1024 dims (`internal/registry/catalog.yaml:19`:
`qwen3-embed-0.6b` → `dims: 1024`, `default_dims: 512`; los otros embedding: 1024, 768,
768). `8192` no aparece en ninguna parte del catálogo — parece un round number genérico.

**Qué se rompe.** `index.dims: 4096` pasa `Validate()` y falla después, en
`EnsureCollection` (`cmd/argosctl/main.go:1803`), con el error de Qdrant en vez de un
error de configuración. El `index.dims` que el usuario escribió es legal según el validador
e ilegal según la realidad.

**Por qué importa.** El validador promete "rechaza valores que fallarían después con un
error confuso" (`config.go:205`). Acá acepta un valor que falla después con un error
confuso — exactamente lo que el validador debería evitar.

**Por qué `Validate()` no puede saberlo.** `internal/registry` **importa** `internal/config`
(`internal/registry/catalog.go:295` usa `config.Home()`), así que `config` no puede importar
`registry` sin ciclo. La validación cruzada con el catálogo tiene que vivir en otro lado
(`argosctl` ya tiene el catálogo a mano en `cmd/argosctl/main.go:1430-1436`).

**Fix.** Bajar el techo a 1024 (o al máximo real del catálogo), y/o validar
`cfg.Index.Dims` contra `catalog.Get(cfg.Defaults.Embedding).Specs.Dims` en `argosctl`,
que es donde ya se resuelve el modelo.

---

## BUG-12 — `index.dims: 0` y `defaults.embedding` no tienen una relación que se pueda verificar

**Severidad: LOW** (es una pregunta, no una rotura)
**`internal/config/config.go:139`** y **`config.go:127-130`**

**Estado: ARREGLADO** — commit `a99e4b8`.

**Qué cambió.** La relación dejó de ser sólo convención: un test en el paquete externo
(`catalog_bounds_test.go`) la verifica contra el catálogo real — `index.dims` del default
sigue siendo 0 (la dimensión la pone el modelo), `defaults.embedding` existe en el
catálogo y es un embedding, y sus dims efectivas caen dentro del techo que impone
`Validate()`. Un cambio de `defaults.embedding` se nota en la suite y no en la creación
de la colección.

**Tests.** `TestDefaultEmbeddingIsCoherentWithTheCatalog`.

**Lo que queda fuera.** El desalineo de una base **ya creada** (cambiar el modelo
después de indexar deja la colección con las dims viejas) se detecta en
`cmd/argosctl`, que ya avisa con `warnDefaultDims`; no es de este paquete.

El encargo pedía verificar si los defaults de `Index.Dims` y `Defaults.Embedding` son
coherentes entre sí. **Lo son**, pero sólo por convención:

- `Defaults.Embedding = "qwen3-embed-0.6b"` → `EffectiveDims()` = `default_dims` = **512**
  (`internal/registry/catalog.go:87-94`, `catalog.yaml:19-20`).
- `Index.Dims = 0` significa "usar la dimensión por defecto del modelo" (`config.go:65-67`),
  que se resuelve en `effectiveDims` (`cmd/argosctl/main.go:1574-1579`).

O sea: la colección por defecto se crea con 512 dims, que es lo que produce el modelo por
defecto. Coherente. Pero nada en `Validate()` lo ata: un `defaults.embedding` de otro
modelo con otra dimensión no produce ningún error de configuración — la colección vieja
queda con las dims de antes y la búsqueda falla.

**La evidencia de que esto pasa en la vida real** está en `warnDefaultDims`
(`cmd/argosctl/main.go:1541-1543`):

> "warnDefaultDims catches the common case after `models use`: the default collection was
> built with another model/dimension, so a plain `search` without --db will fail even though
> the model itself is fine."

Ese comentario describe exactamente el síntoma de BUG-2 con otra causa: después de
`argosctl models use <otro-modelo>`, la colección por defecto queda desalineada y la
búsqueda sin `--db` falla. El código ya lo anticipa con un aviso, lo cual confirma que el
default de `index.collection` es una noción suelta: **no apunta a ninguna colección que el
sistema cree jamás**.

**Fix.** Documentar (hecho en el `README.md`) que `index.dims: 0` significa "el default del
modelo" y que cambiar `defaults.embedding` después de crear la base exige recrear la
colección.

---

## Resumen

## Resumen

| # | Bug | Severidad | Ubicación | Estado | Commit |
|---|---|---|---|---|---|
| BUG-3 | `paths.compose` apuntaba a `~/Documents/Github/argos`, que no existe | HIGH | `config.go:409` | **ARREGLADO** | `4a50706`, `19dc40f` |
| BUG-2 | `index.collection` = `argos_vault` no corresponde a ninguna base | MEDIUM | `config.go:175` | **ARREGLADO** | `9ae8c11` |
| BUG-5 | La precedencia real era `archivo > env > default` | MEDIUM | `config.go:172` | **ARREGLADO** | `f636f9f`, `c95ebb9`, `ffba67a` |
| BUG-4 | `resources.pause_at_pct` no lo lee nadie | LOW | `config.go:109` | **ARREGLADO** | `88409cc` |
| BUG-6 | `paths.vault` no se validaba | LOW | `config.go:254` | **ARREGLADO** | `ceadb28` |
| BUG-7 | `Load()` no validaba cuando el archivo no existe | LOW | `config.go:172` | **ARREGLADO** | `02eb9f3` |
| BUG-8 | Las claves YAML desconocidas se ignoraban en silencio | LOW | `config.go:204` | **ARREGLADO** | `3c74cb5` |
| BUG-9 | No había expansión de `~` | LOW | `config.go:352` | **ARREGLADO** | `8864648` |
| BUG-10 | `ARGOS_HOME` relativo no se rechazaba | LOW | `config.go:157` | **ARREGLADO** | `1dbdb87` |
| BUG-11 | `index.dims` aceptaba hasta 8192, pero el catálogo llega a 1024 | LOW | `config.go:24` | **ARREGLADO** | `d5e84c1` |
| BUG-12 | `index.dims: 0` y `defaults.embedding` no estaban atados | LOW | `config.go:139` | **ARREGLADO** | `a99e4b8` |

**9 ARREGLADOS, 2 PROPUESTAS, 0 ACEPTADOS.** Cada ARREGLADO tiene su test y su commit;
cada PROPUESTA tiene escrito por qué no se puede cerrar acá y cuál es la opción.

Los `archivo:línea` de arriba son los de **después** de los cambios. Los originales de
cada entrada (antes del arreglo) están en el texto de la entrada.

### Verificación

```bash
go build ./...                                  # exit 0
go test ./internal/config/ -count=1             # ok
go test ./... -count=1                          # 24 paquetes ok, 0 FAIL
go vet ./internal/config/                       # limpio
gofmt -l internal/config/                       # limpio
go test ./internal/config/... -cover -count=1   # coverage: 96.2% of statements
```
