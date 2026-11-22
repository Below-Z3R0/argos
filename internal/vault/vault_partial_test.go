package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// Un recorrido que no pudo leer una parte del árbol tiene que decirlo.
//
// Antes, `Walk` salteaba la entrada con error y, si había encontrado algún
// archivo, devolvía la lista incompleta con `err == nil`. El llamador la
// tomaba por el corpus entero, la usaba como `present` y el prune borraba del
// índice los archivos que seguían en disco.
//
// Este test documenta el bug: la aserción está invertida, el recorrido tiene
// que informar las entradas que no pudo leer.
func TestWalkCheckedReportsTheEntriesItCouldNotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: a 0000 directory is still readable")
	}
	root := t.TempDir()
	writeFile(t, root, "ok.md", "x")
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, blocked, "hidden.md", "x")
	if err := os.Chmod(blocked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })

	res, err := WalkChecked(root, DefaultOptions())
	if err != nil {
		t.Fatalf("WalkChecked: %v", err)
	}
	if !has(res.Files, "ok.md") {
		t.Fatalf("the readable part of the tree must survive: %v", rels(res.Files))
	}
	if has(res.Files, "blocked/hidden.md") {
		t.Fatalf("the unreadable subtree must be skipped: %v", rels(res.Files))
	}
	if len(res.Skipped) == 0 {
		t.Fatal("the walk must report the subtree it could not read")
	}
	if !res.Partial() {
		t.Fatal("a walk that skipped an entry is partial")
	}
	var found bool
	for _, s := range res.Skipped {
		if s.Err == nil {
			t.Fatalf("a skipped entry without an error: %+v", s)
		}
		if filepath.Base(s.Path) == "blocked" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the skipped path must be reported: %+v", res.Skipped)
	}
}

// Un recorrido completo no informa nada: la lista es el corpus entero y el
// prune puede correr.
func TestWalkCheckedOnAReadableTreeReportsNoSkips(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.md", "x")
	writeFile(t, root, "sub/b.md", "x")

	res, err := WalkChecked(root, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Skipped) != 0 {
		t.Fatalf("unexpected skips: %+v", res.Skipped)
	}
	if res.Partial() {
		t.Fatal("a complete walk is not partial")
	}
	if len(res.Files) != 2 {
		t.Fatalf("got %v", rels(res.Files))
	}
}

// `Walk` sigue existiendo con su firma de siempre: no rompe a nadie. Un
// recorrido parcial devuelve los archivos que pudo leer y ningún error, como
// siempre; lo que cambió es que ahora hay `WalkChecked` para quien necesite
// distinguir "recorrí todo" de "recorrí lo que pude".
func TestWalkKeepsItsSignatureOnAPartialTree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: a 0000 directory is still readable")
	}
	root := t.TempDir()
	writeFile(t, root, "ok.md", "x")
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, blocked, "hidden.md", "x")
	if err := os.Chmod(blocked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })

	files, err := Walk(root, DefaultOptions())
	if err != nil {
		t.Fatalf("Walk must not fail on one unreadable subtree: %v", err)
	}
	if !has(files, "ok.md") {
		t.Fatalf("the readable part of the tree must survive: %v", rels(files))
	}
}
