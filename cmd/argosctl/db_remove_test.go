package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
)

// db rm tiene que poder borrar una base cuyo meta.json está roto: es
// justamente la base que el operador necesita sacar. El comando no puede
// abortar en la lectura inicial del metadata.
func TestDBRemoveDeletesABaseWithCorruptMetadata(t *testing.T) {
	mgr := dbpkg.New(filepath.Join(t.TempDir(), "dbs"))
	dir := mgr.Dir("rota")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	// Qdrant inaccesible a propósito: el borrado de la base no puede
	// depender de que el servidor de vectores responda.
	cfg.Qdrant.URL = "127.0.0.1:1"
	if err := dbRemove(cfg, mgr, []string{"rota", "--force"}); err != nil {
		t.Fatalf("db rm con meta.json corrupto: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("la base sigue en disco: %v", err)
	}
}
