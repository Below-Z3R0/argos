package db

import (
	"os"
	"path/filepath"
	"testing"
)

// Una base con meta.json corrupto es justo la que hay que poder borrar: exigir
// un meta válido para el borrado la dejaba imposible de sacar desde la CLI.
func TestRemoveDeletesABaseWithCorruptMetadata(t *testing.T) {
	m := New(t.TempDir())
	dir := m.Dir("rota")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := m.Remove("rota"); err != nil {
		t.Fatalf("Remove on a corrupt base: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory still there: %v", err)
	}
}

func TestRemoveRejectsNamesThatEscapeTheRoot(t *testing.T) {
	m := New(t.TempDir())
	for _, name := range []string{"", ".", "..", "../otra", "a/b"} {
		if err := m.Remove(name); err == nil {
			t.Errorf("Remove(%q) accepted an invalid name", name)
		}
	}
}

func TestRemoveMissingBaseIsAnError(t *testing.T) {
	m := New(t.TempDir())
	if err := m.Remove("nope"); err == nil {
		t.Fatal("Remove on a missing base returned no error")
	}
}

// Un directorio cualquiera bajo la raíz no es una base: sin meta.json, no se
// borra. La contracara del arreglo: no confundir "meta corrupto" con "no es
// una base".
func TestRemoveRefusesADirectoryWithoutMetadata(t *testing.T) {
	m := New(t.TempDir())
	dir := m.Dir("no-es-una-base")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "otra-cosa.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("no-es-una-base"); err == nil {
		t.Fatal("Remove deleted a directory that is not a base")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the directory was deleted anyway: %v", err)
	}
}
