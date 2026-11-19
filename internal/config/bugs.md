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

**Test que lo fija.** `TestDefaultComposePointsAtTheOldRepoPath`
(`internal/config/config_paths_test.go`) — pinea el literal actual, así que el fix obliga a
actualizar el test a propósito.

---

## BUG-2 — `index.collection` por defecto no corresponde a ninguna base

**Severidad: MEDIUM**
**`internal/config/config.go:139`** (consumo en `internal/service/engine.go:169`)

```go
Index: Index{Collection: "argos_vault", Dims: 0, Quantization: "int8"},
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

**Test que lo fija.** El nombre derivado se documenta en `README.md` y en
`bugs.md`; el default actual está pineado por `TestDefaultIsValid` (heredado).

---

## BUG-4 — `resources.pause_at_pct` es configuración muerta

**Severidad: LOW**
**`internal/config/config.go:109`** (default en `config.go:141`, validación en `config.go:255`)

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

## BUG-5 — La precedencia real es `archivo > env > default`, no al revés

**Severidad: MEDIUM**
**`internal/config/config.go:160-176`**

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

Resultado: **el archivo gana al env**. Consecuencia concreta y fácil de surprising:

```bash
export ARGOS_QDRANT_URL=http://qdrant:6334
# config.yaml contiene:  qdrant: {url: 127.0.0.1:6334}
# → cfg.Qdrant.URL == "127.0.0.1:6334"  (el archivo, no el env)
```

Lo mismo con `paths.home`: `ARGOS_HOME=/mnt/datos/argos` + `paths.home: /srv/argos` en el
archivo → `cfg.Paths.Home == "/srv/argos"`, **aunque** el archivo se haya leído desde
`/mnt/datos/argos/config.yaml`. El home del estado y el home desde el que se leyó la
config son distintos.

**Por qué importa.** La convención habitual (y la que el resto del stack asume) es que el
env pisa al archivo, para que el despliegue pueda sobreescribir la config sin editar el
disco. Acá es al revés: en Docker, `compose.yaml` setea `ARGOS_HOME` y `ARGOS_VAULT`
(`compose.yaml:56-57`, `91-94`) precisamente para que ganen sobre lo que haya en el
`config.yaml` montado — y no ganan.

La **única** excepción donde el env sí pisa al archivo es la *ruta* del archivo:
`ARGOS_CONFIG` (`config.go:149`) decide cuál se lee, y `ARGOS_HOME` decide dónde vive por
default (`config.go:152`).

**Por qué no es un bug de código sino de contrato:** el código es coherente consigo mismo
y no hay test que afirme lo contrario. Lo que falta es la documentación. Por eso se
reporta acá y no se "arregla" — cambiar la precedencia es un cambio de comportamiento que
tocaría `argosctl`, `argosd` y el compose.

**Fix.** Documentar la precedencia real en el `README.md` del módulo y en `docs/cli.md`
(hecho en este trabajo). Si se quiere la convención habitual, hay que re-derivar el env
**después** del unmarshal, no antes.

**Test que lo fija.** `TestLoadFileOverridesEnvironment` y
`TestLoadKeepsEnvironmentWhenFileOmitsTheKey`
(`internal/config/config_paths_test.go`): ambos lados de la precedencia, con nombres que
dicen qué se espera.

---

## BUG-6 — `paths.vault` no se valida

**Severidad: LOW**
**`internal/config/config.go:206-259`** (la ausencia de un check)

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

**Test que lo fija.** `TestLoadMissingFileSkipsValidation`
(`internal/config/config_paths_test.go`): documenta el comportamiento actual (no valida) y
comprueba que el config devuelto **no** valida.

---

## BUG-8 — Las claves YAML desconocidas se ignoran en silencio

**Severidad: LOW**
**`internal/config/config.go:169`**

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

**Test que lo fija.** `TestLoadIgnoresUnknownKeys`
(`internal/config/config_paths_test.go`): documenta el comportamiento actual (ignora la
clave y queda el default).

---

## BUG-9 — No hay expansión de `~`

**Severidad: LOW**
**`internal/config/config.go`** (todo el archivo: 0 ocurrencias de handling de `~`)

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

**Test que lo fija.** `TestValidateAcceptsATildePathOnlyAsNonAbsolute`
(`internal/config/config_paths_test.go`).

---

## BUG-10 — `ARGOS_HOME` relativo pasa `defaultHome()` y rompe `FilePath()`

**Severidad: LOW**
**`internal/config/config.go:268-276`**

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

| # | Bug | Severidad | Ubicación | Estado |
|---|---|---|---|---|
| BUG-3 | `paths.compose` apunta a `~/Documents/Github/argos`, que no existe | HIGH | `config.go:317` | Abierto, verificado |
| BUG-2 | `index.collection` = `argos_vault` no corresponde a ninguna base | MEDIUM | `config.go:139` | Abierto, verificado |
| BUG-5 | La precedencia real es `archivo > env > default` | MEDIUM | `config.go:160-176` | Documentado en este trabajo |
| BUG-4 | `resources.pause_at_pct` no lo lee nadie | LOW | `config.go:109` | Abierto, verificado |
| BUG-6 | `paths.vault` no se valida | LOW | `config.go:206-259` | Abierto, verificado |
| BUG-7 | `Load()` no valida cuando el archivo no existe | LOW | `config.go:163-165` | Abierto, verificado |
| BUG-8 | Las claves YAML desconocidas se ignoran en silencio | LOW | `config.go:169` | Abierto, verificado |
| BUG-9 | No hay expansión de `~` | LOW | todo el módulo | Abierto, verificado |
| BUG-10 | `ARGOS_HOME` relativo no se rechaza | LOW | `config.go:268-276` | Abierto, verificado |
| BUG-11 | `index.dims` acepta hasta 8192, pero el catálogo llega a 1024 | LOW | `config.go:237-239` | Abierto, verificado |
| BUG-12 | `index.dims: 0` y `defaults.embedding` no están atados por el validador | LOW | `config.go:139` | Documentado en este trabajo |

Ningún fix aplicado: el encargo era sólo documentación y tests. `config.go` no se tocó.
