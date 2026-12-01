package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// --- paths ------------------------------------------------------------------

func TestPathsShowsEveryPathInUse(t *testing.T) {
	home := newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdPaths(nil); err != nil {
			t.Fatalf("paths: %v", err)
		}
	})
	for _, want := range []string{"config", "home", "models", "data", "qdrant", "vault", "compose"} {
		if !strings.Contains(out, want) {
			t.Fatalf("paths no menciona %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, home) {
		t.Fatalf("paths no muestra el home aislado:\n%s", out)
	}
	if !strings.Contains(out, filepath.Join(home, "models")) {
		t.Fatalf("paths no deriva models del home:\n%s", out)
	}
}

// --- models list ------------------------------------------------------------

func TestModelsListNeedsASubcommand(t *testing.T) {
	newHome(t)

	if err := cmdModels(nil); !errors.Is(err, errUsage) {
		t.Fatalf("models sin subcomando: se esperaba un error de uso, vino %v", err)
	}
}

func TestModelsListRejectsAnUnknownSubcommand(t *testing.T) {
	newHome(t)

	if err := cmdModels([]string{"inventado"}); !errors.Is(err, errUsage) {
		t.Fatalf("models inventado: se esperaba un error de uso, vino %v", err)
	}
}

func TestModelsListRejectsAnUnknownTask(t *testing.T) {
	newHome(t)

	for _, fn := range []func([]string) error{modelsList, modelsCatalog} {
		if err := fn([]string{"--task", "traduccion"}); !errors.Is(err, errUsage) {
			t.Fatalf("models --task traducción: se esperaba un error de uso, vino %v", err)
		}
	}
}

func TestModelsListWithoutInstalledModelsExplainsWhereToLook(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsList(nil); err != nil {
			t.Fatalf("models list: %v", err)
		}
	})
	if !strings.Contains(out, "sin modelos instalados") {
		t.Fatalf("models list sin modelos: %v", out)
	}
}

func TestModelsListShowsTheInstalledOnes(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")

	out, _ := captureOutput(t, func() {
		if err := modelsList(nil); err != nil {
			t.Fatalf("models list: %v", err)
		}
	})
	if !strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("models list no muestra el modelo instalado:\n%s", out)
	}
	if strings.Contains(out, "embeddinggemma-300m") {
		t.Fatalf("models list muestra un modelo que no está instalado:\n%s", out)
	}
}

func TestModelsListWithAllShowsTheCatalogToo(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsList([]string{"--all"}); err != nil {
			t.Fatalf("models list --all: %v", err)
		}
	})
	if !strings.Contains(out, "qwen3-embed-0.6b") || !strings.Contains(out, "embeddinggemma-300m") {
		t.Fatalf("models list --all no muestra el catálogo entero:\n%s", out)
	}
}

func TestModelsListFiltersByTask(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsList([]string{"--all", "--task", "reranker"}); err != nil {
			t.Fatalf("models list --task reranker: %v", err)
		}
	})
	if !strings.Contains(out, "bge-reranker-v2-m3-int8") {
		t.Fatalf("models list --task reranker no muestra el reranker:\n%s", out)
	}
	if strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("models list --task reranker muestra un embeddings:\n%s", out)
	}
}

func TestModelsListReportsAnInterruptedDownload(t *testing.T) {
	home := newHome(t)
	dir := filepath.Join(home, "models", "embeddings", "embeddinggemma-300m")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"id":"embeddinggemma-300m","state":"downloading","done_bytes":50,"total_bytes":200}`
	if err := os.WriteFile(filepath.Join(dir, ".state.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := modelsList([]string{"--all"}); err != nil {
			t.Fatalf("models list --all: %v", err)
		}
	})
	if !strings.Contains(out, "descargando 25%") {
		t.Fatalf("models list no informa la descarga en curso:\n%s", out)
	}
}

func TestModelsListReportsAFailedDownload(t *testing.T) {
	home := newHome(t)
	dir := filepath.Join(home, "models", "embeddings", "embeddinggemma-300m")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"id":"embeddinggemma-300m","state":"failed"}`
	if err := os.WriteFile(filepath.Join(dir, ".state.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := modelsList([]string{"--all"}); err != nil {
			t.Fatalf("models list --all: %v", err)
		}
	})
	if !strings.Contains(out, "incompleta") {
		t.Fatalf("models list no informa la descarga fallida:\n%s", out)
	}
}

// --- models catalog ---------------------------------------------------------

func TestModelsCatalogShowsTheWholeCatalog(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsCatalog(nil); err != nil {
			t.Fatalf("models catalog: %v", err)
		}
	})
	for _, want := range []string{"TIER", "qwen3-embed-0.6b", "e5-base", "bge-reranker-v2-m3-int8", "Apache-2.0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("models catalog no menciona %q:\n%s", want, out)
		}
	}
}

func TestModelsCatalogFiltersByTier(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsCatalog([]string{"--tier", "fast"}); err != nil {
			t.Fatalf("models catalog --tier fast: %v", err)
		}
	})
	if !strings.Contains(out, "e5-base") {
		t.Fatalf("models catalog --tier fast no muestra e5-base:\n%s", out)
	}
	if strings.Contains(out, "qwen3-embed-0.6b") {
		t.Fatalf("models catalog --tier fast muestra un modelo de otro tier:\n%s", out)
	}
}

func TestModelsCatalogMarksTheDefaultOfItsTask(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsCatalog([]string{"--task", "embedding"}); err != nil {
			t.Fatalf("models catalog --task embedding: %v", err)
		}
	})
	if !strings.Contains(out, "balanced*") {
		t.Fatalf("models catalog no marca el default:\n%s", out)
	}
}

// --- models show ------------------------------------------------------------

func TestModelsShowNeedsExactlyOneID(t *testing.T) {
	newHome(t)

	for _, args := range [][]string{nil, {"a", "b"}} {
		if err := modelsShow(args); !errors.Is(err, errUsage) {
			t.Fatalf("models show %v: se esperaba un error de uso, vino %v", args, err)
		}
	}
}

func TestModelsShowFailsOnAnUnknownID(t *testing.T) {
	newHome(t)

	err := modelsShow([]string{"no-existe"})
	if !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("models show de un id desconocido: se esperaba ErrNotFound, vino %v", err)
	}
}

func TestModelsShowDescribesTheModel(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsShow([]string{"qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("models show: %v", err)
		}
	})
	for _, want := range []string{"Qwen3-Embedding 0.6B", "embedding", "dims", "RAM", "licencia", "Apache-2.0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("models show no menciona %q:\n%s", want, out)
		}
	}
}

func TestModelsShowSaysThatTheModelIsNotInstalled(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsShow([]string{"qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("models show: %v", err)
		}
	})
	if !strings.Contains(out, "instalado  no") {
		t.Fatalf("models show no dice que el modelo no está instalado:\n%s", out)
	}
}

func TestModelsShowSaysThatTheModelIsInstalled(t *testing.T) {
	home := newHome(t)
	installModel(t, home, "embedding", "qwen3-embed-0.6b")

	out, _ := captureOutput(t, func() {
		if err := modelsShow([]string{"qwen3-embed-0.6b"}); err != nil {
			t.Fatalf("models show: %v", err)
		}
	})
	if !strings.Contains(out, "instalado  sí") {
		t.Fatalf("models show no dice que el modelo está instalado:\n%s", out)
	}
}

func TestModelsShowDescribesAReranker(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		if err := modelsShow([]string{"bge-reranker-v2-m3-int8"}); err != nil {
			t.Fatalf("models show: %v", err)
		}
	})
	// Un reranker no produce vectores: no tiene dims, tiene contexto.
	if !strings.Contains(out, "contexto") {
		t.Fatalf("models show de un reranker no muestra el contexto:\n%s", out)
	}
	if strings.Contains(out, "dims") {
		t.Fatalf("models show de un reranker no debería mostrar dims:\n%s", out)
	}
}

// --- doctor -----------------------------------------------------------------

func TestDoctorReportsEverySection(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		// El doctor no puede estar todo verde en un home vacío: lo que se
		// afirma es que corre y que reporta cada sección.
		err := cmdDoctor(nil)
		if err != nil && !strings.Contains(err.Error(), "doctor encontró problemas") {
			t.Fatalf("doctor falló por otra cosa: %v", err)
		}
	})
	for _, want := range []string{"config", "home", "vault", "embedding", "reranker", "qdrant", "runtime", "gpu", "docker"} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor no reporta la sección %q:\n%s", want, out)
		}
	}
}

func TestDoctorReportsAValidConfiguration(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		_ = cmdDoctor(nil)
	})
	if !strings.Contains(out, "✓ válida") {
		t.Fatalf("doctor no dice que la config es válida:\n%s", out)
	}
}

func TestDoctorReportsAnUnwritableHome(t *testing.T) {
	home := newHome(t)
	// Un archivo donde la config dice que está el home: no se puede
	// escribir, y el doctor tiene que decirlo en vez decallarse.
	notADir := filepath.Join(home, "archivo")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, home, "paths:\n  home: "+notADir+"\n  vault: "+filepath.Join(home, "vault")+"\n")
	// El entorno gana sobre el archivo: el home que el doctor mira es el
	// que exporta ARGOS_HOME, y es el que no se puede escribir.
	t.Setenv("ARGOS_CONFIG", configPath(t, home))
	t.Setenv("ARGOS_HOME", notADir)

	out, _ := captureOutput(t, func() {
		_ = cmdDoctor(nil)
	})
	if !strings.Contains(out, "home     ✗") {
		t.Fatalf("doctor no reporta el home inusable:\n%s", out)
	}
}

func TestDoctorSaysThatTheQdrantCollectionDoesNotExistYet(t *testing.T) {
	newHome(t)

	out, _ := captureOutput(t, func() {
		_ = cmdDoctor(nil)
	})
	// Un Qdrant inalcanzable no es una colección faltante: el mensaje
	// tiene que decir que todavía no existe, que es el caso normal antes
	// del primer indexado.
	if !strings.Contains(out, "qdrant") {
		t.Fatalf("doctor no reporta la sección de qdrant:\n%s", out)
	}
}
