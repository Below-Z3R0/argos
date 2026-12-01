package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

// daemonErrorBody is the envelope that argosd answers with when it fails.
func daemonErrorBody(code, message string) string {
	body, _ := json.Marshal(map[string]any{
		"error": map[string]any{"code": code, "message": message},
	})
	return string(body)
}

// TestSearchShowsTheRealErrorOfTheDaemon pins that the message of argosd
// reaches the user as it is: the code is for the machines and the message is
// already written for the person.
func TestSearchShowsTheRealErrorOfTheDaemon(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(daemonErrorBody("collection_not_found",
			`la colección "argos_vault" no existe; creá una base o cambiá index.collection`)))
	})
	writeFakeConfig(t, home, srv.URL)

	var err error
	captureOutput(t, func() {
		err = cmdSearch([]string{"q"})
	})
	if err == nil {
		t.Fatal("se esperaba un error: el daemon respondió 404")
	}
	msg := err.Error()
	if !strings.Contains(msg, "no existe") {
		t.Fatalf("mensaje %q no dice qué pasa", msg)
	}
	// El prefijo "argosd:" queda sólo cuando el cuerpo no trae el sobre.
	if strings.HasPrefix(msg, "argosd:") {
		t.Fatalf("mensaje %q: el sobre ya trae el código, no hace falta el prefijo", msg)
	}
}

// TestSearchDoesNotFallBackWhenTheDaemonAnswersAnError pins that un error del
// daemon no se cambia por el pipeline local: el fallback existe para el
// daemon que no contesta, no para el que contesta con un error.
func TestSearchDoesNotFallBackWhenTheDaemonAnswersAnError(t *testing.T) {
	home := newHome(t)
	calls := 0
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(daemonErrorBody("model_unavailable", "el modelo no entra en RAM")))
	})
	writeFakeConfig(t, home, srv.URL)

	var err error
	captureOutput(t, func() {
		err = cmdSearch([]string{"q"})
	})
	if err == nil {
		t.Fatal("se esperaba un error: el daemon respondió 503")
	}
	if !strings.Contains(err.Error(), "el modelo no entra en RAM") {
		t.Fatalf("mensaje %q no trae el del daemon", err.Error())
	}
	if calls != 1 {
		t.Fatalf("llamadas al daemon = %d, want 1 (no hay fallback local)", calls)
	}
}

// TestSearchFailsWhenTheDaemonAnswersSomethingThatIsNotTheAnswer pins that
// un 200 que no parsea es un error, no un motivo para correr el pipeline
// local: el fallback silencioso tapaba la causa real.
func TestSearchFailsWhenTheDaemonAnswersSomethingThatIsNotTheAnswer(t *testing.T) {
	home := newHome(t)
	srv := newFakeDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("esto no es la respuesta"))
	})
	writeFakeConfig(t, home, srv.URL)

	var err error
	captureOutput(t, func() {
		err = cmdSearch([]string{"q"})
	})
	if err == nil {
		t.Fatal("se esperaba un error: el daemon respondió 200 con algo que no es la respuesta")
	}
	if !strings.Contains(err.Error(), "ilegible") {
		t.Fatalf("mensaje %q no dice que la respuesta no se pudo leer", err.Error())
	}
}

// TestSearchFallsBackWhenTheDaemonIsNotThere pins the one case where the
// local pipeline is the right path: el daemon no contesta.
func TestSearchFallsBackWhenTheDaemonIsNotThere(t *testing.T) {
	home := newHome(t)
	// Un puerto cerrado: el daemon no está.
	writeFakeConfig(t, home, "http://127.0.0.1:1")

	var err error
	captureOutput(t, func() {
		err = cmdSearch([]string{"q"})
	})
	// El pipeline local tampoco puede responder (no hay Qdrant ni modelo),
	// pero el error NO es del daemon: es del intento local.
	if err == nil {
		t.Fatal("se esperaba un error del intento local")
	}
	if strings.Contains(err.Error(), "argosd:") {
		t.Fatalf("mensaje %q: el daemon no contesta, no hay error suyo que mostrar", err.Error())
	}
}

// TestServiceErrorKeepsTheRawBodyWhenItIsNotTheEnvelope pins that un cuerpo
// que no es el sobre (un argosd viejo, un proxy) se muestra como vino.
func TestServiceErrorKeepsTheRawBodyWhenItIsNotTheEnvelope(t *testing.T) {
	err := serviceError([]byte("store unavailable: la colección no existe"))
	if !strings.HasPrefix(err.Error(), "argosd: ") {
		t.Fatalf("mensaje %q no conserva el prefijo", err.Error())
	}
	if !strings.Contains(err.Error(), "la colección no existe") {
		t.Fatalf("mensaje %q no conserva el cuerpo", err.Error())
	}
}

// TestServiceErrorPrefersTheMessageOverTheCode pins that el código no le
// llega a la persona: el mensaje ya está escrito para ella.
func TestServiceErrorPrefersTheMessageOverTheCode(t *testing.T) {
	err := serviceError([]byte(daemonErrorBody("collection_not_found", "la colección X no existe")))
	if err.Error() != "la colección X no existe" {
		t.Fatalf("mensaje %q", err.Error())
	}
}

// TestIsTransportError pins qué fallos son de transporte (y por lo tanto
// habilitan el fallback local) y cuáles no.
func TestIsTransportError(t *testing.T) {
	if isTransportError(nil) {
		t.Fatal("nil no es un fallo de transporte")
	}
	if isTransportError(os.ErrNotExist) {
		t.Fatal("un archivo que no existe no es un fallo de transporte")
	}
	refused := &url.Error{
		Op:  "Post",
		URL: "http://127.0.0.1:7712/v1/search",
		Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED},
	}
	if !isTransportError(refused) {
		t.Fatal("connection refused es un fallo de transporte")
	}
	if !isTransportError(context.DeadlineExceeded) {
		t.Fatal("un deadline vencido es un fallo de transporte")
	}
}
