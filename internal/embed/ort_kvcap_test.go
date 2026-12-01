package embed

import (
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

// This file covers the bound of the KV cache.
//
// The embedder keeps one set of empty KV tensors per batch size it has
// seen. A long index run can pick many sizes (the group size depends on
// the token lengths of the passages), and without a bound every size that
// was ever used stays alive until Close, holding memory that lives outside
// the Go heap, where the RAM guard cannot see it.
//
// The tests here need neither the ONNX model nor the ONNX Runtime: the
// embedder is built by hand with no KV inputs, so a "set" is empty and no
// tensor is ever created.

// TestKVCacheKeepsAtMostFourSizes pins the bound: asking for more batch
// sizes than the cache holds must not make it grow.
//
// The bound is spelled out as a number instead of the constant so the test
// compiles against the code that had no bound at all. Before the fix the
// map kept one set per size until Close, so this test saw eight.
//
// The four sizes that survive are the four newest: the oldest ones are the
// ones that go.
func TestKVCacheKeepsAtMostFourSizes(t *testing.T) {
	const bound = 4
	o := &ORT{kvShape: ort.NewShape(1, 2, 0, 8), kvTensors: map[int][]ort.Value{}}
	for batch := 1; batch <= 8; batch++ {
		if _, err := o.kvFor(batch); err != nil {
			t.Fatalf("kvFor(%d): %v", batch, err)
		}
	}
	if len(o.kvTensors) > bound {
		t.Fatalf("the KV cache holds %d batch sizes, want at most %d", len(o.kvTensors), bound)
	}
	for _, batch := range []int{5, 6, 7, 8} {
		if _, ok := o.kvTensors[batch]; !ok {
			t.Errorf("batch %d is not cached, want it kept", batch)
		}
	}
	for _, batch := range []int{1, 2, 3, 4} {
		if _, ok := o.kvTensors[batch]; ok {
			t.Errorf("batch %d is still cached, want it evicted", batch)
		}
	}
}

// TestKVCacheKeepsTheSizeThatWasJustUsed pins the order of use: the size
// that was asked for last is the one that survives the next eviction.
//
// The cache is least-recently-used, not least-inserted: an index run that
// keeps returning to the same size must not lose it to a size that was
// used once and never again.
func TestKVCacheKeepsTheSizeThatWasJustUsed(t *testing.T) {
	o := &ORT{kvShape: ort.NewShape(1, 2, 0, 8), kvTensors: map[int][]ort.Value{}}
	// Fill the cache and then ask again for the first size, which makes
	// it the most recently used one.
	for _, batch := range []int{1, 2, 3, 4} {
		if _, err := o.kvFor(batch); err != nil {
			t.Fatalf("kvFor(%d): %v", batch, err)
		}
	}
	if _, err := o.kvFor(1); err != nil {
		t.Fatalf("kvFor(1): %v", err)
	}
	// A fifth size does not fit: the oldest one (batch 2) goes, and
	// batch 1 stays because it was just used.
	if _, err := o.kvFor(5); err != nil {
		t.Fatalf("kvFor(5): %v", err)
	}
	if _, ok := o.kvTensors[1]; !ok {
		t.Error("batch 1 was evicted, want it kept: it was the last one used")
	}
	if _, ok := o.kvTensors[2]; ok {
		t.Error("batch 2 is still cached, want it evicted: it was the oldest")
	}
}

// TestKVCacheReusesTheTensorsOfASize pins that asking twice for the same
// size does not build a second set: the cache is a cache, not a leak.
func TestKVCacheReusesTheTensorsOfASize(t *testing.T) {
	o := &ORT{kvShape: ort.NewShape(1, 2, 0, 8), kvTensors: map[int][]ort.Value{}}
	if _, err := o.kvFor(3); err != nil {
		t.Fatalf("kvFor(3): %v", err)
	}
	first := o.kvTensors[3]
	if _, err := o.kvFor(3); err != nil {
		t.Fatalf("kvFor(3): %v", err)
	}
	if len(o.kvTensors) != 1 {
		t.Fatalf("the cache holds %d sizes, want 1", len(o.kvTensors))
	}
	if len(o.kvTensors[3]) != len(first) {
		t.Errorf("batch 3 has %d tensors, want the same %d", len(o.kvTensors[3]), len(first))
	}
}

// fakeTensor is a KV tensor that only counts how many times it was
// destroyed.
//
// The real tensor type of the ONNX Runtime is a cgo value that cannot be
// built by hand, so the fake is what lets the eviction be observed.
type fakeTensor struct {
	destroyed *int
}

func (f *fakeTensor) Destroy() error {
	*f.destroyed++
	return nil
}

// TestKVEvictionDestroysTheFreedTensors pins that the tensors of an
// evicted size are destroyed, not just dropped from the map.
//
// A tensor that leaves the map without being destroyed keeps its memory in
// the ONNX Runtime, which is exactly the memory the bound is about.
func TestKVEvictionDestroysTheFreedTensors(t *testing.T) {
	destroyed := 0
	tensors := map[int][]*fakeTensor{
		1: {{destroyed: &destroyed}},
		2: {{destroyed: &destroyed}},
		3: {{destroyed: &destroyed}},
	}
	// A limit of 3 leaves room for one more size, so the oldest one goes.
	order := kvEvict(tensors, []int{1, 2, 3}, 3)
	if destroyed != 1 {
		t.Errorf("%d tensors were destroyed, want 1", destroyed)
	}
	if _, ok := tensors[1]; ok {
		t.Error("batch 1 is still in the map, want it evicted")
	}
	if _, ok := tensors[3]; !ok {
		t.Error("batch 3 was evicted, want it kept")
	}
	if len(order) != 2 {
		t.Errorf("the order of use has %d sizes, want 2", len(order))
	}
	if order[0] != 2 || order[1] != 3 {
		t.Errorf("the order of use is %v, want [2 3]", order)
	}
}

// TestKVEvictionNeverFreesTheBatchInFlight pins the safety rule: the size
// that is being stored is never one of the ones freed.
//
// Destroying a tensor the session is about to use is a segfault, so the
// eviction has to happen before the new size enters the cache.
func TestKVEvictionNeverFreesTheBatchInFlight(t *testing.T) {
	destroyed := 0
	tensors := map[int][]*fakeTensor{
		1: {{destroyed: &destroyed}},
		2: {{destroyed: &destroyed}},
	}
	// The eviction makes room for the size of the batch in flight, which
	// the caller stores right after.
	order := kvEvict(tensors, []int{1, 2}, 2)
	tensors[3] = []*fakeTensor{{destroyed: &destroyed}}
	order = append(order, 3)
	if _, ok := tensors[3]; !ok {
		t.Fatal("the batch in flight is not in the cache")
	}
	if destroyed != 1 {
		t.Errorf("%d tensors were destroyed, want 1: only the oldest one", destroyed)
	}
	if len(order) != 2 {
		t.Errorf("the order of use has %d sizes, want 2", len(order))
	}
	if order[len(order)-1] != 3 {
		t.Errorf("the order of use is %v, want 3 at the end", order)
	}
}

// TestKVDestroyAllFreesEveryTensorOnce pins that Close frees what is left
// in the cache, and each tensor exactly once.
func TestKVDestroyAllFreesEveryTensorOnce(t *testing.T) {
	destroyed := 0
	tensors := map[int][]*fakeTensor{
		1: {{destroyed: &destroyed}, {destroyed: &destroyed}},
		2: {{destroyed: &destroyed}},
	}
	kvDestroyAll(tensors)
	if destroyed != 3 {
		t.Errorf("%d tensors were destroyed, want 3", destroyed)
	}
}

// TestKVTouchMovesTheSizeToTheEnd pins the order of use: the size that was
// just asked for is the last one to be evicted.
func TestKVTouchMovesTheSizeToTheEnd(t *testing.T) {
	order := []int{1, 2, 3}
	order = kvTouch(order, 1)
	if len(order) != 3 {
		t.Fatalf("the order of use has %d sizes, want 3", len(order))
	}
	if order[0] != 2 || order[1] != 3 || order[2] != 1 {
		t.Errorf("the order of use is %v, want [2 3 1]", order)
	}
	// A size that was never used goes to the end too.
	order = kvTouch(order, 9)
	if order[len(order)-1] != 9 {
		t.Errorf("the order of use is %v, want 9 at the end", order)
	}
}
