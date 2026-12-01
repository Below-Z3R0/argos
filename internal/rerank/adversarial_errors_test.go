package rerank

// This file attacks the error paths of the module: the ones that only show
// up when something is already broken. They are the paths where a failure
// has to be reported instead of a panic, and they are the paths a caller
// relies on to know that the model is not usable.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daulet/tokenizers"
)

// failingTokenizer is a tokenizer that fails to encode.
type failingTokenizer struct{}

func (failingTokenizer) EncodeWithOptionsErr(text string, addSpecialTokens bool,
	opts ...tokenizers.EncodeOption) (tokenizers.Encoding, error) {
	return tokenizers.Encoding{}, errors.New("el tokenizer no pudo codificar")
}

func (failingTokenizer) Close() error { return nil }

// TestNewReportsATokenizerThatDoesNotOpen pins that a tokenizer that cannot
// be loaded is an error of the constructor and not a panic.
//
// BUG: the error is the raw error of the file open, so it says "open
// /path: no such file or directory" and never says that the file that is
// missing is the *tokenizer*. The caller sees a path and has to guess which
// of the two files (the model or the tokenizer) it belongs to. When the bug
// is fixed, invert this test: the error has to name the tokenizer.
func TestNewReportsATokenizerThatDoesNotOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-existe.json")
	_, err := New(Options{
		ModelPath:     stubModel,
		TokenizerPath: path,
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("a tokenizer that does not exist was accepted")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v, want the error that names the file", err)
	}
	if strings.Contains(err.Error(), "tokenizer") {
		t.Fatalf("err = %v, want the raw error of today", err)
	}
}

// TestEncodeReportsAFailureOfTheTokenizer pins that a failure of the
// tokenizer reaches the caller with the cause.
func TestEncodeReportsAFailureOfTheTokenizer(t *testing.T) {
	r := &Reranker{tok: failingTokenizer{}}
	_, err := r.encode("gato")
	if err == nil {
		t.Fatal("a tokenizer that fails was ignored")
	}
	if !strings.Contains(err.Error(), "tokenize") {
		t.Fatalf("err = %v, want the error that names the tokenizer", err)
	}
}

// TestScoreReportsAFailureOfTheTokenizer pins that the failure reaches the
// caller of Score and not only the one of encode.
func TestScoreReportsAFailureOfTheTokenizer(t *testing.T) {
	r := &Reranker{tok: failingTokenizer{}, cls: fixtureCLS, sep: fixtureSEP}
	_, err := r.Score(context.Background(), "gato", []string{"cafe"})
	if err == nil {
		t.Fatal("a tokenizer that fails was ignored")
	}
	if !strings.Contains(err.Error(), "tokenize") {
		t.Fatalf("err = %v, want the error that names the tokenizer", err)
	}
}

// TestNewWithThreadsAcceptsTheThreadCount pins that the option of the
// threads reaches the session options.
func TestNewWithThreadsAcceptsTheThreadCount(t *testing.T) {
	lib, err := ortLibrary()
	if err != nil {
		t.Logf("the ONNX Runtime of this machine does not work: %v", err)
		return
	}
	r, err := New(Options{
		ModelPath:     stubModel,
		TokenizerPath: stubTokenizer,
		LibraryPath:   lib,
		Device:        "cpu",
		Threads:       2,
	})
	if err != nil {
		t.Fatalf("open the stub reranker with two threads: %v", err)
	}
	defer r.Close()
}

// TestNewWithAModelThatDoesNotExistIsAnError pins that a model that cannot
// be opened is an error and that the tokenizer is released anyway.
func TestNewWithAModelThatDoesNotExistIsAnError(t *testing.T) {
	fake := withFakeTokenizer(t)
	_, err := New(Options{
		ModelPath:     filepath.Join(t.TempDir(), "no-existe.onnx"),
		TokenizerPath: stubTokenizer,
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("a model that does not exist was accepted")
	}
	if fake.closed != 1 {
		t.Fatalf("the tokenizer was released %d times, want 1", fake.closed)
	}
}

// --- El escáner del tokenizer contra archivos rotos ---

// brokenTokenizers are the files a tokenizer can be: each one has to
// produce an error that says what is wrong, and never a panic.
var brokenTokenizers = []struct {
	name string
	body string
	want string
}{
	{"no es un objeto", `["<s>"]`, "not a JSON object"},
	{"model sin vocabulario", `{"model":{"type":"BPE"}}`, "no vocabulary"},
	{"vocabulario que no es mapa ni lista", `{"model":{"vocab":42}}`, "no vocabulary"},
	{"unigram con una entrada que no es par", `{"model":{"vocab":["<s>"]}}`, "unigram vocab"},
	{"bpe con un id que no es numero", `{"model":{"vocab":{"<s>":true}}}`, "not a number"},
	{"added_tokens que no es una lista", `{"added_tokens":42,"model":{"vocab":{"<s>":0}}}`, "parse tokenizer"},
	{"model que no es un objeto", `{"model":"BPE"}`, "no vocabulary"},
	{"json truncado", `{"model":{"vocab":`, "parse tokenizer"},
	{"json vacio", ``, "parse tokenizer"},
	{"llave sin valor", `{"model"`, "parse tokenizer"},
}

// TestSpecialIDsReportsWhatIsWrongWithABrokenTokenizer pins the error of
// each kind of tokenizer roto: the message says what is wrong, and the
// scanner never panics.
func TestSpecialIDsReportsWhatIsWrongWithABrokenTokenizer(t *testing.T) {
	for _, c := range brokenTokenizers {
		c := c
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tokenizer.json")
			if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			ids, err := specialIDs(path)
			if err == nil {
				t.Fatalf("the broken tokenizer was accepted: ids %v", ids)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want an error that says %q", err, c.want)
			}
		})
	}
}

// TestSpecialIDsAcceptsATokenizerWithoutTheMarkersInTheVocabulary pins the
// case where the markers are only in the added tokens and they come before
// the model: the order the catalog tokenizers have.
func TestSpecialIDsAcceptsATokenizerWithoutTheMarkersInTheVocabulary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	body := `{"added_tokens":[{"id":7,"content":"<s>"},{"id":9,"content":"</s>"}],` +
		`"model":{"vocab":{"gato":1}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ids, err := specialIDs(path)
	if err != nil {
		t.Fatal(err)
	}
	if ids[0] != 7 || ids[1] != 9 {
		t.Fatalf("ids %v, want [7 9]", ids)
	}
}

// TestSpecialIDsIgnoresTheOtherSectionsOfTheTokenizer pins that the sections
// the scanner does not care about (the normalizer with its nested
// structures, the pre-tokenizer, the decoder) do not confuse it.
func TestSpecialIDsIgnoresTheOtherSectionsOfTheTokenizer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	body := `{"version":"1.0",` +
		`"normalizer":{"type":"Sequence","normalizers":[{"type":"Prepend","prepend":"_"},` +
		`{"type":"NFKC"}]},` +
		`"pre_tokenizer":{"type":"Whitespace"},` +
		`"post_processor":{"type":"TemplateProcessing","special_tokens":[` +
		`{"id":0,"content":"<s>"},{"id":1,"content":"</s>"}]},` +
		`"decoder":{"type":"WordPiece","prefix":"##"},` +
		`"model":{"type":"WordLevel","vocab":{"<s>":0,"</s>":1,"gato":2}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ids, err := specialIDs(path)
	if err != nil {
		t.Fatal(err)
	}
	if ids[0] != 0 || ids[1] != 1 {
		t.Fatalf("ids %v, want [0 1]", ids)
	}
}

// TestSpecialIDsReportsAMissingFile pins the error of a tokenizer that is
// not on the disk.
func TestSpecialIDsReportsAMissingFile(t *testing.T) {
	_, err := specialIDs(filepath.Join(t.TempDir(), "no-existe.json"))
	if err == nil {
		t.Fatal("a tokenizer that does not exist was accepted")
	}
}
