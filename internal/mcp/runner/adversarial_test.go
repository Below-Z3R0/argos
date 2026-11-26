package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Dobles de este archivo
// ---------------------------------------------------------------------------

// advBin escribe un script de shell con permisos y devuelve su ruta.
func advBin(t *testing.T, script string, mode os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "argosctl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// ---------------------------------------------------------------------------
// El binario
// ---------------------------------------------------------------------------

// TestABinaryThatIsNotExecutableIsAnError: un archivo que existe pero sin
// permiso de ejecución es un error de exec, no un panic.
func TestABinaryThatIsNotExecutableIsAnError(t *testing.T) {
	bin := advBin(t, "echo hola", 0o644)
	_, err := New(bin, 5*time.Second, 1024).Run(context.Background(), "search")
	if err == nil {
		t.Fatal("expected an error for a non-executable binary")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("error = %q, want a permission error", err.Error())
	}
}

// TestABinaryThatDoesNotExistIsAnError: una ruta que no existe es un error de
// exec con el mensaje de "no such file".
func TestABinaryThatDoesNotExistIsAnError(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "no-existe")
	_, err := New(bin, 5*time.Second, 1024).Run(context.Background(), "search")
	if err == nil {
		t.Fatal("expected an error for a missing binary")
	}
	if !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("error = %q, want a no-such-file error", err.Error())
	}
}

// TestABinaryThatIsADirectoryIsAnError: una ruta que es un directorio no se
// puede ejecutar.
func TestABinaryThatIsADirectoryIsAnError(t *testing.T) {
	dir := t.TempDir()
	_, err := New(dir, 5*time.Second, 1024).Run(context.Background(), "search")
	if err == nil {
		t.Fatal("expected an error for a directory as binary")
	}
}

// ---------------------------------------------------------------------------
// El código de salida
// ---------------------------------------------------------------------------

// TestExitCodeThreeIsNotAnError: un exit code 3 es un resultado, no un error
// de Go. El runner lo devuelve sin error.
func TestExitCodeThreeIsNotAnError(t *testing.T) {
	bin := advBin(t, "echo nope; exit 3", 0o755)
	res, err := New(bin, 5*time.Second, 1024).Run(context.Background(), "doctor")
	if err != nil {
		t.Fatalf("error = %v, want nil (exit 3 is not a Go error)", err)
	}
	if res.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "nope") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
}

// TestExitCode127IsReportedAsIs: el 127 de "comando no encontrado" también
// sale como resultado.
func TestExitCode127IsReportedAsIs(t *testing.T) {
	bin := advBin(t, "exit 127", 0o755)
	res, err := New(bin, 5*time.Second, 1024).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 127 {
		t.Fatalf("exit code = %d, want 127", res.ExitCode)
	}
}

// ---------------------------------------------------------------------------
// La salida
// ---------------------------------------------------------------------------

// TestOneMegabyteOfOutputIsCapped: 1 MB de salida con un tope de 1 KiB
// devuelve el tope y avisa que se perdió.
func TestOneMegabyteOfOutputIsCapped(t *testing.T) {
	bin := advBin(t, "yes x | head -c 1048576", 0o755)
	res, err := New(bin, 10*time.Second, 1024).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stdout) > 1024+64 {
		t.Fatalf("stdout = %d bytes, want the 1 KiB cap", len(res.Stdout))
	}
	if !strings.Contains(res.Stdout, "truncada") {
		t.Fatal("missing the truncation marker")
	}
}

// TestStderrIsCappedSeparately: cada stream tiene su propio tope: 1 KiB de
// stdout y 1 KiB de stderr pueden convivir.
func TestStderrIsCappedSeparately(t *testing.T) {
	bin := advBin(t, "yes o | head -c 5000; yes e | head -c 5000 >&2", 0o755)
	res, err := New(bin, 10*time.Second, 1024).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stdout) > 1024+64 {
		t.Fatalf("stdout = %d bytes, want the cap", len(res.Stdout))
	}
	if len(res.Stderr) > 1024+64 {
		t.Fatalf("stderr = %d bytes, want the cap", len(res.Stderr))
	}
	if !strings.Contains(res.Stdout, "truncada") || !strings.Contains(res.Stderr, "truncada") {
		t.Fatalf("stdout=%q stderr=%q, want the marker on both", res.Stdout, res.Stderr)
	}
}

// TestTheOutputIsTrimmed: la salida viene sin los espacios de los bordes.
func TestTheOutputIsTrimmed(t *testing.T) {
	bin := advBin(t, "printf '  hola  \\n'", 0o755)
	res, err := New(bin, 5*time.Second, 1024).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "hola" {
		t.Fatalf("stdout = %q, want %q", res.Stdout, "hola")
	}
}

// TestTheTruncationMarkerSurvivesTheTrim: el marcador de truncación no se
// pierde con el TrimSpace.
func TestTheTruncationMarkerSurvivesTheTrim(t *testing.T) {
	bin := advBin(t, "yes x | head -c 5000", 0o755)
	res, _ := New(bin, 5*time.Second, 100).Run(context.Background())
	if !strings.HasSuffix(res.Stdout, "(salida truncada)") {
		t.Fatalf("stdout = %q, want the marker at the end", res.Stdout)
	}
}

// ---------------------------------------------------------------------------
// El timeout y la cancelación
// ---------------------------------------------------------------------------

// TestTimeoutDoesNotBoundTheWallClockWhenTheChildSpawnsGrandchildren
// documenta que el timeout NO acota el tiempo de pared: el runner mata al
// shell pero el nieto que hereda el pipe sigue vivo, así que Run espera a que
// termine.
//
// BUG: `cmd.Run` espera a que las goroutines de copia del pipe terminen, y el
// nieto (el `sleep` que cuelga del shell) tiene el write-end del pipe
// abierto. El timeout se cumple (TimedOut=true) pero Run no vuelve hasta que
// el nieto muere: el llamador cree que tiene un timeout y en realidad tiene
// el timeout del nieto. Ver bugs.md, BUG-04. Cuando se arregle, invertir este
// test.
func TestTimeoutDoesNotBoundTheWallClockWhenTheChildSpawnsGrandchildren(t *testing.T) {
	bin := advBin(t, "sleep 2 & wait", 0o755)
	start := time.Now()
	res, err := New(bin, 100*time.Millisecond, 1024).Run(context.Background(), "index")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Fatal("timed out = false, want true")
	}
	// BUG: Run volvió mucho después del timeout, porque el nieto tenía el pipe.
	if elapsed < time.Second {
		t.Fatalf("Run returned in %v, want it to wait for the grandchild (BUG-04: el timeout no acota la pared)", elapsed)
	}
}

// TestTimeoutReportsMinusOneAndTimedOut documenta el código de salida del
// timeout: -1 y el flag TimedOut.
//
// BUG: el -1 no dice nada y TimedOut nadie lo lee: el mensaje que ve el
// cliente MCP es "argosctl salió con código -1". Ver bugs.md, BUG-01.
// Cuando se arregle, invertir este test.
func TestTimeoutReportsMinusOneAndTimedOut(t *testing.T) {
	bin := advBin(t, "sleep 1", 0o755)
	res, err := New(bin, 150*time.Millisecond, 1024).Run(context.Background(), "index")
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if res.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", res.ExitCode)
	}
	if !res.TimedOut {
		t.Fatal("timed out = false, want true")
	}
}

// TestCanceledContextLooksExactlyLikeATimeout documenta que cancelar el
// contexto y que venza el timeout son indistinguibles para el llamador.
//
// BUG: los dos casos devuelven exit_code -1 y err nil. Solo el flag TimedOut
// los separa, y nadie lo lee. Ver bugs.md, BUG-02. Cuando se arregle,
// invertir este test.
func TestCanceledContextLooksExactlyLikeATimeout(t *testing.T) {
	bin := advBin(t, "sleep 1", 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	res, err := New(bin, 10*time.Second, 1024).Run(ctx, "index")
	if err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	// BUG: la cancelación se ve igual que un timeout, salvo por el flag.
	if res.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", res.ExitCode)
	}
	if res.TimedOut {
		t.Fatal("timed out = true, want false (the ctx was canceled, not the deadline)")
	}
	if err == nil && res.ExitCode == -1 {
		// El runner no puede decir por qué murió el proceso.
		t.Log("el runner no distingue cancelación de timeout")
	}
}

// TestCancelBeforeTheProcessStartsReturnsAContextError: si el contexto ya
// está cancelado cuando arranca, exec falla antes de ejecutar y el error sí
// es el del contexto.
func TestCancelBeforeTheProcessStartsReturnsAContextError(t *testing.T) {
	bin := advBin(t, "sleep 1", 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := New(bin, 10*time.Second, 1024).Run(ctx, "index")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("error = %q, want the context error", err.Error())
	}
}

// TestNoTimeoutMeansNoDeadline: con Timeout 0 el runner no arma un deadline
// propio: el proceso puede dormir lo que quiera.
func TestNoTimeoutMeansNoDeadline(t *testing.T) {
	bin := advBin(t, "sleep 0.3; echo tardio", 0o755)
	res, err := New(bin, 0, 1024).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.TimedOut {
		t.Fatal("timed out = true, want false")
	}
	if !strings.Contains(res.Stdout, "tardio") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
}

// TestTheDurationIsMeasured: el Duration del resultado está.
func TestTheDurationIsMeasured(t *testing.T) {
	bin := advBin(t, "sleep 0.2", 0o755)
	res, err := New(bin, 5*time.Second, 1024).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Duration < 150*time.Millisecond {
		t.Fatalf("duration = %v, want at least 150ms", res.Duration)
	}
}

// ---------------------------------------------------------------------------
// El tope de salida
// ---------------------------------------------------------------------------

// TestNewWithANonPositiveCapUsesTheDefault: un tope <= 0 usa 256 KiB.
func TestNewWithANonPositiveCapUsesTheDefault(t *testing.T) {
	if got := New("x", time.Second, 0).MaxOutput; got != 256<<10 {
		t.Fatalf("max output = %d, want %d", got, 256<<10)
	}
	if got := New("x", time.Second, -5).MaxOutput; got != 256<<10 {
		t.Fatalf("max output = %d, want %d", got, 256<<10)
	}
}

// TestNewWithANonPositiveTimeoutHasNoDeadline: un timeout <= 0 no arma
// deadline.
func TestNewWithANonPositiveTimeoutHasNoDeadline(t *testing.T) {
	if got := New("x", 0, 1024).Timeout; got != 0 {
		t.Fatalf("timeout = %v, want 0", got)
	}
}

// ---------------------------------------------------------------------------
// El buffer limitado, directo
// ---------------------------------------------------------------------------

// TestLimitedBufferCountsTheBytesItDropped documenta que el buffer NO cuenta
// los bytes que descartó.
//
// BUG: el buffer no dice cuántos bytes se perdieron: el marcador de truncación
// es texto fijo. Ver bugs.md, BUG-03. Cuando se arregle, invertir este test.
func TestLimitedBufferCountsTheBytesItDropped(t *testing.T) {
	b := &limitedBuffer{limit: 10}
	if _, err := b.Write([]byte("0123456789ABCDEF")); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "truncada") {
		t.Fatalf("out = %q, want the marker", out)
	}
	// BUG: el mensaje no dice cuántos bytes se perdieron (16).
	if strings.Contains(out, "16") {
		t.Fatalf("out = %q, want no byte count (BUG-03)", out)
	}
	if len(out) > 64 {
		t.Fatalf("out = %d bytes, want the cap plus the marker", len(out))
	}
}

// TestLimitedBufferIgnoresWritesAfterTruncation: una vez truncado, el buffer
// acepta más escrituras y las descarta.
func TestLimitedBufferIgnoresWritesAfterTruncation(t *testing.T) {
	b := &limitedBuffer{limit: 4}
	n, err := b.Write([]byte("abcd"))
	if err != nil || n != 4 {
		t.Fatalf("write = %d, %v", n, err)
	}
	n, err = b.Write([]byte("efgh"))
	if err != nil {
		t.Fatal(err)
	}
	// El writer tiene que reportar que escribió todo, aunque no lo hizo:
	// si no, exec corta la copia y el comando ve un SIGPIPE.
	if n != 4 {
		t.Fatalf("write = %d, want 4 (the writer must not report a short write)", n)
	}
	if b.buf.String() != "abcd" {
		t.Fatalf("buffer = %q, want abcd", b.buf.String())
	}
	if !b.truncated {
		t.Fatal("truncated = false, want true")
	}
}

// TestLimitedBufferWithAZeroLimitKeepsNothing: un tope de 0 no guarda nada,
// pero el marcador sigue.
func TestLimitedBufferWithAZeroLimitKeepsNothing(t *testing.T) {
	b := &limitedBuffer{limit: 0}
	if _, err := b.Write([]byte("hola")); err != nil {
		t.Fatal(err)
	}
	if b.buf.Len() != 0 {
		t.Fatalf("buffer = %q, want empty", b.buf.String())
	}
	if !strings.Contains(b.String(), "truncada") {
		t.Fatalf("out = %q, want the marker", b.String())
	}
}

// ---------------------------------------------------------------------------
// Concurrencia
// ---------------------------------------------------------------------------

// TestTheSameRunnerCanRunInParallel: un runner es un tipo concreto sin estado
// mutable entre llamadas, así que se puede usar desde varias goroutines.
func TestTheSameRunnerCanParallelRun(t *testing.T) {
	bin := advBin(t, "echo args: $@", 0o755)
	r := New(bin, 10*time.Second, 1024)
	done := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func(i int) {
			res, err := r.Run(context.Background(), "search", "q")
			if err != nil {
				done <- err
				return
			}
			if !strings.Contains(res.Stdout, "search q") {
				done <- errUnexpected(res.Stdout)
				return
			}
			done <- nil
		}(i)
	}
	for i := 0; i < 8; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// errUnexpected arma un error con un mensaje.
func errUnexpected(got string) error {
	return &unexpectedError{got}
}

type unexpectedError struct{ got string }

func (e *unexpectedError) Error() string { return "unexpected output: " + e.got }
