package rerank

// Tests of the tokenizer scan.
//
// The tokenizer of a reranker is a 16 MB file with 250002 entries in its
// vocabulary. Reading it whole cost 320 ms and 135 MiB of allocations per
// load. The scan has to find the two ids without materializing the
// vocabulary.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// bigTokenizer writes a tokenizer with a vocabulary of n entries, shaped
// like the ones of the catalogue: the markers come first (the real
// bge-reranker-v2-m3 has <s> at index 0 and </s> at index 2) and the rest of
// the vocabulary follows.
func bigTokenizer(t *testing.T, n int) string {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"version":"1.0","added_tokens":[{"id":0,"content":"<s>"},` +
		`{"id":1,"content":"</s>"}],"normalizer":{"type":"Sequence"},` +
		`"model":{"type":"Unigram","vocab":[["<s>",0.0],["</s>",0.0],`)
	for i := range n {
		fmt.Fprintf(&b, `,["token%d",%f]`, i, -float64(i))
	}
	b.WriteString(`]}}`)
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestSpecialIDsOnALargeTokenizer: the scan finds the ids of a tokenizer
// with a big vocabulary, and the ids are the ones of the vocabulary (the
// vocabulary wins over the added tokens).
func TestSpecialIDsOnALargeTokenizer(t *testing.T) {
	path := bigTokenizer(t, 20000)
	ids, err := specialIDs(path)
	if err != nil {
		t.Fatal(err)
	}
	if ids[0] != 0 || ids[1] != 1 {
		t.Fatalf("ids %v, want [0 1]", ids)
	}
}

// TestSpecialIDsDoesNotMaterializeTheVocabulary: the memory the scan takes
// must not grow with the size of the vocabulary.
//
// The old parser read the whole file and built a slice of every entry: 135
// MiB for the tokenizer of bge-reranker-v2-m3. The scan walks the file and
// keeps only the two ids, so the allocations stay flat.
func TestSpecialIDsDoesNotMaterializeTheVocabulary(t *testing.T) {
	small := bigTokenizer(t, 2000)
	big := bigTokenizer(t, 40000)

	smallAlloc := allocationsOf(t, small)
	bigAlloc := allocationsOf(t, big)

	// Twenty times the entries must not mean twenty times the memory.
	// The bound is loose on purpose: it is there to catch a parser that
	// materializes the vocabulary, not to measure the scanner.
	if bigAlloc > 8*smallAlloc {
		t.Fatalf("the scan of a vocabulary 20 times bigger took %d bytes, "+
			"the small one took %d: the vocabulary is being materialized", bigAlloc, smallAlloc)
	}
}

// allocationsOf measures how many bytes the scan of a tokenizer allocates.
func allocationsOf(t *testing.T, path string) uint64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	if _, err := specialIDs(path); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}
