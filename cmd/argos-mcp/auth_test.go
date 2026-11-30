package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/mcp/tools"
)

// writeTokens writes a token file and returns its path.
func writeTokens(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokens.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write tokens: %v", err)
	}
	return path
}

// TestLoadTokensReadsTheFile: una línea por token, y el sufijo `:ro` marca
// el token de solo lectura.
func TestLoadTokensReadsTheFile(t *testing.T) {
	path := writeTokens(t, "# los tokens del servidor\nsecreto-1\n\nsecreto-2:ro\n")
	tokens, err := loadTokens(path)
	if err != nil {
		t.Fatalf("load tokens: %v", err)
	}
	if len(tokens) != 2 {
		t.Fatalf("%d tokens, want 2", len(tokens))
	}
	if tokens[0].Value != "secreto-1" || tokens[0].ReadOnly {
		t.Fatalf("the first token is %+v", tokens[0])
	}
	if tokens[1].Value != "secreto-2" || !tokens[1].ReadOnly {
		t.Fatalf("the second token is %+v", tokens[1])
	}
	if tokens[0].Name == tokens[1].Name {
		t.Fatal("the two tokens have the same name")
	}
}

// TestLoadTokensFailsWithAnEmptyFile: un archivo sin tokens es un error: el
// servidor no escucha sin credenciales.
func TestLoadTokensFailsWithAnEmptyFile(t *testing.T) {
	if _, err := loadTokens(writeTokens(t, "# nada\n\n")); err == nil {
		t.Fatal("the empty file was accepted")
	}
	if _, err := loadTokens(filepath.Join(t.TempDir(), "no-existe")); err == nil {
		t.Fatal("the missing file was accepted")
	}
}

// TestTheMiddlewareRejectsTheBadTokens: sin token o con un token que no
// existe, la respuesta es 401.
func TestTheMiddlewareRejectsTheBadTokens(t *testing.T) {
	auth := tools.NewAuth([]tools.Token{{Name: "token-1", Value: "secreto"}})
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := authMiddleware(ok, auth)

	cases := []struct {
		name   string
		header string
		want   int
	}{
		{"sin token", "", http.StatusUnauthorized},
		{"token equivocado", "Bearer otro", http.StatusUnauthorized},
		{"token valido", "Bearer secreto", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("the status is %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

// TestTheMiddlewareLetsEverythingPassWithoutTokens: sin tokens, el servidor
// no pide nada: escucha en loopback.
func TestTheMiddlewareLetsEverythingPassWithoutTokens(t *testing.T) {
	handler := authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want 200", rec.Code)
	}
}

// TestEveryRequestGetsAnID: cada request lleva un id, y el header lo
// devuelve.
func TestEveryRequestGetsAnID(t *testing.T) {
	var seen string
	handler := requestIDMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get(requestIDHeader)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if seen == "" {
		t.Fatal("the request has no id")
	}
	if rec.Header().Get(requestIDHeader) != seen {
		t.Fatalf("the response header is %q, want %q", rec.Header().Get(requestIDHeader), seen)
	}
}

// TestTheIDOfTheClientIsKept: si el cliente manda un id, ese se usa.
func TestTheIDOfTheClientIsKept(t *testing.T) {
	var seen string
	handler := requestIDMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get(requestIDHeader)
	}))
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set(requestIDHeader, "id-del-cliente")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if seen != "id-del-cliente" {
		t.Fatalf("the request id is %q, want id-del-cliente", seen)
	}
}
