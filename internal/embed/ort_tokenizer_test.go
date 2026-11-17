package embed

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/daulet/tokenizers"
	ort "github.com/yalue/onnxruntime_go"

	"github.com/Below-Z3R0/argos/internal/registry"
)

// This file holds the tests that need a tokenizer but not the ONNX model.
//
// The tokenizer is a BPE built in memory with a vocabulary the test controls.
// The model has no unk token and no byte fallback, so a text that is not in
// the vocabulary tokenizes to zero tokens instead of to some placeholder.
//
// That is the seam: the embedder refuses an input with no tokens, so the
// error tells the test which string reached the tokenizer. With the
// vocabulary holding exactly one candidate assembly, the test can tell
// whether the embedder used the instruction template or the plain prefix.

// bpeTokenizer builds a tokenizer whose vocabulary is exactly the given
// strings, one token each.
//
// The model has no pre-tokenizer, so the whole input is looked up as one
// string: a text that is not in the vocabulary tokenizes to zero tokens.
// That is what makes the assembled query observable.
func bpeTokenizer(t *testing.T, words ...string) *tokenizers.Tokenizer {
	t.Helper()
	return buildBPE(t, nil, words)
}

// bpeWordsTokenizer builds a tokenizer that splits the input on whitespace
// and looks up each word separately.
func bpeWordsTokenizer(t *testing.T, words ...string) *tokenizers.Tokenizer {
	t.Helper()
	return buildBPE(t, map[string]any{"type": "Whitespace"}, words)
}

func buildBPE(t *testing.T, preTokenizer any, words []string) *tokenizers.Tokenizer {
	t.Helper()
	entries := make([]string, 0, len(words))
	for i, w := range words {
		entries = append(entries, fmt.Sprintf("%q:%d", w, i+1))
	}
	pre := "null"
	if preTokenizer != nil {
		raw, err := json.Marshal(preTokenizer)
		if err != nil {
			t.Fatal(err)
		}
		pre = string(raw)
	}
	js := fmt.Sprintf(`{"version":"1.0","truncation":null,"padding":null,"added_tokens":[],`+
		`"normalizer":null,"pre_tokenizer":%s,"post_processor":null,"decoder":null,`+
		`"model":{"type":"BPE","vocab":{%s},"merges":[],"dropout":null,"unk_token":null,`+
		`"fuse_unk":false,"byte_fallback":false,"ignore_merges":true}}`,
		pre, strings.Join(entries, ","))
	tok, err := tokenizers.FromBytes([]byte(js))
	if err != nil {
		t.Fatalf("build the tokenizer: %v", err)
	}
	t.Cleanup(func() { _ = tok.Close() })
	return tok
}

// noTokens reports whether the error is the embedder refusing an input that
// tokenized to nothing.
func noTokens(err error) bool {
	return err != nil && strings.Contains(err.Error(), "empty input")
}

// tokenized reports whether the input reached the model, meaning the
// tokenizer produced at least one token.
func tokenized(err error) bool {
	return err != nil && !noTokens(err)
}

// The instruction template and the plain prefix, spelled the way the
// embedder spells them.
const (
	instructionAssembly = "Instruct: hello\nQuery: chunking"
	prefixAssembly      = "query: chunking"
	passageAssembly     = "passage: chunking"
)

// TestEmbedQueryUsesTheInstructionTemplate pins the query side: when the
// family carries an instruction, the text that reaches the tokenizer is the
// instruction template, and the plain prefix is not used at all.
//
// The vocabulary holds only the template, so if the embedder had built the
// prefix instead, the tokenizer would return nothing and the embedder would
// refuse the input.
func TestEmbedQueryUsesTheInstructionTemplate(t *testing.T) {
	if ort.IsInitialized() {
		t.Skip("the ONNX Runtime is up: the embedder would reach the session instead of failing")
	}
	o := &ORT{
		tok: bpeTokenizer(t, instructionAssembly),
		opts: ORTOptions{
			Pooling:       "last_token",
			MaxTokens:     512,
			Prefixes:      registry.Prefixes{Query: "query: ", Passage: "passage: "},
			QueryInstruct: "hello",
		},
	}
	_, err := o.EmbedQuery(context.Background(), "chunking")
	if !tokenized(err) {
		t.Fatalf("err = %v, want the instruction template to reach the tokenizer", err)
	}
}

// TestEmbedQueryInstructionOverridesTheQueryPrefix is the counterpart: with
// the same instruction, the plain prefix must not reach the tokenizer.
//
// The vocabulary holds only the prefix assembly. If the embedder had built
// the prefix, the tokenizer would return tokens; it must not.
func TestEmbedQueryInstructionOverridesTheQueryPrefix(t *testing.T) {
	if ort.IsInitialized() {
		t.Skip("the ONNX Runtime is up: the embedder would reach the session instead of failing")
	}
	o := &ORT{
		tok: bpeTokenizer(t, prefixAssembly),
		opts: ORTOptions{
			Pooling:       "last_token",
			MaxTokens:     512,
			Prefixes:      registry.Prefixes{Query: "query: ", Passage: "passage: "},
			QueryInstruct: "hello",
		},
	}
	_, err := o.EmbedQuery(context.Background(), "chunking")
	if !noTokens(err) {
		t.Fatalf("err = %v, want the prefix to be replaced by the instruction", err)
	}
}

// TestEmbedQueryUsesThePrefixWithoutInstruction pins the other side: with
// no instruction, the query is the plain prefix glued to the text.
func TestEmbedQueryUsesThePrefixWithoutInstruction(t *testing.T) {
	if ort.IsInitialized() {
		t.Skip("the ONNX Runtime is up: the embedder would reach the session instead of failing")
	}
	o := &ORT{
		tok: bpeTokenizer(t, prefixAssembly),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 512,
			Prefixes:  registry.Prefixes{Query: "query: ", Passage: "passage: "},
		},
	}
	_, err := o.EmbedQuery(context.Background(), "chunking")
	if !tokenized(err) {
		t.Fatalf("err = %v, want the prefix to reach the tokenizer", err)
	}
}

// TestEmbedQueryWithoutPrefixAndWithoutInstruction pins that with neither a
// prefix nor an instruction, the bare text is what reaches the tokenizer.
func TestEmbedQueryWithoutPrefixAndWithoutInstruction(t *testing.T) {
	if ort.IsInitialized() {
		t.Skip("the ONNX Runtime is up: the embedder would reach the session instead of failing")
	}
	o := &ORT{
		tok: bpeTokenizer(t, "chunking"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 512,
		},
	}
	_, err := o.EmbedQuery(context.Background(), "chunking")
	if !tokenized(err) {
		t.Fatalf("err = %v, want the bare text to reach the tokenizer", err)
	}
}

// TestEmbedPassagesUseThePassagePrefix pins the passage side: the passages
// are prefixed even though the queries carry an instruction.
func TestEmbedPassagesUseThePassagePrefix(t *testing.T) {
	if ort.IsInitialized() {
		t.Skip("the ONNX Runtime is up: the embedder would reach the session instead of failing")
	}
	o := &ORT{
		tok: bpeTokenizer(t, passageAssembly),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 512,
			Prefixes:  registry.Prefixes{Query: "query: ", Passage: "passage: "},
		},
	}
	_, err := o.EmbedPassages(context.Background(), []string{"chunking"})
	if !tokenized(err) {
		t.Fatalf("err = %v, want the passage prefix to reach the tokenizer", err)
	}
}

// TestEmbedPassagesRejectAnEmptyPassage pins that a passage that tokenizes
// to nothing is an error and not a zero vector.
func TestEmbedPassagesRejectAnEmptyPassage(t *testing.T) {
	o := &ORT{
		tok: bpeTokenizer(t, "something else"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 512,
			Prefixes:  registry.Prefixes{Query: "query: ", Passage: "passage: "},
		},
	}
	_, err := o.EmbedPassages(context.Background(), []string{"chunking"})
	if !noTokens(err) {
		t.Fatalf("err = %v, want an empty input error", err)
	}
}

// TestEmbedBatchRejectsAnEmptyPassage pins the same for the batched path,
// where the empty check happens per row.
func TestEmbedBatchRejectsAnEmptyPassage(t *testing.T) {
	o := &ORT{
		tok: bpeTokenizer(t, "something else"),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 512,
			BatchSize: 4,
			Prefixes:  registry.Prefixes{Query: "query: ", Passage: "passage: "},
		},
	}
	_, err := o.EmbedPassages(context.Background(), []string{"chunking"})
	if !noTokens(err) {
		t.Fatalf("err = %v, want an empty input error", err)
	}
}

// TestEmbedBatchPrefixesEveryRow pins that the batched path prefixes every
// row, not only the first one. A batch that drops the prefix on the second
// row would index the passages in two different spaces.
func TestEmbedBatchPrefixesEveryRow(t *testing.T) {
	if ort.IsInitialized() {
		t.Skip("the ONNX Runtime is up: the embedder would reach the session instead of failing")
	}
	o := &ORT{
		tok: bpeTokenizer(t, passageAssembly),
		opts: ORTOptions{
			Pooling:   "last_token",
			MaxTokens: 512,
			BatchSize: 4,
			Prefixes:  registry.Prefixes{Query: "query: ", Passage: "passage: "},
		},
	}
	_, err := o.EmbedPassages(context.Background(), []string{"chunking", "chunking"})
	if !tokenized(err) {
		t.Fatalf("err = %v, want the passage prefix to reach the tokenizer", err)
	}
}

// TestCountTokens pins the token count the indexer uses to split the
// documents: it is the number of tokens, not the number of words.
func TestCountTokens(t *testing.T) {
	o := &ORT{tok: bpeWordsTokenizer(t, "query", ":", "chunking"), opts: ORTOptions{MaxTokens: 512}}
	if got := o.CountTokens("query: chunking"); got != 3 {
		t.Errorf("CountTokens() = %d, want 3", got)
	}
	if got := o.CountTokens("query chunking"); got != 2 {
		t.Errorf("CountTokens() = %d, want 2", got)
	}
	if got := o.CountTokens(""); got != 0 {
		t.Errorf("CountTokens() = %d, want 0", got)
	}
}

// TestCountTokensIgnoresUnknownWords pins that the fixture drops the words
// it does not know. The assembly tests rely on it.
func TestCountTokensIgnoresUnknownWords(t *testing.T) {
	o := &ORT{tok: bpeWordsTokenizer(t, "query"), opts: ORTOptions{MaxTokens: 512}}
	if got := o.CountTokens("qqqq wwww"); got != 0 {
		t.Errorf("CountTokens() = %d, want 0", got)
	}
}
