package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// El error de `d.Info()` no se registraba: el archivo se saltaba en silencio
// y `firstErr` quedaba en `nil`.
//
// Con un directorio legible pero no ejecutable (0400) el `readdir` funciona y
// el `stat` de cada entrada falla: el recorrido terminaba con **cero archivos
// y ningún error**, que es la forma exacta de la falla silenciosa.
//
// Este test documenta el bug: la aserción está invertida, el error tiene que
// llegar al llamador.
func TestWalkReportsTheErrorWhenTheStatFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: permissions do not block reads")
	}
	root := t.TempDir()
	// 0400: se puede listar el contenido, no se puede hacer stat de lo que
	// hay adentro.
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, locked, "inside.md", "x")
	if err := os.Chmod(locked, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	res, err := WalkChecked(root, DefaultOptions())
	if err != nil {
		t.Fatalf("WalkChecked: %v", err)
	}
	if len(res.Files) != 0 {
		t.Fatalf("nothing could be stat'ed: %v", rels(res.Files))
	}
	if len(res.Skipped) == 0 {
		t.Fatal("the failed stat must be reported")
	}
	if !res.Partial() {
		t.Fatal("a walk that could not stat its entries is partial")
	}
	var found bool
	for _, s := range res.Skipped {
		if s.Err == nil {
			t.Fatalf("a skipped entry without an error: %+v", s)
		}
		if filepath.Base(s.Path) == "inside.md" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the file whose stat failed must be reported: %+v", res.Skipped)
	}

	// Y la forma corta: cero archivos con un error adentro nunca es una
	// respuesta válida.
	files, err := Walk(root, DefaultOptions())
	if err == nil {
		t.Fatalf("a walk that could not stat anything must report the error, got %d files", len(files))
	}
	if len(files) != 0 {
		t.Fatalf("no file could be read: %v", rels(files))
	}
}
