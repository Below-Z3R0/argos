package tools

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// maxVaultDocBytes caps one vault document: the resource feeds an agent's
// context, and a 20 MB note would eat it whole.
const maxVaultDocBytes = 1 << 20

// vaultDocTemplate is the URI template of the read-only vault resource.
//
// {+path} is RFC 6570 reserved expansion: it accepts the slashes of a nested
// path as they are, without percent-encoding.
const vaultDocTemplate = "vault://doc/{+path}"

// readVaultDoc returns the text and MIME type of a .md/.txt inside the vault.
//
// path is relative to the vault: absolute paths, "..", symlinks that leave the
// tree, other extensions and files over maxVaultDocBytes are rejected before
// any byte reaches the client.
func (d Deps) readVaultDoc(uri string) (string, string, error) {
	if d.Vault == "" {
		return "", "", fmt.Errorf("vault no configurado: paths.vault está vacío")
	}
	u, err := url.Parse(uri)
	if err != nil {
		return "", "", fmt.Errorf("URI inválida %q: %v", uri, err)
	}
	if u.Scheme != "vault" || u.Host != "doc" {
		return "", "", fmt.Errorf("recurso desconocido: %s", uri)
	}
	p := strings.TrimPrefix(u.Path, "/")
	if p == "" {
		return "", "", fmt.Errorf("ruta vacía: falta el documento")
	}
	if filepath.IsAbs(p) {
		return "", "", fmt.Errorf("ruta absoluta no permitida: %q", p)
	}
	clean := filepath.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", "", fmt.Errorf("ruta fuera del vault: %q", p)
	}
	ext := strings.ToLower(filepath.Ext(clean))
	if ext != ".md" && ext != ".txt" {
		return "", "", fmt.Errorf("extensión no permitida: %q (sólo .md y .txt)", filepath.Ext(clean))
	}

	root, err := filepath.EvalSymlinks(d.Vault)
	if err != nil {
		return "", "", fmt.Errorf("vault inaccesible: %v", err)
	}
	if root, err = filepath.Abs(root); err != nil {
		return "", "", fmt.Errorf("vault inaccesible: %v", err)
	}
	full := filepath.Join(root, clean)
	if err := insideVault(root, full); err != nil {
		return "", "", err
	}
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", "", fmt.Errorf("documento no encontrado: %q", clean)
	}
	if err := insideVault(root, resolved); err != nil {
		return "", "", err
	}

	f, err := os.Open(resolved)
	if err != nil {
		return "", "", fmt.Errorf("documento no se puede leer: %q", clean)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", "", fmt.Errorf("documento no se puede leer: %q", clean)
	}
	if !st.Mode().IsRegular() {
		return "", "", fmt.Errorf("no es un archivo regular: %q", clean)
	}
	if st.Size() > maxVaultDocBytes {
		return "", "", fmt.Errorf("archivo demasiado grande: %d bytes (máximo %d)", st.Size(), maxVaultDocBytes)
	}
	// The second cap covers a file that grows between Stat and Read.
	data, err := io.ReadAll(io.LimitReader(f, maxVaultDocBytes+1))
	if err != nil {
		return "", "", fmt.Errorf("documento no se puede leer: %q", clean)
	}
	if len(data) > maxVaultDocBytes {
		return "", "", fmt.Errorf("archivo demasiado grande: %d bytes (máximo %d)", len(data), maxVaultDocBytes)
	}
	mime := "text/markdown"
	if ext == ".txt" {
		mime = "text/plain"
	}
	return string(data), mime, nil
}

// insideVault checks that path stays under root after both are clean.
func insideVault(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return fmt.Errorf("ruta fuera del vault: %q", path)
	}
	if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return fmt.Errorf("ruta fuera del vault: %q", path)
	}
	return nil
}
