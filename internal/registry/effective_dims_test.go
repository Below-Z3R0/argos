package registry

import (
	"strings"
	"testing"
)

// --- BUG-11: un 0 que significa algo ---------------------------------------
//
// `EffectiveDims()` devolvía 0 para los rerankers y también 0 para un
// modelo de embedding al que le faltaban las dims. El mismo número
// significaba dos cosas: "este modelo no produce vectores" y "no lo sé".
// El 0 ambiguo es el que hace que un `if dims > 0` en medio del camino sea
// la única salida.
//
// Con BUG-12 (todo modelo de embedding declara sus dims) el 0 queda
// unívoco: significa "este modelo no produce vectores".

// TestEveryEmbeddingModelHasDims: en el catálogo embebido ningún modelo de
// embedding se queda sin dims, así que su EffectiveDims nunca es 0.
func TestEveryEmbeddingModelHasDims(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Models {
		if m.Task != TaskEmbedding {
			continue
		}
		if m.EffectiveDims() <= 0 {
			t.Errorf("the embedding model %q reports %d dims", m.ID, m.EffectiveDims())
		}
	}
}

// TestRerankersReportNoVectorDims: el 0 de un reranker es la respuesta
// correcta, no un dato que falte. Un reranker puntúa pares y no produce
// vectores.
func TestRerankersReportNoVectorDims(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var rerankers int
	for _, m := range c.Models {
		if m.Task != TaskReranker {
			continue
		}
		rerankers++
		if m.EffectiveDims() != 0 {
			t.Errorf("the reranker %q reports %d dims, want 0", m.ID, m.EffectiveDims())
		}
	}
	if rerankers == 0 {
		t.Fatal("the catalogue has no reranker to check")
	}
}

// TestZeroDimsMeansNoVectors: en un catálogo validado el 0 significa una
// sola cosa. Un consumidor que use EffectiveDims para decidir una dimensión
// de colección puede confiar en el número.
func TestZeroDimsMeansNoVectors(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Models {
		zero := m.EffectiveDims() == 0
		vectors := m.Task == TaskEmbedding
		if zero == vectors {
			t.Errorf("the model %q reports %d dims and task %q: the 0 and the task have to agree",
				m.ID, m.EffectiveDims(), m.Task)
		}
	}
}

// TestAValidatedCatalogueHasNoAmbiguousZero: la garantía es del módulo, no
// del dato. Una entrada de embedding sin dims no pasa la validación, así
// que un catálogo validado no puede tener un 0 ambiguo.
func TestAValidatedCatalogueHasNoAmbiguousZero(t *testing.T) {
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
}

// TestProducesVectorsIsTheExplicitQuestion: la pregunta "produce vectores"
// tiene su propia respuesta, sin depender de interpretar un 0.
func TestProducesVectorsIsTheExplicitQuestion(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range c.Models {
		want := m.Task == TaskEmbedding
		if m.ProducesVectors() != want {
			t.Errorf("the model %q: ProducesVectors() = %t, want %t", m.ID, m.ProducesVectors(), want)
		}
		// El 0 y la pregunta tienen que coincidir.
		if (m.EffectiveDims() == 0) == want {
			t.Errorf("the model %q reports %d dims and ProducesVectors() = %t", m.ID, m.EffectiveDims(), want)
		}
	}
}

// TestProducesVectorsOnAHandBuiltModel: la respuesta no depende del
// catálogo: sale de la tarea del modelo.
func TestProducesVectorsOnAHandBuiltModel(t *testing.T) {
	if !(Model{Task: TaskEmbedding}).ProducesVectors() {
		t.Error("an embedding model produces vectors")
	}
	if (Model{Task: TaskReranker}).ProducesVectors() {
		t.Error("a reranker does not produce vectors")
	}
}
