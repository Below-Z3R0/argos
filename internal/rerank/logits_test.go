package rerank

// Tests of the shape handling of the logits tensor, without ONNX: the
// function is pure, so the guard can be checked for every wrong shape.

import (
	"strings"
	"testing"

	ort "github.com/yalue/onnxruntime_go"
)

// TestLogitWidthOneColumn: the shape the catalogue models export.
func TestLogitWidthOneColumn(t *testing.T) {
	width, err := logitWidth(ort.NewShape(4, 1), 4, 4)
	if err != nil {
		t.Fatal(err)
	}
	if width != 1 {
		t.Fatalf("width %d, want 1", width)
	}
}

// TestLogitWidthTwoColumns: a two-class head. The width is what says which
// element of the flat buffer belongs to which row.
func TestLogitWidthTwoColumns(t *testing.T) {
	width, err := logitWidth(ort.NewShape(4, 2), 8, 4)
	if err != nil {
		t.Fatal(err)
	}
	if width != 2 {
		t.Fatalf("width %d, want 2", width)
	}
}

// TestLogitWidthRejectsUnknownWidth: three columns are not a score head the
// module knows how to read. It has to say so instead of guessing.
func TestLogitWidthRejectsUnknownWidth(t *testing.T) {
	_, err := logitWidth(ort.NewShape(4, 3), 12, 4)
	if err == nil {
		t.Fatal("expected an error for a three-column output")
	}
	if !strings.Contains(err.Error(), "width") {
		t.Fatalf("err %v, want it to name the width", err)
	}
}

// TestLogitWidthRejectsShapeMismatch: the buffer and the shape the runtime
// reported disagree, so the module cannot know which row is which.
func TestLogitWidthRejectsShapeMismatch(t *testing.T) {
	_, err := logitWidth(ort.NewShape(4, 2), 4, 4)
	if err == nil {
		t.Fatal("expected an error when the shape does not match the buffer")
	}
	if !strings.Contains(err.Error(), "shape") {
		t.Fatalf("err %v, want it to name the shape", err)
	}
}

// TestLogitWidthRejectsRaggedBuffer: a buffer that is not a multiple of the
// number of pairs means a row is missing.
func TestLogitWidthRejectsRaggedBuffer(t *testing.T) {
	_, err := logitWidth(ort.NewShape(4, 1), 5, 4)
	if err == nil {
		t.Fatal("expected an error for a buffer that is not a multiple of the pairs")
	}
	if !strings.Contains(err.Error(), "values") {
		t.Fatalf("err %v, want it to name the number of values", err)
	}
}

// TestLogitWidthRejectsEmptyBatch: nothing to score is an error, not a
// division by zero.
func TestLogitWidthRejectsEmptyBatch(t *testing.T) {
	if _, err := logitWidth(ort.NewShape(0, 1), 0, 0); err == nil {
		t.Fatal("expected an error for an empty batch")
	}
}
