package qdrant

import (
	"context"
	"strings"
	"testing"

	"github.com/qdrant/go-client/qdrant"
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

// BUG-M6 (MEDIUM): filterFor could only build keyword matches, but the store
// indexes "mtime" as an integer. A keyword match against an integer payload
// returns zero results and no error, so a filter on a date silently found
// nothing.
//
// Fix: the filter builder knows the payload schema and emits an integer
// match for integer fields.
func TestFilterForUsesAnIntegerMatchForIntegerFields(t *testing.T) {
	flt, err := filterFor(map[string]string{"mtime": "1700000000"})
	if err != nil {
		t.Fatalf("filterFor: %v", err)
	}

	must := flt.GetMust()
	if len(must) != 1 {
		t.Fatalf("got %d conditions, want 1", len(must))
	}
	fc := must[0].GetField()
	if fc == nil {
		t.Fatal("the condition is not a field match")
	}
	if fc.GetMatch().GetInteger() != 1700000000 {
		t.Errorf("the match is not an integer match: %v", fc.GetMatch())
	}
	if fc.GetMatch().GetKeyword() != "" {
		t.Errorf("the match still carries a keyword: %v", fc.GetMatch())
	}
}

// BUG-M6d: a field the store does not index has no known type, so the filter
// carries both matches: the payload may hold it as a string or as a number.
func TestFilterForTriesBothTypesForUnknownFields(t *testing.T) {
	flt, err := filterFor(map[string]string{"tokens": "42"})
	if err != nil {
		t.Fatalf("filterFor: %v", err)
	}
	group := flt.GetMust()[0].GetFilter()
	if group == nil {
		t.Fatal("the condition is not a group of alternatives")
	}
	alts := group.GetShould()
	if len(alts) != 2 {
		t.Fatalf("got %d alternatives, want 2", len(alts))
	}
	if alts[0].GetField().GetMatch().GetKeyword() != "42" {
		t.Errorf("the first alternative is not the keyword match: %v", alts[0])
	}
	if alts[1].GetField().GetMatch().GetInteger() != 42 {
		t.Errorf("the second alternative is not the integer match: %v", alts[1])
	}
}

// BUG-M6b: a keyword field keeps its keyword match.
func TestFilterForKeepsKeywordMatchesForKeywordFields(t *testing.T) {
	flt, err := filterFor(map[string]string{"lang": "es"})
	if err != nil {
		t.Fatalf("filterFor: %v", err)
	}
	fc := flt.GetMust()[0].GetField()
	if fc.GetMatch().GetKeyword() != "es" {
		t.Errorf("the match is not a keyword match: %v", fc.GetMatch())
	}
}

// BUG-M6c: a filter on an integer field with a value that is not an integer
// is an error, not a filter that matches nothing.
func TestFilterForRejectsANonIntegerForAnIntegerField(t *testing.T) {
	if _, err := filterFor(map[string]string{"mtime": "not-a-number"}); err == nil {
		t.Fatal("filterFor accepted a non-integer for an integer field, want an error")
	}
}

// BUG-M7 (MEDIUM): EnsureCollection accepted a collection whose dense vector
// uses another distance metric. The whole pipeline assumes cosine, so every
// score of such a collection means something else, and nothing said so.
//
// Fix: the metric and the sparse modifier are part of the schema the store
// verifies.
func TestEnsureCollectionRejectsAnotherDistanceMetric(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seedWithMetric("argos_euclid", 512, qdrant.Distance_Euclid)

	_, err := s.EnsureCollection(ctx, "argos_euclid", 512, "int8")
	if err == nil {
		t.Fatal("EnsureCollection accepted a collection with another metric, want an error")
	}
	if !strings.Contains(err.Error(), "Euclid") {
		t.Errorf("the error does not name the metric found: %v", err)
	}
}

// BUG-M7b: the sparse vector without the IDF modifier is not the sparse
// vector this index describes either.
func TestEnsureCollectionRejectsASparseVectorWithoutIDF(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seedWithoutIDF("argos_noidf", 512)

	_, err := s.EnsureCollection(ctx, "argos_noidf", 512, "int8")
	if err == nil {
		t.Fatal("EnsureCollection accepted a sparse vector without the IDF modifier, want an error")
	}
	if !strings.Contains(err.Error(), "modifier") {
		t.Errorf("the error does not name the modifier: %v", err)
	}
}

// BUG-M8 (MEDIUM): the in-process fake stored any point id, while the real
// Qdrant parses it as a UUID and answers InvalidArgument when it cannot.
// The contract tests used ids like "id-1" that no production upsert could
// ever store, so the whole suite passed green with ids the server rejects.
//
// Fix: the fake rejects the ids the server rejects.
func TestTheFakeRejectsThePointIDsTheServerRejects(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	err := s.Upsert(ctx, "argos_test", []Point{{
		ID:      "id-1",
		Vector:  []float32{0.1},
		Payload: map[string]any{"path": "a.md"},
	}})
	if err == nil {
		t.Fatal("the fake accepted a point id the server rejects, want an error")
	}
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("the error is not InvalidArgument: %v", err)
	}
	if !strings.Contains(err.Error(), "id-1") {
		t.Errorf("the error does not name the id: %v", err)
	}
}

// BUG-M8b: the ids the production pipeline produces are UUIDs, and those
// the fake accepts.
func TestTheFakeAcceptsUUIDPointIDs(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	id := "11111111-1111-1111-1111-111111111111"
	if err := s.Upsert(ctx, "argos_test", []Point{{
		ID:     id,
		Vector: []float32{0.1},
	}}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if got := f.pointCount("argos_test"); got != 1 {
		t.Errorf("got %d points, want 1", got)
	}
}

// BUG-L10 (LOW): Health only asked whether a collection that does not exist
// existed. It proved the server answers, but nothing of the store, and the
// name of the probe read like a resource the system owns.
//
// Fix: Health asks the server for its collections, so the call exercises the
// collections service itself, and a failure reaches the caller.
func TestHealthReportsTheServerFailure(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.listErr = status.Error(codes.Unavailable, "boom")

	err := s.Health(ctx)
	if err == nil {
		t.Fatal("Health reported a broken server as healthy")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("the error lost the cause: %v", err)
	}
}

// BUG-L10b: a server that answers is healthy, and Health needs no
// collection to exist.
func TestHealthIsGreenOnALiveServer(t *testing.T) {
	s, _ := startFake(t)
	if err := s.Health(context.Background()); err != nil {
		t.Errorf("Health: %v", err)
	}
}

// BUG-L13 (LOW): EnsureCollection accepted a collection whose dense vector
// reports dimension 0, while CollectionDim rejected the very same
// collection. The two methods disagreed about one collection.
//
// Fix: EnsureCollection rejects it too, with the same reason.
func TestEnsureCollectionRejectsADimensionOfZero(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_zero", 0, true)

	_, err := s.EnsureCollection(ctx, "argos_zero", 512, "int8")
	if err == nil {
		t.Fatal("EnsureCollection accepted a collection that reports dimension 0, want an error")
	}
	if !strings.Contains(err.Error(), "dimension 0") {
		t.Errorf("the error does not name the problem: %v", err)
	}
}

// BUG-M3 (MEDIUM): the filter of a hybrid search has to be in three places:
// Qdrant applies the filter of the fusion query before the fusion, so it
// does not filter the fused result, and each prefetch needs it so the leg
// retrieves only what matches.
//
// This test pins the three places, so nobody removes one of them.
func TestSearchHybridFiltersEveryLegAndTheFusion(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if _, err := s.SearchHybrid(ctx, "argos_test", []float32{0.1}, []uint32{3}, []float32{0.9}, 4, map[string]string{"lang": "es"}); err != nil {
		t.Fatalf("SearchHybrid: %v", err)
	}
	req := f.queryReqs[0]
	if len(req.GetPrefetch()) != 2 {
		t.Fatalf("got %d prefetches, want 2", len(req.GetPrefetch()))
	}
	for i, p := range req.GetPrefetch() {
		if p.GetFilter() == nil {
			t.Errorf("prefetch %d carries no filter", i)
		}
	}
	if req.GetFilter() == nil {
		t.Error("the fusion query carries no filter")
	}
}

// BUG-L9 (LOW): the in-process fake implements the RPCs the Store uses and
// leaves the rest Unimplemented on purpose. QueryBatch is one of those: the
// Store does not call it, and if it ever starts, the test has to fail in
// voice high instead of passing against a double that answers whatever.
//
// Fix: the guard is pinned by a test, so it cannot be closed by accident.
func TestTheFakeLeavesQueryBatchUnimplementedOnPurpose(t *testing.T) {
	s, _ := startFake(t)
	ctx := context.Background()

	// The fake speaks gRPC, so the call goes through the real client and
	// lands on the unimplemented RPC.
	_, err := s.client.GetPointsClient().QueryBatch(ctx, &qdrant.QueryBatchPoints{
		CollectionName: "argos_test",
		QueryPoints: []*qdrant.QueryPoints{
			{Query: qdrant.NewQueryDense([]float32{0.1})},
		},
	})
	if err == nil {
		t.Fatal("the fake answered a QueryBatch, want Unimplemented")
	}
	if status.Code(err) != codes.Unimplemented {
		t.Errorf("the error is not Unimplemented: %v", err)
	}
}
