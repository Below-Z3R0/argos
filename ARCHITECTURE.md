# Arquitectura de Argos

> Nivel "país": dónde está lo que hace X y qué puede importar qué.
> El nivel "estado" (qué hace cada módulo, archivo por archivo) vive en el `README.md` de cada
> paquete. El nivel cross-file ("qué rompe si cambio esto") es el grafo de `docs/graph/`.
> Medido el 2026-11-25 sobre `mod/doctor`: 30 paquetes, 14.404 líneas de código y 26.445 de
> test (ratio 1,8), sin ciclos de import.

## Las tres entradas

| Binario | Qué es | Regla |
|---|---|---|
| `cmd/argosctl` | el CLI de administración: `db`, `models`, `index`, `search`, `doctor` | parsea flags, llama al dominio, imprime |
| `cmd/argosd` | el servicio HTTP que mantiene los modelos cargados | pide el motor armado y sirve |
| `cmd/argos-mcp` | el servidor MCP para clientes LLM | traduce tools a CLI/daemon |

Las tres son entradas: **ninguna importa a otra** y nadie las importa a ellas.

## Las dos cadenas

```text
INDEXAR
  vault ──► parse ──► chunk ──► ingest ──► store/qdrant
              │                   │
              └─ layout           ├─► manifest   (qué se indexó)
                                  └─► embed      (texto → vector)

BUSCAR
  service ──► store/qdrant  (candidatos)
     │  └───► rerank        (reordena)
     └──────► sparse        (BM25, fusión)
  api ◄── service            (HTTP)
```

## Los paquetes

### Dominio del documento
| Paquete | Concepto |
|---|---|
| `internal/vault` | qué archivos hay en el corpus |
| `internal/parse` | documento (MD, HTML, DOCX, EPUB, PDF) → estructura con headings |
| `internal/parse/layout` | resuelve columnas de un PDF |
| `internal/chunk` | estructura → pedazos con heading e `ID` estable |

### Dominio de los vectores
| Paquete | Concepto |
|---|---|
| `internal/embed` | texto → vector, vía ONNX |
| `internal/rerank` | par (consulta, documento) → score, vía ONNX |
| `internal/sparse` | texto → vector disperso (BM25) |
| `internal/store/qdrant` | vectores → colección, por gRPC |

### Dominio del indexado
| Paquete | Concepto |
|---|---|
| `internal/ingest` | archivos → Qdrant; define los puertos `Embedder` y `Store` |
| `internal/manifest` | qué se indexó y con qué hash |

### Dominio de la búsqueda
| Paquete | Concepto |
|---|---|
| `internal/service` | consulta → hits; resuelve target, fusiona, reordena; define `Embedder`, `Store`, `Reranker` |
| `internal/api` | la misma consulta por HTTP |

### Catálogo y modelos
| Paquete | Concepto |
|---|---|
| `internal/registry` | qué modelos existen: catálogo embebido, overrides del usuario, defaults |
| `internal/models` | qué modelos están instalados: descarga, verificación, pin |

### Estado local
| Paquete | Concepto |
|---|---|
| `internal/config` | la configuración del usuario |
| `internal/db` | qué bases y generaciones hay, y su metadata; **crear la base y su colección** es un caso de uso |
| `internal/resources` | qué hardware hay: RAM, GPU, disco |
| `internal/runtime` | versión, métricas e init de ONNX (**instrumentación, no dominio**) |

### Diagnóstico
| Paquete | Concepto |
|---|---|
| `internal/doctor` | qué está bien y qué falta en el entorno: sondea y devuelve datos, no imprime |

### Composition root
| Paquete | Concepto |
|---|---|
| `internal/wiring` | arma lo que las entradas piden: el motor, el store y el almacén de modelos |

### MCP
| Paquete | Concepto |
|---|---|
| `internal/mcp/tools` | las 12 tools del servidor |
| `internal/mcp/daemon` | cliente del servicio |
| `internal/mcp/jobs` | trabajos largos en background |
| `internal/mcp/runner` | ejecuta `argosctl` |

## Reglas de dependencia

1. **Ningún dominio importa a otro para pedirle datos**: se pasa por parámetro o se define un puerto
   en el consumidor.
2. **Los puertos viven en el dominio; los adapters afuera.** `ingest.Embedder`, `ingest.Store`,
   `service.Embedder`, `service.Store`, `service.Reranker` y `db.Collection` son interfaces;
   `embed`, `rerank` y `store/qdrant` las implementan.
3. **`cmd/` no contiene reglas de negocio.** Parsea, llama e imprime.
4. **`internal/runtime` lo importan todos y no importa a nadie**: es técnico y transversal.
5. **`internal/wiring` es el composition root**: lo importan `cmd/` y `internal/doctor`, y él
   importa a los dominios para conectarlos. No es un dominio: no define reglas, arma lo que las
   entradas piden.
6. **Sin ciclos.** Si aparece uno, el límite está mal puesto.

## Duplicación conocida (2026-11-25)

Medida con ventanas de tokens sobre el código; el detalle está en
`../docs/plans/architecture-map.md` (capa agente).

| Qué | Dónde | Consecuencia |
|---|---|---|
| `embed` y `rerank` repiten el ciclo ONNX | `NewORT`/`New`, `runGroup`/`runBatch` | 52 y 133 ventanas compartidas |
| `parse` repite el armado de secciones | `docx`, `html`, `markdown` | 126 ventanas |

Las otras dos son las fases F2 y F5 del plan de refactors.

El motor y el store ya no están en la lista: `internal/wiring` los arma una vez y las dos entradas
los piden (`wiring.Open`, `wiring.OpenStore`, `wiring.OpenModels`).

El catálogo tampoco: las dos entradas cargan el mismo con `registry.LoadEffective()`.

## Lo que falta

- **Grafo cross-file**: regenerado el 2026-11-26 sobre **código de producción** (995 nodos, 2.589
  aristas, 47 comunidades). Los `_test.go` quedan afuera con `--exclude '*_test.go'`: incluidos, los
  hubs del reporte son archivos de test y el mapa de arquitectura se pierde. Las comunidades están
  **nombradas** (`tools/graph-community-names.json`); `graphify cluster-only --no-label` borra los
  nombres, así que después de re-clusterizar se corre `python3 tools/apply-graph-names.py`, que
  verifica la huella de cada cluster antes de aplicarlo. Se consulta con
  `graphify explain "<símbolo>" --graph docs/graph/graphify-out/graph.json`.
- **Nada más de arquitectura**: `wiring` y `doctor` existen y `db` tiene el caso de uso de creación.
