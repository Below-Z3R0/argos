package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newVault builds a vault with one markdown file and returns its root.
func newVault(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "nota.md"), []byte("# Nota\n\ncuerpo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "plano.txt"), []byte("texto plano"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestVaultDocRejectsTraversal is the first defense: ".." never escapes the
// vault, not even when the client percent-encodes the slash.
func TestVaultDocRejectsTraversal(t *testing.T) {
	d := Deps{Vault: newVault(t)}
	for _, uri := range []string{
		"vault://doc/../etc/passwd",
		"vault://doc/..%2F..%2Fetc%2Fpasswd",
		"vault://doc/sub%2F..%2F..%2Fetc%2Fpasswd",
	} {
		_, _, err := d.readVaultDoc(uri)
		if err == nil {
			t.Fatalf("%s: expected an error, got content", uri)
		}
		if !strings.Contains(err.Error(), "vault") {
			t.Fatalf("%s: error %q does not name the vault", uri, err)
		}
	}
}

// TestVaultDocRejectsAbsolutePath: an absolute path is refused instead of
// being joined under the vault root.
func TestVaultDocRejectsAbsolutePath(t *testing.T) {
	d := Deps{Vault: newVault(t)}
	for _, uri := range []string{
		"vault://doc/%2Fetc%2Fpasswd",
		"vault://doc/%2Fetc%2Fpasswd.md",
	} {
		_, _, err := d.readVaultDoc(uri)
		if err == nil {
			t.Fatalf("%s: expected an error, got content", uri)
		}
		if !strings.Contains(err.Error(), "absoluta") {
			t.Fatalf("%s: error %q does not say the path is absolute", uri, err)
		}
	}
}

// TestVaultDocRejectsSymlinkOutside: a link inside the vault that points
// outside is refused by the second, symlink-aware check.
func TestVaultDocRejectsSymlinkOutside(t *testing.T) {
	root := newVault(t)
	outside := filepath.Join(t.TempDir(), "secreto.md")
	if err := os.WriteFile(outside, []byte("afuera"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	d := Deps{Vault: root}
	_, _, err := d.readVaultDoc("vault://doc/link.md")
	if err == nil {
		t.Fatal("expected an error for a symlink that points outside the vault")
	}
	if !strings.Contains(err.Error(), "vault") {
		t.Fatalf("error %q does not name the vault", err)
	}
}

// TestVaultDocRejectsOversizeFile: the 1 MiB cap is enforced and the error
// says the real size.
func TestVaultDocRejectsOversizeFile(t *testing.T) {
	root := newVault(t)
	big := filepath.Join(root, "grande.md")
	if err := os.WriteFile(big, make([]byte, 2<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Deps{Vault: root}
	_, _, err := d.readVaultDoc("vault://doc/grande.md")
	if err == nil {
		t.Fatal("expected an error for a 2 MB file")
	}
	if !strings.Contains(err.Error(), "2097152") {
		t.Fatalf("error %q does not report the size", err)
	}
}

// TestVaultDocRejectsForeignExtension: only .md and .txt are readable.
func TestVaultDocRejectsForeignExtension(t *testing.T) {
	root := newVault(t)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("x: 1"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Deps{Vault: root}
	_, _, err := d.readVaultDoc("vault://doc/config.yaml")
	if err == nil {
		t.Fatal("expected an error for a .yaml file")
	}
	if !strings.Contains(err.Error(), "extensión") {
		t.Fatalf("error %q does not name the extension", err)
	}
}

// TestVaultDocReadsMarkdown is the happy path over MCP: the template is
// listed and a nested file comes back with its text.
func TestVaultDocReadsMarkdown(t *testing.T) {
	cs := newToolSession(t, Deps{Vault: newVault(t)})
	ctx := context.Background()

	templates, err := cs.ListResourceTemplates(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tmpl := range templates.ResourceTemplates {
		if tmpl.URITemplate == "vault://doc/{+path}" {
			found = true
		}
	}
	if !found {
		t.Fatalf("vault://doc/{+path} is not listed: %+v", templates.ResourceTemplates)
	}

	res, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "vault://doc/sub%2Fnota.md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Contents) != 1 {
		t.Fatalf("contents = %d, want 1", len(res.Contents))
	}
	if res.Contents[0].Text != "# Nota\n\ncuerpo\n" {
		t.Fatalf("text = %q", res.Contents[0].Text)
	}
	if res.Contents[0].MIMEType != "text/markdown" {
		t.Fatalf("mime = %q", res.Contents[0].MIMEType)
	}
}

// TestVaultDocPathPrefixLeavesTheVaultUntouched: the resource only reads; a
// read of a missing file is an error, not an empty document.
func TestVaultDocMissingFileIsAnError(t *testing.T) {
	d := Deps{Vault: newVault(t)}
	if _, _, err := d.readVaultDoc("vault://doc/no-existe.md"); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

// TestVaultDocRejectsEmptyURI: a URI without a path never resolves to the
// vault root.
func TestVaultDocRejectsEmptyURI(t *testing.T) {
	d := Deps{Vault: newVault(t)}
	if _, _, err := d.readVaultDoc("vault://doc/"); err == nil {
		t.Fatal("expected an error for an empty path")
	}
}

// TestVaultDocNeedsAVault: without a configured vault the resource fails
// instead of reading from the filesystem root.
func TestVaultDocNeedsAVault(t *testing.T) {
	d := Deps{}
	if _, _, err := d.readVaultDoc("vault://doc/nota.md"); err == nil {
		t.Fatal("expected an error without a vault")
	}
}

// TestVaultDocReadsText covers the .txt branch and its MIME type.
func TestVaultDocReadsText(t *testing.T) {
	d := Deps{Vault: newVault(t)}
	text, mime, err := d.readVaultDoc("vault://doc/plano.txt")
	if err != nil {
		t.Fatal(err)
	}
	if text != "texto plano" || mime != "text/plain" {
		t.Fatalf("text = %q, mime = %q", text, mime)
	}
}

// TestVaultDocRejectsDirectory: a directory is not a document, even with a
// .md name.
func TestVaultDocRejectsDirectory(t *testing.T) {
	root := newVault(t)
	if err := os.Mkdir(filepath.Join(root, "carpeta.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := Deps{Vault: root}
	if _, _, err := d.readVaultDoc("vault://doc/carpeta.md"); err == nil {
		t.Fatal("expected an error for a directory")
	}
}

// TestVaultDocAcceptsExactlyOneMiB fixes the boundary: one byte over is an
// error, exactly the cap is allowed.
func TestVaultDocAcceptsExactlyOneMiB(t *testing.T) {
	root := newVault(t)
	if err := os.WriteFile(filepath.Join(root, "borde.md"), make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Deps{Vault: root}
	if text, _, err := d.readVaultDoc("vault://doc/borde.md"); err != nil || len(text) != 1<<20 {
		t.Fatalf("len = %d, err = %v", len(text), err)
	}
}

// TestVaultDocRejectsAMissingVaultRoot: a bad paths.vault is an error, not an
// empty vault.
func TestVaultDocRejectsAMissingVaultRoot(t *testing.T) {
	d := Deps{Vault: filepath.Join(t.TempDir(), "no-existe")}
	if _, _, err := d.readVaultDoc("vault://doc/nota.md"); err == nil {
		t.Fatal("expected an error for a missing vault root")
	}
}

// TestVaultDocRejectsAnotherScheme: only vault://doc is this resource.
func TestVaultDocRejectsAnotherScheme(t *testing.T) {
	d := Deps{Vault: newVault(t)}
	if _, _, err := d.readVaultDoc("http://doc/nota.md"); err == nil {
		t.Fatal("expected an error for another scheme")
	}
}

// TestVaultDocReadsNestedPathWithoutEncoding: the {+path} template routes a
// multi-segment path with raw slashes, the form a client gets when it expands
// the template with reserved expansion.
func TestVaultDocReadsNestedPathWithoutEncoding(t *testing.T) {
	root := newVault(t)
	deep := filepath.Join(root, "learning", "ia")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "archivo.md"), []byte("# Hondo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := newToolSession(t, Deps{Vault: root})
	res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{
		URI: "vault://doc/learning/ia/archivo.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Contents) != 1 || res.Contents[0].Text != "# Hondo\n" {
		t.Fatalf("contents = %+v", res.Contents)
	}
	if res.Contents[0].MIMEType != "text/markdown" {
		t.Fatalf("mime = %q", res.Contents[0].MIMEType)
	}
}
