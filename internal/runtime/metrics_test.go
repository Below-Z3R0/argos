package runtime

import (
	"strings"
	"testing"
)

func TestRenderCounterGaugeSummary(t *testing.T) {
	r := New()
	l := Labels{"model": "qwen3", "state": "ready"}
	r.Inc("argos_model_load_total", l)
	r.Add("argos_model_load_total", 2, l)
	r.Set("argos_models_loaded", 1, Labels{"kind": "embed"})
	r.Observe("argos_search_seconds", 0.05, nil)
	r.Observe("argos_search_seconds", 0.15, nil)

	out := r.Render()
	for _, want := range []string{
		`argos_model_load_total{model="qwen3",state="ready"} 3`,
		`argos_models_loaded{kind="embed"} 1`,
		"argos_search_seconds_sum 0.2",
		"argos_search_seconds_count 2",
		"# TYPE argos_search_seconds summary",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLabelOrderIsStable(t *testing.T) {
	r := New()
	r.Inc("m", Labels{"b": "2", "a": "1"})
	if !strings.Contains(r.Render(), `m{a="1",b="2"} 1`) {
		t.Fatalf("labels not sorted:\n%s", r.Render())
	}
}

// TestRenderLabeledSummary exercises the summary path with labels, the one
// Argos uses in production for argos_model_load_seconds.
//
// The position of the _sum/_count suffix was a known defect (B-1 in bugs.md):
// Prometheus expects `name_sum{labels}`, the module emitted `name{labels}_sum`.
// The canonical form is now asserted by TestRenderLabeledSummarySuffixBeforeLabels.
func TestRenderLabeledSummary(t *testing.T) {
	r := New()
	r.Observe("argos_model_load_seconds", 0.5, Labels{"model": "qwen3"})
	out := r.Render()
	for _, want := range []string{
		"argos_model_load_seconds",
		`model="qwen3"`,
		"_sum",
		"_count",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

// TestRenderLabeledSummarySuffixBeforeLabels cierra B-1 (bugs.md).
//
// Prometheus exige el sufijo del summary ANTES del bloque de labels:
// `nombre_sum{labels}`, nunca `nombre{labels}_sum`. La forma vieja no es una
// línea fea: es una métrica inválida que tumba el scrape entero.
func TestRenderLabeledSummarySuffixBeforeLabels(t *testing.T) {
	r := New()
	r.Observe("argos_model_load_seconds", 0.5, Labels{"model": "qwen3"})
	r.Observe("argos_model_load_seconds", 1.5, Labels{"model": "qwen3"})

	out := r.Render()
	for _, want := range []string{
		`argos_model_load_seconds_sum{model="qwen3"} 2`,
		`argos_model_load_seconds_count{model="qwen3"} 2`,
		"# TYPE argos_model_load_seconds summary",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	for _, bad := range []string{
		`argos_model_load_seconds{model="qwen3"}_sum`,
		`argos_model_load_seconds{model="qwen3"}_count`,
		"}_sum",
		"}_count",
	} {
		if strings.Contains(out, bad) {
			t.Fatalf("invalid exposition %q in:\n%s", bad, out)
		}
	}
}

// TestRenderSameNameTwoKindsDoesNotPanic cierra B-2 (bugs.md).
//
// Un nombre es una familia con un solo tipo, como en Prometheus: la primera
// registracion reclama el tipo y una segunda con otro tipo se ignora. Lo que
// no puede pasar es un panic en el handler de /metrics, que antes decia
// "panic: invalid memory address or nil pointer dereference".
func TestRenderSameNameTwoKindsDoesNotPanic(t *testing.T) {
	// El contador registra primero: el summary se ignora.
	r := New()
	r.Inc("m", Labels{"a": "1"})
	r.Observe("m", 7, nil)

	out := r.Render() // antes: panic por nil
	if !strings.Contains(out, `m{a="1"} 1`) {
		t.Fatalf("counter series missing in:\n%s", out)
	}
	if strings.Contains(out, "m_sum") || strings.Contains(out, "m_count") {
		t.Fatalf("summary rendered under a counter family in:\n%s", out)
	}
	if n := strings.Count(out, "# TYPE m "); n != 1 {
		t.Fatalf("want 1 TYPE line for m, got %d in:\n%s", n, out)
	}

	// El summary registra primero: el contador se ignora.
	r2 := New()
	r2.Observe("m", 7, Labels{"a": "1"})
	r2.Inc("m", Labels{"a": "1"})

	out2 := r2.Render()
	if !strings.Contains(out2, `m_sum{a="1"} 7`) || !strings.Contains(out2, `m_count{a="1"} 1`) {
		t.Fatalf("summary series missing in:\n%s", out2)
	}
	if n := strings.Count(out2, `m{a="1"} 1`); n != 0 {
		t.Fatalf("counter rendered under a summary family %d times in:\n%s", n, out2)
	}
	if n := strings.Count(out2, "# TYPE m "); n != 1 {
		t.Fatalf("want 1 TYPE line for m, got %d in:\n%s", n, out2)
	}

	// Un gauge que reusa un nombre de contador tambien se ignora.
	r3 := New()
	r3.Inc("m", nil)
	r3.Set("m", 5, nil)

	out3 := r3.Render()
	if strings.Contains(out3, "5") {
		t.Fatalf("gauge rendered under a counter family in:\n%s", out3)
	}
	if !strings.Contains(out3, "m 1") {
		t.Fatalf("counter series missing in:\n%s", out3)
	}
}

// TestRenderSortsSeriesOfTheSameFamily covers the ordering of the series
// inside one family: several label sets of the same metric name are sorted by
// their label block, so the exposition is stable between renders.
func TestRenderSortsSeriesOfTheSameFamily(t *testing.T) {
	r := New()
	r.Inc("argos_model_load_total", Labels{"state": "ready"})
	r.Inc("argos_model_load_total", Labels{"model": "qwen3"})
	r.Inc("argos_model_load_total", Labels{"model": "qwen3", "state": "ready"})

	out := r.Render()
	// The label block is sorted as a string, so "," (0x2C) sorts before "}".
	want := []string{
		`argos_model_load_total{model="qwen3",state="ready"} 1`,
		`argos_model_load_total{model="qwen3"} 1`,
		`argos_model_load_total{state="ready"} 1`,
	}
	prev := -1
	for _, w := range want {
		i := strings.Index(out, w)
		if i < 0 {
			t.Fatalf("missing %q in:\n%s", w, out)
		}
		if i < prev {
			t.Fatalf("series out of order in:\n%s", out)
		}
		prev = i
	}
}
