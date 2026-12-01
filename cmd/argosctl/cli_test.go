package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/config"
	dbpkg "github.com/Below-Z3R0/argos/internal/db"
)

// closedQdrant is a port nobody listens on: every command that needs the
// vector store gets a connection error instead of a silent success.
const closedQdrant = "127.0.0.1:1"

// newHome isolates the whole state of Argos in a temporary directory.
//
// Every path the CLI can touch comes from the environment (ARGOS_HOME and
// friends), so pointing them at a temp dir is enough to keep the tests from
// reading or writing ~/Services/argos. Qdrant, the daemon and the layout
// sidecar all get closed ports: the tests assert the error, never a hang.
func newHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	vault := filepath.Join(home, "vault")
	compose := filepath.Join(home, "compose")
	for _, dir := range []string{vault, compose} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	t.Setenv("ARGOS_HOME", home)
	t.Setenv("ARGOS_VAULT", vault)
	t.Setenv("ARGOS_COMPOSE_DIR", compose)
	// A stray ARGOS_CONFIG in the operator's shell would make the CLI read a
	// config that has nothing to do with this test: the suite has to be immune
	// to the ambient environment.
	t.Setenv("ARGOS_CONFIG", "")
	t.Setenv("ARGOS_QDRANT_URL", closedQdrant)
	t.Setenv("ARGOS_SERVICE_URL", "http://127.0.0.1:1")
	t.Setenv("ARGOS_LAYOUT_URL", "http://127.0.0.1:1")
	// The ONNX runtime is not the subject of these tests: pointing it at a
	// library that does not exist makes the probe fail fast instead of
	// loading a 500 MB runtime into the test process.
	t.Setenv("ARGOS_ORT_LIB", filepath.Join(home, "no-such-libonnxruntime.so"))
	return home
}

// testConfig is the configuration of the isolated home, with the vector store
// deliberately unreachable.
func testConfig(t *testing.T, home string) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.Paths.Home = home
	cfg.Qdrant.URL = closedQdrant
	cfg.Service.URL = "http://127.0.0.1:1"
	return cfg
}

// newManager points a base manager at a directory inside the temp home.
func newManager(t *testing.T, home string) *dbpkg.Manager {
	t.Helper()
	return dbpkg.New(filepath.Join(home, "dbs"))
}

// installModel fabricates the on-disk record of an installed model.
//
// The CLI asks the model store whether a model is installed before using it.
// The record is a small JSON file, so writing it is enough to exercise every
// path that depends on an installed model without downloading 600 MB.
func installModel(t *testing.T, home, task, id string) {
	t.Helper()
	sub := "embeddings"
	if task == "reranker" {
		sub = "rerankers"
	}
	dir := filepath.Join(home, "models", sub, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	body := `{"id":"` + id + `","task":"` + task + `","sha256":"deadbeef","size_bytes":1234,` +
		`"installed_at":"2026-01-01T00:00:00Z","source":"test"}`
	if err := os.WriteFile(filepath.Join(dir, "installed.json"), []byte(body), 0o644); err != nil {
		t.Fatalf("write installed.json: %v", err)
	}
}

// captureOutput runs fn with stdout and stderr redirected to pipes and
// returns what each of them received.
//
// The restoration of the streams is deferred: a command that panics must
// not leave the test binary writing into a pipe nobody reads.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()

	var outBuf, errBuf bytes.Buffer
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(&outBuf, outR); done <- struct{}{} }()
	go func() { _, _ = io.Copy(&errBuf, errR); done <- struct{}{} }()

	func() {
		defer func() {
			_ = outW.Close()
			_ = errW.Close()
		}()
		fn()
	}()

	<-done
	<-done
	_ = outR.Close()
	_ = errR.Close()
	return outBuf.String(), errBuf.String()
}
