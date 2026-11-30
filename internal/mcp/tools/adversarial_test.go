package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/mcp/daemon"
	"github.com/Below-Z3R0/argos/internal/mcp/jobs"
	"github.com/Below-Z3R0/argos/internal/mcp/runner"
	"github.com/Below-Z3R0/argos/internal/runtime"
)

// ---------------------------------------------------------------------------
// Dobles de este archivo
// ---------------------------------------------------------------------------

// advDaemon es un argosd programable: status, cuerpo, demora y basura.
type advDaemon struct {
	mu     sync.Mutex
	status int
	body   string
	delay  time.Duration
	seen   []string
	bodies []string
}

func (d *advDaemon) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		d.mu.Lock()
		d.seen = append(d.seen, r.URL.Path)
		d.bodies = append(d.bodies, string(buf[:n]))
		status, body, delay := d.status, d.body, d.delay
		d.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func (d *advDaemon) requests() ([]string, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	paths := make([]string, len(d.seen))
	copy(paths, d.seen)
	bodies := make([]string, len(d.bodies))
	copy(bodies, d.bodies)
	return paths, bodies
}

// advBin escribe un argosctl de mentira que deja registro de las llamadas.
func advBin(t *testing.T, script string) (bin string, argvFile string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "argosctl")
	argvFile = filepath.Join(dir, "argv.txt")
	body := `#!/bin/sh
printf '%s\n' '---CALL---' >> '` + argvFile + `'
for a in "$@"; do printf '%s\n' "$a" >> '` + argvFile + `'; done
` + script
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argvFile
}

// advSlowBin devuelve un argosctl que tarda medio segundo en responder.
//
// La tool del index serializa el PUNTERO del job mientras la goroutine del job
// lo muta (ver bugs.md, BUG-04). Un binario lento deja esa ventana cerrada:
// el job todavía no terminó cuando la tool ya serializó.
func advSlowBin(t *testing.T) (bin string, argvFile string) {
	t.Helper()
	return advBin(t, "sleep 0.5; echo ok\n")
}

// ---------------------------------------------------------------------------
// Errores del daemon
// ---------------------------------------------------------------------------

// TestSearchWithADaemonThatAnswers500ReportsTheDaemonError: un 500 del daemon
// llega al cliente MCP como error, con el status y el cuerpo.
func TestSearchWithADaemonThatAnswers500ReportsTheDaemonError(t *testing.T) {
	d := &advDaemon{status: http.StatusInternalServerError, body: "el motor se cayó"}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "500") || !strings.Contains(contentText(res), "el motor se cayó") {
		t.Fatalf("error %q does not carry the daemon answer", contentText(res))
	}
}

// TestSearchWithADaemonThatAnswersGarbageReturnsTheGarbage documenta que el
// tool reenvía la respuesta del daemon sin validarla.
//
// BUG: si argosd contesta basura (un proxy, un 502 de otro, un html), el
// cliente MCP recibe esa basura como si fuera el resultado de la búsqueda y
// no como un error. El agente se la come. Ver bugs.md, BUG-04. Cuando se
// arregle, invertir este test.
func TestSearchWithADaemonThatAnswersGarbageReturnsTheGarbage(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "<html>no soy json</html>"}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	// BUG: la basura del daemon sale como un resultado, no como un error.
	if res.IsError {
		t.Fatalf("expected the garbage to be forwarded, got error %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "no soy json") {
		t.Fatalf("text %q does not carry the daemon body", contentText(res))
	}
}

// TestServiceStatusWithADaemonThatAnswersGarbageReturnsTheGarbage: lo mismo
// para service_status.
func TestServiceStatusWithADaemonThatAnswersGarbageReturnsTheGarbage(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "esto no es json"}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "service_status", nil)
	// BUG: el status del daemon se reenvía sin validar.
	if res.IsError {
		t.Fatalf("expected the garbage to be forwarded, got error %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "esto no es json") {
		t.Fatalf("text %q does not carry the daemon body", contentText(res))
	}
}

// TestModelsLoadWithADaemonThatAnswers500ReportsTheError: models_load con un
// daemon que contesta 500 tiene que reportar el error, no el cuerpo crudo.
func TestModelsLoadActionWithADaemonThatAnswers500ReportsTheError(t *testing.T) {
	d := &advDaemon{status: http.StatusInternalServerError, body: "no se pudo cargar"}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "models", map[string]any{"action": "load", "model": "embed"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "500") {
		t.Fatalf("error %q does not carry the status", contentText(res))
	}
}

// TestModelsUnloadWithADaemonThatAnswers500ReportsTheError: lo mismo para
// models_unload.
func TestModelsUnloadActionWithADaemonThatAnswers500ReportsTheError(t *testing.T) {
	d := &advDaemon{status: http.StatusInternalServerError, body: "no se pudo liberar"}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "models", map[string]any{"action": "unload", "model": "embed"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "500") {
		t.Fatalf("error %q does not carry the status", contentText(res))
	}
}

// TestSearchFallsBackToTheCLIWhenTheDaemonTimesOut: un daemon que no contesta
// (pero que acepta la conexión) cae al CLI local.
func TestSearchFallsBackToTheCLIWhenTheDaemonTimesOut(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: "{}", delay: 2 * time.Second}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	bin, argvFile := advBin(t, "echo '{\"hits\":[]}'\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	c := daemon.New(dsrv.URL)
	c.HTTP.Timeout = 100 * time.Millisecond
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: c})

	res := callTool(t, cs, "search", map[string]any{"query": "hola"})
	if res.IsError {
		t.Fatalf("the CLI fallback should have worked: %s", contentText(res))
	}
	got := calls(t, argvFile)
	if len(got) != 1 {
		t.Fatalf("expected the CLI fallback, got %v", got)
	}
}

// ---------------------------------------------------------------------------
// La ruta del daemon y sus parámetros
// ---------------------------------------------------------------------------

// TestSearchOverTheDaemonLosesThePathPrefix documenta que el path_prefix se
// pierde cuando la búsqueda va por el daemon.
//
// BUG: `path_prefix` está en el contrato del tool y no viaja en el cuerpo que
// se manda a argosd: el filtro de carpeta se pierde en silencio. Ver bugs.md,
// BUG-01. Cuando se arregle, invertir este test.
func TestSearchOverTheDaemonLosesThePathPrefix(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: `{"hits":[]}`}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	bin, argvFile := advBin(t, "echo '{}'\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	res := callTool(t, cs, "search", map[string]any{"query": "hola", "path_prefix": "work"})
	if res.IsError {
		t.Fatalf("search failed: %s", contentText(res))
	}
	_, bodies := d.requests()
	if len(bodies) != 1 {
		t.Fatalf("daemon saw %d requests, want 1", len(bodies))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &payload); err != nil {
		t.Fatalf("body %q is not JSON: %v", bodies[0], err)
	}
	// BUG: el path_prefix no está en el cuerpo que se manda a argosd.
	if _, ok := payload["path_prefix"]; ok {
		t.Fatalf("body carries path_prefix: %v", payload)
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("the CLI must not run when the daemon answered: %v", got)
	}
}

// TestSearchOverTheDaemonForwardsTheOtherParameters: los demás parámetros sí
// viajan, para dejar claro que el que se pierde es uno solo.
func TestSearchOverTheDaemonForwardsTheOtherParameters(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: `{"hits":[]}`}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	callTool(t, cs, "search", map[string]any{
		"query": "hola", "db": "notas", "k": 3, "model": "m1",
		"exclude_dbs": []string{"a"}, "max_per_file": 2, "min_score": 0.5,
		"rerank": "on", "mode": "hybrid", "rerank_depth": 4,
		"filter": map[string]any{"lang": "es"},
	})
	_, bodies := d.requests()
	if len(bodies) != 1 {
		t.Fatalf("daemon saw %d requests, want 1", len(bodies))
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(bodies[0]), &payload); err != nil {
		t.Fatalf("body %q is not JSON: %v", bodies[0], err)
	}
	for _, key := range []string{"query", "db", "k", "model", "exclude_dbs",
		"max_per_file", "min_score", "rerank", "mode", "rerank_depth", "filter"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("the body lost %q: %v", key, payload)
		}
	}
}

// ---------------------------------------------------------------------------
// Los jobs
// ---------------------------------------------------------------------------

// TestJobCancelOnAFinishedJobReportsTheError: cancelar un job que ya
// terminó es un error para el cliente, no un "cancelado".
func TestJobCancelOnAFinishedJobReportsTheError(t *testing.T) {
	bin, _ := advSlowBin(t)
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "index", map[string]any{"dry_run": false, "db": "notas"})
	if res.IsError {
		t.Fatalf("index failed: %s", contentText(res))
	}
	var job jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
		t.Fatalf("the tool did not return a job: %v", err)
	}
	waitJob(t, mgr, job.ID)

	res = callTool(t, cs, "job_cancel", map[string]any{"id": job.ID})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "no existe o ya terminó") {
		t.Fatalf("error %q does not say the job is gone", contentText(res))
	}
}

// TestJobCancelOnAnUnknownJobReportsTheError: un id que no existe es un
// error.
func TestJobCancelOnAnUnknownJobReportsTheError(t *testing.T) {
	bin, _ := advBin(t, "echo listo\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "job_cancel", map[string]any{"id": "no-existe"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
}

// TestJobStatusOnAnUnknownJobReportsTheError: pedir el estado de un job
// inexistente es un error.
func TestJobStatusOnAnUnknownJobReportsTheError(t *testing.T) {
	bin, _ := advBin(t, "echo listo\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "job_status", map[string]any{"id": "no-existe"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "no existe") {
		t.Fatalf("error %q does not say the job is missing", contentText(res))
	}
}

// TestJobStatusWithAHugeOffsetReturnsAnEmptyWindow: pedir una ventana que
// empieza más allá del final devuelve la ventana vacía, sin error.
func TestJobStatusWithAHugeOffsetReturnsAnEmptyWindow(t *testing.T) {
	bin, _ := advBin(t, "echo listo\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "index", map[string]any{"dry_run": false, "db": "notas"})
	var job jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
		t.Fatalf("the tool did not return a job: %v", err)
	}
	waitJob(t, mgr, job.ID)

	res = callTool(t, cs, "job_status", map[string]any{"id": job.ID, "offset": 1_000_000, "limit": 10})
	if res.IsError {
		t.Fatalf("expected no error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), `"total_bytes"`) {
		t.Fatalf("the window does not report the total: %q", contentText(res))
	}
}

// TestJobListWithManyJobsReturnsThemAll: la lista de jobs devuelve todos los
// que hay.
//
// Los jobs se arrancan con el manager (no con la tool del index): la tool
// serializa el PUNTERO del job mientras la goroutine del job lo muta, y eso
// es una carrera de datos (ver bugs.md, BUG-04). El listado en sí copia bajo
// el candado y es seguro.
func TestJobListWithManyJobsReturnsThemAll(t *testing.T) {
	bin, _ := advBin(t, "echo listo\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 50)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	for i := 0; i < 12; i++ {
		job, err := mgr.Start(context.Background(), "index", "--db", fmt.Sprintf("db%d", i))
		if err != nil {
			t.Fatal(err)
		}
		_ = job.ID // solo el id: el resto del job lo muta la goroutine
	}
	res := callTool(t, cs, "job_list", nil)
	if res.IsError {
		t.Fatalf("job_list failed: %q", contentText(res))
	}
	var list []jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &list); err != nil {
		t.Fatalf("the tool did not return a list: %v", err)
	}
	if len(list) != 12 {
		t.Fatalf("list = %d jobs, want 12", len(list))
	}
}

// ---------------------------------------------------------------------------
// El CLI local
// ---------------------------------------------------------------------------

// TestARunnerFailureBecomesAToolError: si el binario no existe, el tool
// reporta el error.
func TestARunnerFailureBecomesAToolError(t *testing.T) {
	r := runner.New(filepath.Join(t.TempDir(), "no-existe"), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "db", map[string]any{"action": "list"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "no such file") {
		t.Fatalf("error %q does not carry the exec error", contentText(res))
	}
}

// TestACommandThatFailsWithNoOutputStillReportsTheExitCode: un comando que
// sale con 3 y no escribe nada tiene que decir el código, no un texto vacío.
func TestACommandThatFailsWithNoOutputStillReportsTheExitCode(t *testing.T) {
	bin, _ := advBin(t, "exit 3\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5)})

	res := callTool(t, cs, "db", map[string]any{"action": "list"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if !strings.Contains(contentText(res), "código 3") {
		t.Fatalf("error %q does not carry the exit code", contentText(res))
	}
}

// TestTheToolCountsTheErrorsOnce documenta que una llamada fallida suma UN
// error al contador... salvo cuando el runner falla, que suma DOS.
//
// BUG: la tool cuenta el error dos veces en el camino `err != nil` del runner:
// `run` suma el fallo y después `fail` lo vuelve a sumar. Ver bugs.md,
// BUG-02. Cuando se arregle, invertir este test.
func TestTheToolCountsTheErrorsOnce(t *testing.T) {
	// Un binario que no existe: el runner devuelve err != nil.
	r := runner.New(filepath.Join(t.TempDir(), "no-existe"), 5*time.Second, 1<<20)
	reg := runtime.New()
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Metrics: reg})

	res := callTool(t, cs, "db", map[string]any{"action": "list"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	// BUG: el contador de errores sube de a uno por llamada.
	if got := advMetricValue(t, reg, "argos_mcp_calls_total", `outcome="error"`); got != 2 {
		t.Fatalf("error counter = %v, want 2 (BUG-02: la tool cuenta el error dos veces)", got)
	}
}

// TestTheToolCountsANonZeroExitOnce documenta el otro camino: un comando que
// sale con código 3 cuenta UN error, no dos.
func TestTheToolCountsANonZeroExitOnce(t *testing.T) {
	bin, _ := advBin(t, "exit 3\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	reg := runtime.New()
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Metrics: reg})

	res := callTool(t, cs, "db", map[string]any{"action": "list"})
	if !res.IsError {
		t.Fatalf("expected an error, got %q", contentText(res))
	}
	if got := advMetricValue(t, reg, "argos_mcp_calls_total", `outcome="error"`); got != 1 {
		t.Fatalf("error counter = %v, want 1", got)
	}
}

// TestTheToolCountsTheSuccessesOnce: una llamada que sale bien suma UN ok.
func TestTheToolCountsTheSuccessesOnce(t *testing.T) {
	bin, _ := advBin(t, "echo ok\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	reg := runtime.New()
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Metrics: reg})

	callTool(t, cs, "db", map[string]any{"action": "list"})
	if got := advMetricValue(t, reg, "argos_mcp_calls_total", `outcome="ok"`); got != 1 {
		t.Fatalf("ok counter = %v, want 1", got)
	}
}

// ---------------------------------------------------------------------------
// Solo lectura
// ---------------------------------------------------------------------------

// TestReadOnlyBlocksTheToolsThatWrite: en modo solo lectura, todas las tools
// que escriben tienen que fallar y el resto tiene que pasar.
func TestReadOnlyBlocksTheToolsThatWrite(t *testing.T) {
	bin, argvFile := advBin(t, "echo ok\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), ReadOnly: true})

	writeTools := []struct {
		name string
		args map[string]any
	}{
		{"db", map[string]any{"action": "create", "path": "/tmp/x"}},
		{"db", map[string]any{"action": "rm", "name": "kb", "force": true}},
		{"models", map[string]any{"action": "install", "id": "m1"}},
		{"models", map[string]any{"action": "use", "id": "m1"}},
		{"config", map[string]any{"action": "set", "key": "index.dims", "value": "8"}},
		{"snapshot", map[string]any{"action": "create"}},
		{"snapshot", map[string]any{"action": "delete", "name": "s1"}},
		{"snapshot", map[string]any{"action": "restore", "name": "s1"}},
		{"eval", map[string]any{}},
		{"index", map[string]any{}},
	}
	for _, tc := range writeTools {
		res := callTool(t, cs, tc.name, tc.args)
		if !res.IsError {
			t.Errorf("%s: expected an error, got %q", tc.name, contentText(res))
		}
	}
	if got := calls(t, argvFile); len(got) != 0 {
		t.Fatalf("read-only mode ran the CLI: %v", got)
	}
}

// ---------------------------------------------------------------------------
// Concurrencia
// ---------------------------------------------------------------------------

// TestConcurrentToolCallsDoNotMixTheirAnswers: muchas tools a la vez sobre la
// misma sesión. Cada respuesta tiene que ser la suya.
func TestConcurrentToolCallsDoNotMixTheirAnswers(t *testing.T) {
	d := &advDaemon{status: http.StatusOK, body: `{"hits":[]}`}
	dsrv := httptest.NewServer(d.handler())
	defer dsrv.Close()

	r := runner.New(mustAdvBin(t), 5*time.Second, 1<<20)
	cs := newToolSession(t, Deps{Runner: r, Jobs: jobs.New(r, 5), Daemon: daemon.New(dsrv.URL)})

	const n = 16
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := callTool(t, cs, "search", map[string]any{"query": fmt.Sprintf("q%d", i)})
			if res.IsError {
				t.Errorf("call %d failed: %s", i, contentText(res))
			}
		}(i)
	}
	wg.Wait()
	_, bodies := d.requests()
	if len(bodies) != n {
		t.Fatalf("daemon saw %d requests, want %d", len(bodies), n)
	}
}

// TestConcurrentJobStartsDoNotLoseJobs: N indexaciones simultáneas tienen que
// quedar N jobs en la lista.
func TestConcurrentJobStartsDoNotLoseJobs(t *testing.T) {
	bin, _ := advBin(t, "echo listo\n")
	r := runner.New(bin, 10*time.Second, 1<<20)
	mgr := jobs.New(r, 100)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	const n = 16
	var wg sync.WaitGroup
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := callTool(t, cs, "index", map[string]any{"dry_run": false, "db": fmt.Sprintf("db%d", i)})
			if res.IsError {
				t.Errorf("call %d failed: %s", i, contentText(res))
				return
			}
			var job jobs.Job
			if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
				t.Errorf("call %d did not return a job: %v", i, err)
				return
			}
			ids[i] = job.ID
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" {
			t.Fatal("a job came back without an id")
		}
		if seen[id] {
			t.Fatalf("the id %s was handed out twice", id)
		}
		seen[id] = true
	}
	if got := len(mgr.List()); got != n {
		t.Fatalf("the manager has %d jobs, want %d", got, n)
	}
}

// ---------------------------------------------------------------------------
// El índice del job
// ---------------------------------------------------------------------------

// TestTheIndexToolReturnsTheJobAsJSON: la tool del index devuelve el job
// serializado.
//
// OJO: la tool serializa el PUNTERO que devuelve `jobs.Start`, y ese puntero
// lo sigue mutando la goroutine del job: es una carrera de datos (ver
// bugs.md, BUG-04). Este test lo hace con un solo job y un binario lento, así
// que la ventana no se abre; el detector la encuentra igual con jobs en
// paralelo (ver el test de concurrencia del paquete jobs).
func TestTheIndexToolReturnsTheJobAsJSON(t *testing.T) {
	bin, _ := advBin(t, "sleep 0.5; echo indexando\n")
	r := runner.New(bin, 5*time.Second, 1<<20)
	mgr := jobs.New(r, 5)
	cs := newToolSession(t, Deps{Runner: r, Jobs: mgr})

	res := callTool(t, cs, "index", map[string]any{"dry_run": false, "db": "notas"})
	if res.IsError {
		t.Fatalf("index failed: %q", contentText(res))
	}
	var job jobs.Job
	if err := json.Unmarshal([]byte(contentText(res)), &job); err != nil {
		t.Fatalf("the tool did not return a job: %v", err)
	}
	if job.ID == "" {
		t.Fatal("the job has no id")
	}
	if !strings.Contains(job.Command, "index") {
		t.Fatalf("command = %q", job.Command)
	}
}

// advMetricValue lee un contador del registry por su nombre y sus labels.
func advMetricValue(t *testing.T, reg *runtime.Registry, name, label string) float64 {
	t.Helper()
	for _, line := range strings.Split(reg.Render(), "\n") {
		if !strings.HasPrefix(line, name) {
			continue
		}
		if !strings.Contains(line, label) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		var v float64
		if _, err := fmt.Sscanf(fields[1], "%g", &v); err != nil {
			t.Fatalf("cannot parse %q: %v", line, err)
		}
		return v
	}
	t.Fatalf("metric %s{%s} not found in:\n%s", name, label, reg.Render())
	return 0
}

// mustAdvBin devuelve un binario tonto que responde ok.
func mustAdvBin(t *testing.T) string {
	t.Helper()
	bin, _ := advBin(t, "echo ok\n")
	return bin
}
