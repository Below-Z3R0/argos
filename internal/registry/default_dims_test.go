package registry

import (
	"strings"
	"testing"
)

// --- BUG-7: default_dims no puede pasar de las dims nativas ---------------
//
// Un catálogo con `dims: 1024, default_dims: 4096` se aceptaba: la entrada
// entraba al catálogo, `EffectiveDims()` devolvía 4096 y la colección Qdrant
// se creaba con una dimensión que el encoder nunca emite. El error afloraba
// en el embedder, a kilómetros del catálogo que lo causó.
//
// La comparación es `>` y no `!=`: un `default_dims` menor que las dims
// nativas es una elección legítima (un subespacio del modelo); mayor es
// imposible, porque el modelo no produce más dimensiones de las que declara.

// TestValidateRejectsDefaultDimsBiggerThanTheNativeDims: el módulo avisa y
// el mensaje dice qué corregir.
func TestValidateRejectsDefaultDimsBiggerThanTheNativeDims(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "too-wide", Name: "Too Wide", Task: TaskEmbedding, Tier: "light", Default: true,
		Specs: Specs{Dims: 1024, DefaultDims: 4096},
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected a validation error: default_dims 4096 with dims 1024")
	}
	if !strings.Contains(err.Error(), "4096") {
		t.Fatalf("the error must name the default_dims, got %v", err)
	}
	if !strings.Contains(err.Error(), "1024") {
		t.Fatalf("the error must name the native dims, got %v", err)
	}
	if !strings.Contains(err.Error(), "too-wide") {
		t.Fatalf("the error must name the model, got %v", err)
	}
}

// TestValidateRejectsNegativeDefaultDims: un default_dims negativo no es un
// tamaño, es un error de tipeo.
func TestValidateRejectsNegativeDefaultDims(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "negative", Name: "Negative", Task: TaskEmbedding, Tier: "light", Default: true,
		Specs: Specs{Dims: 768, DefaultDims: -1},
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected a validation error: a negative default_dims")
	}
	if !strings.Contains(err.Error(), "-1") {
		t.Fatalf("the error must name the value, got %v", err)
	}
	if !strings.Contains(err.Error(), "negative") {
		t.Fatalf("the error must name the model, got %v", err)
	}
}

// TestValidateAcceptsDefaultDimsZero: 0 significa "usá dims": es legal.
func TestValidateAcceptsDefaultDimsZero(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "x", Name: "X", Task: TaskEmbedding, Tier: "light", Default: true,
		Specs: Specs{Dims: 768},
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	if err := c.Validate(); err != nil {
		t.Fatalf("a catalogue without default_dims must be valid: %v", err)
	}
}

// TestValidateAcceptsDefaultDimsBelowTheNativeDims: un subespacio es una
// elección legítima, no un error.
func TestValidateAcceptsDefaultDimsBelowTheNativeDims(t *testing.T) {
	c := Catalog{Models: []Model{{
		ID: "x", Name: "X", Task: TaskEmbedding, Tier: "light", Default: true,
		Specs: Specs{Dims: 1024, DefaultDims: 512, MRL: true},
		Files: []File{{URL: "https://example.com/m.onnx", Dest: "model.onnx"}},
	}}}
	if err := c.Validate(); err != nil {
		t.Fatalf("a default_dims below the native dims must be valid: %v", err)
	}
}

// TestEmbeddedCatalogHasNoDefaultDimsAboveItsNative: el catálogo embebido
// sigue siendo consistente y la garantía es del módulo, no del dato.
func TestEmbeddedCatalogHasNoDefaultDimsAboveItsNative(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Models {
		if m.Specs.DefaultDims > m.Specs.Dims {
			t.Errorf("the model %q has default_dims %d above its native dims %d",
				m.ID, m.Specs.DefaultDims, m.Specs.Dims)
		}
	}
}

// TestLoadFileRejectsAnOverrideWithDefaultDimsAboveTheNativeDims: un
// override que deja al modelo pidiendo más dimensiones de las que produce
// se descarta con aviso; el catálogo conserva su default_dims.
func TestLoadFileRejectsAnOverrideWithDefaultDimsAboveTheNativeDims(t *testing.T) {
	path := writeUserCatalog(t, `
overrides:
  - id: qwen3-embed-0.6b
    specs:
      default_dims: 4096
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
	if m.Specs.DefaultDims != 512 {
		t.Fatalf("specs.default_dims = %d, want the catalogue value 512", m.Specs.DefaultDims)
	}
	if !strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("the warning must name the model, got %q", out)
	}
}
