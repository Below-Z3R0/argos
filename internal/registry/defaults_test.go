package registry

import (
	"strings"
	"testing"
)

// --- BUG-10: un default por tarea, garantizado y el del usuario vale ------
//
// `Default(task)` devolvía el primer match en orden de slice, así que el
// `default: true` del usuario era letra muerta: el embebido ganaba siempre.

// TestLoadFileUserDefaultReplacesTheEmbeddedOne: un modelo nuevo con
// `default: true` deja de ser letra muerta.
func TestLoadFileUserDefaultReplacesTheEmbeddedOne(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: my-model
    name: My Model
    task: embedding
    tier: light
    default: true
    specs:
      dims: 512
    files:
      - url: https://example.com/m.onnx
        dest: model.onnx
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Default(TaskEmbedding)
	if err != nil {
		t.Fatalf("Default(embedding): %v", err)
	}
	if m.ID != "my-model" {
		t.Fatalf("Default(embedding) = %q, want my-model", m.ID)
	}
	// El default anterior dejó de serlo: si no, habría dos.
	old, err := got.Get("qwen3-embed-0.6b")
	if err != nil {
		t.Fatal(err)
	}
	if old.Default {
		t.Fatal("the embedded entry is still the default: there would be two")
	}
}

// TestLoadFileUserOverrideDefaultReplacesTheEmbeddedOne: lo mismo por el
// camino de `overrides:`.
func TestLoadFileUserOverrideDefaultReplacesTheEmbeddedOne(t *testing.T) {
	path := writeUserCatalog(t, `
overrides:
  - id: bge-m3
    default: true
`)
	got, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	m, err := got.Default(TaskEmbedding)
	if err != nil {
		t.Fatalf("Default(embedding): %v", err)
	}
	if m.ID != "bge-m3" {
		t.Fatalf("Default(embedding) = %q, want bge-m3", m.ID)
	}
}

// TestLoadFileFirstDefaultClaimWins: dos modelos piden el mismo default.
// El primero gana y el segundo avisa: no puede haber dos.
func TestLoadFileFirstDefaultClaimWins(t *testing.T) {
	path := writeUserCatalog(t, `
models:
  - id: first-claim
    name: First Claim
    task: embedding
    tier: light
    default: true
    specs:
      dims: 512
    files:
      - url: https://example.com/a.onnx
        dest: model.onnx
  - id: second-claim
    name: Second Claim
    task: embedding
    tier: light
    default: true
    specs:
      dims: 512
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
		t.Fatalf("LoadFile: %v", err)
	}
	if !strings.Contains(out, "first-claim") || !strings.Contains(out, "second-claim") {
		t.Fatalf("the warning must name both models, got %q", out)
	}
	m, err := got.Default(TaskEmbedding)
	if err != nil {
		t.Fatalf("Default(embedding): %v", err)
	}
	if m.ID != "first-claim" {
		t.Fatalf("Default(embedding) = %q, want first-claim", m.ID)
	}
}

// TestValidateRejectsATaskWithoutADefault: el módulo garantiza un default
// por tarea.
func TestValidateRejectsATaskWithoutADefault(t *testing.T) {
	c := Catalog{Models: []Model{
		{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "light", Specs: Specs{Dims: 8},
			Files: []File{{URL: "https://example.com/a.onnx", Dest: "model.onnx"}}},
		{ID: "b", Name: "B", Task: TaskEmbedding, Tier: "light", Specs: Specs{Dims: 8},
			Files: []File{{URL: "https://example.com/b.onnx", Dest: "model.onnx"}}},
	}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected a validation error: the task has no default")
	}
	if !strings.Contains(err.Error(), TaskEmbedding) {
		t.Fatalf("the error must name the task, got %v", err)
	}
}

// TestValidateRejectsTwoDefaultsForATask: dos defaults son una ambigüedad.
func TestValidateRejectsTwoDefaultsForATask(t *testing.T) {
	c := Catalog{Models: []Model{
		{ID: "a", Name: "A", Task: TaskEmbedding, Tier: "light", Default: true, Specs: Specs{Dims: 8},
			Files: []File{{URL: "https://example.com/a.onnx", Dest: "model.onnx"}}},
		{ID: "b", Name: "B", Task: TaskEmbedding, Tier: "light", Default: true, Specs: Specs{Dims: 8},
			Files: []File{{URL: "https://example.com/b.onnx", Dest: "model.onnx"}}},
	}}
	err := c.Validate()
	if err == nil {
		t.Fatal("expected a validation error: the task has two defaults")
	}
	if !strings.Contains(err.Error(), TaskEmbedding) {
		t.Fatalf("the error must name the task, got %v", err)
	}
}

// TestEmbeddedCatalogHasOneDefaultPerTask: la garantía vale para el
// catálogo embebido.
func TestEmbeddedCatalogHasOneDefaultPerTask(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range c.Tasks() {
		var count int
		for _, m := range c.ByTask(task) {
			if m.Default {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("task %q has %d defaults, want exactly 1", task, count)
		}
	}
}
