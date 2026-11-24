package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Con la raíz symlink, `File.Path` queda bajo la raíz **resuelta**: el filtro
// por path del CLI (`filterByPath`) compara contra la ruta configurada y deja
// de matchear.
//
// Este test documenta el bug: la aserción está invertida, el path sale bajo la
// raíz que el llamador configuró.
func TestFilePathStaysUnderTheConfiguredRootWhenTheRootIsASymlink(t *testing.T) {
	real := t.TempDir()
	writeFile(t, real, "a.md", "x")
	configured := filepath.Join(t.TempDir(), "vault-link")
	if err := os.Symlink(real, configured); err != nil {
		t.Fatal(err)
	}

	files, err := Walk(configured, DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %v", rels(files))
	}
	f := files[0]
	if f.Rel != "a.md" {
		t.Fatalf("rel %q, want a.md", f.Rel)
	}
	if !strings.HasPrefix(f.Path, configured+string(filepath.Separator)) {
		t.Fatalf("path %q is not under the configured root %q", f.Path, configured)
	}
	if _, err := os.Stat(f.Path); err != nil {
		t.Fatalf("the path does not point to the file: %v", err)
	}
}
