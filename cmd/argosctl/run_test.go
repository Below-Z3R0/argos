package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// --- despacho ---------------------------------------------------------------

func TestRunWithoutArgumentsIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		if err := run(nil); !errors.Is(err, errUsage) {
			t.Fatalf("run sin argumentos: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunWithAnUnknownCommandIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		err := run([]string{"inventado"})
		if !errors.Is(err, errUsage) {
			t.Fatalf("run con un comando desconocido: se esperaba un error de uso, vino %v", err)
		}
		if !strings.Contains(err.Error(), "unknown command") {
			t.Fatalf("run con un comando desconocido: el error tiene que nombrarlo, vino %v", err)
		}
	})
}

func TestRunVersionPrintsTheVersion(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := run([]string{"version"}); err != nil {
			t.Fatalf("run version: %v", err)
		}
	})
	if strings.TrimSpace(out) == "" {
		t.Fatal("run version no imprimió nada")
	}
}

func TestRunVersionAliases(t *testing.T) {
	newHome(t)

	for _, arg := range []string{"version", "--version", "-v"} {
		captureOutput(t, func() {
			if err := run([]string{arg}); err != nil {
				t.Fatalf("run %s: %v", arg, err)
			}
		})
	}
}

func TestRunHelpPrintsTheUsageAndSucceeds(t *testing.T) {
	newHome(t)

	for _, arg := range []string{"help", "-h", "--help"} {
		captureOutput(t, func() {
			if err := run([]string{arg}); err != nil {
				t.Fatalf("run %s: %v", arg, err)
			}
		})
	}
}

func TestRunHelpListsEveryCommand(t *testing.T) {
	newHome(t)

	_, stderr := captureOutput(t, func() {
		_ = run([]string{"help"})
	})
	for _, want := range []string{"init", "paths", "models", "config", "index", "db", "search", "doctor"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("el uso no menciona %q:\n%s", want, stderr)
		}
	}
}

func TestRunDBWithoutArgumentsIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		err := run([]string{"db"})
		if !errors.Is(err, errUsage) {
			t.Fatalf("run db sin argumentos: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunDBWithAnUnknownSubcommandIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		err := run([]string{"db", "inventado"})
		if !errors.Is(err, errUsage) {
			t.Fatalf("run db inventado: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunDBListUsesTheBasesOfTheConfiguredHome(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	out, _ := captureOutput(t, func() {
		if err := run([]string{"db", "list"}); err != nil {
			t.Fatalf("run db list: %v", err)
		}
	})
	if !strings.Contains(out, "notas") {
		t.Fatalf("run db list no muestra la base del home configurado:\n%s", out)
	}
}

func TestRunDBInfoThroughTheDispatch(t *testing.T) {
	home := newHome(t)
	mgr := newManager(t, home)
	corpus := filepath.Join(home, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}
	newBase(t, mgr, "notas", corpus, "qwen3-embed-0.6b", 512)

	out, _ := captureOutput(t, func() {
		if err := run([]string{"db", "info", "notas"}); err != nil {
			t.Fatalf("run db info: %v", err)
		}
	})
	if !strings.Contains(out, "notas") {
		t.Fatalf("run db info no muestra la base:\n%s", out)
	}
}

func TestRunModelsWithoutArgumentsIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		if err := run([]string{"models"}); !errors.Is(err, errUsage) {
			t.Fatalf("run models sin argumentos: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunModelsWithAnUnknownSubcommandIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		if err := run([]string{"models", "inventado"}); !errors.Is(err, errUsage) {
			t.Fatalf("run models inventado: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunModelsShowThroughTheDispatch(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := run([]string{"models", "show", "qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("run models show: %v", err)
		}
	})
	if !strings.Contains(out, "Qwen3-Embedding 0.6B") {
		t.Fatalf("run models show no describe el modelo:\n%s", out)
	}
}

func TestRunModelsShowFailsOnAnUnknownID(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		err := run([]string{"models", "show", "no-existe"})
		if !errors.Is(err, registry.ErrNotFound) {
			t.Fatalf("run models show de un id desconocido: se esperaba ErrNotFound, vino %v", err)
		}
	})
}

func TestRunConfigWithoutArgumentsIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		if err := run([]string{"config"}); !errors.Is(err, errUsage) {
			t.Fatalf("run config sin argumentos: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunConfigPathThroughTheDispatch(t *testing.T) {
	home := newHome(t)

	out, _ := captureOutput(t, func() {
		if err := run([]string{"config", "path"}); err != nil {
			t.Fatalf("run config path: %v", err)
		}
	})
	if strings.TrimSpace(out) != configPath(t, home) {
		t.Fatalf("run config path = %q", strings.TrimSpace(out))
	}
}

func TestRunPathsThroughTheDispatch(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := run([]string{"paths"}); err != nil {
			t.Fatalf("run paths: %v", err)
		}
	})
	if !strings.Contains(out, "home") {
		t.Fatalf("run paths no muestra el home:\n%s", out)
	}
}

func TestRunCompletionPrintsTheScriptForEachShell(t *testing.T) {
	newHome(t)

	for _, shell := range []string{"bash", "zsh", "fish"} {
		out, _ := captureOutput(t, func() {
			if err := run([]string{"completion", shell}); err != nil {
				t.Fatalf("run completion %s: %v", shell, err)
			}
		})
		if !strings.Contains(out, "argosctl") {
			t.Fatalf("run completion %s no imprime el script:\n%s", shell, out)
		}
	}
}

func TestRunCompletionWithAnUnknownShellIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		if err := run([]string{"completion", "powershell"}); !errors.Is(err, errUsage) {
			t.Fatalf("run completion powershell: se esperaba un error de uso, vino %v", err)
		}
	})
}

func TestRunCompletionWithoutArgumentsIsAUsageError(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		if err := run([]string{"completion"}); !errors.Is(err, errUsage) {
			t.Fatalf("run completion sin argumentos: se esperaba un error de uso, vino %v", err)
		}
	})
}

// --- exitCode ---------------------------------------------------------------

func TestExitCodeTellsTheUsageApartFromTheRest(t *testing.T) {
	if got := exitCode(errUsage); got != 1 {
		t.Fatalf("exitCode(errUsage) = %d, se esperaba 1", got)
	}
	if got := exitCode(registry.ErrNotFound); got != 2 {
		t.Fatalf("exitCode(ErrNotFound) = %d, se esperaba 2", got)
	}
	if got := exitCode(errors.New("otro")); got != 2 {
		t.Fatalf("exitCode(otro) = %d, se esperaba 2", got)
	}
}

func TestExitCodeSeesThroughAWrappedError(t *testing.T) {
	// Un error de uso envuelto en otro sigue siendo un error de uso: el
	// código de salida tiene que ser 1 y no 2.
	wrapped := fmt.Errorf("no se pudo leer la configuración: %w", errUsage)
	if got := exitCode(wrapped); got != 1 {
		t.Fatalf("exitCode(uso envuelto) = %d, se esperaba 1", got)
	}
}
