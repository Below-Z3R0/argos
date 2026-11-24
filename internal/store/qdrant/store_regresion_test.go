package qdrant

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc"
)

// This file documents the behaviour of the findings in bugs.md. It was
// written to assert the buggy behaviour of the 2026-11-19 regression
// review; when each bug was fixed the assertion was inverted, so today
// every test pins the FIXED behaviour and fails if the bug comes back.
// The comment on each test says which finding it belongs to.

// namedVectorServer serves a collection whose only named vector is "text",
// not "dense". The collection exists; only the vector name is different.
type namedVectorServer struct {
	qdrant.UnimplementedCollectionsServer
	vectorName string
}

func (s *namedVectorServer) Get(_ context.Context, _ *qdrant.GetCollectionInfoRequest) (*qdrant.GetCollectionInfoResponse, error) {
	return &qdrant.GetCollectionInfoResponse{
		Result: &qdrant.CollectionInfo{
			Config: &qdrant.CollectionConfig{
				Params: &qdrant.CollectionParams{
					VectorsConfig: qdrant.NewVectorsConfigMap(map[string]*qdrant.VectorParams{
						s.vectorName: {Size: 512, Distance: qdrant.Distance_Cosine},
					}),
					SparseVectorsConfig: qdrant.NewSparseVectorsConfig(map[string]*qdrant.SparseVectorParams{
						"sparse": {Modifier: ptr(qdrant.Modifier_Idf)},
					}),
				},
			},
		},
	}, nil
}

func startNamedVectorStore(t *testing.T, vectorName string) *Store {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	qdrant.RegisterCollectionsServer(srv, &namedVectorServer{vectorName: vectorName})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	_, portStr, _ := net.SplitHostPort(lis.Addr().String())
	port, _ := strconv.Atoi(portStr)
	s, err := New("127.0.0.1", port)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// BUG-1 (MEDIUM): CollectionDim reports a collection that EXISTS but names
// its vector "text" as ErrCollectionNotFound. The sentinel promises "the
// collection is not there", so a caller cannot tell the two apart.
//
// Fixed: the collection exists, so the error is ErrCollectionSchema and NOT
// ErrCollectionNotFound.
func TestCollectionDimExistingCollectionWithOtherVectorNameIsNotCollectionNotFound(t *testing.T) {
	s := startNamedVectorStore(t, "text")

	dim, err := s.CollectionDim(context.Background(), "argos_exists")

	if dim != 0 {
		t.Errorf("dim = %d, want 0 alongside the error", dim)
	}
	if err == nil {
		t.Fatal("CollectionDim accepted a collection without a dense vector, want an error")
	}
	if errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("err = %v, want it NOT to be ErrCollectionNotFound: the collection exists", err)
	}
	if !errors.Is(err, ErrCollectionSchema) {
		t.Errorf("err = %v, want it to be ErrCollectionSchema", err)
	}
	if !strings.Contains(err.Error(), "no dense vector") {
		t.Errorf("error does not mention the vector name: %v", err)
	}
}

// BUG-2 (LOW): EnsureCollection told the user the collection "uses the old
// unnamed schema" when the collection is fine and only names its vector
// differently. The message pointed at the wrong fix.
//
// Fixed: the message names the vector the collection actually uses.
func TestEnsureCollectionWithOtherVectorNameNamesTheRealVector(t *testing.T) {
	s := startNamedVectorStore(t, "text")

	_, err := s.EnsureCollection(context.Background(), "argos_exists", 512, "")

	if err == nil {
		t.Fatal("EnsureCollection accepted a collection without a dense vector, want an error")
	}
	if !strings.Contains(err.Error(), "text") {
		t.Errorf("the error does not name the vector the collection uses: %v", err)
	}
	if strings.Contains(err.Error(), "unnamed") {
		t.Errorf("the error blames the unnamed schema for a named collection: %v", err)
	}
}

// BUG-3 (MEDIUM): Upsert panics when the payload holds a type Qdrant cannot
// encode, instead of returning an error. A panic in the indexer or in the
// daemon takes the process down.
//
// When the bug is fixed this test must fail: Upsert will return an error
// instead of panicking.
func TestUpsertReturnsErrorOnUnsupportedPayloadType(t *testing.T) {
	s, f := startFake(t)
	f.seed("argos_test", 512, true)

	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("Upsert panicked instead of returning an error: %v", r)
			}
		}()
		err = s.Upsert(context.Background(), "argos_test", []Point{{
			ID:      "11111111-1111-1111-1111-111111111111",
			Vector:  []float32{0.1},
			Payload: map[string]any{"when": struct{ Y int }{2026}},
		}})
	}()

	if err == nil {
		t.Fatal("Upsert accepted a payload type Qdrant cannot encode, want an error")
	}
	if !strings.Contains(err.Error(), "payload") {
		t.Errorf("error does not say what failed: %v", err)
	}
}

// BUG-4 (MEDIUM): filterFor could only express a keyword equality, but
// EnsurePayloadIndexes registers "mtime" as an integer field. An integer
// field was not reachable through the only filter the store offers.
//
// Fixed: a filter on an integer field carries an integer match.
func TestFilterForExpressesIntegerFields(t *testing.T) {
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
		t.Errorf("the match does not carry the integer: %v", fc.GetMatch())
	}
	if fc.GetMatch().GetKeyword() != "" {
		t.Errorf("the match still carries a keyword: %v", fc.GetMatch())
	}
}

// BUG-5 (LOW): payloadOf kept only the string items of a list, so a list of
// numbers came back empty.
//
// Fixed: every item keeps its type.
func TestPayloadOfKeepsNonStringListItems(t *testing.T) {
	in := map[string]*qdrant.Value{
		"nums": qdrant.NewValueFromList(
			qdrant.NewValueInt(1),
			qdrant.NewValueInt(2),
			qdrant.NewValueInt(3),
		),
	}

	out := payloadOf(in)

	got, ok := out["nums"].([]any)
	if !ok {
		t.Fatalf("nums is %T, want a list", out["nums"])
	}
	if len(got) != 3 {
		t.Fatalf("got %d items, want 3", len(got))
	}
	for i, want := range []any{int64(1), int64(2), int64(3)} {
		if got[i] != want {
			t.Errorf("item %d = %v (%T), want %v", i, got[i], got[i], want)
		}
	}
}
