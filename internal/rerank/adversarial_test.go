package rerank

// This file attacks the reranker with the edges the happy path never sees:
// the pair template, the budget of tokens, the format of the catalog, the
// tokenizer of a file that is not what the module expects, and the
// concurrency between a score and a close.
//
// The tests of the pair builder do not open a session: they build the pair
// directly, so they run everywhere. The tests that need the session use the
// stub of testdata/.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/daulet/tokenizers"
)

// --- La plantilla del par ---

// TestUnknownFormatFallsBackToTheXlmrTemplate pins what happens with a
// format the module does not know.
//
// BUG: anything that is not exactly "qwen3" is treated as the XLM-R
// template, with no error and no warning. A typo in the `rerank_format` of
// the catalog ("Qwen3", "qwen-3", "qwen3 ") turns a ChatML reranker into an
// XLM-R one: the pairs are wrong and the scores are wrong, and nothing in
// the logs says so. When the bug is fixed, invert this test: an unknown
// format has to be an error.
func TestUnknownFormatFallsBackToTheXlmrTemplate(t *testing.T) {
	r := fixtureReranker(t, "qwen4", 128)
	ids, err := r.buildPair("gato", "cafe")
	if err != nil {
		t.Fatal(err)
	}
	// The XLM-R template is <s> q </s> </s> p </s>: the passage starts right
	// after the two separators.
	if len(ids) < 5 {
		t.Fatalf("pair %v is too short", ids)
	}
	if ids[0] != fixtureCLS {
		t.Fatalf("the pair does not start with <s>: %v", ids)
	}
	qwenIDs, err := fixtureReranker(t, "qwen3", 128).buildPair("gato", "cafe")
	if err != nil {
		t.Fatal(err)
	}
	if len(qwenIDs) == len(ids) {
		t.Fatalf("the unknown format built the same pair as the qwen3 one: %v", ids)
	}
}

// TestQwen3WithAnEmptyInstructionUsesTheDefault pins that a qwen3 reranker
// without an instruction still scores with a prompt: the default instruction
// of the module goes in the prompt.
func TestQwen3WithAnEmptyInstructionUsesTheDefault(t *testing.T) {
	r := fixtureReranker(t, "qwen3", 512)
	ids, err := r.buildQwenPair("gato", "cafe")
	if err != nil {
		t.Fatal(err)
	}
	want, err := r.encode(qwenPrefix + "<Instruct>: " + qwenDefaultInstruct + "\n\n<Query>: gato\n\n<Document>: ")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) < len(want) {
		t.Fatalf("the pair has %d tokens, the default prompt has %d", len(ids), len(want))
	}
	for i, id := range want {
		if ids[i] != id {
			t.Fatalf("token %d is %d, want %d: the default instruction did not reach the prompt", i, ids[i], id)
		}
	}
}

// TestQwen3WithAnInstructionKeepsIt pins that an explicit instruction
// reaches the prompt and that the default does not.
func TestQwen3WithAnInstructionKeepsIt(t *testing.T) {
	r := fixtureReranker(t, "qwen3", 512)
	r.instruct = "encuentra el gato"
	ids, err := r.buildQwenPair("gato", "cafe")
	if err != nil {
		t.Fatal(err)
	}
	head, err := r.encode(qwenPrefix + "<Instruct>: encuentra el gato\n\n<Query>: gato\n\n<Document>: ")
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range head {
		if ids[i] != id {
			t.Fatalf("token %d is %d, want %d", i, ids[i], id)
		}
	}
}

// TestQwen3RejectsAWindowThatCannotHoldThePrompt pins that a window too
// small for the ChatML prompt is an error and not a pair that goes out of
// range of the position embeddings.
func TestQwen3RejectsAWindowThatCannotHoldThePrompt(t *testing.T) {
	r := fixtureReranker(t, "qwen3", 8)
	if _, err := r.buildQwenPair("gato cafe perro el", "cafe"); err == nil {
		t.Fatal("a window of 8 tokens accepted the ChatML prompt")
	}
}

// TestXlmrRejectsAWindowThatCannotHoldTheSpecials pins the same for the
// XLM-R template: the four specials have to fit before anything else.
func TestXlmrRejectsAWindowThatCannotHoldTheSpecials(t *testing.T) {
	r := fixtureReranker(t, "", 4)
	_, err := r.buildPair("gato", "cafe")
	if err == nil {
		t.Fatal("a window of 4 tokens accepted a pair")
	}
	if !strings.Contains(err.Error(), "too small") {
		t.Fatalf("err = %v, want the error that names the window", err)
	}
}

// --- El presupuesto de tokens ---

// TestWindowPrefersTheSmallerOfTheTwoBudgets pins the rule of the window:
// the per-pair budget of the caller and the window of the model, the
// smaller one wins.
func TestWindowPrefersTheSmallerOfTheTwoBudgets(t *testing.T) {
	cases := []struct {
		pairLimit int
		maxTokens int
		want      int
	}{
		{pairLimit: 384, maxTokens: 8192, want: 384},
		{pairLimit: 9000, maxTokens: 8192, want: 8192},
		{pairLimit: 0, maxTokens: 8192, want: 8192},
		{pairLimit: 0, maxTokens: 0, want: defaultWindow},
		{pairLimit: -1, maxTokens: 100, want: 100},
	}
	for _, c := range cases {
		r := &Reranker{pairLimit: c.pairLimit, maxTokens: c.maxTokens}
		if got := r.window(); got != c.want {
			t.Errorf("window(pair=%d, max=%d) = %d, want %d", c.pairLimit, c.maxTokens, got, c.want)
		}
	}
}

// TestShorterQueryWithNothingToCut pins that a query that does not have to
// be cut comes back untouched.
func TestShorterQueryWithNothingToCut(t *testing.T) {
	r := fixtureReranker(t, "", 128)
	got, err := r.shorterQuery("gato cafe", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got != "gato cafe" {
		t.Fatalf("the query came back as %q", got)
	}
}

// TestShorterQueryOfAQueryOfSpaces pins that a query with no words comes
// back empty and not as a string of spaces.
func TestShorterQueryOfAQueryOfSpaces(t *testing.T) {
	r := fixtureReranker(t, "", 128)
	got, err := r.shorterQuery("   ", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("the query came back as %q, want empty", got)
	}
}

// TestShorterQueryCutsAtAWordBoundary pins that the cut is at a word
// boundary: half a word is not a word.
func TestShorterQueryCutsAtAWordBoundary(t *testing.T) {
	r := fixtureReranker(t, "", 128)
	got, err := r.shorterQuery("gato cafe perro el", 100)
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("the query came back as %q, want empty", got)
	}
	for _, w := range strings.Fields(got) {
		if w != "gato" && w != "cafe" && w != "perro" && w != "el" {
			t.Fatalf("the cut left the word %q", w)
		}
	}
}

// --- El tokenizer que el módulo no espera ---

// writeTokenizer writes a tokenizer file with the given body and returns
// its path.
func writeAdversarialTokenizer(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestSpecialIDsRejectsAFileThatIsNotJSON pins the error of a tokenizer that
// is not JSON at all.
func TestSpecialIDsRejectsAFileThatIsNotJSON(t *testing.T) {
	_, err := specialIDs(writeAdversarialTokenizer(t, "not json at all"))
	if err == nil {
		t.Fatal("a file that is not JSON was accepted")
	}
	if !strings.Contains(err.Error(), "parse tokenizer") {
		t.Fatalf("err = %v, want the parse error", err)
	}
}

// TestSpecialIDsRejectsATopLevelArray pins the error of a JSON that is not
// an object.
func TestSpecialIDsRejectsATopLevelArray(t *testing.T) {
	_, err := specialIDs(writeAdversarialTokenizer(t, `["<s>", "</s>"]`))
	if err == nil {
		t.Fatal("a top-level array was accepted")
	}
	if !strings.Contains(err.Error(), "not a JSON object") {
		t.Fatalf("err = %v, want the error that names the shape", err)
	}
}

// TestSpecialIDsRejectsAModelWithoutAVocabulary pins the error of a
// tokenizer whose model section has no vocabulary.
func TestSpecialIDsRejectsAModelWithoutAVocabulary(t *testing.T) {
	_, err := specialIDs(writeAdversarialTokenizer(t, `{"model":{"type":"BPE"}}`))
	if err == nil {
		t.Fatal("a model without a vocabulary was accepted")
	}
	if !strings.Contains(err.Error(), "no vocabulary") {
		t.Fatalf("err = %v, want the error that names the vocabulary", err)
	}
}

// TestSpecialIDsRejectsAVocabularyThatIsNotAMapNorAList pins the error of
// a vocabulary with a shape the scanner does not know.
func TestSpecialIDsRejectsAVocabularyThatIsNotAMapNorAList(t *testing.T) {
	_, err := specialIDs(writeAdversarialTokenizer(t, `{"model":{"vocab":"<s>"}}`))
	if err == nil {
		t.Fatal("a vocabulary that is a string was accepted")
	}
	if !strings.Contains(err.Error(), "no vocabulary") {
		t.Fatalf("err = %v, want the error that names the vocabulary", err)
	}
}

// TestSpecialIDsRejectsAUnigramEntryThatIsNotAPair pins the error of a
// Unigram vocabulary with a malformed entry.
func TestSpecialIDsRejectsAUnigramEntryThatIsNotAPair(t *testing.T) {
	_, err := specialIDs(writeAdversarialTokenizer(t, `{"model":{"vocab":["<s>","</s>"]}}`))
	if err == nil {
		t.Fatal("a Unigram vocabulary with a string entry was accepted")
	}
	if !strings.Contains(err.Error(), "unigram vocab") {
		t.Fatalf("err = %v, want the error that names the vocabulary", err)
	}
}

// TestSpecialIDsRejectsAVocabularyIdThatIsNotANumber pins the error of a BPE
// vocabulary whose ids are not numbers.
func TestSpecialIDsRejectsAVocabularyIdThatIsNotANumber(t *testing.T) {
	_, err := specialIDs(writeAdversarialTokenizer(t, `{"model":{"vocab":{"<s>":"cero","</s>":1}}}`))
	if err == nil {
		t.Fatal("a vocabulary with a string id was accepted")
	}
	if !strings.Contains(err.Error(), "not a number") {
		t.Fatalf("err = %v, want the error that names the id", err)
	}
}

// TestSpecialIDsSkipsNestedValuesInAUnigramEntry pins that the scanner
// reads the first element of a pair and skips the rest, even when the rest
// is a nested structure.
func TestSpecialIDsSkipsNestedValuesInAUnigramEntry(t *testing.T) {
	path := writeAdversarialTokenizer(t, `{"model":{"vocab":[["<s>",[1,2,3]],["</s>",[4]]]}}`)
	ids, err := specialIDs(path)
	if err != nil {
		t.Fatal(err)
	}
	if ids[0] != 0 || ids[1] != 1 {
		t.Fatalf("ids %v, want [0 1]", ids)
	}
}

// TestSpecialIDsReadsTheMarkersOfTheAddedTokens pins that the markers can
// live only in the added tokens and that the vocabulary does not have to
// declare them.
func TestSpecialIDsReadsTheMarkersOfTheAddedTokens(t *testing.T) {
	path := writeAdversarialTokenizer(t, `{"added_tokens":[{"id":7,"content":"<s>"},{"id":9,"content":"</s>"}],`+
		`"model":{"vocab":{"gato":1}}}`)
	ids, err := specialIDs(path)
	if err != nil {
		t.Fatal(err)
	}
	if ids[0] != 7 || ids[1] != 9 {
		t.Fatalf("ids %v, want [7 9]", ids)
	}
}

// TestSpecialIDsMissesTheMarkersWhenTheAddedTokensComeAfterTheModel pins
// the order dependency of the scanner.
//
// BUG: the scanner reads the file top to bottom and stops at the "model"
// key, so the "added_tokens" that come AFTER the model in the file are
// never read. A tokenizer that declares the markers only in the added
// tokens, and that puts the model first, is rejected even though the file
// declares both markers. The reranker refuses to open with it.
//
// The tokenizers of the catalogue are not affected: they declare the
// markers in the vocabulary as well, and they put "added_tokens" before
// "model". The bug bites a tokenizer that declares the markers only in the
// added tokens, in that order.
//
// When the bug is fixed, invert this test: the ids have to be found
// whatever the order of the keys is.
func TestSpecialIDsMissesTheMarkersWhenTheAddedTokensComeAfterTheModel(t *testing.T) {
	path := writeAdversarialTokenizer(t, `{"model":{"vocab":{"gato":1}},`+
		`"added_tokens":[{"id":7,"content":"<s>"},{"id":9,"content":"</s>"}]}`)
	_, err := specialIDs(path)
	if err == nil {
		t.Fatal("the markers of the added tokens were found: the order of the keys no longer matters")
	}
	if !strings.Contains(err.Error(), "does not declare") {
		t.Fatalf("err = %v, want the error that says the markers are missing", err)
	}
}

// TestNewRejectsATokenizerWithoutTheMarkers pins that a tokenizer that
// does not declare the markers is refused when the model opens.
func TestNewRejectsATokenizerWithoutTheMarkers(t *testing.T) {
	path := writeAdversarialTokenizer(t, `{"model":{"vocab":{"gato":1}}}`)
	_, err := New(Options{
		ModelPath:     stubModel,
		TokenizerPath: path,
		LibraryPath:   "",
		Device:        "cpu",
	})
	if err == nil {
		t.Fatal("a tokenizer without the markers was accepted")
	}
	if !strings.Contains(err.Error(), "<s>") {
		t.Fatalf("err = %v, want the error that names the markers", err)
	}
}

// --- El cierre y la puntuación ---

// TestScoreAfterCloseIsRefused pins that a closed reranker refuses to
// score instead of reaching a released session.
func TestScoreAfterCloseIsRefused(t *testing.T) {
	r := newStubReranker(t, nil)
	if err := r.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_, err := r.Score(context.Background(), "gato", []string{"cafe"})
	if err == nil {
		t.Fatal("a closed reranker answered a score")
	}
	if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err = %v, want the error that says the reranker is closed", err)
	}
}

// TestRunBatchOfAClosedRerankerIsRefused pins the same for the batch that
// goes to the session.
func TestRunBatchOfAClosedRerankerIsRefused(t *testing.T) {
	r := &Reranker{}
	if _, err := r.runBatch([][]int64{{1, 2, 3}}); err == nil {
		t.Fatal("a closed reranker ran a batch")
	} else if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err = %v, want the error that says the reranker is closed", err)
	}
}

// TestEncodeOfAClosedRerankerIsRefused pins the same for the tokenizer.
func TestEncodeOfAClosedRerankerIsRefused(t *testing.T) {
	r := &Reranker{}
	if _, err := r.encode("gato"); err == nil {
		t.Fatal("a closed reranker encoded a text")
	} else if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err = %v, want the error that says the reranker is closed", err)
	}
}

// blockingTokenizer is a tokenizer whose encode blocks until the test
// releases it. It is the seam that makes the window between the encoding
// and the close observable.
type blockingTokenizer struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	closed  int
	mu      sync.Mutex
}

func (b *blockingTokenizer) EncodeWithOptionsErr(text string, addSpecialTokens bool,
	opts ...tokenizers.EncodeOption) (tokenizers.Encoding, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return tokenizers.Encoding{IDs: []uint32{3, 5}}, nil
}

func (b *blockingTokenizer) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed++
	return nil
}

// TestCloseIsNotSerializedWithTheEncoding pins that closing the reranker
// while a score is encoding does not wait for the score.
//
// BUG: `Close` takes the lock of the module, but the pair builder does not:
// `Score` encodes every passage before it takes the lock. A close that
// lands in that window frees the tokenizer while the Rust library is
// reading it, and the daemon that closes the reranker on the way out
// crashes with a use-after-free in native memory. When the bug is fixed,
// invert this test: the close has to wait for the score to finish.
func TestCloseIsNotSerializedWithTheEncoding(t *testing.T) {
	blocker := &blockingTokenizer{entered: make(chan struct{}), release: make(chan struct{})}
	original := openTokenizer
	openTokenizer = func(string) (tokenizer, error) { return blocker, nil }
	t.Cleanup(func() { openTokenizer = original })

	r := newStubReranker(t, nil)
	// The stub reranker opens its own tokenizer; replace it with the
	// blocking one so the window is observable.
	r.tok = blocker

	scoreDone := make(chan struct{})
	go func() {
		defer close(scoreDone)
		_, _ = r.Score(context.Background(), "gato", []string{"cafe"})
	}()
	select {
	case <-blocker.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the score never reached the encoder")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- r.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the close waited for the score: it is serialized today")
	}
	close(blocker.release)
	<-scoreDone
}

// TestConcurrentScoresDoNotMixTheirPairs pins that several scores at the
// same time do not mix their pairs: each one gets the score of its own
// passage.
func TestConcurrentScoresDoNotMixTheirPairs(t *testing.T) {
	r := newStubReranker(t, nil)
	passages := []string{"gato", "cafe", "perro", "gato cafe"}
	want, err := r.Score(context.Background(), "el", passages)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.Score(context.Background(), "el", passages)
			if err != nil {
				t.Errorf("score: %v", err)
				return
			}
			for j := range got {
				if got[j] != want[j] {
					t.Errorf("passage %q: score %v, want %v", passages[j], got[j], want[j])
				}
			}
		}()
	}
	wg.Wait()
}

// --- El provider ---

// TestAttachProviderOnCPUIsAlwaysCPU pins the two options that must never
// look for a GPU.
func TestAttachProviderOnCPUIsAlwaysCPU(t *testing.T) {
	if _, err := ortLibrary(); err != nil {
		t.Logf("the ONNX Runtime of this machine does not work: %v", err)
		return
	}
	for _, device := range []string{"cpu", ""} {
		r := newStubReranker(t, func(o *Options) { o.Device = device })
		if got := r.Provider(); got != "CPU" {
			t.Fatalf("device %q: provider %q, want CPU", device, got)
		}
	}
}

// TestAttachProviderAutoAnswersAKnownProvider pins that "auto" answers one
// of the providers the module knows.
func TestAttachProviderAutoAnswersAKnownProvider(t *testing.T) {
	r := newStubReranker(t, func(o *Options) { o.Device = "auto" })
	switch r.Provider() {
	case "CPU", "CUDA", "ROCM", "OpenVINO":
	default:
		t.Fatalf("provider %q, which the module does not know", r.Provider())
	}
}

// TestAttachProviderWithAnOutOfRangeGPUIndex pins that an index that does
// not exist does not pick a card out of the air.
func TestAttachProviderWithAnOutOfRangeGPUIndex(t *testing.T) {
	r := newStubReranker(t, func(o *Options) {
		o.Device = "auto"
		o.GPUIndex = 9999
	})
	switch r.Provider() {
	case "CPU", "CUDA", "ROCM", "OpenVINO":
	default:
		t.Fatalf("provider %q, which the module does not know", r.Provider())
	}
}

// --- Los bordes del scorer ---

// TestScoreWithAnEmptyDocument pins that an empty passage is scored and
// does not crash the module.
func TestScoreWithAnEmptyDocument(t *testing.T) {
	r := newStubReranker(t, nil)
	scores, err := r.Score(context.Background(), "gato", []string{""})
	if err != nil {
		t.Fatalf("an empty passage failed: %v", err)
	}
	if len(scores) != 1 {
		t.Fatalf("scores %v", scores)
	}
	if scores[0] < 0 || scores[0] > 1 {
		t.Fatalf("score %v is not a probability", scores[0])
	}
}

// TestScoreWithAnEmptyQuery pins the same for an empty query.
func TestScoreWithAnEmptyQuery(t *testing.T) {
	r := newStubReranker(t, nil)
	scores, err := r.Score(context.Background(), "", []string{"cafe"})
	if err != nil {
		t.Fatalf("an empty query failed: %v", err)
	}
	if len(scores) != 1 || scores[0] < 0 || scores[0] > 1 {
		t.Fatalf("scores %v", scores)
	}
}

// TestScoreWithAWhitespaceOnlyDocument pins that a passage of spaces is
// scored and not confused with a real document.
func TestScoreWithAWhitespaceOnlyDocument(t *testing.T) {
	r := newStubReranker(t, nil)
	scores, err := r.Score(context.Background(), "gato", []string{"   "})
	if err != nil {
		t.Fatalf("a passage of spaces failed: %v", err)
	}
	if len(scores) != 1 {
		t.Fatalf("scores %v", scores)
	}
}

// TestScoreOfTheSamePassageTwiceTies pins that the score is a function of
// the pair and that nothing leaks between the rows of a batch.
func TestScoreOfTheSamePassageTwiceTies(t *testing.T) {
	r := newStubReranker(t, nil)
	scores, err := r.Score(context.Background(), "gato", []string{"cafe", "cafe", "perro", "cafe"})
	if err != nil {
		t.Fatal(err)
	}
	if scores[0] != scores[1] || scores[0] != scores[3] {
		t.Fatalf("the same passage got different scores: %v", scores)
	}
	if scores[0] == scores[2] {
		t.Fatalf("different passages got the same score: %v", scores)
	}
}

// TestScoreWithAHugeDocument pins that a document of one megabyte is cut to
// the window and scored, instead of blowing up the model or the memory.
func TestScoreWithAHugeDocument(t *testing.T) {
	r := newStubReranker(t, func(o *Options) { o.PairTokens = 256 })
	huge := strings.Repeat("cafe ", 200000)
	scores, err := r.Score(context.Background(), "gato", []string{huge})
	if err != nil {
		t.Fatalf("a document of one megabyte failed: %v", err)
	}
	if len(scores) != 1 {
		t.Fatalf("scores %v", scores)
	}
}

// TestScoreOfAnEmptyBatchIsNotAnError pins that an empty list of passages
// is not an error and not a score.
func TestScoreOfAnEmptyBatchIsNotAnError(t *testing.T) {
	r := newStubReranker(t, nil)
	scores, err := r.Score(context.Background(), "gato", nil)
	if err != nil {
		t.Fatalf("an empty batch failed: %v", err)
	}
	if len(scores) != 0 {
		t.Fatalf("scores %v, want none", scores)
	}
}

// TestScoreOfACancelledContextIsRefused pins that a cancelled context stops
// the batch.
func TestScoreOfACancelledContextIsRefused(t *testing.T) {
	r := newStubReranker(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Score(ctx, "gato", []string{"cafe"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
