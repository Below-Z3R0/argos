package qdrant

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// This file holds the tests for the MEDIUM and LOW findings of bugs.md that
// were fixed in this pass. Each test names the finding it pins.

// BUG-M1 (MEDIUM): EnsurePayloadIndexes decided "this index already exists"
// by looking for the English words in the error message. That swallows a real
// error whose text happens to contain those words, and it fails a legitimate
// reindex when the server words it differently. The decision belongs to the
// gRPC code, not to the text.
//
// Fix: compare status.Code(err) with codes.AlreadyExists.
func TestEnsurePayloadIndexesOnlyToleratesAlreadyExists(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	// A server failure whose message contains "already exists" is NOT the
	// idempotent case: it has to reach the caller.
	f.indexErr = status.Error(codes.Internal, "index already exists but it is invalid")

	err := s.EnsurePayloadIndexes(ctx, "argos_test")
	if err == nil {
		t.Fatal("EnsurePayloadIndexes swallowed a server error because its text contained 'already exists'")
	}
	if !strings.Contains(err.Error(), "path") {
		t.Errorf("error does not name the field: %v", err)
	}
}
