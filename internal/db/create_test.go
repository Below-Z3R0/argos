package db

import (
	"context"
	"errors"
	"testing"
)

// fakeCollection is the port as a test double: it records what it was asked
// for and can fail on each of the two methods.
type fakeCollection struct {
	ensureErr    error
	indexesErr   error
	ensuredName  string
	ensuredDim   int
	ensuredQuant string
	indexed      string
	calls        int
}

func (f *fakeCollection) EnsureCollection(ctx context.Context, name string, dim int, quantization string) (bool, error) {
	f.calls++
	f.ensuredName = name
	f.ensuredDim = dim
	f.ensuredQuant = quantization
	if f.ensureErr != nil {
		return false, f.ensureErr
	}
	return true, nil
}

func (f *fakeCollection) EnsurePayloadIndexes(ctx context.Context, collection string) error {
	f.calls++
	f.indexed = collection
	return f.indexesErr
}

func TestCreateWithCollectionEnsuresTheCollectionAndItsIndexes(t *testing.T) {
	m := manager(t)
	st := &fakeCollection{}

	meta, err := m.CreateWithCollection(context.Background(), st, Meta{
		Name:   "notas",
		Source: source(t, "vault"),
		Model:  "bge-m3",
		Dims:   1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Collection != "argos_notas" {
		t.Fatalf("collection %q", meta.Collection)
	}
	if st.ensuredName != "argos_notas" {
		t.Fatalf("EnsureCollection recibió %q", st.ensuredName)
	}
	if st.ensuredDim != 1024 {
		t.Fatalf("EnsureCollection recibió %d dims", st.ensuredDim)
	}
	if st.indexed != "argos_notas" {
		t.Fatalf("EnsurePayloadIndexes recibió %q", st.indexed)
	}
	if _, err := m.Get("notas"); err != nil {
		t.Fatalf("la base no quedó registrada: %v", err)
	}
}

func TestCreateWithCollectionRollsBackWhenTheCollectionFails(t *testing.T) {
	m := manager(t)
	st := &fakeCollection{ensureErr: errors.New("qdrant caído")}

	_, err := m.CreateWithCollection(context.Background(), st, Meta{
		Name:   "notas",
		Source: source(t, "vault"),
	})
	if err == nil {
		t.Fatal("CreateWithCollection tuvo que fallar")
	}
	// La base sin colección es peor que no tener base: el rollback borra
	// el meta.json y la base deja de existir.
	if _, err := m.Get("notas"); err == nil {
		t.Fatal("la base quedó en disco tras el fallo de EnsureCollection")
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("quedaron bases: %v", list)
	}
}

func TestCreateWithCollectionRollsBackWhenTheIndexesFail(t *testing.T) {
	m := manager(t)
	st := &fakeCollection{indexesErr: errors.New("no se pudo crear el índice")}

	_, err := m.CreateWithCollection(context.Background(), st, Meta{
		Name:   "notas",
		Source: source(t, "vault"),
	})
	if err == nil {
		t.Fatal("CreateWithCollection tuvo que fallar")
	}
	if _, err := m.Get("notas"); err == nil {
		t.Fatal("la base quedó en disco tras el fallo de EnsurePayloadIndexes")
	}
}

func TestCreateWithCollectionRejectsTheBaseBeforeTouchingTheStore(t *testing.T) {
	m := manager(t)
	st := &fakeCollection{}

	// La superposición y el nombre inválido se siguen rechazando antes de
	// tocar el store: un error de la base no es un error del store.
	if _, err := m.CreateWithCollection(context.Background(), st, Meta{Name: "a/b", Source: source(t, "vault")}); err == nil {
		t.Fatal("un nombre inválido tiene que ser rechazado")
	}
	if st.calls != 0 {
		t.Fatalf("el store no tenía que recibir nada: %d llamadas", st.calls)
	}
}

func TestNextGenerationNameTakesTheFirstFreeSlot(t *testing.T) {
	m := manager(t)
	src := source(t, "vault")

	if got := m.NextGenerationName("notas"); got != "notas-v2" {
		t.Fatalf("nombre %q", got)
	}
	if _, err := m.CreateGeneration(Meta{Name: "notas-v2", Source: src}); err != nil {
		t.Fatal(err)
	}
	if got := m.NextGenerationName("notas"); got != "notas-v3" {
		t.Fatalf("nombre %q", got)
	}
	if _, err := m.CreateGeneration(Meta{Name: "notas-v3", Source: src}); err != nil {
		t.Fatal(err)
	}
	if got := m.NextGenerationName("notas"); got != "notas-v4" {
		t.Fatalf("nombre %q", got)
	}
}

func TestCreateNextGenerationKeepsTheSourceAndDerivesTheCollection(t *testing.T) {
	m := manager(t)
	src := source(t, "vault")
	parent, err := m.Create(Meta{Name: "notas", Source: src, Model: "bge-m3", Dims: 1024})
	if err != nil {
		t.Fatal(err)
	}

	fresh, err := m.CreateNextGeneration(GenerationSpec{
		Parent:       parent.Name,
		Source:       parent.Source,
		Model:        "qwen3-embed-0.6b",
		Dims:         768,
		Quantization: "int8",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Name != "notas-v2" {
		t.Fatalf("nombre %q", fresh.Name)
	}
	if fresh.Collection != "argos_notas-v2" {
		t.Fatalf("collection %q", fresh.Collection)
	}
	if fresh.Source != parent.Source {
		t.Fatalf("source %q", fresh.Source)
	}
	if fresh.Model != "qwen3-embed-0.6b" || fresh.Dims != 768 {
		t.Fatalf("meta %+v", fresh)
	}
	// El padre sigue existiendo: una generación no reemplaza a la base.
	if _, err := m.Get("notas"); err != nil {
		t.Fatalf("la base padre desapareció: %v", err)
	}
}
