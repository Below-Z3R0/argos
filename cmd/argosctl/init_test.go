package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
)

// --- cmd init ---------------------------------------------------------------

func TestInitCreatesTheStateRootAndTheConfig(t *testing.T) {
	home := newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdInit(nil); err != nil {
			t.Fatalf("init: %v", err)
		}
	})
	for _, want := range []string{"config", "home", "vault"} {
		if !strings.Contains(out, want) {
			t.Fatalf("init no anuncia %q:\n%s", want, out)
		}
	}
	for _, sub := range []string{"data", "models", "qdrant", "docling"} {
		if _, err := os.Stat(filepath.Join(home, sub)); err != nil {
			t.Fatalf("init no creó %s: %v", sub, err)
		}
	}
	for _, sub := range []string{"embeddings", "rerankers"} {
		if _, err := os.Stat(filepath.Join(home, "models", sub)); err != nil {
			t.Fatalf("init no creó models/%s: %v", sub, err)
		}
	}
	if _, err := os.Stat(configPath(t, home)); err != nil {
		t.Fatalf("init no escribió la config: %v", err)
	}
}

func TestInitWritesTheEnvOfTheStack(t *testing.T) {
	home := newHome(t)

	out, _ := captureOutput(t, func() {
		if err := cmdInit(nil); err != nil {
			t.Fatalf("init: %v", err)
		}
	})
	if !strings.Contains(out, "env") {
		t.Fatalf("init no anuncia el .env:\n%s", out)
	}
	body, err := os.ReadFile(filepath.Join(home, "compose", ".env"))
	if err != nil {
		t.Fatalf("init no escribió el .env: %v", err)
	}
	if !strings.Contains(string(body), "ARGOS_HOME="+home) {
		t.Fatalf("el .env no lleva el home: %s", body)
	}
	if !strings.Contains(string(body), "VAULT_PATH=") {
		t.Fatalf("el .env no lleva el vault: %s", body)
	}
}

func TestInitWithoutComposeDoesNotWriteTheEnv(t *testing.T) {
	home := newHome(t)

	captureOutput(t, func() {
		if err := cmdInit([]string{"--no-compose"}); err != nil {
			t.Fatalf("init --no-compose: %v", err)
		}
	})
	if _, err := os.Stat(filepath.Join(home, "compose", ".env")); !os.IsNotExist(err) {
		t.Fatalf("init --no-compose escribió el .env: %v", err)
	}
}

func TestInitAcceptsAnotherHomeAndVault(t *testing.T) {
	newHome(t)
	other := t.TempDir()
	vault := filepath.Join(other, "corpus")
	if err := os.MkdirAll(vault, 0o755); err != nil {
		t.Fatal(err)
	}

	out, _ := captureOutput(t, func() {
		if err := cmdInit([]string{"--home", other, "--vault", vault}); err != nil {
			t.Fatalf("init --home --vault: %v", err)
		}
	})
	if !strings.Contains(out, other) {
		t.Fatalf("init no usó el home pedido:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(other, "data")); err != nil {
		t.Fatalf("init no creó el data del home pedido: %v", err)
	}
}

func TestInitRejectsARelativeVault(t *testing.T) {
	newHome(t)

	captureOutput(t, func() {
		err := cmdInit([]string{"--vault", "relativo/corpus"})
		if err == nil {
			t.Fatal("init con un vault relativo tuvo que fallar")
		}
		if !strings.Contains(err.Error(), "absolute") && !strings.Contains(err.Error(), "absoluta") {
			t.Fatalf("init con un vault relativo: vino %v", err)
		}
	})
}

// --- el borde del doctor ----------------------------------------------------

func TestDoctorCannotReportAnInvalidConfigBecauseLoadingRejectsItFirst(t *testing.T) {
	home := newHome(t)
	// Una config inválida no llega al doctor: loadConfig la rechaza y el
	// comando aborta antes de imprimir la sección "config". La rama
	// "config ✗" del doctor es inalcanzable por este camino.
	writeConfigFile(t, home, "index:\n  quantization: int4\n")

	out, _ := captureOutput(t, func() {
		err := cmdDoctor(nil)
		if err == nil {
			t.Fatal("doctor con una config inválida tuvo que fallar")
		}
	})
	if strings.Contains(out, "config   ") {
		t.Fatalf("el doctor llegó a reportar la config inválida:\n%s", out)
	}
}

func TestDoctorKeepsWorkingWhenTheUserCatalogIsBroken(t *testing.T) {
	home := newHome(t)
	// Un models.yaml ilegible no es fatal: el catálogo embebido manda y
	// el aviso nombra el archivo roto. El doctor tiene que seguir.
	writeConfigFile(t, home, "paths:\n  home: "+home+"\n  vault: "+filepath.Join(home, "vault")+"\n")
	if err := os.WriteFile(filepath.Join(home, "models.yaml"), []byte("no es un catálogo: ["), 0o644); err != nil {
		t.Fatal(err)
	}

	out, stderr := captureOutput(t, func() {
		_ = cmdDoctor(nil)
	})
	if !strings.Contains(stderr, "models.yaml") {
		t.Fatalf("el doctor no avisó del catálogo roto:\n%s", stderr)
	}
	if !strings.Contains(out, "embedding") || !strings.Contains(out, "reranker") {
		t.Fatalf("el doctor no siguió con el catálogo embebido:\n%s", out)
	}
}

func TestConfigSetOnAnUnreadableConfigFileFails(t *testing.T) {
	home := newHome(t)
	// Un config.yaml que no es YAML: la carga falla y no se escribe nada.
	writeConfigFile(t, home, "paths: [esto no es un mapa\n")

	captureOutput(t, func() {
		if err := cmdConfig([]string{"set", "index.collection", "x"}); err == nil {
			t.Fatal("config set con una config ilegible tuvo que fallar")
		}
	})
	// El archivo roto tiene que seguir roto: nadie lo reescribió.
	data, err := os.ReadFile(configPath(t, home))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "esto no es un mapa") {
		t.Fatalf("config set reescribió una config ilegible: %s", data)
	}
}

func TestConfigSaveKeepsTheFileValid(t *testing.T) {
	home := newHome(t)
	cfg := config.Default()
	cfg.Paths.Home = home
	cfg.Paths.Vault = filepath.Join(home, "vault")
	cfg.Paths.Compose = filepath.Join(home, "compose")
	if err := cfg.Save(configPath(t, home)); err != nil {
		t.Fatalf("guardar la config: %v", err)
	}
	loaded, err := config.Load(configPath(t, home))
	if err != nil {
		t.Fatalf("releer la config: %v", err)
	}
	if loaded.Paths.Home != home {
		t.Fatalf("la config guardada tiene home = %q", loaded.Paths.Home)
	}
}
