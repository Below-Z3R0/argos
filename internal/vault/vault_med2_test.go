package vault

import "testing"

// El match de ExcludeDirs era case-sensitive, a diferencia del de las
// extensiones: `.MD` entra como `.md`, pero un directorio `Node_Modules` no se
// saltaba con la lista por defecto (`node_modules`).
//
// Este test documenta el bug: la aserción está invertida, el match del nombre
// base no distingue mayúsculas de minúsculas.
func TestExcludeDirsMatchesTheBaseNameIgnoringCase(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "Node_Modules/x.md", "x")
	writeFile(t, root, "VENV/y.md", "x")
	writeFile(t, root, ".Venv/z.md", "x")
	writeFile(t, root, "keep/w.md", "x")

	opts := DefaultOptions()
	opts.ExcludeDirs = []string{"node_modules", "venv", ".venv"}
	files, err := Walk(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, skip := range []string{"Node_Modules/x.md", "VENV/y.md", ".Venv/z.md"} {
		if has(files, skip) {
			t.Fatalf("%s must be excluded: the match ignores the case: %v", skip, rels(files))
		}
	}
	if !has(files, "keep/w.md") {
		t.Fatalf("unexpected loss: %v", rels(files))
	}
}
