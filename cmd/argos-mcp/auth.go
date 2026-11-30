package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/Below-Z3R0/argos/internal/mcp/tools"
)

// requestIDHeader is the header that carries the id of a request. The tool
// lo lee de los headers de la llamada MCP.
const requestIDHeader = "X-Request-Id"

// loadTokens reads the token file.
//
// One token per line, in the form `token` or `token:ro`. The `:ro` suffix
// means that token may only read. Empty lines and lines that start with `#`
// are ignored.
func loadTokens(path string) ([]tools.Token, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("no pude leer el archivo de tokens: %w", err)
	}
	out := []tools.Token{}
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		token := tools.Token{Name: fmt.Sprintf("token-%d", i+1)}
		value, readOnly, found := strings.Cut(line, ":")
		if found && strings.TrimSpace(readOnly) == "ro" {
			token.ReadOnly = true
			line = strings.TrimSpace(value)
		}
		if line == "" {
			return nil, fmt.Errorf("línea %d del archivo de tokens: el token está vacío", i+1)
		}
		token.Value = line
		out = append(out, token)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("el archivo de tokens no tiene ningún token")
	}
	return out, nil
}

// authMiddleware rejects the requests without a valid token.
//
// Without tokens (the default) every request passes: el servidor escucha en
// loopback y la autenticación es para el acceso remoto.
func authMiddleware(next http.Handler, auth *tools.Auth) http.Handler {
	if auth == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.Authorize(r.Header); !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="argos-mcp"`)
			http.Error(w, "token inválido", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requestIDMiddleware gives every request an id and logs it.
//
// The id viaja en el header, así que la tool lo ve en los headers de la
// llamada MCP y puede correlacionar su log con el del servidor HTTP.
func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(requestIDHeader)
		if id == "" {
			id = newRequestID()
		}
		r.Header.Set(requestIDHeader, id)
		w.Header().Set(requestIDHeader, id)
		log.Printf("mcp: request_id=%s method=%s path=%s", id, r.Method, r.URL.Path)
		next.ServeHTTP(w, r)
	})
}

// newRequestID returns a random id for a request.
func newRequestID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "sin-id"
	}
	return hex.EncodeToString(buf)
}
