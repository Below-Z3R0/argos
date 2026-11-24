package vault

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// swapEvalSymlinks replaces the root resolution and returns the function that
// restores it.
func swapEvalSymlinks(replacement func(string) (string, error)) func() {
	previous := evalSymlinks
	evalSymlinks = replacement
	return func() { evalSymlinks = previous }
}

// Si la raíz es un symlink y no se puede resolver, el recorrido tiene que
// fallar explícitamente: entrar por el link sin resolver devuelve cero
// archivos sin error, que es el HIGH histórico por otra puerta.
func TestWalkFailsWhenTheRootSymlinkCannotBeResolved(t *testing.T) {
	real := t.TempDir()
	writeFile(t, real, "a.md", "x")
	link := filepath.Join(t.TempDir(), "vault-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(swapEvalSymlinks(func(string) (string, error) {
		return "", errors.New("cannot resolve")
	}))

	files, err := Walk(link, DefaultOptions())
	if err == nil {
		t.Fatalf("expected an error, got %v", rels(files))
	}
	if !strings.Contains(err.Error(), "cannot resolve") {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("a failed walk must not return files: %v", rels(files))
	}
}

// Y si la raíz NO es un symlink, que la resolución falle no es motivo para
// abortar: el recorrido sigue por la raíz tal cual.
func TestWalkSurvivesAFailedResolutionOfAPlainRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.md", "x")

	t.Cleanup(swapEvalSymlinks(func(string) (string, error) {
		return "", errors.New("cannot resolve")
	}))

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !has(files, "a.md") {
		t.Fatalf("got %v", rels(files))
	}
}
