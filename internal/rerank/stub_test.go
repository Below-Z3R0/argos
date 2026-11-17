package rerank

// Tests that exercise the real execution path of the module: ONNX session,
// padding, attention mask, sigmoid, ordering and ties.
//
// They run against the deterministic stub in testdata/, not against the
// 570 MB bge-reranker-v2-m3-int8 export. The stub is a cross-encoder whose
// logit is the sum of the token ids present in the pair (masked), so two
// different passages produce different logits and two identical passages
// produce the same logit.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

const (
	stubModel     = "testdata/stub_reranker.onnx"
	stubTokenizer = "testdata/tokenizer.json"
)

// Ids of the fixture vocabulary (testdata/tokenizer.json). The module reads
// them from the tokenizer file, exactly like it does with a real model.
const (
	fixtureCLS = 0
	fixtureSEP = 1
	fixtureUNK = 2
)

// fixtureVocab mirrors testdata/tokenizer.json. The stub model sums the ids
// of the tokens of a pair, so the expected logit of any pair is computable
// here without running the model.
var fixtureVocab = map[string]int64{
	"<s>":   fixtureCLS,
	"</s>":  fixtureSEP,
	"<unk>": fixtureUNK,
	"gato":  3,
	"perro": 4,
	"cafe":  5,
	"el":    6,
}

// fixtureIDs tokenizes like the fixture tokenizer does: whitespace split,
// one id per word, unknown words become <unk>.
func fixtureIDs(text string) []int64 {
	var out []int64
	for _, word := range strings.Fields(text) {
		if id, ok := fixtureVocab[word]; ok {
			out = append(out, id)
			continue
		}
		out = append(out, fixtureUNK)
	}
	return out
}

// stubPair is the id sequence the module builds for a (query, passage) pair:
// <s> query </s> </s> passage </s>.
func stubPair(query, passage string) []int64 {
	ids := []int64{fixtureCLS}
	ids = append(ids, fixtureIDs(query)...)
	ids = append(ids, fixtureSEP, fixtureSEP)
	ids = append(ids, fixtureIDs(passage)...)
	ids = append(ids, fixtureSEP)
	return ids
}

// stubLogit is the logit the stub model returns for a pair: the sum of the
// ids of the tokens that are present (the stub multiplies by the attention
// mask and reduces).
func stubLogit(query, passage string) float64 {
	var sum float64
	for _, id := range stubPair(query, passage) {
		sum += float64(id)
	}
	return sum
}

// stubScore is the probability the module must return for a pair.
func stubScore(query, passage string) float32 {
	return float32(1 / (1 + math.Exp(-stubLogit(query, passage))))
}

var (
	ortOnce sync.Once
	ortLib  string
	ortErr  error
)

// ortCandidates lists the runtimes that may work. The bindings in
// github.com/yalue/onnxruntime_go request ORT API 31, which means ORT 1.31
// or newer; older runtimes fail with "The requested API version [31] is not
// available".
func ortCandidates() []string {
	var out []string
	if lib := os.Getenv("ARGOS_ORT_LIB"); lib != "" {
		out = append(out, lib)
	}
	out = append(out, "/usr/local/lib/libonnxruntime.so")
	if home, err := os.UserHomeDir(); err == nil {
		matches, _ := filepath.Glob(filepath.Join(home, "Services", "argos", "runtime", "onnxruntime-linux-x64-*", "lib", "libonnxruntime.so"))
		sort.Strings(matches)
		out = append(out, matches...)
	}
	out = append(out, "/usr/lib/libonnxruntime.so")
	return out
}

// ortLibrary resolves a usable libonnxruntime.so once per process. The
// runtime is global inside the bindings: the first successful initialization
// wins, so every test has to use the same library.
func ortLibrary() (string, error) {
	ortOnce.Do(func() {
		var last error
		for _, cand := range ortCandidates() {
			if _, err := os.Stat(cand); err != nil {
				continue
			}
			r, err := New(Options{
				ModelPath:     stubModel,
				TokenizerPath: stubTokenizer,
				LibraryPath:   cand,
				Device:        "cpu",
			})
			if err != nil {
				last = err
				continue
			}
			_ = r.Close()
			ortLib = cand
			return
		}
		if last == nil {
			last = errors.New("no libonnxruntime.so found")
		}
		ortErr = fmt.Errorf("%w (tried %v)", last, ortCandidates())
	})
	return ortLib, ortErr
}

// newStubReranker opens the stub model with the fixture tokenizer.
func newStubReranker(t *testing.T, mutate func(*Options)) *Reranker {
	t.Helper()
	lib, err := ortLibrary()
	if err != nil {
		t.Skipf("no usable ONNX runtime: %v", err)
	}
	opts := Options{
		ModelPath:     stubModel,
		TokenizerPath: stubTokenizer,
		LibraryPath:   lib,
		Device:        "cpu",
	}
	if mutate != nil {
		mutate(&opts)
	}
	r, err := New(opts)
	if err != nil {
		t.Fatalf("open stub reranker: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// TestStubScoreMatchesPairTemplate pins the whole chain: pair template,
// attention mask, padding and sigmoid. The expected value is computed from
// the fixture vocabulary, so a wrong [CLS]/[SEP] layout or a broken mask
// changes the number and fails the test.
func TestStubScoreMatchesPairTemplate(t *testing.T) {
	r := newStubReranker(t, nil)
	passages := []string{"gato", "cafe", "perro", "gato cafe"}
	for _, passage := range passages {
		scores, err := r.Score(context.Background(), "gato", []string{passage})
		if err != nil {
			t.Fatalf("score %q: %v", passage, err)
		}
		if len(scores) != 1 {
			t.Fatalf("scores %v", scores)
		}
		want := stubScore("gato", passage)
		if math.Abs(float64(scores[0]-want)) > 1e-6 {
			t.Errorf("passage %q: score %v, want %v (logit %v)", passage, scores[0], want, stubLogit("gato", passage))
		}
	}
}

// TestStubRelevantPassageScoresHigher is the ordering check of the module:
// the passage that repeats the query term has a higher token id sum, so the
// stub gives it a higher logit and the module returns a higher probability.
// It is a plumbing check (the stub has no semantics), not a relevance check.
func TestStubRelevantPassageScoresHigher(t *testing.T) {
	r := newStubReranker(t, nil)
	query := "gato"
	passages := []string{"cafe", "gato gato", "perro"}
	scores, err := r.Score(context.Background(), query, passages)
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != len(passages) {
		t.Fatalf("scores %v", scores)
	}
	if !(scores[1] > scores[0] && scores[1] > scores[2]) {
		t.Fatalf("scores %v, want the passage repeating the query term on top", scores)
	}
	for i, s := range scores {
		if s <= 0 || s >= 1 {
			t.Fatalf("score %d out of range: %v", i, s)
		}
	}
}

// TestStubIdenticalPassagesTie: two identical passages must get exactly the
// same probability. It pins that the score depends only on the pair and that
// nothing leaks between rows of a batch.
func TestStubIdenticalPassagesTie(t *testing.T) {
	r := newStubReranker(t, nil)
	passages := []string{"gato", "cafe", "gato", "gato"}
	scores, err := r.Score(context.Background(), "el", passages)
	if err != nil {
		t.Fatal(err)
	}
	if scores[0] != scores[2] || scores[0] != scores[3] {
		t.Fatalf("identical passages must tie: %v", scores)
	}
	if scores[0] == scores[1] {
		t.Fatalf("different passages must not tie: %v", scores)
	}
}

// TestStubEmptyPassageList: an empty list is not an error, it returns an
// empty result without touching the model.
func TestStubEmptyPassageList(t *testing.T) {
	r := newStubReranker(t, nil)
	for _, passages := range [][]string{nil, {}} {
		scores, err := r.Score(context.Background(), "gato", passages)
		if err != nil {
			t.Fatalf("score with %d passages: %v", len(passages), err)
		}
		if len(scores) != 0 {
			t.Fatalf("scores %v, want empty", scores)
		}
	}
}

// TestStubSinglePassage: one passage returns one score.
func TestStubSinglePassage(t *testing.T) {
	r := newStubReranker(t, nil)
	scores, err := r.Score(context.Background(), "gato", []string{"cafe"})
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != 1 {
		t.Fatalf("scores %v", scores)
	}
	if math.Abs(float64(scores[0]-stubScore("gato", "cafe"))) > 1e-6 {
		t.Fatalf("score %v, want %v", scores[0], stubScore("gato", "cafe"))
	}
}

// TestStubBatchingIsConsistent: the same passages scored with a batch of one
// and with a batch of eight must give the same numbers. It is the check that
// padding and the attention mask do not leak between rows.
func TestStubBatchingIsConsistent(t *testing.T) {
	passages := []string{"gato", "cafe cafe", "perro", "gato el", "el"}
	batch := newStubReranker(t, func(o *Options) { o.BatchSize = 8 })
	single := newStubReranker(t, func(o *Options) { o.BatchSize = 1 })
	batchScores, err := batch.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	singleScores, err := single.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	if len(batchScores) != len(singleScores) {
		t.Fatalf("scores %v vs %v", batchScores, singleScores)
	}
	for i := range batchScores {
		if batchScores[i] != singleScores[i] {
			t.Errorf("passage %q: batched %v, single %v", passages[i], batchScores[i], singleScores[i])
		}
	}
}

// TestStubTopKOrdering documents the contract between the module and its
// caller: Score returns one probability per passage, in the order of the
// input, and never sorts or truncates. The cut and the ordering belong to
// internal/service/engine.go, which sorts the first RerankDepth results by
// score and keeps the top K.
func TestStubTopKOrdering(t *testing.T) {
	r := newStubReranker(t, nil)
	passages := []string{"cafe", "gato gato", "perro"}
	scores, err := r.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	if len(scores) != len(passages) {
		t.Fatalf("scores %v", scores)
	}
	// The module keeps the input order: score[i] belongs to passages[i].
	for i, passage := range passages {
		if want := stubScore("gato", passage); math.Abs(float64(scores[i]-want)) > 1e-6 {
			t.Errorf("score %d is not the score of %q: %v", i, passage, scores[i])
		}
	}
	// The caller sorts by score and cuts the top K.
	type hit struct {
		passage string
		score   float32
	}
	hits := make([]hit, len(passages))
	for i := range passages {
		hits[i] = hit{passages[i], scores[i]}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if hits[0].passage != "gato gato" {
		t.Fatalf("top 1 is %q, want %q", hits[0].passage, "gato gato")
	}
	topK := hits[:2]
	if topK[0].passage != "gato gato" || topK[1].passage != "cafe" {
		t.Fatalf("top 2 = %v", topK)
	}
}

// TestStubTruncatesPassageToWindow: with a small window the passage is cut
// and the truncated ids are the ones that reach the model.
func TestStubTruncatesPassageToWindow(t *testing.T) {
	const pairTokens = 40
	r := newStubReranker(t, func(o *Options) { o.PairTokens = pairTokens })
	long := strings.Repeat("cafe ", 50)
	scores, err := r.Score(context.Background(), "gato", []string{long})
	if err != nil {
		t.Fatal(err)
	}
	budget := pairTokens - len(fixtureIDs("gato")) - 4
	if budget < 16 {
		budget = 16
	}
	truncated := strings.TrimSpace(strings.Repeat("cafe ", budget))
	want := stubScore("gato", truncated)
	if math.Abs(float64(scores[0]-want)) > 1e-6 {
		t.Fatalf("score %v, want %v (budget %d)", scores[0], want, budget)
	}
}

// TestStubScoreContextCancelled: a cancelled context stops the batch loop.
func TestStubScoreContextCancelled(t *testing.T) {
	r := newStubReranker(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Score(ctx, "gato", []string{"cafe"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v, want context.Canceled", err)
	}
}

// TestStubProviderIsCPU: the provider reported by the module is the one the
// session was opened with.
func TestStubProviderIsCPU(t *testing.T) {
	r := newStubReranker(t, nil)
	if got := r.Provider(); got != "CPU" {
		t.Fatalf("provider %q, want CPU", got)
	}
}

// TestStubAutoProviderIsKnown: with the automatic device the module picks a
// provider it knows how to attach. The concrete one depends on the host.
func TestStubAutoProviderIsKnown(t *testing.T) {
	r := newStubReranker(t, func(o *Options) { o.Device = "auto" })
	switch p := r.Provider(); p {
	case "CPU", "CUDA", "ROCM", "OpenVINO":
	default:
		t.Fatalf("provider %q", p)
	}
}

// TestStubModelMatchesGenerator regenerates the stub with the script in
// testdata/ and checks that it behaves like the committed binary. It needs
// python3 with the onnx package; without it the test skips.
func TestStubModelMatchesGenerator(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not found: cannot regenerate the stub model")
	}
	if err := exec.Command("python3", "-c", "import onnx").Run(); err != nil {
		t.Skip("python3 without the onnx package: cannot regenerate the stub model")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "generate_stub_model.py")
	src, err := os.ReadFile(filepath.Join("testdata", "generate_stub_model.py"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, src, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generate stub: %v\n%s", err, out)
	}
	regenerated := filepath.Join(dir, "stub_reranker.onnx")
	if _, err := os.Stat(regenerated); err != nil {
		t.Fatalf("generator produced no model: %v", err)
	}
	lib, err := ortLibrary()
	if err != nil {
		t.Skipf("no usable ONNX runtime: %v", err)
	}
	regen, err := New(Options{
		ModelPath:     regenerated,
		TokenizerPath: stubTokenizer,
		LibraryPath:   lib,
		Device:        "cpu",
	})
	if err != nil {
		t.Fatalf("open regenerated stub: %v", err)
	}
	defer regen.Close()
	committed := newStubReranker(t, nil)
	passages := []string{"gato", "cafe", "perro", "gato cafe"}
	want, err := committed.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	got, err := regen.Score(context.Background(), "gato", passages)
	if err != nil {
		t.Fatal(err)
	}
	for i := range want {
		if want[i] != got[i] {
			t.Errorf("passage %q: regenerated %v, committed %v", passages[i], got[i], want[i])
		}
	}
}
