package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Dobles de este archivo
// ---------------------------------------------------------------------------

// advDaemon es un argosd programable: decide el status, el cuerpo, si tarda
// y si devuelve basura.
type advDaemon struct {
	mu       sync.Mutex
	status   int
	body     string
	delay    time.Duration
	hang     bool
	garbage  bool
	requests []string
}

func (d *advDaemon) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		status, body, delay, hang, garbage := d.status, d.body, d.delay, d.hang, d.garbage
		d.mu.Unlock()
		if hang {
			// Tarda más que el timeout del cliente, pero no para siempre: un
			// handler que cuelga para siempre deja el httptest.Server trabado
			// en Close().
			time.Sleep(2 * time.Second)
			return
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if garbage {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("esto no es json {{{"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func (d *advDaemon) seen() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.requests))
	copy(out, d.requests)
	return out
}

// ---------------------------------------------------------------------------
// Errores del daemon
// ---------------------------------------------------------------------------

// TestDaemonAnswering500BecomesAStatusError: un 500 del daemon es un StatusError
// y el cuerpo del daemon viaja en el error.
func TestDaemonAnswering500BecomesAStatusError(t *testing.T) {
	d := &advDaemon{status: http.StatusInternalServerError, body: "se rompió el motor"}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	_, err := New(srv.URL).Search(context.Background(), map[string]any{"query": "q"})
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error = %v, want a StatusError", err)
	}
	if statusErr.Status != "500 Internal Server Error" {
		t.Fatalf("status = %q", statusErr.Status)
	}
	if !strings.Contains(statusErr.Body, "se rompió el motor") {
		t.Fatalf("body = %q, want the daemon body", statusErr.Body)
	}
}

// TestDaemonAnswering503BecomesAStatusError: un 503 (el daemon vivo pero
// ocupado) también es StatusError, no un error de transporte.
func TestDaemonAnswering503BecomesAStatusError(t *testing.T) {
	d := &advDaemon{status: http.StatusServiceUnavailable, body: "cargando modelos"}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	_, err := New(srv.URL).Load(context.Background(), "embed")
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error = %v, want a StatusError", err)
	}
	if statusErr.Status != "503 Service Unavailable" {
		t.Fatalf("status = %q", statusErr.Status)
	}
}

// TestDaemonThatNeverAnswersTimesOut: un daemon que no contesta agota el
// timeout del cliente. El error NO es un StatusError (el daemon no respondió
// nada), y el mensaje lleva el prefijo "argosd:".
func TestDaemonThatNeverAnswersTimesOut(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "{}", hang: true}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	c := New(srv.URL)
	c.HTTP.Timeout = 100 * time.Millisecond

	_, err := c.Search(context.Background(), map[string]any{"query": "q"})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	var statusErr *StatusError
	if errors.As(err, &statusErr) {
		t.Fatalf("error = %v, want a transport error, not a StatusError", err)
	}
	if !strings.Contains(err.Error(), "argosd:") {
		t.Fatalf("error = %q, want the argosd: prefix", err.Error())
	}
}

// TestDaemonThatAnswersGarbageIsForwardedVerbatim documenta que el cliente NO
// valida el JSON de la respuesta: devuelve los bytes crudos.
//
// BUG: el cliente devuelve la respuesta del daemon sin verificarla. Si argosd
// contesta con HTML (un proxy, un 502 de otro) o con basura, el cliente MCP
// lo reenvía al modelo como si fuera un resultado de búsqueda. Cuando se
// arregle, invertir este test.
func TestDaemonThatAnswersGarbageIsForwardedVerbatim(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, garbage: true}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	raw, err := New(srv.URL).Search(context.Background(), map[string]any{"query": "q"})
	if err != nil {
		t.Fatalf("error = %v, want nil (BUG: el JSON del daemon no se valida)", err)
	}
	// BUG: la basura del daemon sale como si fuera una respuesta buena.
	if !strings.Contains(string(raw), "esto no es json") {
		t.Fatalf("raw = %q, want the daemon bytes verbatim", string(raw))
	}
}

// TestDaemonThatAnswersAnEmptyBodyReturnsNothing: un 200 con cuerpo vacío
// devuelve un slice vacío y ningún error.
func TestDaemonThatAnswersAnEmptyBodyReturnsNothing(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: ""}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	raw, err := New(srv.URL).Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 0 {
		t.Fatalf("raw = %q, want empty", string(raw))
	}
}

// TestDaemonErrorBodyIsTrimmed: el cuerpo del error viene sin espacios de los
// bordes.
func TestDaemonErrorBodyIsTrimmed(t *testing.T) {
	d := &advDaemon{status: http.StatusBadRequest, body: "  query vacía  \n"}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	_, err := New(srv.URL).Search(context.Background(), map[string]any{"query": ""})
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("error = %v, want a StatusError", err)
	}
	if statusErr.Body != "query vacía" {
		t.Fatalf("body = %q, want the trimmed body", statusErr.Body)
	}
}

// ---------------------------------------------------------------------------
// El cuerpo de la respuesta
// ---------------------------------------------------------------------------

// TestDaemonBodyOverEightMiBIsTruncated documenta el tope de 8 MiB: la
// respuesta se recorta y NO se avisa.
//
// BUG: el cuerpo se recorta a 8 MiB sin ningún aviso. El cliente MCP recibe
// un JSON truncado y no puede distinguirlo de uno completo: si la respuesta
// era un error, el mensaje sale partido. Cuando se arregle, invertir este
// test.
func TestDaemonBodyOverEightMiBIsTruncated(t *testing.T) {
	big := strings.Repeat("x", (8<<20)+1024)
	d := &advDaemon{status: http.StatusOK, body: big}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	raw, err := New(srv.URL).Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// BUG: la respuesta llega truncada y sin aviso.
	if len(raw) != 8<<20 {
		t.Fatalf("len = %d, want %d (BUG: el cuerpo se recorta sin avisar)", len(raw), 8<<20)
	}
}

// ---------------------------------------------------------------------------
// Errores de construcción de la petición
// ---------------------------------------------------------------------------

// TestBaseURLWithAnInvalidSchemeFailsToBuildTheRequest: una base URL inválida
// falla al construir la petición, antes de tocar la red.
func TestBaseURLWithAnInvalidSchemeFailsToBuildTheRequest(t *testing.T) {
	c := New("://no-es-una-url")
	if c == nil {
		t.Fatal("expected a client")
	}
	_, err := c.Search(context.Background(), map[string]any{"query": "q"})
	if err == nil {
		t.Fatal("expected an error")
	}
}

// TestUnmarshalableBodyFailsBeforeTheNetwork: un cuerpo que json no puede
// serializar falla antes de la petición.
func TestUnmarshalableBodyFailsBeforeTheNetwork(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "{}"}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	_, err := New(srv.URL).Search(context.Background(), map[string]any{"q": func() {}})
	if err == nil {
		t.Fatal("expected a marshal error")
	}
	if len(d.seen()) != 0 {
		t.Fatalf("the daemon was reached: %v", d.seen())
	}
}

// ---------------------------------------------------------------------------
// Concurrencia
// ---------------------------------------------------------------------------

// TestConcurrentCallsOverTheSameClientAreSafe: el cliente se usa desde varias
// goroutines a la vez. Con -race tiene que pasar limpio.
func TestConcurrentCallsOverTheSameClientAreSafe(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: `{"hits":[]}`}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	c := New(srv.URL)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var err error
			switch i % 4 {
			case 0:
				_, err = c.Search(context.Background(), map[string]any{"query": "q"})
			case 1:
				_, err = c.Status(context.Background())
			case 2:
				_, err = c.Load(context.Background(), "embed")
			case 3:
				_, err = c.Unload(context.Background(), "embed")
			}
			if err != nil {
				t.Errorf("call %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if len(d.seen()) != 24 {
		t.Fatalf("daemon saw %d requests, want 24", len(d.seen()))
	}
}

// TestContextCancellationStopsTheRequest: el llamador cancela su contexto y
// el cliente suelta la petición.
func TestContextCancellationStopsTheRequest(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "{}", hang: true}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err := New(srv.URL).Search(ctx, map[string]any{"query": "q"})
	if err == nil {
		t.Fatal("expected a cancellation error")
	}
}

// TestBaseURLWithATrailingSlashDoesNotDoubleIt: la barra final se quita, así
// que la ruta no queda con "//".
func TestBaseURLWithATrailingSlashDoesNotDoubleIt(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "{}"}
	srv := httptest.NewServer(d.handler())
	defer srv.Close()

	c := New(srv.URL + "/")
	if _, err := c.Search(context.Background(), map[string]any{"query": "q"}); err != nil {
		t.Fatal(err)
	}
	seen := d.seen()
	if len(seen) != 1 || seen[0] != "POST /v1/search" {
		t.Fatalf("requests = %v, want [POST /v1/search]", seen)
	}
}

// TestTheRequestBodyIsTheJSONOfTheArgument: lo que se manda es el JSON del
// argumento, no otra cosa.
func TestTheRequestBodyIsTheJSONOfTheArgument(t *testing.T) {
	var got string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = string(b)
		mu.Unlock()
		w.Write([]byte("{}"))
	}))
	defer srv.Close()

	payload := map[string]any{"query": "hola", "k": 3}
	if _, err := New(srv.URL).Search(context.Background(), payload); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var back map[string]any
	if err := json.Unmarshal([]byte(got), &back); err != nil {
		t.Fatalf("body %q is not JSON: %v", got, err)
	}
	if back["query"] != "hola" || back["k"].(float64) != 3 {
		t.Fatalf("body = %v, want the payload", back)
	}
}

// TestStatusErrorMessageFormat: el mensaje del StatusError lleva el status y
// el cuerpo, que es lo que el cliente MCP muestra al usuario.
func TestStatusErrorMessageFormat(t *testing.T) {
	err := &StatusError{Status: "503 Service Unavailable", Body: "cargando"}
	want := "argosd: 503 Service Unavailable: cargando"
	if got := err.Error(); got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
}

// TestNewWithABlankBaseURLReturnsNil: un base URL de espacios desactiva el
// cliente.
func TestNewWithABlankBaseURLReturnsNil(t *testing.T) {
	if New("   ") != nil {
		t.Fatal("expected a nil client for a blank base URL")
	}
}

// TestRequestConstructionErrorHasNoArgosdPrefix documenta que un error al
// CONSTRUIR la petición no lleva el prefijo "argosd:", a diferencia del error
// de transporte.
//
// BUG: el mensaje no dice de qué daemon vino el error. Ver bugs.md, BUG-02.
// Cuando se arregle, invertir este test.
func TestRequestConstructionErrorHasNoArgosdPrefix(t *testing.T) {
	c := New("://malo")
	_, err := c.Status(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	// BUG: sin el prefijo "argosd:", el error no dice de dónde vino.
	if strings.HasPrefix(err.Error(), "argosd:") {
		t.Fatalf("error = %q, want no argosd: prefix (BUG-02)", err.Error())
	}
	if !strings.Contains(err.Error(), "://malo/v1/status") {
		t.Fatalf("error = %q, want the bad URL in the message", err.Error())
	}
}
