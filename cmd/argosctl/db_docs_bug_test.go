package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/manifest"
)

// TestDBDocsPanicsWithANegativeLimit documents BUG-1.
//
// `argosctl db docs <base> --limit -5` no valida el límite: la ventana se
// calcula como all[offset:end] con end = offset + limit, y un limit
// negativo deja end por debajo de offset. El comando entra en panic con
// "slice bounds out of range" y el operador pierde la terminal en vez de
// leer un mensaje.
//
// El arreglo (validar limit/offset o usar max(0, ...)) es de otra ronda:
// este encargo no toca producción. El test afirma el comportamiento
// actual para que el panic no pase inadvertido, y hay que invertirlo
// cuando se arregle: después del arreglo tiene que devolver un error
// claro, no entrar en panic.
func TestDBDocsPanicsWithANegativeLimit(t *testing.T) {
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

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("db docs --limit -5 no entró en panic: el bug fue arreglado, hay que invertir este test")
		}
		msg := ""
		switch v := r.(type) {
		case string:
			msg = v
		case error:
			msg = v.Error()
		}
		if !strings.Contains(msg, "slice bounds out of range") {
			t.Fatalf("db docs --limit -5 entró en panic con otra cosa: %v", r)
		}
	}()

	captureOutput(t, func() {
		_ = dbDocs(mgr, []string{"notas", "--limit", "-5"})
	})
}

// TestDBDocsPanicsWithANegativeOffset documenta el mismo BUG-1 por el otro
// lado: un offset negativo deja el corte abajo del principio de la lista.
//
// Mismo criterio que TestDBDocsPanicsWithANegativeLimit: afirma el
// comportamiento actual y hay que invertirlo cuando se arregle.
func TestDBDocsPanicsWithANegativeOffset(t *testing.T) {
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

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("db docs --offset -5 no entró en panic: el bug fue arreglado, hay que invertir este test")
		}
	}()

	captureOutput(t, func() {
		_ = dbDocs(mgr, []string{"notas", "--offset", "-5"})
	})
}
