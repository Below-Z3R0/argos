package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// Un error en un solo archivo no puede abortar el recorrido entero.
func TestWalkSkipsAnUnreadableSubtree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: permissions do not block reads")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ok.md"), []byte("# ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "inside.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatalf("Walk aborted on one unreadable directory: %v", err)
	}
	if len(files) != 1 || files[0].Rel != "ok.md" {
		t.Fatalf("got %+v, want only ok.md", files)
	}
}

// Cero archivos con un error adentro no es una respuesta válida: es la forma de
// las fallas silenciosas que este paquete ya produjo dos veces.
func TestWalkNeverReturnsZeroFilesAndNoError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: permissions do not block reads")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o755) })

	files, err := Walk(root, DefaultOptions())
	if err == nil && len(files) == 0 {
		t.Fatal("Walk returned no files and no error")
	}
}
