package embed

import (
	"context"
	"testing"
)

// TestTheStubEmbedderWorksWithAndWithoutTheCPUArena covers both sides of
// resources.cpu_arena: the setting reaches SessionOptions either way and the
// session still embeds.
func TestTheStubEmbedderWorksWithAndWithoutTheCPUArena(t *testing.T) {
	for _, arena := range []bool{false, true} {
		arena := arena
		t.Run(map[bool]string{false: "sin arena", true: "con arena"}[arena], func(t *testing.T) {
			e, ok := openStubEmbedder(t, func(o *ORTOptions) { o.CPUArena = arena })
			if !ok {
				return
			}
			defer e.Close()
			vecs, err := e.EmbedPassages(context.Background(), []string{"hola"})
			if err != nil {
				t.Fatalf("embed: %v", err)
			}
			if len(vecs) != 1 || len(vecs[0]) == 0 {
				t.Fatalf("vectors = %v", vecs)
			}
		})
	}
}
