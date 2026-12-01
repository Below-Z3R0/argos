package embed

import (
	"errors"
	"reflect"
	"testing"
)

// errFake is the error a failing forward pass returns in these tests.
var errFake = errors.New("fake forward pass failure")

// This file holds the pure tests of the batch grouping: no model, no
// runtime, no tokenizer.
//
// They pin the property that makes batch=N equivalent to batch=1 for this
// export: the rows that share a forward pass share a width, so there is no
// padding at all. The export quantizes dynamically, so the scales are
// computed over the whole tensor: a padded row changes the vector of the
// rows next to it, and the change is silent. See bugs.md, the CRÍTICO.

// rowsWithWidths builds rows with the given token counts. The token ids are
// distinctive per row, so a reordering would show up in the vectors.
func rowsWithWidths(widths ...int) [][]int64 {
	rows := make([][]int64, len(widths))
	for i, w := range widths {
		row := make([]int64, w)
		for j := range row {
			row[j] = int64(i*100 + j)
		}
		rows[i] = row
	}
	return rows
}

// groupWidths returns the token count of every row of a group.
func groupWidths(group [][]int64) []int {
	out := make([]int, len(group))
	for i, row := range group {
		out[i] = len(row)
	}
	return out
}

// TestGroupByLengthGroupsRowsByWidth pins the grouping itself: rows of
// equal width land in the same group, and the groups come out sorted by
// width.
func TestGroupByLengthGroupsRowsByWidth(t *testing.T) {
	rows := rowsWithWidths(1, 5, 1, 12, 5)
	got := groupByLength(rows)
	want := [][]int{{0, 2}, {1, 4}, {3}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
}

// TestEmbedGroupedKeepsTheOrderOfTheInput is the pure version of the
// padding regression: a batch with mixed widths has to come back in the
// order of the input, with the same vectors it would have if every row had
// been embedded on its own.
func TestEmbedGroupedKeepsTheOrderOfTheInput(t *testing.T) {
	rows := rowsWithWidths(1, 5, 1, 12, 5)
	var calls [][]int
	embed := func(group [][]int64) ([][]float32, error) {
		calls = append(calls, groupWidths(group))
		vecs := make([][]float32, len(group))
		for i, row := range group {
			vecs[i] = []float32{float32(row[0]), float32(len(row))}
		}
		return vecs, nil
	}

	got, err := embedGrouped(rows, embed)
	if err != nil {
		t.Fatalf("embed grouped: %v", err)
	}
	if len(got) != len(rows) {
		t.Fatalf("got %d vectors, want %d", len(got), len(rows))
	}

	// The vector of a row is the one it would get embedded on its own.
	for i, row := range rows {
		want := []float32{float32(row[0]), float32(len(row))}
		if !reflect.DeepEqual(got[i], want) {
			t.Errorf("vector %d is %v, want %v", i, got[i], want)
		}
	}

	// One forward pass per distinct width, and never a mixed-width one.
	if len(calls) != 3 {
		t.Fatalf("got %d forward passes, want 3 (one per distinct width): %v", len(calls), calls)
	}
	for _, widths := range calls {
		for _, w := range widths {
			if w != widths[0] {
				t.Errorf("a forward pass mixed widths: %v", widths)
			}
		}
	}
}

// TestEmbedGroupedRejectsAWrongVectorCount guards the reassembly: a group
// that comes back with the wrong number of vectors is an error, not a
// silent misplacement.
func TestEmbedGroupedRejectsAWrongVectorCount(t *testing.T) {
	rows := rowsWithWidths(1, 5)
	embed := func(group [][]int64) ([][]float32, error) {
		return make([][]float32, len(group)-1), nil
	}
	if _, err := embedGrouped(rows, embed); err == nil {
		t.Fatal("a group with a wrong vector count was accepted")
	}
}

// TestEmbedGroupedPropagatesTheError checks that a failing forward pass
// stops the whole batch instead of returning half the vectors.
func TestEmbedGroupedPropagatesTheError(t *testing.T) {
	rows := rowsWithWidths(1, 5, 1, 12, 5)
	embed := func(group [][]int64) ([][]float32, error) {
		return nil, errFake
	}
	if _, err := embedGrouped(rows, embed); err != errFake {
		t.Fatalf("got error %v, want %v", err, errFake)
	}
}

// TestGroupByLengthNeverMixesWidths pins the invariant that makes the
// whole thing work: a group holds rows of a single width, so the tensor
// built from it is exact and needs no padding.
//
// It is the pure half of the padding regression. The model half lives in
// ort_batch_test.go, where the batch=1 vs batch=N comparison is measured
// against the real model.
func TestGroupByLengthNeverMixesWidths(t *testing.T) {
	rows := rowsWithWidths(1, 5, 1, 12, 5, 12, 3)
	for _, group := range groupByLength(rows) {
		width := len(rows[group[0]])
		for _, idx := range group {
			if len(rows[idx]) != width {
				t.Fatalf("group %v mixes widths: row %d has %d tokens, row %d has %d",
					group, idx, len(rows[idx]), group[0], width)
			}
		}
	}
}
