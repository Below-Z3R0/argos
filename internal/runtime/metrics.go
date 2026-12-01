package runtime

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

type observation struct {
	sum   float64
	count uint64
}

// seriesKey identifies one series: the metric name and the rendered label
// block ("" when the series has no labels).
//
// Keeping the name and the labels in separate fields is what puts the summary
// suffix in the right place. Prometheus expects name_sum{labels}: the suffix
// belongs to the name, not to the label block.
type seriesKey struct {
	name   string
	labels string
}

// Registry holds counters, gauges and summaries.
//
// It is a tiny Prometheus-compatible registry. It exists to avoid pulling a
// client library for four counters: the exposition format is a few lines of
// text and the rest is state we already have.
//
// A metric name is one family with one type, as in Prometheus: the first
// registration of a name claims its type, and a later registration of the
// same name with a different type is ignored. Prometheus itself rejects that
// ("second TYPE line for metric name"), and here it would also mean mixing
// two types under one name in the exposition.
type Registry struct {
	mu     sync.Mutex
	values map[seriesKey]float64
	obs    map[seriesKey]*observation
	kinds  map[string]string // metric name -> counter|gauge|summary
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{
		values: map[seriesKey]float64{},
		obs:    map[seriesKey]*observation{},
		kinds:  map[string]string{},
	}
}

// Inc adds one to a counter.
func (r *Registry) Inc(name string, labels Labels) { r.Add(name, 1, labels) }

// Add adds v to a counter.
func (r *Registry) Add(name string, v float64, labels Labels) {
	key := seriesKey{name: name, labels: renderLabels(labels)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.claim(name, "counter") {
		return
	}
	r.values[key] += v
}

// Set stores a gauge value.
func (r *Registry) Set(name string, v float64, labels Labels) {
	key := seriesKey{name: name, labels: renderLabels(labels)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.claim(name, "gauge") {
		return
	}
	r.values[key] = v
}

// Observe records one duration in a summary (name_sum / name_count).
func (r *Registry) Observe(name string, v float64, labels Labels) {
	key := seriesKey{name: name, labels: renderLabels(labels)}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.claim(name, "summary") {
		return
	}
	o := r.obs[key]
	if o == nil {
		o = &observation{}
		r.obs[key] = o
	}
	o.sum += v
	o.count++
}

// claim reserves the type of the metric family name and reports whether the
// caller may write to it.
//
// The first registration of a name wins: a second registration with another
// type is ignored instead of corrupting the exposition. The caller must hold
// the lock.
func (r *Registry) claim(name, kind string) bool {
	if k, ok := r.kinds[name]; ok {
		return k == kind
	}
	r.kinds[name] = kind
	return true
}

// Labels are rendered as name="value" (sorted for stable output).
type Labels map[string]string

// renderLabels renders the label block of a series: "{k=\"v\",...}", or ""
// when there are no labels.
func renderLabels(labels Labels) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `%s=%q`, k, labels[k])
	}
	b.WriteString("}")
	return b.String()
}

// Render returns the Prometheus text exposition.
func (r *Registry) Render() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Group the series by family name. A family has one type, so the
	// counter/gauge series and the summary series never mix.
	plain := map[string][]seriesKey{}
	for key := range r.values {
		plain[key.name] = append(plain[key.name], key)
	}
	summaries := map[string][]seriesKey{}
	for key := range r.obs {
		summaries[key.name] = append(summaries[key.name], key)
	}

	names := make([]string, 0, len(r.kinds))
	for name := range r.kinds {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, "# TYPE %s %s\n", name, r.kinds[name])
		if r.kinds[name] == "summary" {
			keys := summaries[name]
			sortSeries(keys)
			for _, key := range keys {
				o := r.obs[key]
				// The suffix goes on the name, before the labels:
				// name_sum{labels}, never name{labels}_sum.
				fmt.Fprintf(&b, "%s_sum%s %g\n%s_count%s %d\n", key.name, key.labels, o.sum, key.name, key.labels, o.count)
			}
			continue
		}
		keys := plain[name]
		sortSeries(keys)
		for _, key := range keys {
			fmt.Fprintf(&b, "%s%s %g\n", key.name, key.labels, r.values[key])
		}
	}
	return b.String()
}

// sortSeries orders the series of a family by their label block, so the
// exposition is stable between renders.
func sortSeries(keys []seriesKey) {
	sort.Slice(keys, func(i, j int) bool { return keys[i].labels < keys[j].labels })
}
