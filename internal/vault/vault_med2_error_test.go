package vault

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// swapWalkDir replaces the traversal and returns the function that restores
// it.
func swapWalkDir(replacement func(string, fs.WalkDirFunc) error) func() {
	previous := walkDir
	walkDir = replacement
	return func() { walkDir = previous }
}

// El error de la raíz sale envuelto con el prefijo del paquete
// (`vault: <error>`); el error del recorrido salía crudo. Un caller que
// filtra por prefijo para distinguir "error de vault" de "error de otro lado"
// se rompía con el segundo.
//
// Este test documenta el bug: la aserción está invertida, el error del
// recorrido sale envuelto igual que el de la raíz.
func TestTheWalkErrorIsWrappedLikeTheRootError(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.md", "x")

	// El error de la raíz: ya salía envuelto.
	_, err := Walk(filepath.Join(root, "nope"), DefaultOptions())
	if err == nil {
		t.Fatal("expected an error for a missing root")
	}
	if !strings.HasPrefix(err.Error(), "vault: ") {
		t.Fatalf("the root error is not prefixed: %v", err)
	}

	// El error del recorrido: tiene que salir envuelto también.
	sentinel := errors.New("the walk exploded")
	t.Cleanup(swapWalkDir(func(string, fs.WalkDirFunc) error { return sentinel }))

	_, err = Walk(root, DefaultOptions())
	if err == nil {
		t.Fatal("expected the walk error to reach the caller")
	}
	if !strings.HasPrefix(err.Error(), "vault: ") {
		t.Fatalf("the walk error is not prefixed with the package name: %v", err)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("the walk error must keep its cause: %v", err)
	}
}
