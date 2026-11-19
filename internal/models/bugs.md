# `internal/models` — bugs y refactors

Severidad: **ALTO** (rompe el producto o deja el disco en estado incorrecto),
**MEDIO** (el sistema miente o pierde trabajo), **BAJO** (limpieza o doc).

Cada entrada: dónde, qué se rompe, por qué importa y cómo se reproduce.

---

## ALTO — BUG-4: `Verify` no verifica nada en los modelos sin pin

**Estado:** ✅ **arreglado** — `Verify` devuelve `UnpinnedFilesError` (envuelve `ErrUnpinned`) nombrando los archivos que el catálogo no fija, en vez de darlos por buenos. Cubierto por 5 tests en `store_fixes_test.go`.
**Dónde:** `internal/models/store.go:307-309` (el `continue` que saltea los
archivos sin `sha256`).

**Qué se rompe:** `Verify` recorre los archivos y compara el hash con el del
catálogo, pero **se saltea los que no tienen `sha256`**:

```go
for _, f := range files {
    if f.SHA256 == "" {
        continue          // ← archivo sin pin: no se comprueba nada
    }
    ...
}
```

En el catálogo real, `bge-m3` y `embeddinggemma-300m` **no tienen ningún
pin** (`internal/registry/catalog.yaml`: `sha256: ""` en los tres archivos de
cada uno). Para esos modelos `Verify` devuelve `nil` sin haber leído un solo
byte.

**Por qué importa:** `argosctl models verify` es la puerta de integridad que
el usuario consulta cuando suspecta que una instalación se corrompió. Para la
mitad del catálogo devuelve "ok" sin comprobar nada. Es peor que no tener el
comando, porque el usuario deja de sospechar.

**Cómo se reproduce:** instalar `bge-m3` (con `AllowUnpinned`), pisar
`model.onnx` con basura y correr `argosctl models verify bge-m3` → sale
"verificado".

**Fix propuesto:** `Verify` debería fallar si **ningún** archivo tiene pin
(`ErrUnpinned`), y avisar por archivo sin pin en vez de saltearlo en
silencio. El store no debería poder afirmar integridad sobre algo que no
verificó.

---

## ALTO — BUG-5: `DiscoverRuntime` ordena las versiones por texto

**Dónde:** `internal/embed/ort.go:87-99` (el `sort.Strings(matches)` de la
línea 94). **No es de este módulo** — está en `internal/embed` — pero se
documenta acá porque el store comparte la misma raíz `$ARGOS_HOME` y el
runtime se despliega junto a los modelos.

**Qué se rompe:** la búsqueda del runtime ordena los candidatos
alfabéticamente y se queda con el último:

```go
matches, _ := filepath.Glob(filepath.Join(home, "runtime", "onnxruntime-*", "lib", "libonnxruntime.so"))
if len(matches) > 0 {
    sort.Strings(matches)
    return matches[len(matches)-1]   // ← el "mayor" alfabético
}
```

Alfabéticamente `"1.9" > "1.10"`, así que con las dos versiones instaladas
gana la **1.9**. Comprobado:

```
sort.Strings(["onnxruntime-1.10/…", "onnxruntime-1.9/…"])[last] = onnxruntime-1.9
sort.Strings(["onnxruntime-1.29/…", "onnxruntime-1.31/…"])[last] = onnxruntime-1.31
```

`1.29` vs `1.31` funciona por casualidad (mismo número de dígitos); `1.9` vs
`1.10` falla.

**Por qué importa:** el binding `onnxruntime_go v1.38.0` pide **API 31**, o
sea ONNX Runtime 1.31+. Con la 1.9 elegida, el arranque falla con
`The requested API version [31] is not available, only API versions [1, 29]`,
un error que habla de la API y no de "había dos versiones y elegí la
mala". Ver `internal/embed/bugs.md`, que ya lo registra.

**Cómo se reproduce:** crear dos directorios
`$ARGOS_HOME/runtime/onnxruntime-1.9/lib/libonnxruntime.so` y
`…-1.10/lib/libonnxruntime.so` y llamar `embed.DiscoverRuntime(home)`.

**Fix propuesto:** parsear la versión del nombre del directorio y comparar
numéricamente por segmentos. Un test con dos versiones en un `home`
temporal lo cubre entero, sin modelo y sin red.

**Estado:** pendiente en la rama del módulo `embed`. Acá no se toca código
ajeno.

---

## MEDIO — BUG-1: el commit no es atómico aunque el comentario diga que lo es

**Dónde:** `internal/models/store.go:177-185` (el commit) contra el comentario
de `store.go:87-88` y el doc del paquete (`store.go:5-6`).

**Qué se rompe.** El doc promete:

> Nothing is written outside `<dir>/.tmp` until all files verify. The rename of
> the temp directory is the commit point.

El código no renombra ningún directorio: renombra **archivo por archivo**:

```go
for _, f := range m.Files {
    if err := os.Rename(filepath.Join(tmp, f.Dest), filepath.Join(dir, f.Dest)); err != nil {
        return fmt.Errorf("commit %s: %w", f.Dest, err)
    }
}
if err := os.Rename(filepath.Join(tmp, "installed.json"), filepath.Join(dir, "installed.json")); err != nil {
    return fmt.Errorf("commit record: %w", err)
}
```

Un rename por archivo es atómico, pero **la secuencia no lo es**. Si el
proceso muere entre el rename del archivo 1 y el del archivo 2, el directorio
final queda con una mezcla.

**Por qué importa:** la propiedad que de verdad importa sí se sostiene —
`installed.json` se mueve **último**, así que un corte no deja un modelo que
"parezca instalado" (`Status` devuelve `false`). Pero:

1. Quedan archivos sueltos en `<dir>/` que ocupan cientos de MB y que
   `argosctl models list` no explica.
2. **Si el modelo ya estaba instalado y se re-instala**, el `installed.json`
   viejo sobrevive al corte (el commit nuevo nunca llegó a tocarlo).
   `Status` sigue reportando "instalado", con el `sha256` y el
   `installed_at` de la versión anterior, mientras los pesos ya están a medio
   cambiar. El sistema cree que hay un modelo íntegro y hay medio modelo.
3. Un `.tmp/` con archivos a medias se limpia con `defer`, pero ese `defer`
   no corre si el proceso muere de golpe.

**Cómo se reproduce:** re-instalar un modelo ya instalado y matar el proceso
entre commits (o simularlo con un `Rename` que falle). Verificado en disco:
`installed.json` viejo + pesos nuevos.

**Fix propuesto:** commitear con **un** rename de directorio
(`os.Rename(tmp, dir)`), que sí es atómico, o escribir el registro **primero**
con un campo `complete: false` y ponerlo en `true` al final. La segunda es
menos invasiva y no rompe el layout.

---

## MEDIO — BUG-2: `installed.json` mezcla el hash de un archivo con el tamaño de todos

**Dónde:** `internal/models/store.go:161-168`.

**Qué se rompe:**

```go
rec := Installed{
    ID:          m.ID,
    Task:        m.Task,
    SHA256:      m.Files[0].SHA256,   // ← el hash del PRIMER archivo
    SizeBytes:   total,               // ← la suma de TODOS los archivos
    InstalledAt: time.Now().UTC(),
    Source:      m.Files[0].URL,      // ← la URL del PRIMER archivo
}
```

`sha256` y `source` son del primer archivo; `size_bytes` es el total. Con un
modelo de dos archivos (`model.onnx` + `tokenizer.json`), el registro dice
"sha256 = X, 596 MB" donde X es el hash de un archivo de 585 MB y los 596 MB
son dos archivos. **El hash no es del modelo, es de una parte, y no hay
ningún campo que diga cuál.**

**Por qué importa:** cualquier consumidor que use el registro como
"identidad del modelo" (un cache, un índice de qué hay instalado, un
`argosctl models show`) compara hashes que no son comparables entre modelos.
Y `SizeBytes` no se puede comparar con ningún hash de forma consistente.

**Cómo se reproduce:** instalar un modelo de dos archivos y leer
`installed.json`: el `sha256` de `model.onnx` con un `size_bytes` que incluye
`tokenizer.json`.

**Fix propuesto:** `sha256` como mapa `dest → hash`, o eliminarlo del
registro y dejar que `Verify` sea la única fuente de verdad (que es como
está implementado hoy en el resto del código).

---

## MEDIO — BUG-3: "instalado" es un metadato, no un hecho

**Dónde:** `internal/models/store.go:66-83` (`Status`).

**Qué se rompe:** `Status` lee `installed.json`, parsea el JSON y compara
`id` y `task`. **No mira si los archivos siguen ahí**, ni su tamaño, ni su
hash. Si el JSON está corrupto, devuelve `false`; si los pesos desaparecieron,
devuelve `true`.

**Por qué importa:** `Status` es la respuesta a "¿está instalado?" que usan
`argosctl models list`, `argosctl models show` y el chequeo del daemon antes
de indexar (`cmd/argosctl/main.go:1772`). Un modelo con los pesos borrados
aparece instalado y el indexado falla después, con un error de ONNX Runtime
que no señala la causa real.

**Cómo se reproduce:** instalar, `rm <dir>/model.onnx`, y preguntar por
`Status` → `(rec, true)`.

**Fix propuesto:** `Status` sigue siendo barato (sólo metadatos) pero
`argosctl models list` debería poder marcar los modelos cuyo conjunto de
archivos no está completo. Como el store no guarda la lista de archivos
instalados, el primer paso es guardarla (ver BUG-2).

---

## MEDIO — BUG-6: la guardia de espacio se salta sola en la primera instalación

**Dónde:** `internal/models/store.go:109-114` y `store.go:345-351`.

**Qué se rompe:**

```go
if neededBytes > 0 {
    if free, err := freeSpace(s.Root); err == nil && free < neededBytes+neededBytes/5 {
        return fmt.Errorf("no hay espacio: …")
    }
}
```

`freeSpace` usa `syscall.Statfs(s.Root)`, con `s.Root` = `$ARGOS_HOME/models`.
La guarda corre **antes** del `os.MkdirAll(dir)` de la línea 120, así que si
esa raíz todavía no existe, `Statfs` falla con `ENOENT`, `err != nil`, y la
guarda entera se salta sin avisar. Peor: el error de `Statfs` se descarta en
silencio.

La raíz la crea `argosctl init` (`cmd/argosctl/main.go:196-199`, que hace
`MkdirAll` de `$HOME/models/embeddings` y `$HOME/models/rerankers`), pero
**`argosctl models install` no la crea** y **`argosd` tampoco**
(`cmd/argosd/main.go:65` arma el store sin tocar el disco). O sea: el primer
`models install` sobre un home recién creado, sin `init` previo, corre sin
guarda de espacio.

**Por qué importa:** el error "no hay espacio" es la forma limpia de fallar
antes de descargar 600 MB a un disco lleno. En el caso más común —instalar
por primera vez— el usuario no la ve nunca; se queda sin espacio a mitad de
la descarga, y el `.tmp/` de 600 MB queda ahí.

**Cómo se reproduce:** apuntar el store a un root inexistente y pedir un
modelo grande: la instalación sigue adelante en vez de fallar con el mensaje
de espacio. Es exactamente lo que hace
`TestInstallSkipsTheSpaceGuardWhenTheRootDoesNotExist`.

**Fix propuesto:** hacer `os.MkdirAll(s.Root)` antes de la guardia, o usar
`Statfs` sobre el padre existente más cercano (`filepath.Dir` en loop). Y
reportar el error de `Statfs` en vez de tragárselo.

---

## MEDIO — BUG-7: dos instalaciones simultáneas del mismo modelo se pisan

**Dónde:** `internal/models/store.go:123-130`.

**Qué se rompe:** el staging vive en `<dir>/.tmp` y cada instalación arranca
con `os.RemoveAll(tmp)`:

```go
tmp := filepath.Join(dir, ".tmp")
if err := os.RemoveAll(tmp); err != nil { return err }
if err := os.MkdirAll(tmp, 0o755); err != nil { return err }
```

No hay lock. Dos procesos instalando el mismo `id` al mismo tiempo (un
`argosctl models install` y el daemon, o dos terminals) comparten el mismo
`.tmp`: el segundo borra el directorio del primero y los dos escriben los
mismos `dest`. El resultado es un `.tmp` con archivos de una y otra descarga
mezclados, y hashes que no corresponden a nadie.

**Por qué importa:** el store no es concurrente-safe, y nada en el código lo
avisa. El MCP `models_install` corre síncrono (BUG-8 en
`docs/phase1-bugs.md`), lo que agrava el caso: una instalación larga bloquea
la tool mientras otro proceso toca el mismo `.tmp`.

**Cómo se reproduce:** dos `Install` concurrentes del mismo modelo con el
mismo `Store`.

**Fix propuesto:** staging por instalación (`<dir>/.tmp-<pid>` o un nombre
aleatorio) en vez de un `.tmp` fijo, o un lock de archivo (`flock`) por
modelo.

---

## BAJO — BUG-8: `DownloadState` escribe en el directorio final, no en `.tmp`

**Dónde:** `internal/models/store.go:206-212` (`statePath`) y `store.go:140-141`
(primer `saveState`).

**Qué se rompe:** el marcador `.state.json` se escribe en `<dir>/`, o sea en
el directorio **final** del modelo, desde el primer byte de la descarga. El
comentario del paquete (`store.go:5-6`) y el de `Install` (`store.go:87`)
dicen que "nada se escribe fuera de `<dir>/.tmp`". No es cierto: `.state.json`
está fuera.

**Por qué importa:** es cosmético en el caso normal (el archivo se borra al
completar la instalación, `store.go:157`) pero rompe la afirmación que hace el
doc del módulo, y un lector que se fie del comentario va a buscar los
artefactos del modelo en `.tmp/` y no los encuentra.

**Cómo se reproduce:** durante una descarga, `ls <dir>` muestra
`.state.json` junto al directorio `.tmp`.

**Fix propuesto:** mover el marcador a `<dir>/.tmp/.state.json` y copiarlo o
moverlo al final, o ajustar el comentario.

---

## BAJO — BUG-9: `Verify` no sabe qué archivos había instalados

**Dónde:** `internal/models/store.go:298-319`.

**Qué se rompe:** `Verify` recibe `files []registry.File` del caller y los
compara contra lo que está en disco. Si el catálogo cambió desde la
instalación (un archivo que ya no se descarga, un `dest` renombrado), el store
no lo nota: verifica los archivos del catálogo nuevo y deja los viejos
colgados en el directorio, ocupando espacio.

Además, `installed.json` no guarda la lista de archivos instalados, así que
`Store` no puede saber por sí solo qué debería haber en disco.

**Por qué importa:** los `dest` del catálogo son parte del contrato de disco
(`internal/service` los lee por nombre). Un `dest` que cambia entre versiones
del catálogo deja el modelo instalado a medias y nadie lo detecta.

**Cómo se reproduce:** instalar con un catálogo que tenga `model.onnx` +
`tokenizer.json`, cambiar el catálogo a uno con un solo archivo y volver a
instalar: el archivo viejo sigue en disco.

**Fix propuesto:** guardar la lista de `dest` en `installed.json` y verificar
que el directorio tenga exactamente ese conjunto.

---

## BAJO — BUG-10: `Remove` borra el directorio entero, incluidos archivos ajenos

**Dónde:** `internal/models/store.go:322-331`.

**Qué se rompe:** `os.RemoveAll(dir)` borra todo lo que haya bajo el
directorio del modelo, no sólo lo que el store puso ahí. Si el usuario dejó
un archivo a mano (un `README`, un `.env`), se va con el modelo.

**Por qué importa:** es lo esperable de un `remove` de modelo, pero no está
documentado y no hay `Verify` previo: si el modelo está corrupto, `Remove`
igual lo borra sin avisar.

**Cómo se reproduce:** instalar, dejar un archivo suelto en el directorio,
`argosctl models remove`.

**Fix propuesto:** documentarlo. Si se quiere ir más lejos, borrar sólo los
`dest` conocidos y el `installed.json`.

---

## BAJO — BUG-11: `status != 200` se reporta como "sin conexión"

**Dónde:** `internal/models/store.go:250-252`.

**Qué se rompe:**

```go
if resp.StatusCode != http.StatusOK {
    return 0, fmt.Errorf("sin conexión o URL inaccesible (status %s)", resp.Status)
}
```

Un 404 (URL rota), un 403 (HF pide token) o un 429 (rate limit) se reportan
como "sin conexión". El 429 en particular es el caso real de HuggingFace: el
mensaje correcto ("te ratearon, reintentá en un rato") se pierde.

**Por qué importa:** el mensaje va a la cara del usuario en el MCP tool. Un
"sin conexión" hace que el usuario revise su wifi en vez de su catálogo.

**Cómo se reproduce:** un server que devuelve 404.

**Fix propuesto:** distinguir 4xx/5xx de un error de transporte real, y
mencionar el rate limit cuando el status es 429.

---

## Refactors propuestos (no son bugs)

1. **`Store.Client` como campo exportado en vez de interfaz.** El store usa
   `*http.Client` y los tests inyectan un `Transport`. Una interfaz de una
   línea (`Doer`) haría la dependencia explícita y los tests más simples.
   Hoy funciona; es deuda, no un defecto.
2. **`freeSpace` depende de `syscall`**, así que el paquete no compila en
   Windows. Argos es Linux-only (`internal/embed` ya depende de
   `libonnxruntime.so`), así que no es un problema hoy.
3. **`statePath` devuelve `""` en error y `saveState` lo ignora en
   silencio** (`store.go:209-211`, `store.go:229-231`). Un error de path
   debería propagarse o al menos quedar registrado; hoy un task inválido
   deja la descarga sin marcador y sin que nadie se entere.
