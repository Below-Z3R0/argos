package models

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// ---------------------------------------------------------------------------
// BUG-4: Verify no verificaba nada en los modelos sin pin
// ---------------------------------------------------------------------------

// TestVerifyListsUnpinnedFiles pins BUG-4: a file the catalogue does not pin
// cannot be checked against anything, so Verify has to say so instead of
// passing as if the model were intact.
func TestVerifyListsUnpinnedFiles(t *testing.T) {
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
		t.Fatal("Verify must not pass when a file cannot be verified")
	}
	var unpinned *UnpinnedFilesError
	if !errors.As(err, &unpinned) {
		t.Fatalf("error = %v, want *UnpinnedFilesError", err)
	}
	if len(unpinned.Dests) != 1 || unpinned.Dests[0] != "tokenizer.json" {
		t.Fatalf("unpinned = %v, want [tokenizer.json]", unpinned.Dests)
	}
}

// TestVerifyFailsWhenNoFileIsPinned pins the other half of BUG-4: a model
// with no pin at all (bge-m3 and embeddinggemma-300m in the real catalogue)
// cannot be verified, and the store must not claim that it is.
func TestVerifyFailsWhenNoFileIsPinned(t *testing.T) {
	s := New(t.TempDir())
	m := unpinnedModel(t, s, "weights")

	err := s.Verify(m.Task, m.ID, m.Files)
	if !errors.Is(err, ErrUnpinned) {
		t.Fatalf("error = %v, want ErrUnpinned", err)
	}
}

// TestVerifyDetectsAMissingUnpinnedFile pins that an unpinned file is at
// least checked for existence: the store can say "it is there" even when it
// cannot say "it is the right one".
func TestVerifyDetectsAMissingUnpinnedFile(t *testing.T) {
	s := New(t.TempDir())
	m := unpinnedModel(t, s, "weights")
	dir, _ := s.Dir(m.Task, m.ID)
	if err := os.Remove(filepath.Join(dir, "model.onnx")); err != nil {
		t.Fatal(err)
	}

	err := s.Verify(m.Task, m.ID, m.Files)
	if err == nil {
		t.Fatal("expected an error for a missing artifact")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want a not-exist error", err)
	}
}

// TestVerifyRejectsAnEmptyFileList pins that "verify nothing" is not a
// successful verification.
func TestVerifyRejectsAnEmptyFileList(t *testing.T) {
	s := New(t.TempDir())
	m := installModel(t, s, "weights")

	err := s.Verify(m.Task, m.ID, nil)
	if !errors.Is(err, ErrUnpinned) {
		t.Fatalf("error = %v, want ErrUnpinned", err)
	}
}

// TestVerifyNamesTheUnpinnedFiles pins the message: the user has to know
// WHICH files were not verified, not just that something was not.
func TestVerifyNamesTheUnpinnedFiles(t *testing.T) {
	s := New(t.TempDir())
	m := unpinnedModel(t, s, "weights")

	err := s.Verify(m.Task, m.ID, m.Files)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "model.onnx") {
		t.Fatalf("error = %v, want it to name model.onnx", err)
	}
}

// unpinnedModel installs a one-file model with no pin in the catalogue.
func unpinnedModel(t *testing.T, s *Store, payload string) registry.Model {
	t.Helper()
	m := registry.Model{
		ID: "m", Name: "M", Task: registry.TaskEmbedding, Tier: "balanced",
		Files: []registry.File{{
			URL: "https://example.invalid/model.onnx", Dest: "model.onnx", SizeMB: 1,
		}},
	}
	s.Client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okBody(payload), nil
	})}
	if err := s.Install(context.Background(), m, Options{AllowUnpinned: true}); err != nil {
		t.Fatalf("install: %v", err)
	}
	return m
}
