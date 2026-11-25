# Bugs y refactors — `internal/parse/layout`

Riesgos conocidos del cliente de docling-serve. Los dos primeros ya están arreglados y tienen
test; los que siguen son límites del diseño, no defectos.

Severidades: **alta** = el corpus queda incompleto en silencio · **media** = una conversión se
pierde o tarda demasiado · **baja** = ruido o caso límite.

Los bugs de este paquete también están listados en el `bugs.md` del paquete padre
(`internal/parse/bugs.md`), que es donde el ciclo de la tanda los agrupó.

---

## MEDIO — El presupuesto del sidecar es de 5 minutos por archivo

**Estado:** ✅ **arreglado** — `a9e83af`
**Dónde:** `client.go:33`

**Qué se rompía:** el presupuesto por defecto eran 10 minutos. El timeout del indexado es de 30
minutos, así que un docling que no responde bloqueaba el indexado entero durante 10 minutos **por
archivo**, no una vez.

**Cómo se reproduce:** un `httptest` que no responde, con el `Timeout` del cliente sin tocar.

**Impacto:** con un lote de PDFs, el indexado se comía horas esperando a un sidecar caído.

**Fix:** `DefaultTimeout` son 5 minutos y el cliente lo usa como presupuesto por defecto. El
`http.Client` comparte el valor, así que el timeout del cliente HTTP nunca es más laxo.

**Test que lo cubre:** `TestDefaultTimeoutIsNotTenMinutes`,
`TestConvertUsesTheConfiguredTimeout`, `TestConvertHasAClientTimeout`.

---

## BAJO — Un docling caído no se distinguía de uno lento

**Estado:** ✅ **arreglado** — `e1e3d3f`
**Dónde:** `client.go:138`

**Qué se rompía:** `Convert` devolvía el error de red tal cual (`layout: %w`). El indexador
**descarta** el error de la conversión, así que un sidecar caído dejaba el corpus incompleto sin
que nadie lo supiera: los PDFs seguían sin estar en el índice y no había ningún registro.

**Cómo se reproduce:** `httptest` cerrado antes de la llamada.

**Impacto:** un corpus incompleto, en silencio.

**Fix:** los errores de red se clasifican. `ErrUnavailable` (el proceso está caído, el puerto está
cerrado, el host no resuelve) y `ErrTimeout` (no respondió dentro del presupuesto) son
distinguibles con `errors.Is`. Lo demás sale con el prefijo `layout: %w`.

**Test que lo cubre:** `TestConvertReportsAnUnreachableSidecar`, `TestConvertReportsATimeout`.

---

## MEDIO — Un PDF que el sidecar no puede convertir se pierde sin aviso

**Estado:** 🟠 **aceptado** (límite de diseño)
**Dónde:** `client.go:53`

**Qué se pierde:** `internal/ingest` descarta el error de `Convert`: si el sidecar devuelve un
error, el documento sigue siendo el que `internal/parse` produjo —un PDF con una sola sección
plana, o vacío— y el archivo se indexa sin la estructura que el sidecar iba a recuperar.

**Por qué se acepta:** el fallback es mejor que perder el archivo. Un PDF escaneado sin OCR no
tiene texto: indexarlo produce un chunk vacío, que es peor que indexarlo con el texto plano que
`pdftotext` haya podido sacar.

**Qué se pierde de verdad:** la estructura de columnas y el OCR de un PDF que docling rechaza con
un error (no con un timeout). El archivo queda en el índice, pero con el contenido degradado.

**Cómo se cerraría:** registrar el error de la conversión en el manifiesto del archivo, para que
un operador pueda ver cuáles salieron del sidecar con contenido plano.

---

## BAJO — El cuerpo del error del sidecar se trunca a 200 bytes

**Estado:** 🟡 **propuesta**
**Dónde:** `client.go:109`

**Qué se rompe:** el mensaje de error con un status != 200 incluye los primeros 200 bytes del
cuerpo de la respuesta. Si la causa está después, no se ve.

**Por qué importa poco:** 200 bytes alcanzan para identificar la causa en la mayoría de los
casos (un mensaje de nginx, un stack trace corto). El propósito del truncado es que un HTML de
error largo no ensucie el log.

**Cómo se cerraría:** subir el límite, o incluirlo solo en el log de debug.

---

## BAJO — Una respuesta JSON con una forma nueva se pierde

**Estado:** 🟡 **propuesta**
**Dónde:** `client.go:117`

**Qué se rompe:** se aceptan `document.md_content` y `md_content` de primer nivel. Si docling
cambia la forma del JSON, `Convert` devuelve `layout: response has no markdown content` y el
documento sale sin estructura.

**Por qué importa poco:** el indexador descarta el error y sigue, así que el archivo no se pierde:
se indexa con el contenido plano.

**Cómo se cerraría:** leer la forma del JSON de la versión instalada de docling-serve, o aceptar
cualquier clave que termine en `md_content` en el primer nivel.

---

## BAJO — No hay reintentos

**Estado:** 🟡 **propuesta**
**Dónde:** `client.go:53`

**Qué se rompe:** un docling que se cae a mitad de un lote deja los archivos de ese lote sin
estructura, y no hay reintento.

**Por qué importa poco:** el indexador puede reindexar los archivos afectados en la corrida
siguiente. El módulo no reintenta porque la política de reintento pertenece a quien indexa.

**Cómo se cerraría:** en `internal/ingest`, reintentar una vez los archivos cuyo error fue
`ErrUnavailable`, que es reintentable por definición.

---

## Lo que NO es un bug de este módulo

- **El sidecar ausente.** No es un error: el pipeline indexa con `pdftotext` y marca lo que
  necesita OCR. Ver `README.md`, "Qué NO hace".
- **El PDF sin capa de texto.** Lo detecta `internal/parse` (marca `needs_ocr`), no este módulo.
- **La forma del JSON de docling.** La arregla este módulo cuando aparece: se agrega la forma
  nueva a la lista de aceptadas.
