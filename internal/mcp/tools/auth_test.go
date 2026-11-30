package tools

import (
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// authTokens is the token set of the tests.
func authTokens() *Auth {
	return NewAuth([]Token{
		{Name: "token-1", Value: "secreto-de-escritura"},
		{Name: "token-2", Value: "secreto-de-lectura", ReadOnly: true},
	})
}

// headerWith returns the headers of a call with a bearer token.
func headerWith(token string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	return h
}

// TestTheValidTokenIsAccepted: el token bueno entra.
func TestTheValidTokenIsAccepted(t *testing.T) {
	id, ok := authTokens().Authorize(headerWith("secreto-de-escritura"))
	if !ok {
		t.Fatal("the valid token was rejected")
	}
	if id.Key != "token-1" {
		t.Fatalf("the caller is %q, want token-1", id.Key)
	}
	if id.ReadOnly {
		t.Fatal("the write token came back as read-only")
	}
}

// TestTheInvalidTokenIsRejected: un token que no existe no entra, ni aunque
// se parezca al bueno.
func TestTheInvalidTokenIsRejected(t *testing.T) {
	for _, token := range []string{"", "secreto-de-escritur", "SEcreto-DE-ESCRITURA", "otro"} {
		if _, ok := authTokens().Authorize(headerWith(token)); ok {
			t.Fatalf("the token %q was accepted", token)
		}
	}
}

// TestTheMissingHeaderIsRejected: sin header no hay token.
func TestTheMissingHeaderIsRejected(t *testing.T) {
	if _, ok := authTokens().Authorize(nil); ok {
		t.Fatal("the request without a token was accepted")
	}
	if _, ok := authTokens().Authorize(http.Header{}); ok {
		t.Fatal("the request without an Authorization header was accepted")
	}
}

// TestTheReadOnlyTokenIsResolved: el token `:ro` es de solo lectura.
func TestTheReadOnlyTokenIsResolved(t *testing.T) {
	id, ok := authTokens().Authorize(headerWith("secreto-de-lectura"))
	if !ok {
		t.Fatal("the read-only token was rejected")
	}
	if !id.ReadOnly {
		t.Fatal("the read-only token came back as a write token")
	}
	if id.Key != "token-2" {
		t.Fatalf("the caller is %q, want token-2", id.Key)
	}
}

// TestTheWriteTokenCanWrite: el token de escritura pasa el control.
func TestTheWriteTokenCanWrite(t *testing.T) {
	d := Deps{Auth: authTokens()}
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: headerWith("secreto-de-escritura")}}
	if err := d.writable(req); err != nil {
		t.Fatalf("the write token was blocked: %v", err)
	}
}

// TestTheReadOnlyTokenCannotWrite: el token `:ro` no escribe, aunque el
// servidor no esté en modo solo lectura.
func TestTheReadOnlyTokenCannotWrite(t *testing.T) {
	d := Deps{Auth: authTokens()}
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: headerWith("secreto-de-lectura")}}
	if err := d.writable(req); err == nil {
		t.Fatal("the read-only token could write")
	}
}

// TestTheGlobalReadOnlyStillBlocks: el modo solo lectura del servidor sigue
// mandando sobre cualquier token.
func TestTheGlobalReadOnlyStillBlocks(t *testing.T) {
	d := Deps{Auth: authTokens(), ReadOnly: true}
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: headerWith("secreto-de-escritura")}}
	if err := d.writable(req); err == nil {
		t.Fatal("the server in read-only mode allowed a write")
	}
}

// TestOneHeavyJobPerToken: un index o un eval por token.
func TestOneHeavyJobPerToken(t *testing.T) {
	auth := authTokens()
	if !auth.Acquire("token-1") {
		t.Fatal("the first job was rejected")
	}
	if auth.Acquire("token-1") {
		t.Fatal("the second job of the same token was accepted")
	}
	if !auth.Acquire("token-2") {
		t.Fatal("the job of another token was rejected")
	}
	auth.Release("token-1")
	if !auth.Acquire("token-1") {
		t.Fatal("the slot was not given back")
	}
}

// TestTheHeavyJobIsRejectedForABusyToken: el tool devuelve 429 cuando el
// token ya tiene un job pesado.
func TestTheHeavyJobIsRejectedForABusyToken(t *testing.T) {
	auth := authTokens()
	if !auth.Acquire("token-1") {
		t.Fatal("the first job was rejected")
	}
	d := Deps{Auth: auth}
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: headerWith("secreto-de-escritura")}}
	err := d.heavyJobSlot(req, "job-que-no-existe")
	if err == nil {
		t.Fatal("the busy token was accepted")
	}
}
