package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// missingCollectionStore es un store cuya colección no está. El chequeo de
// existencia dice que no y la búsqueda falla por lo mismo.
type missingCollectionStore struct {
	existsCalls int
	searchCalls int
}

func (s *missingCollectionStore) Search(_ context.Context, coll string, _ []float32, _ int, _ map[string]string) ([]runtime.Hit, error) {
	s.searchCalls++
	return nil, errors.New("collection not found: " + coll)
}

func (s *missingCollectionStore) SearchHybrid(_ context.Context, coll string, _ []float32, _ []uint32, _ []float32, _ int, _ map[string]string) ([]runtime.Hit, error) {
	s.searchCalls++
	return nil, errors.New("collection not found: " + coll)
}

func (s *missingCollectionStore) Health(context.Context) error { return nil }

// CollectionExists es el preflight que el motor tiene que hacer antes de
// cargar el modelo. Hoy nadie lo pregunta: el motor carga el modelo primero
// y el error de RAM tapa el de la colección.
func (s *missingCollectionStore) CollectionExists(_ context.Context, _ string) (bool, error) {
	s.existsCalls++
	return false, nil
}

// TestSearchSaysTheCollectionIsMissingBeforeLoadingTheModel reproduce el
// error enmascarado: la colección no existe y no hay RAM para el modelo, así
// que el mensaje que ve el usuario era "RAM insuficiente" y la causa real
// (la colección que no existe) nunca se veía.
func TestSearchSaysTheCollectionIsMissingBeforeLoadingTheModel(t *testing.T) {
	cfg := testConfig(t)
	cat := &registry.Catalog{Models: []registry.Model{
		{ID: "embed", Name: "E", Task: registry.TaskEmbedding, Tier: "balanced", Default: true,
			Specs: registry.Specs{Dims: 2, RAMMB: 4096}},
	}}
	store := &missingCollectionStore{}
	e := New(cfg, cat, store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})
	// La máquina no tiene RAM para el modelo: sin el preflight, este es el
	// error que gana y el de la colección se pierde.
	e.ramAvailable = func() int { return 512 }

	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err == nil {
		t.Fatal("se esperaba un error")
	}
	if !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("error = %v, want ErrCollectionNotFound (hoy gana el de RAM)", err)
	}
	if errors.Is(err, ErrInsufficientRAM) {
		t.Fatalf("error = %v, must not be the RAM error", err)
	}
	if !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("error = %v, want the missing-collection message", err)
	}
	// El modelo ni se tocó: el preflight va antes.
	if store.existsCalls == 0 {
		t.Fatal("el motor no comprobó la colección")
	}
	if store.searchCalls != 0 {
		t.Fatalf("store search calls = %d, want 0 (el preflight corta antes)", store.searchCalls)
	}
}

// TestSearchWithAMissingCollectionDoesNotTouchTheModel es el caso simple:
// la colección no está y el motor lo dice sin cargar nada.
func TestSearchWithAMissingCollectionDoesNotTouchTheModel(t *testing.T) {
	cfg := testConfig(t)
	store := &missingCollectionStore{}
	loads := 0
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) {
			loads++
			return &countingEmbedder{}, nil
		},
	})

	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("error = %v, want ErrCollectionNotFound", err)
	}
	if loads != 0 {
		t.Fatalf("loads = %d, want 0 (el modelo no se carga si la colección no está)", loads)
	}
}

// TestResolveWithoutACollectionFailsWithAnActionableMessage pins que la
// resolución de la base por defecto sin colección configurada falla con un
// mensaje que dice qué hacer: sin colección no hay nada que resolver.
func TestResolveWithoutACollectionFailsWithAnActionableMessage(t *testing.T) {
	cfg := testConfig(t)
	cfg.Index.Collection = ""
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})

	_, err := e.Resolve("")
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
	if !strings.Contains(err.Error(), "index.collection") {
		t.Fatalf("error = %v, want the hint about index.collection", err)
	}
}

// TestResolveWithACollectionUsesIt pins que la colección configurada es la
// que resuelve la base por defecto.
func TestResolveWithACollectionUsesIt(t *testing.T) {
	cfg := testConfig(t)
	cfg.Index.Collection = "mi_coleccion"
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})

	target, err := e.Resolve("")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if target.Collection != "mi_coleccion" {
		t.Fatalf("collection = %q, want mi_coleccion", target.Collection)
	}
}

// TestSearchWithoutACollectionConfiguredIsAnInvalidRequest pins el otro
// extremo: sin colección configurada no hay nada que buscar y el motor lo
// dice con el mensaje que dice qué hacer.
func TestSearchWithoutACollectionConfiguredIsAnInvalidRequest(t *testing.T) {
	cfg := testConfig(t)
	cfg.Index.Collection = ""
	e := New(cfg, catalog(), &fakeStore{}, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})

	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("error = %v, want ErrInvalidRequest", err)
	}
	if !strings.Contains(err.Error(), "index.collection") {
		t.Fatalf("error = %v, want the hint about index.collection", err)
	}
}

// TestSearchTellsWhichCollectionIsMissing pins que el mensaje dice cuál
// colección falta: el error tiene que nombrar la que no está.
func TestSearchTellsWhichCollectionIsMissing(t *testing.T) {
	cfg := testConfig(t)
	store := &missingCollectionStore{}
	e := New(cfg, catalog(), store, Factories{
		Embedder: func(registry.Model, int) (Embedder, error) { return &countingEmbedder{}, nil },
	})

	_, err := e.Search(context.Background(), SearchRequest{Query: "q", Rerank: "off"})
	if err == nil {
		t.Fatal("se esperaba un error")
	}
	if !strings.Contains(err.Error(), `"c"`) {
		t.Fatalf("error = %v, want the name of the missing collection", err)
	}
}
