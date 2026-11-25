# `internal/parse/layout` — cliente de docling-serve

## Qué es y por qué existe

Cliente HTTP de **docling-serve**, el sidecar que resuelve las columnas de un PDF: los PDFs
escaneados (sin capa de texto) y los de layout complejo no se pueden leer con un extractor de
texto plano, porque el texto sale en el orden visual y no en el orden de lectura.

El módulo sube el archivo a docling y devuelve **Markdown con la estructura del documento**. Es
opcional: sin el sidecar configurado, el pipeline funciona igual con `pdftotext` y marca lo que
necesita OCR. Por eso vive en su propio paquete y no dentro de `internal/parse`: el dispatcher de
formatos no tiene que saber que existe un servidor externo.

Es el tercer eslabón de la cadena del documento, y el único que sale de la máquina:

```
internal/vault    internal/parse        internal/parse/layout    internal/chunk
 (qué archivos) → (estructura)     →   (columnas/OCR de PDF)  →  (pasajes)
```

El resultado de `Convert` no va al chunker directamente: pasa por `parse.MarkdownString`, así que
el Markdown que devuelve docling pasa por el mismo pipeline que los `.md` del vault — mismo
frontmatter, mismos headings, mismas reglas de sección.

## Qué NO hace

- **No hace el OCR ni el análisis de layout.** Eso es docling-serve: este módulo es el cliente
  HTTP, no el motor.
- **No parsea el Markdown que devuelve.** Eso es `internal/parse`: el resultado es una cadena de
  texto, y pasarla por el parser es decisión de quien la consume (`internal/ingest`).
- **No chunkifica.** Eso es `internal/chunk`.
- **No guarda ni indexa nada.** Es una llamada y su resultado; no hay caché, ni disco, ni estado.
- **No es obligatorio.** Sin `layout.url` configurado, el pipeline sigue: `internal/parse` extrae
  con `pdftotext` y marca lo que necesita OCR con `needs_ocr`.
- **No reintenta.** Un docling caído devuelve un error: reintentar es política del indexador, no
  del cliente.

## Features

### Convertir un archivo

- **Entrada:** la ruta de un archivo en disco (cualquier formato que docling acepte; en la
  práctica, un PDF) y un `context.Context`.
- **Salida:** el Markdown con la estructura del documento, como `string`. Viene de una de tres
  formas, según lo que devuelva el sidecar:
  1. `Content-Type: text/markdown` o `text/plain` → el cuerpo crudo es el Markdown.
  2. JSON con `document.md_content` → el Markdown de ahí.
  3. JSON con `md_content` de primer nivel → el Markdown de ahí.
  4. Cualquier otra cosa → error `layout: response has no markdown content`.
- **Errores:**

| Situación | Error |
|---|---|
| Sin URL configurada | `layout: no docling URL configured` |
| El archivo no existe o no se puede abrir | El error de `os.Open`, tal cual |
| El sidecar responde con un status != 200 | `layout: docling returned <status>: <cuerpo truncado a 200 bytes>` |
| El sidecar no es alcanzable (proceso caído, puerto cerrado, host que no resuelve) | `ErrUnavailable` envuelto: `layout: docling unavailable: <causa>` |
| El sidecar no responde dentro del presupuesto | `ErrTimeout` envuelto: `layout: docling timed out: <causa>` |
| La respuesta no es Markdown ni JSON válido | `layout: unexpected response: <error>` |
| La respuesta es JSON válido sin Markdown | `layout: response has no markdown content` |

Los dos errores distinguibles (`ErrUnavailable` y `ErrTimeout`) son los que permiten saber si el
archivo se puede reintentar más tarde. Los demás se distinguen con `errors.Is` contra
`os.ErrNotExist` o leyendo el mensaje.

### El contrato con docling-serve

La petición es un `POST` multipart a `/v1/convert/file` con el archivo en el campo `files` y
cuatro campos de control:

| Campo | Valor | Para qué |
|---|---|---|
| `to_formats` | `md` | el sidecar devuelve Markdown |
| `do_ocr` | `true` | el OCR corre sobre las páginas escaneadas |
| `table_mode` | `fast` | el análisis de tablas no se hace lento |
| `image_export_mode` | `placeholder` | las imágenes no se exportan: en el índice son ruido |

El nombre del archivo subido es el base del path: docling lo usa para nombrar sus artefactos.

### El presupuesto de una conversión

`DefaultTimeout` son **5 minutos por archivo**. Es el techo de una conversión, no el del indexado:
un docling colgado bloquea el index por ese tiempo (BUG-10). El presupuesto se puede ajustar por
cliente con `Client.Timeout`, y `Client.HTTP.Timeout` sigue siendo el mismo valor, así que el
`http.Client` no puede tardar más que el presupuesto.

Si el `Timeout` del cliente es cero o negativo, se usa `DefaultTimeout`.

### La clasificación de los errores de red

`classifyError` (`client.go:138`) separa lo que está **caído** de lo que está **lento**:

| Causa | Error |
|---|---|
| `context.DeadlineExceeded` | `ErrTimeout` |
| Un error de red con `Timeout() == true` | `ErrTimeout` |
| Un error de DNS | `ErrUnavailable` |
| `ECONNREFUSED`, `ECONNRESET`, `EHOSTUNREACH`, `ENETUNREACH` | `ErrUnavailable` |
| Cualquier otro error | `layout: <error>`, sin clasificar |

Un docling que se cayó y uno que no contesta necesitan respuestas distintas del indexador: el
primero se reintenta cuando vuelva, el segundo se marca como timeout del archivo. Sin la
distinción, un sidecar caído dejaba el corpus incompleto en silencio (BUG-11).

## Cómo lo consume otro módulo

```go
// firma exacta
func New(baseURL string) *Client
func (c *Client) Convert(ctx context.Context, path string) (string, error)
```

- **Qué recibe y qué devuelve.** `New` recibe la URL base del sidecar (`http://host:5001`) y
  devuelve un cliente con el timeout por defecto ya puesto. `Convert` recibe el path de un archivo
  y devuelve el Markdown del documento, o un error.
- **Qué errores puede devolver y cuándo.** Los de la tabla de arriba. Los dos distinguibles se
  comprueban con `errors.Is` contra `ErrUnavailable` y `ErrTimeout`.
- **Si tiene estado propio (DB, archivo, cache) y dónde vive.** Ninguno: el `Client` tiene la
  URL y los timeouts, y nada más. No hay caché de conversiones: el mismo archivo convertido dos
  veces pega dos veces al sidecar.

Quién lo consume hoy:

| Consumidor | Qué usa |
|---|---|
| `internal/ingest` | `New` con la URL de la configuración y `Convert` sobre un archivo que corresponde enviar al sidecar |

El consumo es condicional: `internal/ingest` sólo llama a `Convert` si hay URL configurada y si
el documento lo necesita (`internal/ingest/ingest.go:190-196`). El resultado se pasa por
`parse.MarkdownString` y recién después al chunker.

## Archivos

Una fila por archivo `.go` de producción (sin tests), en el orden en que se lee.

| Archivo | Líneas | Qué hace | Expone | Depende de |
|---|---|---|---|---|
| `client.go` | 171 | Sube un archivo a docling-serve por HTTP multipart y devuelve el Markdown con la estructura; clasifica los errores de red en caído o lento | `ErrUnavailable`, `ErrTimeout`, `DefaultTimeout`, `Client`, `New`, `Convert` | — (solo biblioteca estándar) |

## Decisiones

### Un subpaquete propio, y no un archivo más de `internal/parse`

- **Por qué:** el cliente necesita su propia API, sus propios errores distinguibles y sus
  propios tests, y el pipeline tiene que funcionar sin él. Con el subpaquete, el dispatcher de
  formatos no menciona docling y el README del parser no documenta dos cosas distintas.
- **Alternativa descartada:** un `pdf_layout.go` dentro de `internal/parse`. Se descartó porque
  entonces el paquete de parsing dependía de un servidor externo, y el README del dispatcher
  tendría que documentar el cliente HTTP, el contrato multipart y los timeouts.
- **Costo:** `internal/parse` tiene que exportar `MarkdownString` para que el Markdown del
  sidecar pase por el mismo pipeline que los `.md` del vault.

### El sidecar es opcional y su ausencia no es un error

- **Por qué:** docling-serve es un proceso aparte que puede no estar instalado. El corpus se
  indexa igual: `internal/parse` extrae con `pdftotext` y marca lo que necesita OCR.
- **Alternativa descartada:** hacer del sidecar un requisito del indexado. Se descartó porque
  el vault real es mayoritariamente Markdown, y los PDFs son la excepción.
- **Costo:** un PDF que necesita OCR y no tiene sidecar queda sin indexar: el pipeline lo
  registra y sigue, pero el archivo no aparece en el índice.

### El presupuesto es de 5 minutos por archivo, no por indexado

- **Por qué:** el timeout del indexado es de 30 minutos. Con 10 minutos por archivo, un docling
  que no responde bloquea el indexado entero (BUG-10).
- **Alternativa descartada:** 10 minutos, que era el valor original. Se descartó porque un
  docling colgado bloquea el index por 10 minutos **por archivo**, no una vez.
- **Costo:** un PDF tan grande que docling tarde más de 5 minutos en convertirlo se pierde. Con un
  corpus local de PDFs esto no aparece; con documentos de 500 páginas, aparece.

### El presupuesto se puede ajustar por cliente

- **Por qué:** el llamador puede saber cuánto se le permite esperar. `Client.Timeout` a cero usa
  `DefaultTimeout`, así que el default nunca es "sin límite".
- **Alternativa descartada:** un timeout solo global. Se descartó porque el indexador y un uso
  interactivo quieren presupuestos distintos.
- **Costo:** `Client.Timeout` y `Client.HTTP.Timeout` son dos campos que tienen que coincidir; si
  difieren, manda el menor de los dos en la práctica.

### Los errores de red se clasifican en caído y lento

- **Por qué:** el indexador descarta el error de la conversión, así que sin la distinción un
  sidecar que se cayó dejaba el corpus incompleto sin que nadie lo supiera (BUG-11).
- **Alternativa descartada:** devolver el error de red tal cual. Se descartó porque el indexador
  no puede distinguir "reintentá en un rato" de "este archivo no se pudo".
- **Costo:** la clasificación mira cuatro errno y dos tipos de error de red. Un error de red que
  no cae en ninguna de esas categorías sale sin clasificar, con el prefijo `layout:`.

### Se aceptan las dos formas del JSON de docling

- **Por qué:** la forma de la respuesta cambió entre versiones de docling: unas devuelven
  `document.md_content`, otras `md_content` de primer nivel. Aceptar las dos evita que una
  actualización del sidecar rompa el indexado.
- **Alternativa descartada:** una sola forma, y fallar si la otra llega. Se descartó porque la
  forma del JSON depende de la versión del sidecar, que este módulo no controla.
- **Costo:** dos paths de parseo y un test para cada uno. Si docling agrega una tercera forma,
  hay que tocar el código.

### El cuerpo del error del sidecar se trunca a 200 bytes

- **Por qué:** un sidecar puede devolver una página de HTML de error o un stack trace enorme, y
  eso termina en el log del indexador. 200 bytes alcanzan para identificar la causa.
- **Alternativa descartada:** el cuerpo completo. Se descartó porque ensucia el log sin agregar
  información útil.
- **Costo:** la causa exacta puede quedar cortada a mitad de palabra.

### Instalación y actualización

El módulo no se instala: es parte del binario de Argos. Lo que hay que instalar aparte es
**docling-serve**, que es un proceso externo. La URL se configura en `layout.url` de la
configuración de Argos (`cmd/argosctl`), y el modo, en `layout.mode`. Si no hay URL, este módulo
no se usa: el pipeline sigue con `pdftotext`.

## Bugs y tests

- `bugs.md`: los riesgos conocidos de este cliente, con lo que ya está arreglado y lo que no.
- `tests.md`: qué prueba cada test del paquete.
