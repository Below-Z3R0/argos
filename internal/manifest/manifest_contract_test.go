package manifest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// openTemp opens a manifest inside a fresh temp dir and closes it at the end
// of the test.
func openTemp(t *testing.T) (*Manifest, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manifest.db")
	m, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m, path
}

// injectCorruptValue writes a value that is not valid JSON straight into the
// bucket, bypassing the API. It is the only way to reproduce a manifest that
// was damaged on disk.
func injectCorruptValue(t *testing.T, m *Manifest, rel string) {
	t.Helper()
	err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Put([]byte(rel), []byte("{not json"))
	})
	if err != nil {
		t.Fatalf("inject corrupt value: %v", err)
	}
}

// demoteBucketToPlainKey turns the "files" bucket into a plain key in the
// root bucket, so the next Open finds a conflicting value where it expects a
// bucket. It manipulates the raw page because bbolt has no public API to
// write a root-level key.
func demoteBucketToPlainKey(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	needle := []byte("files")
	for i := 0; i+len(needle)+16 <= len(data); i++ {
		if !bytes.Equal(data[i:i+len(needle)], needle) {
			continue
		}
		// A leaf element is {flags, pos, ksize, vsize} followed by the key,
		// so the flags word sits 16 bytes before the key. Bit 0 of the flags
		// is BucketLeafFlag.
		flags := binary.LittleEndian.Uint32(data[i-16 : i-12])
		if flags&0x01 != 0x01 {
			continue
		}
		data[i-16] &^= 0x01
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
		return
	}
	t.Skip("no bucket-leaf element found: bbolt changed its page layout")
}

func TestOpenCreatesMissingParentDirectories(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "collection", "manifest.db")
	m, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer m.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("manifest file not created: %v", err)
	}
	if err := m.Put(FileState{Rel: "a.md", Hash: "h"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
}

func TestOpenFailsWhenParentPathIsAFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Open(filepath.Join(blocker, "manifest.db"))
	if err == nil {
		t.Fatal("Open must fail when the parent path is a regular file")
	}
	if !strings.Contains(err.Error(), "create directory") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOpenFailsOnGarbageFileAndKeepsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.db")
	garbage := []byte("this is not a bolt database")
	if err := os.WriteFile(path, garbage, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Open(path)
	if err == nil {
		_ = m.Close()
		t.Fatal("Open must fail on a file that is not a manifest")
	}
	if !strings.Contains(err.Error(), "invalid database") {
		t.Fatalf("unexpected error: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, garbage) {
		t.Fatal("a failed Open must not rewrite the file: a corrupt manifest is never silently reset")
	}
}

func TestCorruptManifestCanBeReplacedAfterRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.db")
	if err := os.WriteFile(path, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("expected Open to fail")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m, err := Open(path)
	if err != nil {
		t.Fatalf("Open after removal: %v", err)
	}
	defer m.Close()
	if err := m.Put(FileState{Rel: "a.md", Hash: "h"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
}

func TestOpenFailsWhenBucketNameIsTaken(t *testing.T) {
	m, path := openTemp(t)
	if err := m.Put(FileState{Rel: "a.md", Hash: "h"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	demoteBucketToPlainKey(t, path)

	m2, err := Open(path)
	if err == nil {
		_ = m2.Close()
		t.Fatal("Open must fail when the bucket name is taken by a plain key")
	}
	if !strings.Contains(err.Error(), "bucket") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Un registro danado existe pero no es usable: Get lo trata como ausente
// (estado cero, found == false, sin error) para que el archivo se reindexe,
// y AllWithCorrupt sigue nombrando la clave para que el operador lo vea.
func TestGetTreatsADamagedRecordAsAbsent(t *testing.T) {
	m, _ := openTemp(t)
	injectCorruptValue(t, m, "bad.md")
	st, ok, err := m.Get("bad.md")
	if err != nil {
		t.Fatalf("Get must not fail on a damaged record: %v", err)
	}
	if ok {
		t.Fatal("a damaged record must not be reported as found")
	}
	if st.Rel != "" || st.Hash != "" || st.Model != "" || len(st.Chunks) != 0 {
		t.Fatalf("expected the zero state, got %+v", st)
	}
	_, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatal(err)
	}
	if len(corrupt) != 1 || corrupt[0] != "bad.md" {
		t.Fatalf("expected the damaged key to be reported, got %+v", corrupt)
	}
}

// BUG-2: un solo valor ilegible tumbaba el All completo, y con él el prune
// entero: los archivos que ya no estaban en disco no se borraban de Qdrant.
//
// Este test documentaba el bug. Ahora la aserción está invertida: la entrada
// ilegible se saltea y el resto se devuelve.
func TestAllSkipsCorruptValue(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Put(FileState{Rel: "good.md", Hash: "h"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	injectCorruptValue(t, m, "bad.md")
	all, err := m.All()
	if err != nil {
		t.Fatalf("a corrupt value must not fail the whole All: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("expected the healthy record, got %+v", all)
	}
	if all[0].Rel != "good.md" {
		t.Fatalf("expected good.md, got %+v", all[0])
	}
}

// La entrada saltada tiene que ser visible: sin saber qué rel es el ilegible,
// el operador no puede repairing el manifiesto.
func TestAllWithCorruptReportsTheUnreadableEntries(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Put(FileState{Rel: "good.md", Hash: "h"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	injectCorruptValue(t, m, "bad.md")
	all, corrupt, err := m.AllWithCorrupt()
	if err != nil {
		t.Fatalf("AllWithCorrupt: %v", err)
	}
	if len(all) != 1 || all[0].Rel != "good.md" {
		t.Fatalf("expected the healthy record, got %+v", all)
	}
	if len(corrupt) != 1 || corrupt[0] != "bad.md" {
		t.Fatalf("expected the corrupt rel to be reported, got %+v", corrupt)
	}
}

// Un error de la base es otra cosa que un registro ilegible: la base está
// rota, no el dato.
func TestAllFailsOnDatabaseError(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	all, err := m.All()
	if err == nil {
		t.Fatal("All must fail when the database is closed")
	}
	if !strings.Contains(err.Error(), "manifest: all") {
		t.Fatalf("unexpected error: %v", err)
	}
	if all != nil {
		t.Fatalf("expected no records, got %+v", all)
	}
}

// Un registro ilegible ya no es un error de Get: se trata como ausente
// (BUG-7) para que el archivo se reindexe y el Put siguiente repare la
// entrada. El marcador ErrCorruptValue queda para los errores de la BASE
// (ver TestGetMarksDatabaseErrorsAsCorruptValue).
func TestGetDoesNotFailOnACorruptValue(t *testing.T) {
	m, _ := openTemp(t)
	injectCorruptValue(t, m, "bad.md")
	st, ok, err := m.Get("bad.md")
	if err != nil {
		t.Fatalf("Get must not fail on a corrupt value: %v", err)
	}
	if errors.Is(err, ErrCorruptValue) {
		t.Fatalf("a damaged value must not be reported as a corrupt-value error: %v", err)
	}
	if ok {
		t.Fatal("a corrupt value must not be reported as found")
	}
	if st.Rel != "" || st.Hash != "" || len(st.Chunks) != 0 {
		t.Fatalf("expected the zero state, got %+v", st)
	}
}

func TestPutFailsOnUnmarshalableTime(t *testing.T) {
	m, _ := openTemp(t)
	err := m.Put(FileState{Rel: "a.md", Hash: "h", Indexed: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err == nil {
		t.Fatal("Put must fail when the state cannot be serialized")
	}
	if !strings.Contains(err.Error(), "year outside of range") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok, _ := m.Get("a.md"); ok {
		t.Fatal("a failed Put must not write anything")
	}
}

func TestPutReplacesTheWholeRecord(t *testing.T) {
	m, _ := openTemp(t)
	withChunks := FileState{
		Rel:    "a.md",
		Hash:   "h1",
		Model:  "bge-m3",
		Chunks: []ChunkRef{{ID: "id-1", Hash: "c1"}, {ID: "id-2", Hash: "c2"}},
	}
	if err := m.Put(withChunks); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// A second Put replaces the record. It does not merge, so the chunk ids
	// are gone: see bugs.md, BUG-1.
	if err := m.Put(FileState{Rel: "a.md", Hash: "h2"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, ok, err := m.Get("a.md")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if len(got.Chunks) != 0 {
		t.Fatalf("expected the chunk list to be replaced, got %+v", got.Chunks)
	}
	if got.Hash != "h2" {
		t.Fatalf("expected the new hash, got %q", got.Hash)
	}
}

func TestPutRejectsEmptyRel(t *testing.T) {
	m, _ := openTemp(t)
	err := m.Put(FileState{Rel: "", Hash: "h"})
	if err == nil {
		t.Fatal("Put must fail when Rel is empty: the rel is the key")
	}
	if !strings.Contains(err.Error(), "key required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDeleteMissingKeyIsNotAnError(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Delete("never-existed.md"); err != nil {
		t.Fatalf("Delete of a missing key must not fail: %v", err)
	}
}

func TestGetMissingFileReturnsZeroState(t *testing.T) {
	m, _ := openTemp(t)
	st, ok, err := m.Get("missing.md")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if ok {
		t.Fatal("expected not found")
	}
	if st.Rel != "" || st.Hash != "" || st.Model != "" || len(st.Chunks) != 0 {
		t.Fatalf("expected the zero state, got %+v", st)
	}
}

func TestAllOnEmptyManifestReturnsNoRecords(t *testing.T) {
	m, _ := openTemp(t)
	all, err := m.All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("expected no records, got %+v", all)
	}
}

func TestAllReturnsRecordsSortedByKey(t *testing.T) {
	m, _ := openTemp(t)
	for _, rel := range []string{"b.md", "a.md", "C.md"} {
		if err := m.Put(FileState{Rel: rel, Hash: rel}); err != nil {
			t.Fatalf("Put %s: %v", rel, err)
		}
	}
	all, err := m.All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	got := make([]string, len(all))
	for i, st := range all {
		got[i] = st.Rel
	}
	// Byte order, not insertion order and not case-insensitive.
	want := []string{"C.md", "a.md", "b.md"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestSeveralFilesRoundTrip(t *testing.T) {
	m, _ := openTemp(t)
	files := []FileState{
		{Rel: "a.md", Hash: "h1", MTime: 10, Size: 100, Model: "bge-m3"},
		{Rel: "dir/b.md", Hash: "h2", MTime: 20, Size: 200, Model: "bge-m3"},
		{Rel: "dir/c.md", Hash: "h3", MTime: 30, Size: 300, Model: "e5"},
	}
	for _, f := range files {
		if err := m.Put(f); err != nil {
			t.Fatalf("Put %s: %v", f.Rel, err)
		}
	}
	for _, want := range files {
		got, ok, err := m.Get(want.Rel)
		if err != nil || !ok {
			t.Fatalf("Get %s: ok=%v err=%v", want.Rel, ok, err)
		}
		if got.Hash != want.Hash || got.MTime != want.MTime || got.Size != want.Size || got.Model != want.Model {
			t.Fatalf("state mismatch for %s: %+v", want.Rel, got)
		}
	}
	all, err := m.All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(all) != len(files) {
		t.Fatalf("expected %d records, got %d", len(files), len(all))
	}
}

func TestFileWithEmptyChunkListRoundTrips(t *testing.T) {
	m, _ := openTemp(t)
	// A file that produced no chunks: the record exists, the list is empty.
	if err := m.Put(FileState{Rel: "empty.md", Hash: "h", Chunks: []ChunkRef{}}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, ok, err := m.Get("empty.md")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if len(got.Chunks) != 0 {
		t.Fatalf("expected no chunks, got %+v", got.Chunks)
	}
	if got.Hash != "h" {
		t.Fatalf("expected the hash to survive, got %q", got.Hash)
	}
}

func TestChunkListSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.db")
	m, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []ChunkRef{{ID: "id-1", Hash: "c1"}, {ID: "id-2", Hash: "c2"}}
	if err := m.Put(FileState{Rel: "a.md", Hash: "h", Chunks: want}); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	got, ok, err := m2.Get("a.md")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if len(got.Chunks) != len(want) {
		t.Fatalf("expected %d chunks, got %+v", len(want), got.Chunks)
	}
	for i, c := range got.Chunks {
		if c != want[i] {
			t.Fatalf("chunk %d = %+v, want %+v", i, c, want[i])
		}
	}
}

func TestConcurrentPutsAreSerialized(t *testing.T) {
	m, _ := openTemp(t)
	const writers = 8
	const perWriter = 20
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				rel := string(rune('a'+w)) + "-" + string(rune('a'+i)) + ".md"
				if err := m.Put(FileState{Rel: rel, Hash: rel}); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Put: %v", err)
	}
	all, err := m.All()
	if err != nil {
		t.Fatalf("All: %v", err)
	}
	if len(all) != writers*perWriter {
		t.Fatalf("expected %d records, got %d", writers*perWriter, len(all))
	}
}

func TestEmptyFileIsOpenedAsANewManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Open(path)
	if err != nil {
		t.Fatalf("Open on an empty file: %v", err)
	}
	defer m.Close()
	if _, ok, err := m.Get("a.md"); ok || err != nil {
		t.Fatalf("expected an empty manifest, got ok=%v err=%v", ok, err)
	}
}

func TestSecondOpenOfTheSameFileTimesOut(t *testing.T) {
	if testing.Short() {
		t.Skip("the lock timeout waits 5 seconds")
	}
	m, path := openTemp(t)
	start := time.Now()
	_, err := Open(path)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("a second Open of the same manifest must fail")
	}
	if !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("unexpected error: %v", err)
	}
	if elapsed < 4*time.Second {
		t.Fatalf("expected the open to wait about 5s, waited %v", elapsed)
	}
	_ = m
}

// BUG-5: los errores de escritura tienen que llevar el prefijo del módulo, como
// los de lectura.
func TestPutAndDeleteCarryTheManifestPrefix(t *testing.T) {
	m, _ := openTemp(t)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := m.Put(FileState{Rel: "x.md"}); err == nil || !strings.Contains(err.Error(), "manifest: put") {
		t.Fatalf("Put on a closed db: %v", err)
	}
	if err := m.Delete("x.md"); err == nil || !strings.Contains(err.Error(), "manifest: delete") {
		t.Fatalf("Delete on a closed db: %v", err)
	}
}

// BUG-6: bbolt devuelve "timeout" pelado. La causa habitual es otro proceso con
// el manifiesto abierto, y el mensaje tiene que decirlo.
func TestOpenSaysWhenAnotherProcessHoldsTheManifest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	first, err := Open(path)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	defer first.Close()
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "otro proceso") {
		t.Fatalf("second Open: %v", err)
	}
}
