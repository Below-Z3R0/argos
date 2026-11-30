package registry

import (
	"os"
	"path/filepath"
	"testing"
)

// --- BUG-8: la ruta del catálogo del usuario sigue al Config ya cargado ----
//
// `UserCatalogPath()` leía el entorno en vivo (config.Home()), así que una
// config con `paths.home` propio y el catálogo del usuario quedaban en
// directorios distintos: los pines se leían de un lado y los modelos se
// guardaban del otro.

// writeConfig writes a config.yaml with the given paths.home.
func writeConfig(t *testing.T, path, home string) {
	t.Helper()
	body := "paths:\n  home: " + home + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// TestUserCatalogPathFollowsTheConfigHome es el test invertido del que
// decía que el home del catálogo seguía al home de la config: el entorno
// gana sobre el archivo, así que ARGOS_HOME manda.
func TestUserCatalogPathFollowsTheEnvironmentHome(t *testing.T) {
	envHome := t.TempDir()
	stateRoot := t.TempDir()
	t.Setenv("ARGOS_HOME", envHome)
	t.Setenv("ARGOS_CONFIG", filepath.Join(envHome, "config.yaml"))
	writeConfig(t, filepath.Join(envHome, "config.yaml"), stateRoot)

	got, err := UserCatalogPath()
	if err != nil {
		t.Fatalf("UserCatalogPath: %v", err)
	}
	want := filepath.Join(envHome, "models.yaml")
	if got != want {
		t.Fatalf("UserCatalogPath() = %q, want %q", got, want)
	}
}

// TestUserCatalogPathFollowsTheConfigHomeWhenTheEnvironmentIsSilent es el
// caso que queda: sin ARGOS_HOME, el home del archivo manda.
func TestUserCatalogPathFollowsTheConfigHomeWhenTheEnvironmentIsSilent(t *testing.T) {
	envHome := t.TempDir()
	stateRoot := t.TempDir()
	// El home del usuario también se aísla: el catálogo legacy vive ahí.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ARGOS_HOME", "")
	t.Setenv("ARGOS_CONFIG", filepath.Join(envHome, "config.yaml"))
	writeConfig(t, filepath.Join(envHome, "config.yaml"), stateRoot)

	got, err := UserCatalogPath()
	if err != nil {
		t.Fatalf("UserCatalogPath: %v", err)
	}
	want := filepath.Join(stateRoot, "models.yaml")
	if got != want {
		t.Fatalf("UserCatalogPath() = %q, want %q", got, want)
	}
}

func TestUserCatalogPathKeepsTheOldLocationWhenTheCatalogueIsThere(t *testing.T) {
	// Un catálogo escrito antes de que la config moviera el state root
	// sigue siendo válido: los pines son hashes de contenido, no rutas.
	envHome := t.TempDir()
	stateRoot := t.TempDir()
	t.Setenv("ARGOS_HOME", envHome)
	t.Setenv("ARGOS_CONFIG", filepath.Join(envHome, "config.yaml"))
	writeConfig(t, filepath.Join(envHome, "config.yaml"), stateRoot)

	old := filepath.Join(envHome, "models.yaml")
	if err := os.WriteFile(old, []byte("models: []\n"), 0o644); err != nil {
		t.Fatalf("write old catalogue: %v", err)
	}

	got, err := UserCatalogPath()
	if err != nil {
		t.Fatalf("UserCatalogPath: %v", err)
	}
	if got != old {
		t.Fatalf("UserCatalogPath() = %q, want the old location %q", got, old)
	}
}

func TestUserCatalogPathInIsPure(t *testing.T) {
	// La variante con el home ya resuelto no lee el entorno: dos llamadas
	// dan el mismo resultado aunque el entorno cambie en medio.
	first := t.TempDir()
	second := t.TempDir()

	t.Setenv("ARGOS_HOME", first)
	a, err := UserCatalogPathIn(first)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGOS_HOME", second)
	b, err := UserCatalogPathIn(first)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("UserCatalogPathIn is not pure: %q vs %q", a, b)
	}
	if want := filepath.Join(first, "models.yaml"); a != want {
		t.Fatalf("UserCatalogPathIn(%q) = %q, want %q", first, a, want)
	}
	if _, err := UserCatalogPathIn(""); err == nil {
		t.Fatal("expected an error for an empty home")
	}
}
