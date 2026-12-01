package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ataque adversarial al camino del documento: la base del manifiesto.
//
// Cada test afirma UN comportamiento. Los marcados con BUG afirman el
// comportamiento DEFECTUOSO de hoy: cuando se arregle, hay que invertir el
// test.

// TestPutOnAClosedManifestIsNotADatabaseError: el contrato del módulo dice
// que una falla de la base se marca con ErrDatabase.
func TestPutOnAClosedManifestIsNotADatabaseError(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	err := m.Put(FileState{Rel: "a.md", Hash: "h"})
	if err == nil {
		t.Fatal("expected an error on a closed manifest")
	}
	// BUG: Get y All marcan la falla de la base con ErrDatabase, pero Put y
	// Delete no: el error sale pelado ("database not open"). El llamador no
	// puede distinguir "la base se cayó" de "el estado era inválido", que
	// es justo la distinción que ErrDatabase existe para hacer. Cuando Put
	// y Delete marquen la falla con ErrDatabase, invertir este test.
	if errors.Is(err, ErrDatabase) {
		t.Fatalf("the bug was fixed: Put now marks the database failure: %v", err)
	}
	if errors.Is(err, ErrCorruptValue) {
		t.Fatalf("a closed database is not a corrupt value: %v", err)
	}
}

// TestDeleteOnAClosedManifestIsNotADatabaseError: la misma falta en Delete.
func TestDeleteOnAClosedManifestIsNotADatabaseError(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	err := m.Delete("a.md")
	if err == nil {
		t.Fatal("expected an error on a closed manifest")
	}
	// BUG: igual que en Put: la falla de la base no se marca con
	// ErrDatabase. Cuando Delete lo marque, invertir este test.
	if errors.Is(err, ErrDatabase) {
		t.Fatalf("the bug was fixed: Delete now marks the database failure: %v", err)
	}
}

// TestTheManifestDoesNotNoticeThatItsFileWasReplaced: la base del manifiesto
// se borra a mano mientras el proceso la tiene abierta.
func TestTheManifestDoesNotNoticeThatItsFileWasReplaced(t *testing.T) {
	m, path := openTemp(t)
	if err := m.Put(FileState{Rel: "a.md", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	// El operador (o un rsync descuidado) borra el archivo del manifiesto.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// El manifiesto sigue abierto y sigue aceptando escrituras: el sistema
	// de archivos las manda al inode que ya no tiene nombre.
	if err := m.Put(FileState{Rel: "b.md", Hash: "h2"}); err != nil {
		t.Fatalf("the write to the unlinked file failed: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	// Un Open nuevo sobre la misma ruta crea OTRO manifiesto, vacío.
	m2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	all, _ := m2.All()
	if len(all) != 0 {
		t.Fatalf("the new manifest has %d records: %+v", len(all), all)
	}
	// BUG: el manifiesto no se da cuenta de que su archivo fue reemplazado:
	// las escrituras siguientes van a un inode sin nombre y el estado
	// disappears. Consecuencia: si el operador borra el manifiesto para
	// empezar de cero, el indexador sigue escribiendo en el archivo viejo y
	// el manifiesto nuevo queda vacío: la próxima corrida cree que no hay
	// nada indexado y reindexa todo el vault. Cuando el manifiesto detecte
	// el cambio de inode, invertir este test.
	if _, found, err := m2.Get("a.md"); err != nil || found {
		t.Fatalf("the record survived the replacement: found=%v err=%v", found, err)
	}
}

// TestOpenOnADirectoryFailsWithAClearError: la ruta del manifiesto es un
// directorio.
func TestOpenOnADirectoryFailsWithAClearError(t *testing.T) {
	dir := t.TempDir()
	_, err := Open(dir)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "manifest: open") {
		t.Fatalf("err = %v", err)
	}
}

// TestOpenOnAPathWhoseParentIsAFileFails: el padre de la ruta del manifiesto
// es un archivo.
func TestOpenOnAPathWhoseParentIsAFileFails(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "bloqueante")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Open(filepath.Join(blocker, "manifest.db"))
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "manifest: create directory") {
		t.Fatalf("err = %v", err)
	}
}
