package registry

import (
	"strings"
	"testing"
)

// --- BUG-12: un modelo de embedding tiene que declarar sus dims ---------
//
// `Validate` aceptaba entradas sin `dims` en un modelo de embedding: la
// entrada pasaba la validación con `EffectiveDims() == 0` y el error
// aparecía tres capas más abajo, en el embedder.

// TestValidateRejectsAnEmbeddingModelWithoutDims: el módulo avisa.
func TestValidateRejectsAnEmbeddingModelWithoutDims(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "x", Name: "X", Task: TaskEmbedding, Tier: "light", Default: true,
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected a validation error: an embedding model without dims")
	}
	if !strings.Contains(err.Error(), "dims") {
		t.Fatalf("the error must name the missing field, got %v", err)
	}
	if !strings.Contains(err.Error(), "x") {
		t.Fatalf("the error must name the model, got %v", err)
	}
}

// TestValidateAcceptsAnEmbeddingModelWithDims: la regla no es una trampa.
func TestValidateAcceptsAnEmbeddingModelWithDims(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "x", Name: "X", Task: TaskEmbedding, Tier: "light", Default: true,
		Specs: Specs{Dims: 768, DefaultDims: 512},
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	if err := c.Validate(); err != nil {
		t.Fatalf("an embedding model with dims must be valid: %v", err)
	}
}

// TestValidateAcceptsARerankerWithoutDims: un reranker no produce vectores,
// así que no tiene dims que declarar.
func TestValidateAcceptsARerankerWithoutDims(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "r", Name: "R", Task: TaskReranker, Tier: "light", Default: true,
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	if err := c.Validate(); err != nil {
		t.Fatalf("a reranker without dims must be valid: %v", err)
	}
}

// TestLoadFileDropsAnEmbeddingEntryWithoutDims: la entrada inválida no
// invalida el archivo entero. El resto del archivo del usuario sigue
// sirviendo y el error dice qué entrada es y por qué.
func TestLoadFileDropsAnEmbeddingEntryWithoutDims(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: no-dims
    name: No Dims
    task: embedding
    tier: light
    default: true
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
`)
	var got *Catalog
	var err error
	out := captureStderr(t, func() {
		got, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("one bad entry must not fail the load: %v", err)
	}
	if _, err := got.Get("no-dims"); err == nil {
		t.Fatal("the entry without dims must not be in the catalogue")
	}
	if !strings.Contains(out, "no-dims") {
		t.Fatalf("the warning must name the model, got %q", out)
	}
	if !strings.Contains(out, "dims") {
		t.Fatalf("the warning must name the missing field, got %q", out)
	}
	// El catálogo embebido sigue sirviendo.
	m, err := got.Default(TaskEmbedding)
	if err != nil {
		t.Fatalf("Default(embedding): %v", err)
	}
	if m.ID != "qwen3-embed-0.6b" {
		t.Fatalf("Default(embedding) = %q, want the embedded one", m.ID)
	}
}

// TestLoadFileKeepsTheGoodEntriesWhenOneHasNoDims: una entrada mala no tira
// abajo las otras.
func TestLoadFileKeepsTheGoodEntriesWhenOneHasNoDims(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: good
    name: Good
    task: embedding
    tier: light
    specs:
      dims: 512
    files:
      - url: https://example.com/g.onnx
        dest: model.onnx
  - id: bad
    name: Bad
    task: embedding
    tier: light
    files:
      - url: https://example.com/b.onnx
        dest: model.onnx
`)
	var got *Catalog
	var err error
	out := captureStderr(t, func() {
		got, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("one bad entry must not fail the load: %v", err)
	}
	if _, err := got.Get("good"); err != nil {
		t.Fatalf("the valid entry must survive: %v", err)
	}
	if _, err := got.Get("bad"); err == nil {
		t.Fatal("the entry without dims must be dropped")
	}
	if !strings.Contains(out, "bad") {
		t.Fatalf("the warning must name the dropped model, got %q", out)
	}
}

// TestLoadFileRejectsAnOverrideThatRemovesTheDims: un override que deja al
// modelo de embedding sin dims se descarta con aviso; el catálogo conserva
// sus dims.
func TestLoadFileRejectsAnOverrideThatRemovesTheDims(t *testing.T) {
	path := writeUserCatalog(t, `
overrides:
  - id: qwen3-embed-0.6b
    specs:
      dims: 0
`)
	var got *Catalog
	var err error
	out := captureStderr(t, func() {
		got, err = LoadFile(path)
	})
	if err != nil {
		t.Fatalf("a bad override must not fail the load: %v", err)
	}
	m, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	if m.Specs.Dims != 1024 {
		t.Fatalf("specs.dims = %d, want the catalogue value 1024", m.Specs.Dims)
	}
	if !strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("the warning must name the model, got %q", out)
	}
}

// TestLoadFileAcceptsARerankerWithoutDims: un reranker del usuario sin dims
// es una entrada válida.
func TestLoadFileAcceptsARerankerWithoutDims(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: my-reranker
    name: My Reranker
    task: reranker
    tier: light
    files:
      - url: https://example.com/r.onnx
        dest: model.onnx
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if _, err := got.Get("my-reranker"); err != nil {
		t.Fatalf("the reranker must be in the catalogue: %v", err)
	}
}
