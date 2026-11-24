package manifest

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// captureWarnings redirects the slog warnings to a buffer for the duration of
// the test, so a test can assert that something was reported.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// BUG-8: Get marcaba como ErrCorruptValue los errores de la BASE, no solo los
// del valor. El error de una base cerrada salia como "corrupt value", que es
// justo la distincion que el tipo dice hacer: "no es una falla de la base".
//
// Este test documentaba el bug. Ahora la asercion esta invertida: el fallo de
// la base se marca con ErrDatabase y NUNCA con ErrCorruptValue.
func TestGetDoesNotMarkDatabaseErrorsAsCorruptValue(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, err := m.Get("a.md")
	if err == nil {
		t.Fatal("Get on a closed database must fail")
	}
	if errors.Is(err, ErrCorruptValue) {
		t.Fatalf("a database failure must not be reported as a corrupt value: %v", err)
	}
	if !errors.Is(err, ErrDatabase) {
		t.Fatalf("a database failure must be marked as such: %v", err)
	}
	if !strings.Contains(err.Error(), "database not open") {
		t.Fatalf("unexpected error: %v", err)
	}
	// All marca el mismo error de base con la misma marca: los dos verbos
	// del módulo dan el mismo veredicto sobre la misma taxonomia.
	all, aerr := m.All()
	if aerr == nil {
		t.Fatalf("expected an error, got %v", all)
	}
	if errors.Is(aerr, ErrCorruptValue) {
		t.Fatalf("All must not mark a database error as a corrupt value: %v", aerr)
	}
	if !errors.Is(aerr, ErrDatabase) {
		t.Fatalf("All must mark a database failure as such: %v", aerr)
	}
}

// BUG-7: un valor ilegible es invisible para All() (el prune no lo ve) y
// Get() lo trata como AUSENTE: el archivo se reindexa como si fuera nuevo y
// el Put siguiente pisa el registro roto. Antes Get() fallaba y el archivo
// quedaba muerto para siempre.
//
// Este test documentaba el bug. Ahora la asercion esta invertida.
func TestCorruptRecordIsTreatedAsAbsentByGetAndRepairedByPut(t *testing.T) {
	logs := captureWarnings(t)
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
	// El registro roto no aparece en All: el prune no lo ve.
	_, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrupt) != 1 || corrupt[0] != "bad.md" {
		t.Fatalf("expected the corrupt rel to be reported, got %+v", corrupt)
	}
	// Get tampoco lo declara sano: lo trata como ausente, asi que el archivo
	// se reindexa en la corrida siguiente.
	st, found, err := m.Get("bad.md")
	if err != nil {
		t.Fatalf("Get must not fail on a damaged record: %v", err)
	}
	if found {
		t.Fatal("a damaged record is not a usable record")
	}
	if st.Rel != "" || st.Hash != "" || len(st.Chunks) != 0 {
		t.Fatalf("expected the zero state, got %+v", st)
	}
	// Y el archivo queda vivo: el Put siguiente repara el registro.
	if err := m.Put(FileState{Rel: "bad.md", Hash: "h2"}); err != nil {
		t.Fatal(err)
	}
	got, found, err := m.Get("bad.md")
	if err != nil || !found {
		t.Fatalf("Get after the repair: found=%v err=%v", found, err)
	}
	if got.Hash != "h2" {
		t.Fatalf("expected the repaired record, got %+v", got)
	}
	all, corrupt, err = m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrupt) != 0 {
		t.Fatalf("expected the record to be repaired, got %+v", corrupt)
	}
	if len(all) != 2 {
		t.Fatalf("expected both records, got %+v", all)
	}
	// La reparacion no es silenciosa: el log nombra el registro danado.
	if !strings.Contains(logs.String(), "bad.md") {
		t.Fatalf("expected a warning naming the damaged record, got %q", logs.String())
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
// decodifica a un FileState vacio y se reporta como registro SANO.
//
// Este test documenta el comportamiento ACTUAL. Con la identidad por clave de
// BUG-9, el rel del fantasma es su clave, y por eso ahora se puede borrar con
// la API. Lo que sigue siendo un bug es que el prune lo tome por un archivo
// sano que fue borrado.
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
	// La clave es la identidad (BUG-9): el rel del registro es "ghost.md".
	if all[0].Rel != "ghost.md" {
		t.Fatalf("expected the key as the rel, got %q", all[0].Rel)
	}
	// Y con la clave conocida el fantasma se puede borrar con la API.
	if err := m.Delete(all[0].Rel); err != nil {
		t.Fatalf("Delete must not fail: %v", err)
	}
	if _, still, _ := m.Get("ghost.md"); still {
		t.Fatal("documenta el bug: the phantom record should still be there")
	}
}

// BUG-9: All() devolvia el rel del VALOR, no la clave. Con los dos distintos,
// el prune decide y borra por el rel equivocado.
//
// Este test documentaba el bug. Ahora la asercion esta invertida: la clave es
// la identidad del registro y es lo que All devuelve.
func TestAllReturnsTheRelOfTheKeyNotTheValue(t *testing.T) {
	logs := captureWarnings(t)
	m, _ := openTemp(t)
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte("clave.md"), []byte(`{"rel":"otro.md","hash":"h","chunks":[{"id":"id-1","hash":"c1"}]}`))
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
	if all[0].Rel != "clave.md" {
		t.Fatalf("All must return the rel of the key, got %q", all[0].Rel)
	}
	// Los ids de los chunks son los del registro: son los que el prune borra.
	if len(all[0].Chunks) != 1 || all[0].Chunks[0].ID != "id-1" {
		t.Fatalf("expected the chunk list to survive, got %+v", all[0].Chunks)
	}
	// El prune borra por el rel que devuelve All: con la clave, borra la
	// entrada real y no un archivo que no existe.
	if err := m.Delete(all[0].Rel); err != nil {
		t.Fatal(err)
	}
	if _, still, _ := m.Get("clave.md"); still {
		t.Fatal("the entry under the real key must be deletable with the rel All returns")
	}
	// Y la divergencia no es silenciosa: queda nombrada en el log.
	if !strings.Contains(logs.String(), "clave.md") {
		t.Fatalf("expected a warning naming the diverging record, got %q", logs.String())
	}
}

// BUG-9: la clave es la identidad. Get devuelve el rel que se pidio, no el
// que dice el valor.
func TestGetReturnsTheRelOfTheKeyNotTheValue(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte("clave.md"), []byte(`{"rel":"otro.md","hash":"h"}`))
	}); err != nil {
		t.Fatal(err)
	}
	st, found, err := m.Get("clave.md")
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("the record exists under that key")
	}
	if st.Rel != "clave.md" {
		t.Fatalf("Get must return the rel of the key, got %q", st.Rel)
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
