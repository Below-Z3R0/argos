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

// BUG-10: un valor que es JSON valido pero no describe ningun archivo (null,
// {}) decodifica a un FileState vacio y se reportaba como registro SANO.
//
// Este test documentaba el bug. Ahora la asercion esta invertida: un valor
// que no describe nada es un registro danado, y lo dice la lista de
// corruptos (con la clave, que si se conoce).
func TestEmptyJSONValueIsReportedAsACorruptRecord(t *testing.T) {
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
	if len(all) != 0 {
		t.Fatalf("a value that describes no file must not be a healthy record: %+v", all)
	}
	if len(corrupt) != 1 || corrupt[0] != "ghost.md" {
		t.Fatalf("expected the phantom to be reported as corrupt, got %+v", corrupt)
	}
	// Y Get da el mismo veredicto que All: un registro que no describe nada
	// es AUSENTE, no un archivo sano (misma regla que BUG-7).
	st, found, err := m.Get("ghost.md")
	if err != nil {
		t.Fatalf("Get must not fail on a phantom record: %v", err)
	}
	if found {
		t.Fatal("a phantom record must not be reported as found")
	}
	if st.Rel != "" || st.Hash != "" || len(st.Chunks) != 0 {
		t.Fatalf("expected the zero state, got %+v", st)
	}
	// Con la clave conocida el fantasma se puede borrar con la API: el
	// registro no nombra ningun archivo, asi que borrarlo no borra nada.
	if err := m.Delete("ghost.md"); err != nil {
		t.Fatalf("Delete must not fail: %v", err)
	}
	all, corrupt, err = m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 || len(corrupt) != 0 {
		t.Fatalf("expected an empty manifest, got all=%+v corrupt=%+v", all, corrupt)
	}
}

// BUG-10: un valor que decodifica pero no tiene ni hash ni ids de chunks
// tampoco describe un archivo indexado: no se puede comparar con el hash
// nuevo para saber si el archivo cambio, ni se puede borrar por id.
//
// Este test documentaba el bug. Ahora la asercion esta invertida.
func TestRecordWithoutHashNorChunksIsReportedAsACorruptRecord(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte("ghost.md"), []byte(`{"rel":"ghost.md"}`))
	}); err != nil {
		t.Fatal(err)
	}
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatalf("a record with no hash and no chunks must not be healthy: %+v", all)
	}
	if len(corrupt) != 1 || corrupt[0] != "ghost.md" {
		t.Fatalf("expected the record to be reported as corrupt, got %+v", corrupt)
	}
	// Y Get tampoco lo declara sano.
	if _, found, err := m.Get("ghost.md"); err != nil || found {
		t.Fatalf("Get must treat it as absent: found=%v err=%v", found, err)
	}
}

// Un archivo que produjo cero chunks SI es un archivo: tiene hash y solo le
// falta la lista de ids. El arreglo de BUG-10 no puede confundirlo con un
// registro fantasma.
func TestRecordWithHashAndNoChunksIsHealthy(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte("empty.md"), []byte(`{"rel":"empty.md","hash":"h"}`))
	}); err != nil {
		t.Fatal(err)
	}
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrupt) != 0 {
		t.Fatalf("expected no corrupt records, got %+v", corrupt)
	}
	if len(all) != 1 || all[0].Rel != "empty.md" || all[0].Hash != "h" {
		t.Fatalf("expected the healthy record, got %+v", all)
	}
}

// BUG-10, defensa de fondo: Put no puede dejar un registro que describe
// ningun archivo. Si lo hiciera, el registro que entra no se puede leer
// despues: Get lo trataria como ausente y All lo reportaria como corrupto.
// El que escribe y el que lee tienen que hablar del mismo registro.
func TestPutRejectsAStateThatDescribesNoFile(t *testing.T) {
	m, _ := openTemp(t)
	err := m.Put(FileState{Rel: "ghost.md"})
	if err == nil {
		t.Fatal("Put must fail when the state describes no file")
	}
	if !strings.Contains(err.Error(), "manifest: put") {
		t.Fatalf("unexpected error: %v", err)
	}
	// Y no escribio nada: el manifiesto sigue vacio.
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 || len(corrupt) != 0 {
		t.Fatalf("expected an empty manifest, got all=%+v corrupt=%+v", all, corrupt)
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

// BUG-11: el mensaje de Open culpara a "otro proceso" en TODOS los fallos,
// incluso cuando el archivo no es una base valida. El mensaje decia dos
// cosas y las dos eran falsas: el archivo no lo tiene nadie abierto, esta
// danado, y el sufijo mandaba al operador a buscar un proceso fantasma.
//
// Este test documentaba el bug. Ahora la asercion esta invertida: el sufijo
// del lock aparece SOLO cuando el error es el del lock (bolt.ErrTimeout).
func TestOpenDoesNotBlameAnotherProcessWhenTheFileIsNotADatabase(t *testing.T) {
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
	if strings.Contains(err.Error(), "otro proceso") {
		t.Fatalf("a file that is not a database is not held by another process: %v", err)
	}
}
