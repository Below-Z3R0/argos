# Tests — `internal/parse/layout`

Qué prueba cada test del cliente de docling-serve y qué quedó afuera.

```bash
go test ./internal/parse/layout/... -cover -count=1
go vet ./internal/parse/layout/... && gofmt -l internal/parse/layout/
```

Los tests son deterministas y no salen a la red: el sidecar es un `httptest` local. El PDF que se
sube es un archivo falso escrito en `t.TempDir()` (`tempPDF`): al sidecar de test no le importa
el contenido.

| | |
|---|---|
| Archivos de test | `client_test.go`, `client_extra_test.go` |
| Tests | 20, todos verdes, sin `t.Skip` |
| Cobertura | 80.0 % de las sentencias (`go test ./internal/parse/layout/... -cover -count=1`) |
| Red | ninguna: `httptest` en proceso |
| Modelo | ninguno |

## `client_test.go` (preexistente)

| Test | Qué afirma | Entrada | Salida esperada |
|---|---|---|---|
| `TestConvertJSON` | la respuesta `{"document":{"md_content":...}}` se parsea; el multipart trae el archivo y `do_ocr=true` | servidor que devuelve JSON | el Markdown del cuerpo |
| `TestConvertMarkdownBody` | `Content-Type: text/markdown` ⇒ el cuerpo crudo es el Markdown | servidor con `text/markdown` | el Markdown crudo |
| `TestConvertErrorStatus` | un 500 ⇒ error | servidor que devuelve 500 | error no nil |
| `TestConvertWithoutURL` | sin URL ⇒ error | `New("")` | error no nil |

## `client_extra_test.go`

| Test | Qué afirma | Entrada | Salida esperada |
|---|---|---|---|
| `TestConvertSendsAllFormFields` | el contrato con docling: `to_formats=md`, `do_ocr=true`, `table_mode=fast`, `image_export_mode=placeholder`, y el archivo subido con su nombre | servidor que inspecciona el multipart | los cuatro campos con esos valores |
| `TestConvertTopLevelMDContent` | se acepta el `md_content` de primer nivel | servidor que devuelve `{"md_content": ...}` | el Markdown de ahí |
| `TestConvertTextPlainBody` | `Content-Type: text/plain` ⇒ el cuerpo crudo es el Markdown | servidor con `text/plain` | el Markdown crudo |
| `TestConvertJSONWithoutMarkdown` | JSON sin `md_content` ⇒ error | servidor que devuelve JSON sin markdown | error con "no markdown content" |
| `TestConvertInvalidJSON` | JSON inválido ⇒ error | cuerpo `{esto no es json` | error con "unexpected response" |
| `TestConvertErrorStatusIncludesBody` | el error incluye el status y el cuerpo del servidor | servidor con 502 | error con "502" y "boom" |
| `TestConvertMissingFile` | archivo inexistente ⇒ `os.ErrNotExist` | path que no existe | error con `errors.Is(err, os.ErrNotExist)` |
| `TestConvertUnreachableServer` | el servidor caído ⇒ error `layout:` | servidor cerrado antes de la llamada | error con prefijo `layout:` |
| `TestConvertRespectsContextCancellation` | el request está atado al contexto del llamador | contexto con timeout de 100 ms | error en menos de 1,5 s |
| `TestConvertHasAClientTimeout` | el cliente tiene timeout distinto de cero | `New` sin tocar | `HTTP.Timeout > 0` |
| `TestConvertUsesTheConfiguredTimeout` | `Client.Timeout` acota la conversión | servidor que no responde, timeout de 100 ms | error en menos de 1,5 s |
| `TestDefaultTimeoutIsNotTenMinutes` | el presupuesto por defecto es 5 min, no 10, y el `http.Client` usa el mismo | `New` sin tocar | `Timeout == 5*time.Minute` |
| `TestConvertReportsAnUnreachableSidecar` | un docling **caído** ⇒ `layout.ErrUnavailable` | servidor cerrado | `errors.Is(err, ErrUnavailable)` |
| `TestConvertReportsATimeout` | un docling **lento** ⇒ `layout.ErrTimeout` | servidor que no responde | `errors.Is(err, ErrTimeout)` |
| `TestNewTrimsTrailingSlash` | `New` normaliza la URL base | `http://host:5001/` | `BaseURL == "http://host:5001"` |
| `TestTruncate` | el truncado a 200 bytes agrega `…` solo cuando hace falta | textos de 4 y 10 bytes | con y sin elipsis |

## Qué NO está cubierto

- **Un docling real.** No hay test contra un `docling-serve` de verdad: el contrato con el
  sidecar (los nombres de los campos, la ruta, la forma del JSON) está fijado contra un
  `httptest` que responde como el sidecar responde. Si docling cambia una de esas cosas, los
  tests siguen verdes y el indexado falla en producción.
- **El upload de un PDF grande.** Los tests suben un archivo de 14 bytes. El multipart de un
  archivo real con el `Content-Length` correcto no está probado.
- **La respuesta `text/markdown` con `charset` en el `Content-Type`.** Se comprueba con
  `strings.Contains`, así que un `text/markdown; charset=utf-8` funciona, pero no hay test que
  lo fije.
- **La concurrencia.** El `Client` es seguro para uso concurrente (solo lee sus campos), pero no
  hay test que lo use desde varias goroutines.
- **El timeout del `http.Client` por separado del `Client.Timeout`.** Los tests los fijan
  iguales; si difieren, el que manda es el menor, y eso no está probado.
