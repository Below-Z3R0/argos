package embed

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Below-Z3R0/argos/internal/rerank"
)

// ONNX Runtime is a process-wide singleton: the C library accepts one
// environment per process and refuses the next one with "The onnxruntime
// has already been initialized".
//
// Before the fix, internal/embed and internal/rerank kept two independent
// initialization states over that one singleton. Whichever module loaded
// first froze the other's error, so the load order decided whether the
// embedder worked at all: with the reranker first, embed.NewORT died with
// "onnxruntime: The onnxruntime has already been initialized" for the rest
// of the process. That is exactly what `argosd --preload rerank` triggers.
//
// The two orders are exercised in child processes because the runtime state
// belongs to the process and cannot be reset between them.

// ortOrderEnv tells the child process which order to load.
const ortOrderEnv = "ARGOS_TEST_ORT_ORDER"

// TestORTInitOrder checks that both load orders work.
//
// It runs the two orders in separate child processes (the runtime is a
// per-process singleton) and fails if either one reports an error.
//
// It needs the real models: ARGOS_TEST_MODEL_DIR for the embedder (the same
// gate as the other embed integration tests, ARGOS_MODEL_DIR accepted as a
// fallback) and ARGOS_RERANKER_DIR for the reranker.
func TestORTInitOrder(t *testing.T) {
	if order := os.Getenv(ortOrderEnv); order != "" {
		runORTInitOrder(t, order)
		return
	}

	embedDir := embedModelDir()
	rerankDir := os.Getenv("ARGOS_RERANKER_DIR")
	if embedDir == "" || rerankDir == "" {
		t.Skip("set ARGOS_TEST_MODEL_DIR and ARGOS_RERANKER_DIR to run the model tests")
	}

	for _, order := range []string{"rerank-first", "embed-first"} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestORTInitOrder$")
		cmd.Env = append(os.Environ(), ortOrderEnv+"="+order)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("load order %q failed: %v\n%s", order, err, out)
		}
	}
}

// runORTInitOrder loads the two models in the given order and fails if
// either one cannot be opened.
func runORTInitOrder(t *testing.T, order string) {
	t.Helper()

	embedDir := embedModelDir()
	rerankDir := os.Getenv("ARGOS_RERANKER_DIR")
	if embedDir == "" || rerankDir == "" {
		t.Skip("set ARGOS_TEST_MODEL_DIR and ARGOS_RERANKER_DIR to run the model tests")
	}
	lib := ortLibraryForTest()

	openReranker := func() {
		r, err := rerank.New(rerank.Options{
			ModelPath:     filepath.Join(rerankDir, "model.onnx"),
			TokenizerPath: filepath.Join(rerankDir, "tokenizer.json"),
			LibraryPath:   lib,
			Device:        "cpu",
		})
		if err != nil {
			t.Fatalf("rerank.New: %v", err)
		}
		defer r.Close()
	}
	openEmbedder := func() {
		e, err := NewORT(ORTOptions{
			ModelPath:     filepath.Join(embedDir, "model.onnx"),
			TokenizerPath: filepath.Join(embedDir, "tokenizer.json"),
			LibraryPath:   lib,
			Name:          "ort-init-order",
			MaxTokens:     512,
			Pooling:       "last_token",
			Device:        "cpu",
		})
		if err != nil {
			t.Fatalf("embed.NewORT: %v", err)
		}
		defer e.Close()
	}

	switch order {
	case "rerank-first":
		openReranker()
		openEmbedder()
	case "embed-first":
		openEmbedder()
		openReranker()
	default:
		t.Fatalf("unknown load order %q", order)
	}
}

// embedModelDir returns the directory of an installed embedding model, or ""
// when the environment does not point at one.
//
// ARGOS_TEST_MODEL_DIR is the canonical name for this gate. ARGOS_MODEL_DIR
// is accepted as a fallback, like the other embed integration tests do.
func embedModelDir() string {
	if dir := os.Getenv("ARGOS_TEST_MODEL_DIR"); dir != "" {
		return dir
	}
	return os.Getenv("ARGOS_MODEL_DIR")
}

// ortLibraryForTest resolves the ONNX Runtime to use: the explicit
// ARGOS_ORT_LIB first, then the copy Argos installs under its home.
func ortLibraryForTest() string {
	if lib := os.Getenv("ARGOS_ORT_LIB"); lib != "" {
		return lib
	}
	home := os.Getenv("ARGOS_HOME")
	if home == "" {
		if user, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(user, "Services", "argos")
		}
	}
	return DiscoverRuntime(home)
}
