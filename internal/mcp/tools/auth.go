package tools

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
)

// Token is one credential of the server.
type Token struct {
	// Name identifies the token for the logs and the rate limit. It is not
	// a secret: it is the line number or the label of the token in the file.
	Name string
	// Value is the secret itself.
	Value string
	// ReadOnly is true for a token that may only read.
	ReadOnly bool
}

// Auth is the token set of the server: it knows who is calling and how many
// heavy jobs each of them may run.
type Auth struct {
	tokens  []Token
	mu      sync.Mutex
	running map[string]int
}

// NewAuth returns the auth of a token set.
func NewAuth(tokens []Token) *Auth {
	return &Auth{tokens: tokens, running: map[string]int{}}
}

// Identity is who is calling and what it may do.
type Identity struct {
	// Key identifies the caller for the rate limit and the logs.
	Key string
	// ReadOnly is true when the token may only read.
	ReadOnly bool
}

// bearerToken returns the token of the Authorization header.
func bearerToken(header http.Header) string {
	if header == nil {
		return ""
	}
	value := strings.TrimSpace(header.Get("Authorization"))
	const prefix = "bearer "
	if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(value[len(prefix):])
}

// Authorize resolves the caller from the headers of a request.
//
// The comparison is in constant time: a token that se compares con el
// primero no puede medir cuánto tardó el resto.
func (a *Auth) Authorize(header http.Header) (Identity, bool) {
	if a == nil || len(a.tokens) == 0 {
		return Identity{}, true
	}
	presented := bearerToken(header)
	if presented == "" {
		return Identity{}, false
	}
	ok := 0
	for _, token := range a.tokens {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(token.Value)) == 1 {
			ok = 1
		}
	}
	if ok == 0 {
		return Identity{}, false
	}
	for _, token := range a.tokens {
		if subtle.ConstantTimeCompare([]byte(presented), []byte(token.Value)) == 1 {
			return Identity{Key: token.Name, ReadOnly: token.ReadOnly}, true
		}
	}
	return Identity{}, false
}

// Acquire takes the one heavy job slot of a caller. It returns false when
// the caller already has one running.
func (a *Auth) Acquire(key string) bool {
	if a == nil {
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running[key] >= 1 {
		return false
	}
	a.running[key]++
	return true
}

// Release gives the slot back.
func (a *Auth) Release(key string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running[key] > 0 {
		a.running[key]--
	}
}
