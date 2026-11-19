package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// BUG-8: Get marca como ErrCorruptValue los errores de la BASE, no solo los
// del valor. El error de una base cerrada sale como "corrupt value", que es
// justo la distincion que el tipo dice hacer.
//
// Este test documenta el comportamiento ACTUAL.
func TestGetMarksDatabaseErrorsAsCorruptValue(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.Get("a.md")
	if err == nil {
		t.Fatal("Get on a closed database must fail")
	}
	if !errors.Is(err, ErrCorruptValue) {
		t.Fatalf("documenta el bug: hoy Get marca el error de base como corrupt value: %v", err)
	}
	if !strings.Contains(err.Error(), "database not open") {
		t.Fatalf("unexpected error: %v", err)
	}
	// All, en cambio, no lo marca: la distincion existe ahi y no en Get.
	all, aerr := m.All()
	if aerr == nil {
		t.Fatalf("expected an error, got %v", all)
	}
	if errors.Is(aerr, ErrCorruptValue) {
		t.Fatalf("All must not mark a database error as a corrupt value: %v", aerr)
	}
}

// BUG-7: un valor ilegible es invisible para All() (el prune no lo ve) pero
// sigue rompiendo Get(). El archivo queda sin indexar y sus puntos no se
// pueden borrar nunca.
//
// Este test documenta el comportamiento ACTUAL.
func TestCorruptRecordIsInvisibleToAllButFatalToGet(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Put(FileState{Rel: "good.md", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	injectCorruptValue(t, m, "bad.md")

	all, err := m.All()
	if err != nil {
		t.Fatalf("All must not fail: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("expected only the healthy record, got %+v", all)
	}
	if all[0].Rel != "good.md" {
		t.Fatalf("expected good.md, got %+v", all[0])
	}
	// El registro roto no aparece en ningun lado de All: el prune no lo ve.
	_, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrupt) != 1 || corrupt[0] != "bad.md" {
		t.Fatalf("expected the corrupt rel to be reported, got %+v", corrupt)
	}
	// Pero Get del mismo registro sigue fallando: el archivo no se indexa.
	if _, _, err := m.Get("bad.md"); err == nil {
		t.Fatal("documenta el bug: Get on a corrupt value must fail")
	}
}

// BUG-7: el primitivo de reparacion existe (Delete borra por clave) pero
// ningun comando del producto lo usa: AllWithCorrupt no tiene un solo
// llamador fuera de los tests.
//
// Este test documenta el comportamiento ACTUAL.
func TestDeleteRepairsACorruptRecord(t *testing.T) {
	m, _ := openTemp(t)
	injectCorruptValue(t, m, "bad.md")
	if err := m.Delete("bad.md"); err != nil {
		t.Fatalf("Delete of a corrupt record must work (it deletes by key): %v", err)
	}
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 || len(corrupt) != 0 {
		t.Fatalf("expected an empty manifest, got all=%+v corrupt=%+v", all, corrupt)
	}
}

// BUG-10: un valor que es JSON valido pero no describe un archivo (null, {})
// decodifica a un FileState vacio y se reporta como registro SANO con Rel
// vacio. El prune no lo puede borrar: Delete("") es un no-op silencioso.
//
// Este test documenta el comportamiento ACTUAL.
func TestEmptyJSONValueIsReportedAsAHealthyRecord(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte("ghost.md"), []byte(`null`))
	}); err != nil {
		t.Fatal(err)
	}
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrupt) != 0 {
		t.Fatalf("documenta el bug: the empty value is not reported as corrupt: %+v", corrupt)
	}
	if len(all) != 1 {
		t.Fatalf("expected the phantom to be reported as healthy, got %+v", all)
	}
	if all[0].Rel != "" {
		t.Fatalf("expected an empty rel, got %q", all[0].Rel)
	}
	// Y no hay forma de borrarlo con la API: la clave es "ghost.md", no "".
	if err := m.Delete(all[0].Rel); err != nil {
		t.Fatalf("Delete must not fail: %v", err)
	}
	if _, still, _ := m.Get("ghost.md"); !still {
		t.Fatal("documenta el bug: the phantom record should still be there")
	}
}

// BUG-9: All() devuelve el rel del VALOR, no la clave. Con los dos distintos,
// el prune decide y borra por el rel equivocado.
//
// Este test documenta el comportamiento ACTUAL.
func TestAllReturnsTheRelFromTheValueNotTheKey(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte("clave.md"), []byte(`{"rel":"otro.md","hash":"h"}`))
	}); err != nil {
		t.Fatal(err)
	}
	all, err := m.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("expected one record, got %+v", all)
	}
	if all[0].Rel != "otro.md" {
		t.Fatalf("documenta el bug: All returns the rel of the value, got %q", all[0].Rel)
	}
	// El prune borraria "otro.md" (que no existe) y dejaria "clave.md" viva.
	if err := m.Delete(all[0].Rel); err != nil {
		t.Fatal(err)
	}
	if _, still, _ := m.Get("clave.md"); !still {
		t.Fatal("documenta el bug: the entry under the real key should still be there")
	}
}

// BUG-12: el mensaje de Open culpa a "otro proceso" en TODOS los fallos,
// incluso cuando el archivo no es una base valida.
//
// Este test documenta el comportamiento ACTUAL.
func TestOpenBlamesAnotherProcessOnEveryError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.db")
	if err := os.WriteFile(path, []byte("esto no es una base"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Open(path)
	if err == nil {
		t.Fatal("expected Open to fail")
	}
	if !strings.Contains(err.Error(), "invalid database") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(err.Error(), "otro proceso") {
		t.Fatalf("documenta el bug: the message blames another process on a corrupt file: %v", err)
	}
}
