package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/manifest"
)

// TestDBDocsRejectsNegativeWindowValues cubre BUG-1.
//
// `argosctl db docs <base> --limit -5` (y `--offset -5`) no validaba los
// flags: la ventana se calculaba como all[offset:end] con end = offset +
// limit, y un valor negativo dejaba end por debajo de offset. El comando
// entraba en panic con "slice bounds out of range" y el operador perdía la
// terminal en vez de leer un mensaje.
//
// El arreglo valida los dos flags mientras los parsea y devuelve un error
// de uso: el panic desaparece por construcción, no con un recover.
func TestDBDocsRejectsNegativeWindowValues(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"limit negativo", []string{"notas", "--limit", "-5"}, "--limit"},
		{"offset negativo", []string{"notas", "--offset", "-5"}, "--offset"},
		{"limit que no es un numero", []string{"notas", "--limit", "abc"}, "--limit"},
		{"offset que no es un numero", []string{"notas", "--offset", "abc"}, "--offset"},
		{"limit sin valor", []string{"notas", "--limit"}, "--limit"},
		{"offset sin valor", []string{"notas", "--offset"}, "--offset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			// Si dbDocs entra en panic, el test revienta con el stack:
			// el panic tiene que estar Eliminado, no atrapado.
			captureOutput(t, func() {
				err = dbDocs(mgr, tc.args)
			})
			if err == nil {
				t.Fatalf("db docs %v: se esperaba un error de uso, vino nil", tc.args)
			}
			if !errors.Is(err, errUsage) {
				t.Fatalf("db docs %v: se esperaba un error de uso, vino %v", tc.args, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("db docs %v: el error tiene que nombrar %s, vino %v", tc.args, tc.want, err)
			}
		})
	}
}

// TestDBDocsAcceptsAnEmptyWindowAndAnOffsetPastTheEnd fija los bordes que
// el recorte permite: --limit 0 es una página vacía legítima y un --offset
// más allá del final devuelve la lista vacía, no un error.
func TestDBDocsAcceptsAnEmptyWindowAndAnOffsetPastTheEnd(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)
	seedManifest(t, mgr, "notas", []manifest.FileState{
		{Rel: "a.md", Hash: "h1", Chunks: []manifest.ChunkRef{{ID: "c1", Hash: "h1"}}},
	})

	out, _ := captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas", "--limit", "0"}); err != nil {
			t.Fatalf("db docs --limit 0: %v", err)
		}
	})
	if strings.Contains(out, "a.md") {
		t.Fatalf("db docs --limit 0 listó un documento:\n%s", out)
	}
	if !strings.Contains(out, "0 de 1 documentos") {
		t.Fatalf("db docs --limit 0 no cuenta la ventana vacía:\n%s", out)
	}

	out, _ = captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas", "--offset", "10"}); err != nil {
			t.Fatalf("db docs --offset 10: %v", err)
		}
	})
	if strings.Contains(out, "a.md") {
		t.Fatalf("db docs --offset 10 listó un documento fuera de la ventana:\n%s", out)
	}
	if !strings.Contains(out, "0 de 1 documentos") {
		t.Fatalf("db docs --offset 10 no cuenta la ventana vacía:\n%s", out)
	}

	// La salida JSON reserva el capacity de la ventana: un end por debajo
	// del offset haría NegativeCap y entraría en panic.
	out, _ = captureOutput(t, func() {
		if err := dbDocs(mgr, []string{"notas", "--json", "--limit", "0"}); err != nil {
			t.Fatalf("db docs --json --limit 0: %v", err)
		}
	})
	if strings.Contains(out, "a.md") {
		t.Fatalf("db docs --json --limit 0 listó un documento:\n%s", out)
	}
}
