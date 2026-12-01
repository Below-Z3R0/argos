package vault

import (
	"os"
	"path/filepath"
	"testing"
)

// `File.Path` promises to be absolute, but `Walk` never made the root
// absolute: with a relative root the path stayed relative.
//
// Este test documenta el bug: la aserción está invertida, el path sale
// absoluto aunque la raíz sea relativa.
func TestWalkReturnsAbsolutePathsWithARelativeRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "sub/a.md", "x")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}

	files, err := Walk("sub", DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %v", rels(files))
	}
	if !filepath.IsAbs(files[0].Path) {
		t.Fatalf("path %q is not absolute", files[0].Path)
	}
	if _, err := os.Stat(files[0].Path); err != nil {
		t.Fatalf("the absolute path does not point to the file: %v", err)
	}
}
