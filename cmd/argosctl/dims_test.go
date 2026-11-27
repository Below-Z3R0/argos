package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// TestValidateDimsChecksTheEffectiveValueAgainstTheCatalogue: la medida
// que va a la colección tiene que ser una que el modelo pueda producir.
func TestValidateDimsChecksTheEffectiveValueAgainstTheCatalogue(t *testing.T) {
	cases := []struct {
		name string
		m    registry.Model
		dims int
		want string
	}{
		{
			name: "sin dims",
			m:    registry.Model{ID: "m", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 1024}},
			dims: 0,
			want: "mayores que cero",
		},
		{
			name: "mas que el modelo",
			m:    registry.Model{ID: "m", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 1024, MRL: true}},
			dims: 2048,
			want: "produce hasta 1024",
		},
		{
			name: "truncado sin MRL",
			m:    registry.Model{ID: "m", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 1024}},
			dims: 512,
			want: "no es MRL",
		},
		{
			name: "truncado con MRL",
			m:    registry.Model{ID: "m", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 1024, MRL: true}},
			dims: 512,
			want: "",
		},
		{
			name: "las del modelo",
			m:    registry.Model{ID: "m", Task: registry.TaskEmbedding, Specs: registry.Specs{Dims: 1024}},
			dims: 1024,
			want: "",
		},
		{
			name: "un reranker no produce vectores",
			m:    registry.Model{ID: "r", Task: registry.TaskReranker},
			dims: 512,
			want: "no produce vectores",
		},
	}
	for _, tc := range cases {
		err := validateDims(tc.m, tc.dims)
		if tc.want == "" {
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("%s: se esperaba un error", tc.name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: el error %q no dice %q", tc.name, err.Error(), tc.want)
		}
	}
}

// TestDBCreateRefusesDimsTheModelCannotProduce: una base con una medida
// que el modelo no produce queda sin indexar, así que no se crea.
func TestDBCreateRefusesDimsTheModelCannotProduce(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	// El modelo del catálogo produce 1024: 2048 no entran.
	cfg.Index.Dims = 2048

	captureOutput(t, func() {
		_, err := dbCreate(cfg, mgr, []string{corpus, "--name", "notas"})
		if err == nil {
			t.Fatal("db create con dims imposibles tuvo que fallar")
		}
		if !strings.Contains(err.Error(), "produce hasta 1024") {
			t.Fatalf("db create: el error tiene que decir las dos cifras, vino %v", err)
		}
	})
	// La base no quedó en disco.
	if _, statErr := os.Stat(mgr.Dir("notas")); !os.IsNotExist(statErr) {
		t.Fatalf("la base quedó en disco tras el fallo: %v", statErr)
	}
}

// TestDBCreateRefusesToTruncateAModelWithoutMRL: truncar un modelo que no
// es Matryoshka pierde más calidad de la esperada. La base queda con una
// medida que el modelo no produce.
func TestDBCreateRefusesToTruncateAModelWithoutMRL(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	cfg := testConfig(t, home)
	installModel(t, home, "embedding", "e5-base")
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	// e5-base produce 768 y no es MRL: 512 no son sus dims.
	cfg.Index.Dims = 512

	captureOutput(t, func() {
		_, err := dbCreate(cfg, mgr, []string{corpus, "--name", "notas", "--model", "e5-base"})
		if err == nil {
			t.Fatal("db create con dims truncados sin MRL tuvo que fallar")
		}
		if !strings.Contains(err.Error(), "no es MRL") {
			t.Fatalf("db create: el error tiene que decir que no es MRL, vino %v", err)
		}
	})
	if _, statErr := os.Stat(mgr.Dir("notas")); !os.IsNotExist(statErr) {
		t.Fatalf("la base quedó en disco tras el fallo: %v", statErr)
	}
}
