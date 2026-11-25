# Bugs y refactors — `internal/mcp/daemon`

Inventario **de este paquete**. Los bugs del árbol MCP están en
`internal/mcp/bugs.md`; el más relevante para este paquete es el BUG-01 de
allá (la distinción entre error del daemon y error de transporte), que **ya
está arreglado** y de hecho es el contrato que este paquete implementa.

Severidades: **HIGH** = resultado incorrecto o pérdida de trabajo · **MEDIUM** =
comportamiento engañoso · **LOW** = ergonomía u observabilidad.

---

## BUG-01 — El cuerpo de la respuesta se recorta a 8 MiB sin avisar

- **Severidad:** LOW
- **Ubicación:** `internal/mcp/daemon/client.go:94`
- **Tipo:** pérdida silenciosa de datos

### Qué se rompe

`do` lee el cuerpo con un `io.LimitReader` de **8 MiB**. Si la respuesta del
daemon es más grande, el `LimitReader` **corta** y no da error: `io.ReadAll`
devuelve los primeros 8 MiB como si fueran el cuerpo entero.

Para un status distinto de 200, el `*StatusError` lleva ese cuerpo recortado:
el cliente ve el principio del mensaje y nada más. Para un 200, el llamador
recibe un JSON **truncado**, que va a fallar al parsear.

### Cómo se reproduce

Un daemon que responda más de 8 MiB (una búsqueda con el texto completo de
muchos pasajes) → el `*StatusError.Body` o el JSON devuelto terminan en 8 MiB,
sin ningún marcador de truncado.

### Por qué importa

Es un tope, no un bug de correctness en el caso normal: las respuestas de
`argosd` son deSearchResponse con los pasajes, y una búsqueda grande puede
superar 8 MiB con facilidad. El síntoma es un JSON inválido sin explicación,
que el agente lee como "el daemon está roto".

El contraste con el runner es instructivo: `internal/mcp/runner` **marca** la
truncación (`… (salida truncada)`). Acá no hay marca.

### Fix propuesto

Detectar el corte (comparar el largo leído con el tope) y agregar un marcador al
cuerpo, o al menos registrarlo. Alternativa: subir el tope y devolver un error
explícito si se alcanzó.

---

## BUG-02 — Un error de construcción de petición no lleva el prefijo `argosd:`

- **Severidad:** LOW
- **Ubicación:** `internal/mcp/daemon/client.go:44-52` (en `Search`) y
  `internal/mcp/daemon/client.go:67-75` (en `post`)
- **Tipo:** mensaje inconsistente

### Qué se rompe

`do` envuelve el error de transporte con `argosd: %w`. Pero los errores que
ocurren **antes** de la petición —`json.Marshal` que falla y
`http.NewRequestWithContext` que falla (una base URL sin esquema o con un
carácter inválido)— se devuelven **crudos**, sin el prefijo.

### Por qué importa

Un `error` de `json.Marshal` o de `NewRequestWithContext` no dice de qué
servicio viene. En un log que mezcla varios clientes HTTP, el mensaje queda
colgado sin contexto. El prefijo existe justamente para eso.

No es alcanzable en el uso normal (el cuerpo de `Search` es un mapa de strings y
números; la base URL viene del flag), pero el camino existe.

### Fix propuesto

Envolver los tres errores con el mismo `argosd: %w` que usa `do`, o devolverlos
como un tipo propio. El criterio es que **todo** error de este paquete se
reconozca por el prefijo.

---

## Limitaciones documentadas (no son bugs)

- **El timeout son 2 minutos y no es configurable.** `Client.HTTP` es exported,
  así que un llamador puede cambiarlo, pero `New` no lo expone como parámetro.
  Una búsqueda que pase de 2 minutos se corta con un error de transporte, que en
  `search` es **precisamente** el caso que habilita el fallback al CLI local.
  La decisión está escrita en el README del paquete.
- **El cliente no reintenta ni hace backoff.** Decisión del árbol: un error del
  daemon es un error de la tool.
- **El body de la respuesta se devuelve sin parsear.** Consecuencia de la
  decisión "el daemon devuelve los bytes crudos": un JSON inválido lo ve el
  llamador, no el cliente.
- **`New` devuelve `nil` con la base URL vacía.** Es el contrato: "sin daemon" es
  una configuración válida. El llamador tiene que comprobarlo (lo hace
  `internal/mcp/tools`).
- **`BaseURL` y `HTTP` son exported y mutables.** No hay setters ni protección:
  cambiarlos después de crear el cliente es legal y no está sincronizado. Hoy
  nadie lo hace.
