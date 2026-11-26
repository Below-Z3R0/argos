package db

import (
	"context"
	"fmt"
)

// Collection is the slice of the vector store a base needs when it is created.
//
// The base is the domain and the store is the adapter, so the port lives here:
// internal/store/qdrant implements it and internal/ingest declares the same two
// methods for its own use, as small interfaces belong to the consumer.
type Collection interface {
	EnsureCollection(ctx context.Context, name string, dim int, quantization string) (created bool, err error)
	EnsurePayloadIndexes(ctx context.Context, collection string) error
}

// CreateWithCollection registers the base and prepares its collection in one
// step. A base whose collection does not exist is worse than no base: search
// fails later, naming neither the base nor the collection. When the second
// half fails the first is undone.
func (m *Manager) CreateWithCollection(ctx context.Context, st Collection, meta Meta) (Meta, error) {
	created, err := m.Create(meta)
	if err != nil {
		return Meta{}, err
	}
	if _, err := st.EnsureCollection(ctx, created.Collection, created.Dims, created.Quantization); err != nil {
		_ = m.Remove(created.Name)
		return Meta{}, err
	}
	if err := st.EnsurePayloadIndexes(ctx, created.Collection); err != nil {
		_ = m.Remove(created.Name)
		return Meta{}, err
	}
	return created, nil
}

// NextGenerationName is the first free "<name>-vN", starting at 2. A new
// generation never overwrites the previous one: the old index stays
// searchable while the new one is built.
func (m *Manager) NextGenerationName(name string) string {
	candidate := name + "-v2"
	for i := 3; i < 100; i++ {
		if _, err := m.Get(candidate); err != nil {
			return candidate
		}
		candidate = fmt.Sprintf("%s-v%d", name, i)
	}
	return candidate
}

// GenerationSpec is what a new generation needs: the base it comes from and
// the model it will be indexed with.
type GenerationSpec struct {
	Parent       string
	Source       string
	Model        string
	Dims         int
	Quantization string
}

// CreateNextGeneration registers a fresh generation over the parent's source.
// The collection is derived from the new name, and the parent stays
// searchable: that is the whole point of a generation.
func (m *Manager) CreateNextGeneration(spec GenerationSpec) (Meta, error) {
	name := m.NextGenerationName(spec.Parent)
	return m.CreateGeneration(Meta{
		Name:         name,
		Source:       spec.Source,
		Collection:   "argos_" + name,
		Model:        spec.Model,
		Dims:         spec.Dims,
		Quantization: spec.Quantization,
	})
}
