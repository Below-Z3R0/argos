package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/service"
)

// ---------------------------------------------------------------------------
// Dobles de este archivo. Prefijo "adv" para no chocar con el resto.
// ---------------------------------------------------------------------------

// advEngine es un motor thread-safe: el doble de server_contract_test.go
// cuenta con ++ sin candado y no sirve para concurrencia.
type advEngine struct {
	mu          sync.Mutex
	calls       int
	queries     []string
	searchErr   error
	searchDelay time.Duration
	cancelled   bool
}

func (e *advEngine) Search(ctx context.Context, req service.SearchRequest) (service.SearchResponse, error) {
	e.mu.Lock()
	e.calls++
	e.queries = append(e.queries, req.Query)
	delay := e.searchDelay
	err := e.searchErr
	e.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			e.mu.Lock()
			e.cancelled = true
			e.mu.Unlock()
			return service.SearchResponse{}, ctx.Err()
		}
	}
	if err != nil {
		return service.SearchResponse{}, err
	}
	return service.SearchResponse{Query: req.Query, Collection: "c", Hits: []service.Hit{{Path: "a.md"}}}, nil
}

func (e *advEngine) Status(context.Context) service.Status {
	return service.Status{Collection: "c", Model: "embed"}
}
func (e *advEngine) Metrics() string                    { return "argos_search_total 1\n" }
func (e *advEngine) Ready(context.Context) error        { return nil }
func (e *advEngine) Load(context.Context, string) error { return nil }
func (e *advEngine) LoadModel(context.Context, string) error {
	return nil
}
func (e *advEngine) Unload(string)            {}
func (e *advEngine) UnloadModel(string) error { return nil }

func (e *advEngine) callCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

func (e *advEngine) wasCancelled() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cancelled
}

// ---------------------------------------------------------------------------
// Cuerpos gigantes
// ---------------------------------------------------------------------------

// TestSearchRejectsATenMegabyteBody verifica el borde grande: un body de 10 MB
// tiene que ser un 400 con el mensaje de "cuerpo demasiado grande", no un 500
// ni un 413.
func TestSearchRejectsATenMegabyteBody(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	big := `{"query":"` + strings.Repeat("x", 10<<20) + `"}`
	resp, err := http.Post(srv.URL+"/v1/search", "application/json", strings.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), "cuerpo demasiado grande") {
		t.Fatalf("body = %q, want the too-large message", string(b))
	}
	if eng.callCount() != 0 {
		t.Fatalf("engine calls = %d, want 0", eng.callCount())
	}
}

// TestSearchRejectsABodyThatIsJustUnderTheLimit verifica el otro lado del
// borde: 1 MiB - 1 byte de JSON válido tiene que pasar y llegar al motor.
func TestSearchRejectsABodyThatIsJustUnderTheLimit(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	// {"query":"..."} -> el sobre es 12 bytes; el relleno deja el total en 1 MiB - 1.
	filler := strings.Repeat("y", (1<<20)-1-12)
	body := `{"query":"` + filler + `"}`
	if len(body) != (1<<20)-1 {
		t.Fatalf("body length = %d, want %d", len(body), (1<<20)-1)
	}
	resp, err := http.Post(srv.URL+"/v1/search", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200 (body of %d bytes)", resp.StatusCode, len(body))
	}
	if eng.callCount() != 1 {
		t.Fatalf("engine calls = %d, want 1", eng.callCount())
	}
}

// TestModelRoutesRejectATenMegabyteBody: la ruta de modelos tiene su propio
// límite (64 KiB) y un body de 10 MB tiene que rebotar ahí, no en el motor.
func TestModelRoutesRejectATenMegabyteBody(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	big := `{"model":"` + strings.Repeat("z", 10<<20) + `"}`
	resp, err := http.Post(srv.URL+"/v1/models/load", "application/json", strings.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Content-Type ausente o equivocado
// ---------------------------------------------------------------------------

// TestSearchWithoutAContentTypeIsAccepted documenta que el servidor no mira el
// Content-Type: un body JSON enviado como text/plain se procesa igual.
//
// BUG: el API no valida el Content-Type de la entrada. Un cliente que manda
// texto plano recibe un 200 con resultados, lo que hace que un error de
// cliente (mandar HTML) se lea como una búsqueda vacía. Cuando se arregle,
// invertir este test.
func TestSearchWithoutAContentTypeIsAccepted(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/search", strings.NewReader(`{"query":"hola"}`))
	if err != nil {
		t.Fatal(err)
	}
	// Sin Content-Type a propósito.
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// BUG: el servidor aceptó un body sin Content-Type.
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200 (BUG: el API no valida el Content-Type)", resp.StatusCode)
	}
	if eng.callCount() != 1 {
		t.Fatalf("engine calls = %d, want 1", eng.callCount())
	}
}

// TestSearchWithAWrongContentTypeIsAccepted: el mismo borde con un
// Content-Type explícito que no es JSON.
func TestSearchWithAWrongContentTypeIsAccepted(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/search", strings.NewReader(`{"query":"hola"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "text/xml")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	// BUG: un Content-Type que no es JSON también se procesa.
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200 (BUG: el API no valida el Content-Type)", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Concurrencia sobre el mismo engine
// ---------------------------------------------------------------------------

// TestConcurrentSearchesOverTheSameEngineAreIndependent manda 32 búsquedas
// simultáneas al mismo servidor y verifica que cada una recibe SU respuesta:
// el motor es compartido, el handler no.
func TestConcurrentSearchesOverTheSameEngineAreIndependent(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	const n = 32
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			q := fmt.Sprintf("query-%d", i)
			resp, err := http.Post(srv.URL+"/v1/search", "application/json",
				strings.NewReader(fmt.Sprintf(`{"query":%q}`, q)))
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("query %d: status %d", i, resp.StatusCode)
				return
			}
			var out service.SearchResponse
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				errs <- fmt.Errorf("query %d: decode: %w", i, err)
				return
			}
			if out.Query != q {
				errs <- fmt.Errorf("query %d: got the response of %q", i, out.Query)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if eng.callCount() != n {
		t.Fatalf("engine calls = %d, want %d", eng.callCount(), n)
	}
}

// TestConcurrentModelLoadAndUnloadOverTheSameServer golpea las rutas de
// modelos a la vez: el servidor tiene que atenderlas todas sin mezclarlas.
func TestConcurrentModelLoadAndUnloadOverTheSameServer(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/v1/models/load", "application/json",
				strings.NewReader(`{"model":"embed"}`))
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("load status %d", resp.StatusCode)
			}
		}()
		go func() {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/v1/models/unload", "application/json",
				strings.NewReader(`{"model":"embed"}`))
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("unload status %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
}

// ---------------------------------------------------------------------------
// El cliente se va en medio de la búsqueda
// ---------------------------------------------------------------------------

// TestSearchClientDisconnectDoesNotKillTheServer: el cliente aborta la
// petición antes de que el motor termine. El servidor tiene que sobrevivir,
// seguir atendiendo y PROPAGAR la cancelación al motor.
func TestSearchClientDisconnectDoesNotKillTheServer(t *testing.T) {
	eng := &advEngine{searchDelay: 2 * time.Second}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/search",
		strings.NewReader(`{"query":"hola"}`))
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{}}
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
	}
	// El motor tiene que ver la cancelación: el ctx de la petición se deriva
	// del ctx del request, que net/http cancela cuando el cliente se va.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !eng.wasCancelled() {
		time.Sleep(20 * time.Millisecond)
	}
	if !eng.wasCancelled() {
		t.Fatal("the engine never saw the cancellation")
	}
	// El servidor sigue vivo: la siguiente petición responde.
	resp2, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("the server died with the client: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("healthz status %d, want 200", resp2.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// JSON con bordes rare
// ---------------------------------------------------------------------------

// TestSearchAcceptsAnUnknownField documenta que el decoder es tolerante: un
// campo que el contrato no conoce se ignora en silencio.
func TestSearchAcceptsAnUnknownField(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/search", "application/json",
		strings.NewReader(`{"query":"hola","campo_inexistente":123}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
}

// TestSearchWithADuplicatedKey documenta qué gana cuando una clave viene
// repetida: la última. JSON dice que el comportamiento es indefinido, así que
// lo que importa es que NO rompa.
func TestSearchWithADuplicatedKey(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/search", "application/json",
		strings.NewReader(`{"query":"primero","query":"segundo"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
	eng.mu.Lock()
	got := eng.queries
	eng.mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("engine calls = %d, want 1", len(got))
	}
	// JSON no define qué gana; hoy gana la última. Si algún día se define,
	// este test es el que hay que invertir.
	if got[0] != "segundo" {
		t.Logf("la clave duplicada resolvió a %q (JSON lo deja indefinido)", got[0])
	}
}

// TestSearchWithANullBody: un body con la palabra "null" es JSON válido que
// no llena el contrato: la query queda vacía y tiene que ser un 400.
func TestSearchWithANullBody(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/search", "application/json", strings.NewReader("null"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
}

// TestSearchWithAnEmptyBody: sin body, el decoder falla con EOF y tiene que
// ser un 400, no un 500.
func TestSearchWithAnEmptyBody(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/search", "application/json", bytes.NewReader(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
}

// TestSearchWithANonObjectJSONArray: un array JSON no llena el contrato.
func TestSearchWithANonObjectJSONArray(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/search", "application/json", strings.NewReader(`["hola"]`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", resp.StatusCode)
	}
}

// TestUnknownRouteIs404ForEveryMethod: el mux responde 404 a cualquier método
// sobre una ruta que no existe.
func TestUnknownRouteIs404ForEveryMethod(t *testing.T) {
	eng := &advEngine{}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		req, err := http.NewRequest(m, srv.URL+"/v1/nope", strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s /v1/nope: status %d, want 404", m, resp.StatusCode)
		}
	}
}

// TestSearchErrorStatusCodesAreStableUnderConcurrency: la tabla de errores
// se mantiene bajo concurrencia (el mismo engine, muchos errores a la vez).
func TestSearchErrorStatusCodesAreStableUnderConcurrency(t *testing.T) {
	eng := &advEngine{searchErr: errors.New("boom")}
	srv := httptest.NewServer(New(eng).Handler())
	defer srv.Close()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Post(srv.URL+"/v1/search", "application/json", strings.NewReader(`{"query":"q"}`))
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusInternalServerError {
				t.Errorf("status %d, want 500", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
}
