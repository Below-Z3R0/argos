package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
)

// TestConfigSetIndexCollectionChangesItAlways pins que `config set
// index.collection` cambia el valor siempre: la clave no es "la primera
// base", es un valor que el usuario puede cambiar cuando quiera.
func TestConfigSetIndexCollectionChangesItAlways(t *testing.T) {
	home := newHome(t)

	captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "mi_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	cfg, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if cfg.Index.Collection != "mi_coleccion" {
		t.Fatalf("index.collection = %q, want mi_coleccion", cfg.Index.Collection)
	}

	// Un segundo set cambia el valor otra vez: no hay "primera vez" en
	// esta clave.
	captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "otra_coleccion"}); err != nil {
			t.Fatalf("config set: %v", err)
		}
	})
	cfg, err = config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if cfg.Index.Collection != "otra_coleccion" {
		t.Fatalf("index.collection = %q, want otra_coleccion", cfg.Index.Collection)
	}
}

// TestConfigSetIndexCollectionRefusesAnEmptyValue pins que la colección no
// puede quedar vacía por un `set`: la vuelta al default es `reset`.
func TestConfigSetIndexCollectionRefusesAnEmptyValue(t *testing.T) {
	home := newHome(t)

	captureOutput(t, func() {
		err := cmdConfig([]string{"set", "index.collection", ""})
		if err == nil {
			t.Fatal("config set index.collection con un valor vacío tuvo que fallar")
		}
		if !strings.Contains(err.Error(), "reset") {
			t.Fatalf("el error no dice cómo volver al default: %v", err)
		}
	})
	// La config no se toco.
	if _, err := os.Stat(configPath(t, home)); err == nil {
		data, _ := os.ReadFile(configPath(t, home))
		if strings.Contains(string(data), "collection:") {
			t.Fatalf("el set fallido escribió la config: %s", data)
		}
	}
}

// TestSetInitialCollectionSetsItWhenItIsEmpty pins que la primera base
// creada deja su colección como configuración inicial.
func TestSetInitialCollectionSetsItWhenItIsEmpty(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)
	cfg.Index.Collection = ""
	path := configPath(t, home)

	out, _ := captureOutput(t, func() {
		if err := setInitialCollection(cfg, path, "argos_notas"); err != nil {
			t.Fatalf("setInitialCollection: %v", err)
		}
	})
	if !strings.Contains(out, "argos_notas") {
		t.Fatalf("no dice qué colección dejó: %q", out)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if saved.Index.Collection != "argos_notas" {
		t.Fatalf("index.collection = %q, want argos_notas", saved.Index.Collection)
	}
}

// TestSetInitialCollectionLeavesAConfiguredCollectionAlone pins que una
// colección ya configurada no se cambia: la primera base no pisa la
// elección del usuario.
func TestSetInitialCollectionLeavesAConfiguredCollectionAlone(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)
	cfg.Index.Collection = "la_que_ya_esta"
	path := configPath(t, home)
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := setInitialCollection(cfg, path, "argos_notas"); err != nil {
			t.Fatalf("setInitialCollection: %v", err)
		}
	})
	if strings.Contains(out, "configuración inicial") {
		t.Fatalf("no debía tocar una colección ya configurada: %q", out)
	}
	saved, err := config.Load(path)
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if saved.Index.Collection != "la_que_ya_esta" {
		t.Fatalf("index.collection = %q, want la_que_ya_esta", saved.Index.Collection)
	}
}

// TestTheDefaultConfigHasNoCollection pins que el default es vacío: el
// nombre "argos_vault" no correspondía a ninguna base y mandaba al
// indexado y a la búsqueda a una colección que no existía.
func TestTheDefaultConfigHasNoCollection(t *testing.T) {
	cfg := config.Default()
	if cfg.Index.Collection != "" {
		t.Fatalf("el default de index.collection = %q, want the empty one", cfg.Index.Collection)
	}
}

// TestAConfigWithoutACollectionIsValid pins que una config sin colección es
// legal: no hay colección hasta que se cree una base.
func TestAConfigWithoutACollectionIsValid(t *testing.T) {
	home := newHome(t)
	cfg := testConfig(t, home)
	cfg.Index.Collection = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("una config sin colección tiene que ser válida: %v", err)
	}
}

// TestTheConfigFileWithoutACollectionLoads pins que un archivo de
// configuración sin la clave collection se carga sin complaintas: la clave
// ausente es el default vacío.
func TestTheConfigFileWithoutACollectionLoads(t *testing.T) {
	home := newHome(t)
	writeConfigFile(t, home, "paths:\n  home: "+home+"\n")

	cfg, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("cargar una config sin collection: %v", err)
	}
	if cfg.Index.Collection != "" {
		t.Fatalf("index.collection = %q, want the empty default", cfg.Index.Collection)
	}
}

// TestTheConfigFileWithACollectionLoads pins que un archivo con la clave
// sigue mandando: el default vacío no pisa lo que el usuario escribió.
func TestTheConfigFileWithACollectionLoads(t *testing.T) {
	home := newHome(t)
	writeConfigFile(t, home, "index:\n  collection: argos_notas\n")

	cfg, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("cargar una config con collection: %v", err)
	}
	if cfg.Index.Collection != "argos_notas" {
		t.Fatalf("index.collection = %q, want argos_notas", cfg.Index.Collection)
	}
}

// TestTheIndexOfAConfigWithoutACollectionFails pins que indexar sin
// colección no es un indexado a una colección llamada "": es un error que
// dice qué hacer.
func TestTheIndexOfAConfigWithoutACollectionFails(t *testing.T) {
	home := newHome(t)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, home, "paths:\n  home: "+home+"\n  vault: "+corpus+"\n")

	_, _ = captureOutput(t, func() {
		err := cmdIndex([]string{})
		if err == nil {
			t.Fatal("indexar sin colección tuvo que fallar")
		}
		if !strings.Contains(err.Error(), "collection") {
			t.Fatalf("el error no dice de la colección: %v", err)
		}
	})
}

// TestTheIndexDryRunWithoutACollectionStillListsTheVault pins que el
// dry-run no necesita colección: no escribe nada, así que no hay destino
// que revisar.
func TestTheIndexDryRunWithoutACollectionStillListsTheVault(t *testing.T) {
	home := newHome(t)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corpus, "a.md"), []byte("# H\n\nhola\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, home, "paths:\n  home: "+home+"\n  vault: "+corpus+"\n")

	out, _ := captureOutput(t, func() {
		if err := cmdIndex([]string{"--dry-run"}); err != nil {
			t.Fatalf("index --dry-run: %v", err)
		}
	})
	if !strings.Contains(out, "total") {
		t.Fatalf("el dry-run no listó el vault:\n%s", out)
	}
}
