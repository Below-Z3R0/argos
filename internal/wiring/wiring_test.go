package wiring

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/config"
	"github.com/Below-Z3R0/argos/internal/resources"
)

// isolateHome points the state root at a temp dir so the catalogue that
// `Open` loads is the embedded one and nothing of the developer's machine
// leaks into the test.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ARGOS_HOME", home)
	t.Setenv("ARGOS_CONFIG", filepath.Join(home, "config.yaml"))
	return home
}

// closedPort is a port with nothing listening on it.
const closedPort = "127.0.0.1:1"

// TestOpenStoreRejectsAMalformedURL pins the parse errors: a URL that is not
// host:port fails before any socket is opened, and the error is marked as
// ErrInvalidURL so the caller can tell it from an unreachable Qdrant.
func TestOpenStoreRejectsAMalformedURL(t *testing.T) {
	for _, url := range []string{"no-port", "127.0.0.1:not-a-port"} {
		st, err := OpenStore(config.Config{Qdrant: config.Qdrant{URL: url}})
		if err == nil {
			t.Fatalf("OpenStore(%q) no falló", url)
		}
		if st != nil {
			t.Fatalf("OpenStore(%q) devolvió un store junto al error", url)
		}
		if !errors.Is(err, ErrInvalidURL) {
			t.Fatalf("OpenStore(%q) = %v, el error no es ErrInvalidURL", url, err)
		}
		if !strings.Contains(err.Error(), "qdrant.url") {
			t.Fatalf("OpenStore(%q) = %v, el error no nombra qdrant.url", url, err)
		}
	}
}

// TestOpenStoreOnAClosedPortOpensLazily documents what the store really does:
// the gRPC client connects on the first call, not when it is opened. The
// failure shows up in Health, not in OpenStore.
func TestOpenStoreOnAClosedPortOpensLazily(t *testing.T) {
	st, err := OpenStore(config.Config{Qdrant: config.Qdrant{URL: closedPort}})
	if err != nil {
		t.Fatalf("OpenStore con el puerto cerrado: %v", err)
	}
	if st == nil {
		t.Fatal("OpenStore devolvió nil sin error")
	}
	if errors.Is(err, ErrInvalidURL) {
		t.Fatal("un puerto cerrado no es un URL inválido")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = st.Health(ctx)
	cancel()
	if err == nil {
		t.Fatal("Health contra un puerto cerrado dio nil")
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestOpenModelsPointsAtTheHomeModels pins the root of the model store: it is
// `<home>/models`, the same place the CLI installed the models.
func TestOpenModelsPointsAtTheHomeModels(t *testing.T) {
	home := t.TempDir()
	store := OpenModels(config.Config{Paths: config.Paths{Home: home}})
	if store == nil {
		t.Fatal("OpenModels devolvió nil")
	}
	want := filepath.Join(home, "models")
	if store.Root != want {
		t.Fatalf("OpenModels().Root = %q, want %q", store.Root, want)
	}
}

// TestOpenFailsOnAMalformedURL pins that a bad URL leaves nothing open: there
// is no store to close because it was never created.
func TestOpenFailsOnAMalformedURL(t *testing.T) {
	isolateHome(t)
	app, err := Open(config.Config{
		Paths:  config.Paths{Home: t.TempDir()},
		Qdrant: config.Qdrant{URL: "no-port"},
	})
	if err == nil {
		t.Fatal("Open con una URL inválida no falló")
	}
	if app != nil {
		t.Fatal("Open devolvió una app junto al error")
	}
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("Open = %v, el error no es ErrInvalidURL", err)
	}
}

// TestOpenBuildsAnAppThatCloses covers the happy path: the catalogue loads,
// the store opens and Close releases both without leaking.
func TestOpenBuildsAnAppThatCloses(t *testing.T) {
	home := isolateHome(t)
	app, err := Open(config.Config{
		Paths:  config.Paths{Home: home},
		Qdrant: config.Qdrant{URL: closedPort},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if app.Engine == nil {
		t.Fatal("Open devolvió una app sin motor")
	}
	if app.Store == nil {
		t.Fatal("Open devolvió una app sin store")
	}
	if err := app.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The store is closed: the connection no longer answers.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = app.Store.Health(ctx)
	cancel()
	if err == nil {
		t.Fatal("Health después de Close dio nil: el store quedó abierto")
	}
}

// TestCloseOnANilApp pins the nil guard: Close on a nil App is a no-op, so a
// caller can defer it before checking the error.
func TestCloseOnANilApp(t *testing.T) {
	var app *App
	if err := app.Close(); err != nil {
		t.Fatalf("Close sobre una app nil: %v", err)
	}
}

// TestTheMissingModelMessageNamesTheCommand pins the one message the refactor
// unified: the daemon used to say only "no está instalado", and now both
// entries say which command installs it.
func TestTheMissingModelMessageNamesTheCommand(t *testing.T) {
	const model = "embeddinggemma-300m"
	// The guard de RAM del motor se mide contra la RAM libre del host: sin
	// margen la prueba mediría la máquina y no el mensaje.
	if free := resources.AvailableRAMMB(); free >= 0 && free < 700 {
		t.Skipf("la máquina tiene %d MB libres: el guard de RAM cortaría antes", free)
	}
	home := isolateHome(t)
	app, err := Open(config.Config{
		Paths:    config.Paths{Home: home},
		Defaults: config.Defaults{Embedding: model},
		Qdrant:   config.Qdrant{URL: closedPort},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer app.Close()

	err = app.Engine.Load(context.Background(), "embed")
	if err == nil {
		t.Fatal("Load de un modelo no instalado dio nil")
	}
	want := model + " no está instalado (argosctl models install " + model + ")"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Load = %v, el error no dice %q", err, want)
	}
}
