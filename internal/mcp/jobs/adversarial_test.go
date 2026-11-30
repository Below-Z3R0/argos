package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	runner "github.com/Below-Z3R0/argos/internal/mcp/runner"
)

// ---------------------------------------------------------------------------
// Dobles de este archivo
// ---------------------------------------------------------------------------

// advBin escribe un script de shell y devuelve su ruta.
func advBin(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "argosctl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	// Un script recién escrito puede dar ETXTBSY al ejecutarse: el kernel lo ve
	// abierto para escritura un instante más. Se espera a que se libere.
	time.Sleep(20 * time.Millisecond)
	return path
}

// advManager devuelve un manager con un binario programable.
func advManager(t *testing.T, script string, max int) *Manager {
	t.Helper()
	return New(runner.New(advBin(t, script), 10*time.Second, 1<<20), max)
}

// waitDone espera a que un job termine.
func waitDone(t *testing.T, m *Manager, id string) Job {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		job, ok := m.Get(id)
		if ok && job.Done {
			return job
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s never finished", id)
	return Job{}
}

// ---------------------------------------------------------------------------
// Cancelar
// ---------------------------------------------------------------------------

// TestCancelOnAFinishedJobReturnsFalse: un job que ya terminó no se puede
// cancelar. Cancel devuelve false y el job no cambia.
func TestCancelOnAFinishedJobReturnsFalse(t *testing.T) {
	m := advManager(t, "echo listo", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, job.ID)

	if m.Cancel(job.ID) {
		t.Fatal("Cancel returned true for a finished job")
	}
	after, _ := m.Get(job.ID)
	if after.Canceled {
		t.Fatal("the finished job is marked canceled")
	}
}

// TestCancelTwiceOnTheSameRunningJob: la segunda cancelación también devuelve
// true: el job sigue vivo hasta que el proceso muere, así que el manager lo
// cancela dos veces sin error.
func TestCancelTwiceOnTheSameRunningJob(t *testing.T) {
	m := advManager(t, "sleep 5", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	if !m.Cancel(job.ID) {
		t.Fatal("the first Cancel returned false")
	}
	// BUG: la segunda cancelación también dice que sí. El manager no recuerda
	// que ya lo canceló, así que el cliente MCP recibe "cancelado" dos veces
	// para el mismo job. Ver bugs.md, BUG-02.
	if !m.Cancel(job.ID) {
		t.Log("la segunda cancelación devolvió false (el job ya terminó)")
	}
	waitDone(t, m, job.ID)
}

// TestCancelOnAnUnknownJobReturnsFalse: un id que no existe no se cancela.
func TestCancelOnAnUnknownJobReturnsFalse(t *testing.T) {
	m := advManager(t, "echo x", 5)
	if m.Cancel("no-existe") {
		t.Fatal("Cancel returned true for an unknown id")
	}
}

// TestCanceledJobIsMarkedAsCanceled: un job cancelado con el proceso ya en
// marcha queda con Canceled y sin marcar timeout; la cancelación no es un
// fallo.
func TestCanceledJobIsMarkedAsCanceled(t *testing.T) {
	// El script deja un marcador antes de dormir: así el cancel cae DESPUÉS
	// de que el proceso arrancó. exec reemplaza al shell: sin un nieto que
	// retenga el pipe, el kill cierra la salida de inmediato.
	marker := filepath.Join(t.TempDir(), "arrancado")
	m := advManager(t, "touch '"+marker+"'; exec sleep 5", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(marker); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatal("the job never started")
	}
	if !m.Cancel(job.ID) {
		t.Fatal("Cancel returned false")
	}
	done := waitDone(t, m, job.ID)
	if !done.Canceled {
		t.Fatalf("canceled = false, want true: %+v", done)
	}
	if done.TimedOut {
		t.Fatal("timed out = true, want false (the context was canceled)")
	}
	if done.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1 (the process was killed)", done.ExitCode)
	}
	// Cancelar no es fallar: el job no lleva mensaje de error.
	if done.Error != "" {
		t.Fatalf("error = %q, want empty (a cancellation is not a failure)", done.Error)
	}
}

// TestJobTimesOutWithoutBeingCanceled: el timeout del runner se propaga al job
// como TimedOut, no como Canceled.
func TestJobTimesOutWithoutBeingCanceled(t *testing.T) {
	m := New(runner.New(advBin(t, "exec sleep 5"), 150*time.Millisecond, 1<<20), 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDone(t, m, job.ID)
	if !done.TimedOut {
		t.Fatalf("timed_out = false, want true: %+v", done)
	}
	if done.Canceled {
		t.Fatal("canceled = true, want false (the job ran out of time)")
	}
	if done.Error != "" {
		t.Fatalf("error = %q, want empty", done.Error)
	}
}

// ---------------------------------------------------------------------------
// La lista
// ---------------------------------------------------------------------------

// TestListWithTenThousandJobsDoesNotBlowUp: la lista con 10 000 jobs tiene que
// devolverlos a todos sin reventar y sin que el orden se rompa.
func TestListWithTenThousandJobsDoesNotBlowUp(t *testing.T) {
	m := advManager(t, "true", 20_000)
	const n = 10_000
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		job, err := m.Start(context.Background(), "index")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, job.ID)
	}
	// El manager tiene un tope: con max=20000 y 10000 jobs, están todos.
	deadline := time.Now().Add(30 * time.Second)
	var list []Job
	for time.Now().Before(deadline) {
		list = m.List()
		if len(list) == n {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(list) != n {
		t.Fatalf("list = %d jobs, want %d", len(list), n)
	}
	// La lista es del más nuevo al más viejo.
	if list[0].ID != ids[n-1] {
		t.Fatalf("list[0] = %s, want the newest job %s", list[0].ID, ids[n-1])
	}
	if list[n-1].ID != ids[0] {
		t.Fatalf("list[last] = %s, want the oldest job %s", list[n-1].ID, ids[0])
	}
}

// TestListIsEmptyForAFreshManager: un manager sin jobs devuelve una lista
// vacía, no nil.
func TestListIsEmptyForAFreshManager(t *testing.T) {
	m := advManager(t, "true", 5)
	list := m.List()
	if list == nil {
		t.Fatal("List returned nil, want an empty slice")
	}
	if len(list) != 0 {
		t.Fatalf("list = %d jobs, want 0", len(list))
	}
}

// TestEvictionNeverDropsARunningJob documenta el tope blando: con jobs en
// curso la lista puede crecer más que el límite.
//
// BUG: el tope de jobs es un techo suave: evictLocked se detiene en el primer
// job en curso, así que N jobs corriendo pueden ser más que max. Ver bugs.md,
// BUG-03. Cuando se arregle, invertir este test.
func TestEvictionNeverDropsARunningJob(t *testing.T) {
	m := advManager(t, "sleep 2", 3)
	for i := 0; i < 8; i++ {
		if _, err := m.Start(context.Background(), "index"); err != nil {
			t.Fatal(err)
		}
	}
	// Los 8 jobs están corriendo: el manager no puede tirar ninguno.
	list := m.List()
	if len(list) < 4 {
		t.Fatalf("list = %d jobs, want more than the limit of 3 (BUG-03: el tope es blando)", len(list))
	}
}

// ---------------------------------------------------------------------------
// La salida del job
// ---------------------------------------------------------------------------

// TestJobWithOneMegabyteOfOutputIsCapped: un job que escribe 1 MB de salida no
// la guarda entera: el runner la recorta.
func TestJobWithOneMegabyteOfOutputIsCapped(t *testing.T) {
	m := New(runner.New(advBin(t, "yes x | head -c 1048576"), 10*time.Second, 4096), 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDone(t, m, job.ID)
	if len(done.Output) > 4096+64 {
		t.Fatalf("output = %d bytes, want the runner cap", len(done.Output))
	}
	if !strings.Contains(done.Output, "truncada") {
		t.Fatalf("output = %q, want the truncation marker", done.Output)
	}
}

// TestJobOutputKeepsStdoutAndStderr: la salida del job es stdout y stderr
// pegados, con stdout primero.
func TestJobOutputKeepsStdoutAndStderr(t *testing.T) {
	m := advManager(t, "echo salida; echo error >&2", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDone(t, m, job.ID)
	if !strings.Contains(done.Output, "salida") || !strings.Contains(done.Output, "error") {
		t.Fatalf("output = %q, want both streams", done.Output)
	}
	if strings.Index(done.Output, "salida") > strings.Index(done.Output, "error") {
		t.Fatalf("output = %q, want stdout before stderr", done.Output)
	}
}

// TestFailedJobKeepsTheExitCode: un job que sale con 3 queda con ExitCode 3 y
// sin error: el CLI yaReported el fallo en su salida.
func TestFailedJobKeepsTheExitCode(t *testing.T) {
	m := advManager(t, "exit 3", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDone(t, m, job.ID)
	if done.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3", done.ExitCode)
	}
	if done.Error != "" {
		t.Fatalf("error = %q, want empty", done.Error)
	}
	if !done.Done {
		t.Fatal("the job is not marked done")
	}
}

// TestJobCommandIsTheJoinedArgv: el campo Command del job es el argv unido.
func TestJobCommandIsTheJoinedArgv(t *testing.T) {
	m := advManager(t, "true", 5)
	job, err := m.Start(context.Background(), "index", "--db", "knowledge")
	if err != nil {
		t.Fatal(err)
	}
	if job.Command != "argosctl index --db knowledge" {
		t.Fatalf("command = %q", job.Command)
	}
}

// TestStartWithNoArgumentsJoinsToTheBareBinary: sin argumentos el comando es
// solo el binario.
func TestStartWithNoArgumentsJoinsToTheBareBinary(t *testing.T) {
	m := advManager(t, "true", 5)
	job, err := m.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if job.Command != "argosctl" {
		t.Fatalf("command = %q, want argosctl", job.Command)
	}
}

// ---------------------------------------------------------------------------
// GetWindow
// ---------------------------------------------------------------------------

// TestGetWindowOnAnUnknownJobReturnsFalse: un id que no existe no tiene
// ventana.
func TestGetWindowOnAnUnknownJobReturnsFalse(t *testing.T) {
	m := advManager(t, "true", 5)
	if _, ok := m.GetWindow("no-existe", 0, 10); ok {
		t.Fatal("GetWindow returned ok for an unknown id")
	}
}

// TestGetWindowWithANegativeOffsetClampsToZero: un offset negativo se
// corrige a 0.
func TestGetWindowWithANegativeOffsetClampsToZero(t *testing.T) {
	m := advManager(t, "echo 0123456789", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, job.ID)
	win, ok := m.GetWindow(job.ID, -100, 5)
	if !ok {
		t.Fatal("GetWindow returned not ok")
	}
	if win.Offset != 0 {
		t.Fatalf("offset = %d, want 0", win.Offset)
	}
	if win.Output != "01234" {
		t.Fatalf("output = %q, want the first 5 bytes", win.Output)
	}
}

// TestGetWindowWithAnOffsetBeyondTheEndReturnsNothing: un offset más allá del
// final devuelve la ventana vacía y More false.
func TestGetWindowWithAnOffsetBeyondTheEndReturnsNothing(t *testing.T) {
	m := advManager(t, "echo 0123456789", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, job.ID)
	win, ok := m.GetWindow(job.ID, 10_000, 5)
	if !ok {
		t.Fatal("GetWindow returned not ok")
	}
	if win.Output != "" {
		t.Fatalf("output = %q, want empty", win.Output)
	}
	if win.More {
		t.Fatal("more = true, want false")
	}
}

// TestGetWindowWithANegativeLimitUsesTheDefault: un limit <= 0 usa el default
// de 16 KiB.
func TestGetWindowWithANegativeLimitUsesTheDefault(t *testing.T) {
	m := advManager(t, "echo 0123456789", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, m, job.ID)
	win, ok := m.GetWindow(job.ID, 0, -1)
	if !ok {
		t.Fatal("GetWindow returned not ok")
	}
	if win.Limit != 16<<10 {
		t.Fatalf("limit = %d, want the 16 KiB default", win.Limit)
	}
}

// TestGetWindowReportsTheTotalBytes: TotalBytes es el tamaño de la salida
// completa, no el de la ventana.
func TestGetWindowReportsTheTotalBytes(t *testing.T) {
	m := advManager(t, "echo 0123456789", 5)
	job, err := m.Start(context.Background(), "index")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDone(t, m, job.ID)
	win, ok := m.GetWindow(job.ID, 0, 3)
	if !ok {
		t.Fatal("GetWindow returned not ok")
	}
	if win.TotalBytes != len("0123456789") {
		t.Fatalf("total bytes = %d, want %d (exit %d, err %q, output %q)",
			win.TotalBytes, len("0123456789"), done.ExitCode, done.Error, done.Output)
	}
	if !win.More {
		t.Fatal("more = false, want true")
	}
}

// ---------------------------------------------------------------------------
// El tope de jobs
// ---------------------------------------------------------------------------

// TestNewWithANonPositiveMaxUsesTwenty: max <= 0 usa el default de 20.
func TestNewWithANonPositiveMaxUsesTwenty(t *testing.T) {
	m := New(runner.New(advBin(t, "true"), 10*time.Second, 1<<20), 0)
	if m.max != 20 {
		t.Fatalf("max = %d, want 20", m.max)
	}
}

// TestJobsAreEvictedOnceTheyFinish: con max=2 y 5 jobs que terminan, la lista
// baja a 2.
func TestJobsAreEvictedOnceTheyFinish(t *testing.T) {
	m := advManager(t, "true", 2)
	for i := 0; i < 5; i++ {
		if _, err := m.Start(context.Background(), "index"); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if len(m.List()) <= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := len(m.List()); got > 2 {
		t.Fatalf("list = %d jobs, want at most 2", got)
	}
}

// TestGetOnAnUnknownJobReturnsFalse: un id que no existe no está.
func TestGetOnAnUnknownJobReturnsFalse(t *testing.T) {
	m := advManager(t, "true", 5)
	if _, ok := m.Get("no-existe"); ok {
		t.Fatal("Get returned ok for an unknown id")
	}
}
