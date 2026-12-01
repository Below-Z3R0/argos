package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// roundTripFunc turns a function into an http.RoundTripper so the tests can
// fake the network without opening a socket.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// okBody serves a fixed payload as a 200 response.
func okBody(data string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(strings.NewReader(data)),
	}
}

func shaOf(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// storeFor returns a store on a temp dir with a fake transport.
func storeFor(t *testing.T, fn roundTripFunc) *Store {
	t.Helper()
	s := New(t.TempDir())
	s.Client = &http.Client{Transport: fn}
	return s
}

// installModel installs a one-file model whose content is payload.
func installModel(t *testing.T, s *Store, payload string) registry.Model {
	t.Helper()
	m := registry.Model{
		ID: "m", Name: "M", Task: registry.TaskEmbedding, Tier: "balanced",
		Files: []registry.File{{
			URL: "https://example.invalid/model.onnx", Dest: "model.onnx",
			SizeMB: 1, SHA256: shaOf(payload),
		}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody(payload), nil
	})}
	if err := s.Install(context.Background(), m, Options{}); err != nil {
		t.Fatalf("install: %v", err)
	}
	return m
}

// ---------------------------------------------------------------------------
// Layout: how a path is resolved from task + id
// ---------------------------------------------------------------------------

func TestDirResolvesTaskAndID(t *testing.T) {
	s := New(t.TempDir())

	dir, err := s.Dir(registry.TaskEmbedding, "qwen3-embed-0.6b")
	if err != nil {
		t.Fatalf("dir: %v", err)
	}
	want := filepath.Join(s.Root, "embeddings", "qwen3-embed-0.6b")
	if dir != want {
		t.Fatalf("dir = %q, want %q", dir, want)
	}

	dir, err = s.Dir(registry.TaskReranker, "bge-reranker-v2-m3-int8")
	if err != nil {
		t.Fatalf("dir: %v", err)
	}
	want = filepath.Join(s.Root, "rerankers", "bge-reranker-v2-m3-int8")
	if dir != want {
		t.Fatalf("dir = %q, want %q", dir, want)
	}
}

func TestDirRejectsUnknownTask(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.Dir("translators", "x"); err == nil {
		t.Fatal("expected an error for an unknown task")
	}
}

// ---------------------------------------------------------------------------
// Status: "is it installed?" is decided by installed.json alone
// ---------------------------------------------------------------------------

func writeInstalled(t *testing.T, s *Store, task, id string, rec Installed) {
	t.Helper()
	dir, err := s.Dir(task, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "installed.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStatusIsFalseWithoutRecord(t *testing.T) {
	s := New(t.TempDir())
	if _, ok := s.Status(registry.TaskEmbedding, "m"); ok {
		t.Fatal("a model without installed.json must not look installed")
	}
}

func TestStatusRejectsRecordOfAnotherModel(t *testing.T) {
	s := New(t.TempDir())
	writeInstalled(t, s, registry.TaskEmbedding, "m", Installed{ID: "other", Task: registry.TaskEmbedding})
	if _, ok := s.Status(registry.TaskEmbedding, "m"); ok {
		t.Fatal("a record with another id must not look installed")
	}

	writeInstalled(t, s, registry.TaskEmbedding, "m2", Installed{ID: "m2", Task: registry.TaskReranker})
	if _, ok := s.Status(registry.TaskEmbedding, "m2"); ok {
		t.Fatal("a record with another task must not look installed")
	}
}

func TestStatusRejectsCorruptRecord(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "installed.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Status(registry.TaskEmbedding, "m"); ok {
		t.Fatal("a corrupt record must not look installed")
	}
}

func TestStatusIsFalseForUnknownTask(t *testing.T) {
	s := New(t.TempDir())
	if _, ok := s.Status("translators", "m"); ok {
		t.Fatal("unknown task must not look installed")
	}
}

func TestStatusTrueAfterInstall(t *testing.T) {
	s := New(t.TempDir())
	installModel(t, s, "weights")

	rec, ok := s.Status(registry.TaskEmbedding, "m")
	if !ok {
		t.Fatal("model should be installed")
	}
	if rec.ID != "m" || rec.Task != registry.TaskEmbedding {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if rec.Source == "" {
		t.Fatal("record should keep the source URL")
	}
	if rec.InstalledAt.IsZero() {
		t.Fatal("record should carry an install timestamp")
	}
}

// ---------------------------------------------------------------------------
// Install: guards
// ---------------------------------------------------------------------------

func TestInstallRejectsModelWithoutFiles(t *testing.T) {
	s := New(t.TempDir())
	err := s.Install(context.Background(), registry.Model{ID: "m", Task: registry.TaskEmbedding}, Options{})
	if err == nil || !strings.Contains(err.Error(), "has no files") {
		t.Fatalf("expected a no-files error, got %v", err)
	}
}

func TestInstallRejectsUnknownTask(t *testing.T) {
	s := New(t.TempDir())
	m := registry.Model{
		ID: "m", Task: "translators",
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected an error for an unknown task")
	}
}

func TestInstallFailsWhenDiskIsFull(t *testing.T) {
	s := New(t.TempDir())
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{
			URL: "https://example.invalid/m", Dest: "model.onnx",
			SizeBytes: 1 << 60, SHA256: shaOf("x"),
		}},
	}
	err := s.Install(context.Background(), m, Options{})
	if err == nil || !strings.Contains(err.Error(), "no hay espacio") {
		t.Fatalf("expected a no-space error, got %v", err)
	}
}

// TestInstallSkipsTheSpaceGuardWhenTheRootDoesNotExist pins down BUG-6: the
// space check runs before the model directory is created, so on a fresh root
// the statfs call fails and the whole guard is skipped.
func TestInstallSkipsTheSpaceGuardWhenTheRootDoesNotExist(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-created-yet")
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the root should not exist yet, got %v", err)
	}
	s := New(root)
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{
			URL: "https://example.invalid/m", Dest: "model.onnx",
			SizeBytes: 1 << 60, SHA256: shaOf("x"),
		}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody("x"), nil
	})}

	err := s.Install(context.Background(), m, Options{})
	if err != nil && strings.Contains(err.Error(), "no hay espacio") {
		t.Fatalf("the space guard should be skipped on a missing root, got %v", err)
	}
}

func TestInstallFailsWhenModelPathIsAFile(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected an error when the model path is a file")
	}
}

func TestInstallFailsWhenStagingCannotBeRemoved(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".tmp", "stale"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A read-only parent makes the staging removal fail.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected an error when the staging directory cannot be removed")
	}
}

func TestInstallFailsWhenStagingCannotBeCreated(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Read-only model directory: nothing can be created inside it.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected an error when the staging directory cannot be created")
	}
}

// ---------------------------------------------------------------------------
// Install: commit
// ---------------------------------------------------------------------------

func TestInstallFailsWhenArtifactTargetIsADirectory(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "model.onnx"), 0o755); err != nil {
		t.Fatal(err)
	}

	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody("x"), nil
	})}
	err = s.Install(context.Background(), m, Options{})
	if err == nil || !strings.Contains(err.Error(), "commit model.onnx") {
		t.Fatalf("expected a commit error, got %v", err)
	}
}

func TestInstallFailsWhenRecordTargetIsADirectory(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "installed.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody("x"), nil
	})}
	err = s.Install(context.Background(), m, Options{})
	if err == nil || !strings.Contains(err.Error(), "commit record") {
		t.Fatalf("expected a commit-record error, got %v", err)
	}
}

func TestInstallRemovesTheStateMarkerOnSuccess(t *testing.T) {
	s := New(t.TempDir())
	installModel(t, s, "weights")

	if _, ok := s.State(registry.TaskEmbedding, "m"); ok {
		t.Fatal("the download marker must be gone after a successful install")
	}
}

func TestInstallAddsUpSizeBytes(t *testing.T) {
	s := New(t.TempDir())
	payload := "weights"
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{
			URL: "https://example.invalid/m", Dest: "model.onnx",
			SizeBytes: int64(len(payload)), SHA256: shaOf(payload),
		}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody(payload), nil
	})}
	if err := s.Install(context.Background(), m, Options{}); err != nil {
		t.Fatalf("install: %v", err)
	}
	rec, ok := s.Status(registry.TaskEmbedding, "m")
	if !ok {
		t.Fatal("model should be installed")
	}
	if rec.SizeBytes != int64(len(payload)) {
		t.Fatalf("size = %d, want %d", rec.SizeBytes, len(payload))
	}
}

func TestInstallReportsProgress(t *testing.T) {
	s := New(t.TempDir())
	payload := "weights"
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{
			URL: "https://example.invalid/m", Dest: "model.onnx",
			SizeMB: 1, SHA256: shaOf(payload),
		}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody(payload), nil
	})}

	var lastDone, lastTotal int64
	calls := 0
	err := s.Install(context.Background(), m, Options{
		Progress: func(done, total int64) {
			calls++
			lastDone, lastTotal = done, total
		},
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if calls == 0 {
		t.Fatal("the progress callback was never called")
	}
	if lastDone != int64(len(payload)) {
		t.Fatalf("last done = %d, want %d", lastDone, len(payload))
	}
	if lastTotal != 1<<20 {
		t.Fatalf("last total = %d, want %d", lastTotal, 1<<20)
	}
}

// ---------------------------------------------------------------------------
// Install: the network
// ---------------------------------------------------------------------------

func TestInstallRejectsUnparsableURL(t *testing.T) {
	s := New(t.TempDir())
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "://not a url", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected an error for an unparsable URL")
	}
}

func TestInstallSurfacesTransportError(t *testing.T) {
	s := storeFor(t, func(*http.Request) (*http.Response, error) {
		return nil, errors.New("boom")
	})
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	err := s.Install(context.Background(), m, Options{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected the transport error, got %v", err)
	}
}

func TestInstallRejectsNonOKStatus(t *testing.T) {
	s := storeFor(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Status:     "404 Not Found",
			Body:       io.NopCloser(strings.NewReader("missing")),
		}, nil
	})
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "model.onnx", SHA256: shaOf("x")}},
	}
	err := s.Install(context.Background(), m, Options{})
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("expected a status error, got %v", err)
	}
}

func TestInstallFailsWhenDestinationDirectoryIsMissing(t *testing.T) {
	s := storeFor(t, func(*http.Request) (*http.Response, error) {
		return okBody("x"), nil
	})
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: "sub/model.onnx", SHA256: shaOf("x")}},
	}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected an error when the destination subdirectory is missing")
	}
}

// truncBody hands out some bytes and then fails, like a download cut in half.
type truncBody struct {
	data []byte
	err  error
	sent bool
}

func (b *truncBody) Read(p []byte) (int, error) {
	if b.sent {
		return 0, b.err
	}
	b.sent = true
	return copy(p, b.data), nil
}

func (b *truncBody) Close() error { return nil }

func TestInstallCleansUpAfterTruncatedDownload(t *testing.T) {
	s := storeFor(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       &truncBody{data: []byte("half"), err: io.ErrUnexpectedEOF},
		}, nil
	})
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{
			URL: "https://example.invalid/m", Dest: "model.onnx",
			SizeMB: 1, SHA256: shaOf("half"),
		}},
	}
	err := s.Install(context.Background(), m, Options{})
	if err == nil {
		t.Fatal("expected the truncated download to fail")
	}

	if _, ok := s.Status(registry.TaskEmbedding, "m"); ok {
		t.Fatal("a cut download must not look installed")
	}
	dir, _ := s.Dir(registry.TaskEmbedding, "m")
	if _, err := os.Stat(filepath.Join(dir, "model.onnx")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cut download must not leave the artifact")
	}
	if _, err := os.Stat(filepath.Join(dir, ".tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cut download must not leave the staging directory")
	}

	st, ok := s.State(registry.TaskEmbedding, "m")
	if !ok {
		t.Fatal("a cut download must leave a marker")
	}
	if st.State != "failed" {
		t.Fatalf("state = %q, want failed", st.State)
	}
	if st.Error == "" {
		t.Fatal("the marker should carry the error")
	}
	if st.TotalBytes != 1<<20 {
		t.Fatalf("total = %d, want %d", st.TotalBytes, 1<<20)
	}
}

func TestInstallFailsWhenTheWriteFails(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("/dev/full is not available on this host")
	}
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	// A relative path that climbs out of the staging directory lands on
	// /dev/full, whose writes always fail with ENOSPC.
	rel, err := filepath.Rel(filepath.Join(dir, ".tmp"), "/dev/full")
	if err != nil {
		t.Fatal(err)
	}
	m := registry.Model{
		ID: "m", Task: registry.TaskEmbedding,
		Files: []registry.File{{URL: "https://example.invalid/m", Dest: rel, SHA256: shaOf("x")}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody("weights"), nil
	})}
	if err := s.Install(context.Background(), m, Options{}); err == nil {
		t.Fatal("expected the write to fail")
	}
}

// ---------------------------------------------------------------------------
// Download marker
// ---------------------------------------------------------------------------

func TestStateRoundTrip(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := DownloadState{
		ID: "m", State: "downloading", DoneBytes: 10, TotalBytes: 20,
		Started: time.Now().UTC().Truncate(time.Second),
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".state.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	got, ok := s.State(registry.TaskEmbedding, "m")
	if !ok {
		t.Fatal("the marker should be readable")
	}
	if got.ID != "m" || got.State != "downloading" || got.DoneBytes != 10 || got.TotalBytes != 20 {
		t.Fatalf("unexpected marker: %+v", got)
	}
}

func TestStateIsFalseWithoutMarker(t *testing.T) {
	s := New(t.TempDir())
	if _, ok := s.State(registry.TaskEmbedding, "m"); ok {
		t.Fatal("there is no marker yet")
	}
}

func TestStateIsFalseForCorruptMarker(t *testing.T) {
	s := New(t.TempDir())
	dir, err := s.Dir(registry.TaskEmbedding, "m")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".state.json"), []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.State(registry.TaskEmbedding, "m"); ok {
		t.Fatal("a corrupt marker must not be read")
	}
}

func TestStatePathIsEmptyForUnknownTask(t *testing.T) {
	s := New(t.TempDir())
	if p := s.statePath("translators", "m"); p != "" {
		t.Fatalf("state path = %q, want empty", p)
	}
	// saveState must not panic nor write anything for an unknown task.
	s.saveState("translators", "m", DownloadState{ID: "m", State: "downloading"})
}

// ---------------------------------------------------------------------------
// Verify
// ---------------------------------------------------------------------------

func TestVerifyRequiresAnInstalledModel(t *testing.T) {
	s := New(t.TempDir())
	err := s.Verify(registry.TaskEmbedding, "m", []registry.File{{Dest: "model.onnx", SHA256: shaOf("x")}})
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("expected ErrNotInstalled, got %v", err)
	}
}

func TestVerifyRejectsUnknownTask(t *testing.T) {
	s := New(t.TempDir())
	if err := s.Verify("translators", "m", nil); err == nil {
		t.Fatal("expected an error for an unknown task")
	}
}

func TestVerifyDetectsCorruptedArtifact(t *testing.T) {
	s := New(t.TempDir())
	m := installModel(t, s, "weights")
	dir, _ := s.Dir(m.Task, m.ID)
	if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := s.Verify(m.Task, m.ID, m.Files)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected a mismatch, got %v", err)
	}
}

func TestVerifyDetectsMissingArtifact(t *testing.T) {
	s := New(t.TempDir())
	m := installModel(t, s, "weights")
	dir, _ := s.Dir(m.Task, m.ID)
	if err := os.Remove(filepath.Join(dir, "model.onnx")); err != nil {
		t.Fatal(err)
	}

	err := s.Verify(m.Task, m.ID, m.Files)
	if err == nil {
		t.Fatal("expected an error for a missing artifact")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected a not-exist error, got %v", err)
	}
}

// TestVerifyReportsFilesWithoutPin pins BUG-4: a file without a pin in the
// catalogue cannot be verified. Verify used to skip it in silence and report
// the model as intact.
func TestVerifyReportsFilesWithoutPin(t *testing.T) {
	s := New(t.TempDir())
	m := installModel(t, s, "weights")
	dir, _ := s.Dir(m.Task, m.ID)
	if err := os.WriteFile(filepath.Join(dir, "tokenizer.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := append([]registry.File{}, m.Files...)
	files = append(files, registry.File{Dest: "tokenizer.json", SHA256: ""})

	err := s.Verify(m.Task, m.ID, files)
	if err == nil {
		t.Fatal("a file without a pin must not be skipped silently")
	}
	if !strings.Contains(err.Error(), "tokenizer.json") {
		t.Fatalf("error = %v, want it to name tokenizer.json", err)
	}
}

// ---------------------------------------------------------------------------
// Remove
// ---------------------------------------------------------------------------

func TestRemoveRejectsUnknownTask(t *testing.T) {
	s := New(t.TempDir())
	if err := s.Remove("translators", "m"); err == nil {
		t.Fatal("expected an error for an unknown task")
	}
}

// ---------------------------------------------------------------------------
// InstalledModels
// ---------------------------------------------------------------------------

func TestInstalledModelsListsOnlyWhatIsOnDisk(t *testing.T) {
	s := New(t.TempDir())
	installModel(t, s, "weights")

	catalog := &registry.Catalog{Models: []registry.Model{
		{ID: "m", Name: "M", Task: registry.TaskEmbedding, Tier: "balanced"},
		{ID: "missing", Name: "Missing", Task: registry.TaskEmbedding, Tier: "fast"},
		{ID: "rr", Name: "RR", Task: registry.TaskReranker, Tier: "balanced"},
	}}

	got := s.InstalledModels(registry.TaskEmbedding, catalog)
	if len(got) != 1 || got[0].ID != "m" {
		t.Fatalf("unexpected list: %+v", got)
	}

	got = s.InstalledModels(registry.TaskReranker, catalog)
	if len(got) != 0 {
		t.Fatalf("expected no rerankers, got %+v", got)
	}
}

// ---------------------------------------------------------------------------
// Helpers with error paths
// ---------------------------------------------------------------------------

func TestFreeSpaceFailsOnMissingPath(t *testing.T) {
	if _, err := freeSpace(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("expected an error for a missing path")
	}
}

func TestHashFileFailsOnMissingFile(t *testing.T) {
	if _, err := hashFile(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}

func TestHashFileReadsTheWholeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := hashFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != shaOf("weights") {
		t.Fatalf("hash = %s", got)
	}
}
