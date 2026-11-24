package resources

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// En un contenedor /proc/meminfo sigue mostrando el host. Si el cgroup es más
// chico, el guard tiene que usar el cgroup: si no, aprueba una carga que el
// kernel después mata por OOM.
func TestAvailableRAMMBPrefersTheCgroupLimit(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemTotal: 7623000 kB\nMemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "2147483648\n")     // 2 GiB
	cgCur := write(t, dir, "memory.current", "1073741824\n") // 1 GiB
	missing := filepath.Join(dir, "nope")

	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 1024 {
		t.Fatalf("availableRAMMB = %d MB, want 1024 (el cgroup manda)", got)
	}
}

func TestAvailableRAMMBFallsBackToTheHostWithoutACgroupLimit(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "max\n")
	missing := filepath.Join(dir, "nope")

	if got := availableRAMMB(meminfo, cgMax, missing, missing, missing); got != 3012 {
		t.Fatalf("availableRAMMB = %d MB, want 3012 (sin límite de cgroup)", got)
	}
}

func TestAvailableRAMMBUsesTheCgroupWhenItIsBigger(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemAvailable: 1048576 kB\n") // 1 GiB
	cgMax := write(t, dir, "memory.max", "8589934592\n")              // 8 GiB
	cgCur := write(t, dir, "memory.current", "0\n")
	missing := filepath.Join(dir, "nope")

	// El host sigue siendo el techo real: el cgroup más grande no inventa RAM.
	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 1024 {
		t.Fatalf("availableRAMMB = %d MB, want 1024", got)
	}
}

func TestAvailableRAMMBCgroupV1(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemAvailable: 3085000 kB\n")
	missing := filepath.Join(dir, "nope")
	v1Limit := write(t, dir, "limit_in_bytes", "1610612736\n") // 1.5 GiB
	v1Usage := write(t, dir, "usage_in_bytes", "536870912\n")  // 0.5 GiB

	if got := availableRAMMB(meminfo, missing, missing, v1Limit, v1Usage); got != 1024 {
		t.Fatalf("availableRAMMB = %d MB, want 1024 (cgroup v1)", got)
	}
}

func TestAvailableRAMMBUnknownWhenNothingIsReadable(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "nope")
	if got := availableRAMMB(missing, missing, missing, missing, missing); got != UnknownRAMMB {
		t.Fatalf("availableRAMMB = %d, want %d (desconocido, no bloquear)", got, UnknownRAMMB)
	}
}

// Un cgroup v1 con límite legible pero uso ilegible es el mismo caso que
// el v2 (BUG-13): el módulo no puede decir cuánto queda libre, así que
// descarta la rama del cgroup y devuelve la cifra del host. Nunca el
// límite entero como si estuviera libre.
func TestAvailableRAMMBCgroupV1UnreadableUsageFallsBackToTheHost(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemAvailable: 3085000 kB\n")
	missing := filepath.Join(dir, "nope")
	v1Limit := write(t, dir, "limit_in_bytes", "1610612736\n") // 1.5 GiB
	// usage_in_bytes no existe: el uso no se puede leer.

	if got := availableRAMMB(meminfo, missing, missing, v1Limit, missing); got != 3012 {
		t.Fatalf("availableRAMMB = %d MB, want 3012 (usage v1 ilegible: cae al host)", got)
	}
}

// Un cgroup cuyo uso supera el límite (el kernel cuenta el uso por debajo
// del límite, pero el redondeo a MB puede cruzarlo) da free negativo.
// El módulo lo recorta a 0, que significa "agotado de verdad" — y el
// consumidor bloquea con 0.
func TestAvailableRAMMBClampsNegativeFreeToZero(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "1048576\n")     // 1 MiB
	cgCur := write(t, dir, "memory.current", "2097152\n") // 2 MiB usados
	missing := filepath.Join(dir, "nope")

	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 0 {
		t.Fatalf("availableRAMMB = %d MB, want 0 (agotado de verdad)", got)
	}
}

// Un archivo de cgroup con basura donde va el número no es legible: el
// módulo lo trata como "no hay cgroup", no como "cgroup de 0 bytes".
func TestAvailableRAMMBIgnoresUnparsableCgroupFiles(t *testing.T) {
	dir := t.TempDir()
	meminfo := write(t, dir, "meminfo", "MemAvailable: 3085000 kB\n")
	cgMax := write(t, dir, "memory.max", "no soy un numero\n")
	cgCur := write(t, dir, "memory.current", "0\n")
	missing := filepath.Join(dir, "nope")

	if got := availableRAMMB(meminfo, cgMax, cgCur, missing, missing); got != 3012 {
		t.Fatalf("availableRAMMB = %d MB, want 3012 (cgroup ilegible: cae al host)", got)
	}
}
