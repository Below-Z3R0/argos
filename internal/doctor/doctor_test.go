package doctor

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
)

// tempConfig is an isolated environment: a home and a vault of their own, a
// Qdrant that nobody listens on and an ONNX runtime that does not exist, so
// the probe fails fast instead of loading a 500 MB library into the test.
func tempConfig(t *testing.T) config.Config {
	t.Helper()
	home := t.TempDir()
	vault := filepath.Join(home, "vault")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGOS_HOME", home)
	t.Setenv("ARGOS_CONFIG", filepath.Join(home, "config.yaml"))
	t.Setenv("ARGOS_ORT_LIB", filepath.Join(home, "no-such-libonnxruntime.so"))

	cfg := config.Default()
	cfg.Paths.Home = home
	cfg.Paths.Vault = vault
	cfg.Qdrant.URL = "127.0.0.1:1"
	cfg.Index.Collection = "test"
	cfg.Layout.URL = ""
	cfg.Layout.Mode = "never"
	return cfg
}

// find returns the check with the label, or nil.
func find(checks []Check, label string) *Check {
	for i, c := range checks {
		if c.Label == label {
			return &checks[i]
		}
	}
	return nil
}

func TestRunReportsEverySection(t *testing.T) {
	cfg := tempConfig(t)

	checks := Run(cfg)
	labels := make([]string, 0, len(checks))
	for _, c := range checks {
		labels = append(labels, c.Label)
	}

	want := []string{"config", "home", "vault", "embedding", "reranker", "qdrant", "runtime", "gpu", "docker"}
	i := 0
	for _, l := range labels {
		if i < len(want) && l == want[i] {
			i++
		}
	}
	if i != len(want) {
		t.Fatalf("el doctor no reporta las nueve secciones en orden: %v", labels)
	}
}

func TestRunReportsAnUnwritableHome(t *testing.T) {
	cfg := tempConfig(t)
	// A file where the config says the home is: it cannot be written to,
	// and the doctor has to say it instead of crashing.
	notADir := filepath.Join(cfg.Paths.Home, "archivo")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.Paths.Home = notADir

	home := find(Run(cfg), "home")
	if home == nil {
		t.Fatal("el doctor no reporta la sección home")
	}
	if home.Status != Fail {
		t.Fatalf("un home que no se puede escribir tiene que ser Fail: %+v", home)
	}
	if !strings.Contains(home.Text, "archivo") {
		t.Fatalf("el fallo del home no dice qué pasó: %q", home.Text)
	}
}

func TestRunIsSilentOnAMalformedQdrantURL(t *testing.T) {
	cfg := tempConfig(t)
	cfg.Qdrant.URL = "no-puerto"

	// A malformed URL was never reported: the parse lived apart and its
	// error was ignored. The doctor stays silent.
	if q := find(Run(cfg), "qdrant"); q != nil {
		t.Fatalf("una URL inválida no se reporta: %+v", q)
	}
}

func TestRunOnAClosedQdrantPortDoesNotPanic(t *testing.T) {
	cfg := tempConfig(t)

	q := find(Run(cfg), "qdrant")
	if q == nil {
		t.Fatal("el doctor no reporta la sección qdrant")
	}
	// The port is closed: the collection cannot be read. That is the state
	// before the first index, not a broken environment.
	if q.Status != Info {
		t.Fatalf("una colección que no se puede leer tiene que ser Info: %+v", q)
	}
	if !strings.Contains(q.Text, "todavía no existe") {
		t.Fatalf("el texto de qdrant no dice lo que pasa: %q", q.Text)
	}
}

func TestRunReportsAnInvalidConfig(t *testing.T) {
	cfg := tempConfig(t)
	cfg.Resources.Mode = "no-existe"

	c := find(Run(cfg), "config")
	if c == nil {
		t.Fatal("el doctor no reporta la sección config")
	}
	if c.Status != Fail {
		t.Fatalf("una config inválida tiene que ser Fail: %+v", c)
	}
	if !strings.Contains(c.Text, "resources.mode") {
		t.Fatalf("el fallo de la config no dice qué pasó: %q", c.Text)
	}
}

func TestRunReportsAVaultThatIsNotADirectory(t *testing.T) {
	cfg := tempConfig(t)
	notADir := filepath.Join(cfg.Paths.Home, "archivo")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.Paths.Vault = notADir

	c := find(Run(cfg), "vault")
	if c == nil {
		t.Fatal("el doctor no reporta la sección vault")
	}
	if c.Status != Fail {
		t.Fatalf("un vault que no es un directorio tiene que ser Fail: %+v", c)
	}
	if c.Text != "no es un directorio" {
		t.Fatalf("el texto del vault no dice qué pasó: %q", c.Text)
	}
}

func TestPresentationHelpers(t *testing.T) {
	if got := orNone(""); got != "none" {
		t.Fatalf("orNone de una cuantización vacía: %q", got)
	}
	if got := orNone("int8"); got != "int8" {
		t.Fatalf("orNone no tiene que cambiar una cuantización: %q", got)
	}
	if got := orNoneList(nil); len(got) != 1 || got[0] != "ninguno" {
		t.Fatalf("orNoneList de una lista vacía: %v", got)
	}
	if got := orNoneList([]string{"CPU"}); len(got) != 1 || got[0] != "CPU" {
		t.Fatalf("orNoneList no tiene que cambiar una lista: %v", got)
	}
	if !containsString([]string{"CPU", "CUDA"}, "CUDA") {
		t.Fatal("containsString tiene que encontrar el valor")
	}
	if containsString([]string{"CPU"}, "CUDA") {
		t.Fatal("containsString no tiene que encontrar un valor que no está")
	}
}

func TestRunPrintsNothing(t *testing.T) {
	cfg := tempConfig(t)

	out := captureStdout(t, func() {
		Run(cfg)
	})
	if out != "" {
		t.Fatalf("el paquete devuelve datos, no imprime: %q", out)
	}
}

// captureStdout runs f with stdout redirected and returns what it wrote.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	f()
	os.Stdout = saved
	w.Close()
	out := <-done
	r.Close()
	return out
}
