package embed

// kvCacheCap is the maximum number of batch sizes the KV cache keeps alive.
//
// Every distinct batch size holds one empty tensor per layer. An index run
// with a variable batch size (the leftover of a batch, the groups of equal
// token length) touches several sizes, and the cache used to keep one set
// per size until Close: the memory grew with the number of sizes used and
// the RAM guard could not see it, because it is not on the Go heap.
//
// Four covers the normal case (the size of resources.batch, the size 1 of
// the sequential path, and the leftovers) without growing without control.
// Going over it costs rebuilding an empty tensor, which is cheap next to
// holding memory nobody sees.
const kvCacheCap = 4

// kvDestroyer is the part of a tensor the cache needs: the ability to free
// it.
//
// The interface exists so the eviction can be tested without the ONNX
// Runtime: the tensor type of the library cannot be built by hand (it is a
// cgo value), so a fake of this interface is what counts the destructions.
type kvDestroyer interface {
	Destroy() error
}

// kvDestroySet frees one cached set of tensors.
func kvDestroySet[T kvDestroyer](tensors []T) {
	for _, t := range tensors {
		_ = t.Destroy()
	}
}

// kvDestroyAll frees every cached set.
//
// It is what Close calls: the sets that were evicted before are already
// gone, so only what is left in the map has to be freed, and each tensor
// exactly once.
func kvDestroyAll[T kvDestroyer](tensors map[int][]T) {
	for _, set := range tensors {
		kvDestroySet(set)
	}
}

// kvTouch moves a batch size to the end of the order of use.
//
// The order of use is what decides who goes when the cache is full: the
// size nobody asked for in a while is the one that gets freed.
func kvTouch(order []int, batch int) []int {
	for i, size := range order {
		if size == batch {
			copy(order[i:], order[i+1:])
			order = order[:len(order)-1]
			break
		}
	}
	return append(order, batch)
}

// kvEvict frees the least recently used sets until there is room for one
// more, and returns the surviving order of use.
//
// The size that is being stored is never one of the ones freed: the caller
// puts it into the cache after the eviction, so the session never loses the
// tensors it is about to use.
//
// The tensor type is a parameter so the eviction can be exercised with a
// fake; in production it is ort.Value.
func kvEvict[T kvDestroyer](tensors map[int][]T, order []int, limit int) []int {
	if limit < 1 {
		limit = 1
	}
	for len(order) >= limit {
		oldest := order[0]
		copy(order, order[1:])
		order = order[:len(order)-1]
		kvDestroySet(tensors[oldest])
		delete(tensors, oldest)
	}
	return order
}
