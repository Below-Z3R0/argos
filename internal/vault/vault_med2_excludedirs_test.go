package vault

import "testing"

// `ExcludeDirs` matchea por nombre base, a cualquier profundidad: con
// `ExcludeDirs: ["build"]` no hay forma de excluir solo el `build` de la raíz
// y dejar el de `/notas/build/`.
//
// Este test documenta el bug: la aserción está invertida, un patrón con
// "/" está anclado a la raíz y solo saltea ese directorio.
func TestExcludeDirsAcceptsARootAnchoredPathPattern(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "build/a.md", "x")
	writeFile(t, root, "x/y/build/b.md", "x")
	writeFile(t, root, "notas/build/c.md", "x")

	opts := DefaultOptions()
	opts.ExcludeDirs = []string{"/build"}
	files, err := Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if has(files, "build/a.md") {
		t.Fatalf("the anchored pattern must skip the root build dir: %v", rels(files))
	}
	if !has(files, "x/y/build/b.md") || !has(files, "notas/build/c.md") {
		t.Fatalf("an anchored pattern must not skip the same name at another depth: %v", rels(files))
	}

	// Y el patrón sin ancla sigue matcheando por nombre base, a cualquier
	// profundidad: el comportamiento viejo no cambia.
	opts.ExcludeDirs = []string{"build"}
	files, err = Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	if has(files, "build/a.md") || has(files, "x/y/build/b.md") || has(files, "notas/build/c.md") {
		t.Fatalf("a bare name still matches at any depth: %v", rels(files))
	}
}
