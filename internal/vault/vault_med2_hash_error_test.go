package vault

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// Si el archivo desaparece entre el stat y el open, el error tiene que llegar
// al caller: un hash vacío no es un hash.
func TestHashFailsWhenTheFileCannotBeOpened(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "content")

	// El stat dice que es un archivo regular, pero el open falla.
	t.Cleanup(swapStatFile(func(name string) (os.FileInfo, error) {
		info, err := os.Stat(name)
		if err != nil {
			return nil, err
		}
		return info, nil
	}))

	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	got, err := Hash(p)
	if err == nil {
		t.Fatal("expected an error: the file is gone")
	}
	if got != "" {
		t.Fatalf("the hash must be empty on error, got %q", got)
	}
}

// Y si el stat posterior al read falla, también es un error: el hash
// descrebiría un contenido que nadie pudo verificar.
func TestHashFailsWhenTheFinalStatFails(t *testing.T) {
	root := t.TempDir()
	p := writeFile(t, root, "a.md", "content")

	calls := 0
	t.Cleanup(swapStatFile(func(name string) (os.FileInfo, error) {
		calls++
		if calls == 1 {
			return os.Stat(name)
		}
		return nil, errors.New("the stat failed")
	}))

	got, err := Hash(p)
	if err == nil {
		t.Fatal("expected an error: the final stat failed")
	}
	if !strings.Contains(err.Error(), "the stat failed") {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "" {
		t.Fatalf("the hash must be empty on error, got %q", got)
	}
}
