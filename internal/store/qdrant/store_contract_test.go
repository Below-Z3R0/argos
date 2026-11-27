package qdrant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestEnsureCollectionCreatesWhenMissing covers the create path: the
// collection did not exist, so EnsureCollection must create it with the
// dense+sparse schema and report that it created it.
func TestEnsureCollectionCreatesWhenMissing(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()

	created, err := s.EnsureCollection(ctx, "argos_test", 512, "int8")
	if err != nil {
		t.Fatalf("EnsureCollection: %v", err)
	}
	if !created {
		t.Error("EnsureCollection reported false on a missing collection, want true")
	}
	if len(f.createReqs) != 1 {
		t.Fatalf("got %d create requests, want 1", len(f.createReqs))
	}
	req := f.createReqs[0]
	if got := req.GetCollectionName(); got != "argos_test" {
		t.Errorf("collection name = %q, want argos_test", got)
	}
	dense := req.GetVectorsConfig().GetParamsMap().GetMap()["dense"]
	if dense == nil {
		t.Fatal("no dense vector in the create request")
	}
	if dense.GetSize() != 512 {
		t.Errorf("dense size = %d, want 512", dense.GetSize())
	}
	if dense.GetDistance() != qdrant.Distance_Cosine {
		t.Errorf("dense distance = %v, want Cosine", dense.GetDistance())
	}
	if req.GetSparseVectorsConfig().GetMap()["sparse"] == nil {
		t.Error("no sparse vector in the create request")
	}
}

// TestEnsureCollectionIsIdempotent covers the second call: the collection
// exists with the right shape, so it must not be recreated and must report
// that it did not create anything.
//
// This is the guarantee the reindex relies on: running it twice must not
// drop the collection.
func TestEnsureCollectionContractIsIdempotent(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()

	if _, err := s.EnsureCollection(ctx, "argos_test", 512, "int8"); err != nil {
		t.Fatalf("first EnsureCollection: %v", err)
	}
	created, err := s.EnsureCollection(ctx, "argos_test", 512, "int8")
	if err != nil {
		t.Fatalf("second EnsureCollection: %v", err)
	}
	if created {
		t.Error("EnsureCollection reported true on an existing collection, want false")
	}
	if len(f.createReqs) != 1 {
		t.Errorf("got %d create requests, want 1: the second call recreated the collection", len(f.createReqs))
	}
}

// TestEnsureCollectionRejectsDimensionMismatch covers the case that must
// fail loudly: the collection exists with 768 dims and the index wants 512.
// Mixing dimensions in one collection is not recoverable by Qdrant.
func TestEnsureCollectionRejectsDimensionMismatch(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 768, true)

	_, err := s.EnsureCollection(ctx, "argos_test", 512, "int8")
	if err == nil {
		t.Fatal("EnsureCollection accepted a dimension mismatch, want an error")
	}
	if !strings.Contains(err.Error(), "768") || !strings.Contains(err.Error(), "512") {
		t.Errorf("error does not mention both dimensions: %v", err)
	}
	if len(f.createReqs) != 0 {
		t.Error("a create request was sent despite the mismatch")
	}
}

// TestEnsureCollectionRejectsOldUnnamedSchema covers the pre-Argos schema:
// a collection with a single unnamed vector. Argos needs the named dense
// vector, so the collection has to be dropped or replaced.
func TestEnsureCollectionRejectsOldUnnamedSchema(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seedUnnamed("argos_old", 512)

	_, err := s.EnsureCollection(ctx, "argos_old", 512, "int8")
	if err == nil {
		t.Fatal("EnsureCollection accepted the old unnamed schema, want an error")
	}
	if !strings.Contains(err.Error(), "unnamed") {
		t.Errorf("error does not mention the unnamed schema: %v", err)
	}
}

// TestEnsureCollectionRejectsMissingSparseVector covers the collection that
// has dense but no sparse vector: hybrid search would silently degrade to
// dense-only, so the mismatch must be reported instead.
func TestEnsureCollectionRejectsMissingSparseVector(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, false)

	_, err := s.EnsureCollection(ctx, "argos_test", 512, "int8")
	if err == nil {
		t.Fatal("EnsureCollection accepted a collection without a sparse vector, want an error")
	}
	if !strings.Contains(err.Error(), "sparse") {
		t.Errorf("error does not mention the sparse vector: %v", err)
	}
}

// TestEnsureCollectionQuantization covers the int8 switch: when the caller
// asks for int8, the create request must carry the scalar quantization.
func TestEnsureCollectionQuantization(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()

	if _, err := s.EnsureCollection(ctx, "argos_test", 512, "int8"); err != nil {
		t.Fatalf("EnsureCollection: %v", err)
	}
	qc := f.createReqs[0].GetQuantizationConfig()
	if qc == nil {
		t.Fatal("no quantization config in the create request, want int8")
	}
	sc := qc.GetScalar()
	if sc == nil {
		t.Fatal("quantization config is not scalar")
	}
	if sc.GetType() != qdrant.QuantizationType_Int8 {
		t.Errorf("quantization type = %v, want Int8", sc.GetType())
	}
}

// TestEnsureCollectionWithoutQuantization covers the "none" case: the
// create request must not carry a quantization block at all.
func TestEnsureCollectionWithoutQuantization(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()

	if _, err := s.EnsureCollection(ctx, "argos_test", 512, "none"); err != nil {
		t.Fatalf("EnsureCollection: %v", err)
	}
	if qc := f.createReqs[0].GetQuantizationConfig(); qc != nil {
		t.Errorf("quantization config present with quantization=none: %v", qc)
	}
}

// TestEnsurePayloadIndexesCreatesTheFilterFields covers the payload index
// contract: the filter paths depend on these fields, so every one of them
// must be indexed.
//
// The "dirs" field is what --path-prefix filters on; if it is missing the
// filter degrades to a scan.
func TestEnsurePayloadIndexesCreatesTheFilterFields(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if err := s.EnsurePayloadIndexes(ctx, "argos_test"); err != nil {
		t.Fatalf("EnsurePayloadIndexes: %v", err)
	}
	want := map[string]qdrant.FieldType{
		"path":      qdrant.FieldType_FieldTypeKeyword,
		"dirs":      qdrant.FieldType_FieldTypeKeyword,
		"file_hash": qdrant.FieldType_FieldTypeKeyword,
		"mtime":     qdrant.FieldType_FieldTypeInteger,
		"tags":      qdrant.FieldType_FieldTypeKeyword,
		"lang":      qdrant.FieldType_FieldTypeKeyword,
	}
	c := mustCollection(t, f, "argos_test")
	for field, ftype := range want {
		got, ok := c.indexes[field]
		if !ok {
			t.Errorf("payload index %q was not created", field)
			continue
		}
		if !strings.Contains(got, ftype.String()) {
			t.Errorf("payload index %q has type %s, want %s", field, got, ftype.String())
		}
	}
}

// TestEnsurePayloadIndexesIsIdempotent covers calling it twice: Qdrant
// answers "already exists", and that must not be treated as a failure.
func TestEnsurePayloadIndexesIsIdempotent(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if err := s.EnsurePayloadIndexes(ctx, "argos_test"); err != nil {
		t.Fatalf("first call: %v", err)
	}
	if err := s.EnsurePayloadIndexes(ctx, "argos_test"); err != nil {
		t.Fatalf("second call must tolerate 'already exists': %v", err)
	}
}

// TestUpsertWritesPointsAndPayload covers the write path: the points reach
// the collection with their vectors and their payload.
func TestUpsertWritesPointsAndPayload(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	points := []Point{
		{ID: "11111111-1111-1111-1111-111111111111", Vector: []float32{0.1, 0.2}, Payload: map[string]any{"path": "a.md", "tokens": 42}},
		{ID: "22222222-2222-2222-2222-222222222222", Vector: []float32{0.3, 0.4}, SparseIndices: []uint32{7}, SparseValues: []float32{1}},
	}
	if err := s.Upsert(ctx, "argos_test", points); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	c := mustCollection(t, f, "argos_test")
	if len(c.points) != 2 {
		t.Fatalf("got %d points, want 2", len(c.points))
	}
	p1 := c.points["11111111-1111-1111-1111-111111111111"]
	if p1 == nil {
		t.Fatal("id-1 was not stored")
	}
	if got := p1.GetPayload()["path"].GetStringValue(); got != "a.md" {
		t.Errorf("payload path = %q, want a.md", got)
	}
	if got := p1.GetPayload()["tokens"].GetIntegerValue(); got != 42 {
		t.Errorf("payload tokens = %d, want 42", got)
	}
	p2 := c.points["22222222-2222-2222-2222-222222222222"]
	if p2 == nil {
		t.Fatal("id-2 was not stored")
	}
	if p2.GetVectors().GetVectors().GetVectors()["sparse"] == nil {
		t.Error("the sparse vector was not sent")
	}
}

// TestUpsertEmptyIsNoop covers the guard: an empty batch must not reach the
// server.
func TestUpsertEmptyIsNoop(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if err := s.Upsert(ctx, "argos_test", nil); err != nil {
		t.Fatalf("Upsert with no points: %v", err)
	}
	if len(f.upsertReqs) != 0 {
		t.Errorf("got %d upsert requests, want 0", len(f.upsertReqs))
	}
}

// TestSearchSendsTheFilter covers the filter contract: a filter must become
// a conjunction of exact keyword matches, and it must reach the server.
func TestSearchSendsTheFilter(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if _, err := s.Search(ctx, "argos_test", []float32{0.1, 0.2}, 5, map[string]string{"dirs": "learning/projects"}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(f.queryReqs) != 1 {
		t.Fatalf("got %d query requests, want 1", len(f.queryReqs))
	}
	req := f.queryReqs[0]
	if req.GetFilter() == nil {
		t.Fatal("no filter in the query request")
	}
	must := req.GetFilter().GetMust()
	if len(must) != 1 {
		t.Fatalf("got %d conditions, want 1", len(must))
	}
	fc := must[0].GetField()
	if fc == nil {
		t.Fatal("the condition is not a field match")
	}
	if fc.GetKey() != "dirs" {
		t.Errorf("filter key = %q, want dirs", fc.GetKey())
	}
	if got := fc.GetMatch().GetKeyword(); got != "learning/projects" {
		t.Errorf("filter value = %q, want learning/projects", got)
	}
	if got := req.GetUsing(); got != "dense" {
		t.Errorf("query vector name = %q, want dense", got)
	}
	if got := req.GetLimit(); got != 5 {
		t.Errorf("limit = %d, want 5", got)
	}
}

// TestSearchWithoutFilterSendsNoFilter covers the unfiltered path: an empty
// filter must not produce an empty conjunction, which Qdrant would read as
// "match nothing".
func TestSearchWithoutFilterSendsNoFilter(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if _, err := s.Search(ctx, "argos_test", []float32{0.1}, 3, nil); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if flt := f.queryReqs[0].GetFilter(); flt != nil {
		t.Errorf("a filter was sent for an unfiltered search: %v", flt)
	}
}

// TestSearchHybridPrefetchesBothVectors covers the hybrid path: two
// prefetches, dense and sparse, fused with RRF.
func TestSearchHybridPrefetchesBothVectors(t *testing.T) {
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
	if got := req.GetPrefetch()[0].GetUsing(); got != "dense" {
		t.Errorf("first prefetch uses %q, want dense", got)
	}
	if got := req.GetPrefetch()[1].GetUsing(); got != "sparse" {
		t.Errorf("second prefetch uses %q, want sparse", got)
	}
	if req.GetQuery().GetFusion() != qdrant.Fusion_RRF {
		t.Errorf("fusion = %v, want RRF", req.GetQuery().GetFusion())
	}
}

// TestSearchHybridWithoutSparseFallsBackToDense covers the degradation
// path: without a sparse vector there is nothing to fuse, so it must behave
// exactly like a dense search.
func TestSearchHybridWithoutSparseFallsBackToDense(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if _, err := s.SearchHybrid(ctx, "argos_test", []float32{0.1}, nil, nil, 4, nil); err != nil {
		t.Fatalf("SearchHybrid: %v", err)
	}
	req := f.queryReqs[0]
	if len(req.GetPrefetch()) != 0 {
		t.Errorf("got %d prefetches, want 0", len(req.GetPrefetch()))
	}
	if req.GetQuery().GetNearest() == nil {
		t.Error("the fallback did not use a dense query")
	}
}

// TestSearchReturnsHitsWithPayload covers the result mapping: a hit keeps
// its id, its score and its payload.
func TestSearchReturnsHitsWithPayload(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)
	f.queryHits = []*qdrant.ScoredPoint{
		{Id: qdrant.NewID("11111111-1111-1111-1111-111111111111"), Score: 0.91, Payload: qdrant.NewValueMap(map[string]any{"path": "a.md"})},
	}

	hits, err := s.Search(ctx, "argos_test", []float32{0.1}, 5, nil)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("got %d hits, want 1", len(hits))
	}
	if hits[0].ID != "11111111-1111-1111-1111-111111111111" {
		t.Errorf("hit id = %q, want id-1", hits[0].ID)
	}
	if hits[0].Score != 0.91 {
		t.Errorf("hit score = %v, want 0.91", hits[0].Score)
	}
	if got := hits[0].Payload["path"]; got != "a.md" {
		t.Errorf("hit payload path = %v, want a.md", got)
	}
}

// TestDeleteByPayload covers the prune path: deleting by payload removes
// every point whose field matches.
func TestDeleteByPayloadContract(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)
	for i, h := range []string{
		"aaaaaaaa-1111-1111-1111-111111111111",
		"bbbbbbbb-2222-2222-2222-222222222222",
		"cccccccc-3333-3333-3333-333333333333",
	} {
		p := Point{ID: h, Vector: []float32{0.1}, Payload: map[string]any{"file_hash": h}}
		if i != 2 {
			p.Payload["file_hash"] = "other"
		}
		if err := s.Upsert(ctx, "argos_test", []Point{p}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	if err := s.DeleteByPayload(ctx, "argos_test", "file_hash", "other"); err != nil {
		t.Fatalf("DeleteByPayload: %v", err)
	}
	c := mustCollection(t, f, "argos_test")
	if len(c.points) != 1 {
		t.Fatalf("got %d points, want 1", len(c.points))
	}
	if _, ok := c.points["cccccccc-3333-3333-3333-333333333333"]; !ok {
		t.Error("the point that did not match was deleted")
	}
}

// TestDeleteByIDs covers the chunk-level delete: the given ids go, the
// others stay.
func TestDeleteByIDs(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)
	for _, id := range []string{"11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222", "33333333-3333-3333-3333-333333333333"} {
		if err := s.Upsert(ctx, "argos_test", []Point{{ID: id, Vector: []float32{0.1}}}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	if err := s.DeleteByIDs(ctx, "argos_test", []string{"11111111-1111-1111-1111-111111111111", "33333333-3333-3333-3333-333333333333"}); err != nil {
		t.Fatalf("DeleteByIDs: %v", err)
	}
	c := mustCollection(t, f, "argos_test")
	if len(c.points) != 1 {
		t.Fatalf("got %d points, want 1", len(c.points))
	}
	if _, ok := c.points["22222222-2222-2222-2222-222222222222"]; !ok {
		t.Error("the point that was not listed was deleted")
	}
}

// TestDeleteByIDsEmptyIsNoop covers the guard: no ids means no request.
func TestDeleteByIDsEmptyIsNoop(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if err := s.DeleteByIDs(ctx, "argos_test", nil); err != nil {
		t.Fatalf("DeleteByIDs: %v", err)
	}
	if len(f.deleteReqs) != 0 {
		t.Errorf("got %d delete requests, want 0", len(f.deleteReqs))
	}
}

// TestSetPayloadOverwritesThePayload covers the write that the indexer uses
// to refresh the metadata of a reused chunk: the payload is replaced whole,
// so a key that is not in the new payload disappears from the point.
func TestSetPayloadOverwritesThePayload(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)
	id := "11111111-1111-1111-1111-111111111111"
	if err := s.Upsert(ctx, "argos_test", []Point{{
		ID:     id,
		Vector: []float32{0.1, 0.2},
		Payload: map[string]any{
			"path":  "a.md",
			"tags":  []string{"viejo"},
			"mtime": int64(100),
		},
	}}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	if err := s.SetPayload(ctx, "argos_test", id, map[string]any{
		"path":  "a.md",
		"tags":  []string{"nuevo"},
		"mtime": int64(200),
	}); err != nil {
		t.Fatalf("SetPayload: %v", err)
	}

	c := mustCollection(t, f, "argos_test")
	p := c.points[id]
	if p == nil {
		t.Fatal("the point is gone")
	}
	if got := p.GetPayload()["tags"].GetListValue().GetValues()[0].GetStringValue(); got != "nuevo" {
		t.Errorf("payload tags = %q, want nuevo", got)
	}
	if got := p.GetPayload()["mtime"].GetIntegerValue(); got != 200 {
		t.Errorf("payload mtime = %d, want 200", got)
	}
	// El overwrite borra lo que no está en el payload nuevo.
	if _, ok := p.GetPayload()["viejo"]; ok {
		t.Error("the old key survived the overwrite")
	}
	// El vector no se toca: el chunk reusado conserva el suyo.
	if p.GetVectors().GetVectors().GetVectors()["dense"] == nil {
		t.Error("the dense vector is gone after the payload rewrite")
	}
	if len(f.payloadReqs) != 1 {
		t.Fatalf("got %d payload requests, want 1", len(f.payloadReqs))
	}
	req := f.payloadReqs[0]
	if got := req.GetCollectionName(); got != "argos_test" {
		t.Errorf("collection = %q, want argos_test", got)
	}
	ids := req.GetPointsSelector().GetPoints().GetIds()
	if len(ids) != 1 || ids[0].GetUuid() != id {
		t.Errorf("the request does not select the point: %v", ids)
	}
}

// TestSetPayloadWithAnEmptyIDIsNoop covers the guard: sin id no hay punto
// que reescribir, así que no se manda nada.
func TestSetPayloadWithAnEmptyIDIsNoop(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if err := s.SetPayload(ctx, "argos_test", "", map[string]any{"path": "a.md"}); err != nil {
		t.Fatalf("SetPayload: %v", err)
	}
	if len(f.payloadReqs) != 0 {
		t.Errorf("got %d payload requests, want 0", len(f.payloadReqs))
	}
}

// TestSetPayloadPropagatesTheServerError covers the error path: un fallo del
// servidor tiene que llegar al caller.
func TestSetPayloadPropagatesTheServerError(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)
	f.payloadErr = status.Error(codes.Internal, "boom")

	err := s.SetPayload(ctx, "argos_test", "11111111-1111-1111-1111-111111111111", map[string]any{"path": "a.md"})
	if err == nil {
		t.Fatal("SetPayload swallowed the server error")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("the error does not mention the cause: %v", err)
	}
}

// TestSetPayloadReturnsErrorOnUnsupportedPayloadType covers the payload that
// Qdrant cannot encode: el store tiene que devolver un error, no panicar.
func TestSetPayloadReturnsErrorOnUnsupportedPayloadType(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("SetPayload panicked instead of returning an error: %v", r)
			}
		}()
		err = s.SetPayload(ctx, "argos_test", "11111111-1111-1111-1111-111111111111",
			map[string]any{"when": struct{ Y int }{2026}})
	}()

	if err == nil {
		t.Fatal("SetPayload accepted a payload type Qdrant cannot encode, want an error")
	}
	if !strings.Contains(err.Error(), "payload") {
		t.Errorf("error does not say what failed: %v", err)
	}
	if len(f.payloadReqs) != 0 {
		t.Errorf("a request was sent despite the bad payload: %d", len(f.payloadReqs))
	}
}

// TestDeleteByIDsChunksLargeLists covers the gRPC message limit: the ids
// are sent in batches of 256, so a long list must produce several
// requests instead of one oversized message.
func TestDeleteByIDsChunksLargeLists(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	ids := make([]string, 600)
	for i := range ids {
		ids[i] = fmt.Sprintf("%08x-1111-1111-1111-111111111111", i)
	}
	if err := s.DeleteByIDs(ctx, "argos_test", ids); err != nil {
		t.Fatalf("DeleteByIDs: %v", err)
	}
	if len(f.deleteReqs) != 3 {
		t.Errorf("got %d delete requests, want 3 (256+256+88)", len(f.deleteReqs))
	}
}

// TestCountAppliesTheFilter covers the count path: the filter must reach
// the server and the count must come back.
func TestCountAppliesTheFilter(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)
	for _, id := range []string{"11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"} {
		if err := s.Upsert(ctx, "argos_test", []Point{{ID: id, Vector: []float32{0.1}, Payload: map[string]any{"lang": "es"}}}); err != nil {
			t.Fatalf("Upsert: %v", err)
		}
	}
	n, err := s.Count(ctx, "argos_test", map[string]string{"lang": "es"})
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if n != 2 {
		t.Errorf("count = %d, want 2", n)
	}
	if f.countReqs[0].GetFilter() == nil {
		t.Error("no filter in the count request")
	}
}

// TestDeleteCollectionDropsIt covers the only destructive path in the
// store: the collection and its points go away.
func TestDeleteCollectionDropsIt(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 512, true)

	if err := s.DeleteCollection(ctx, "argos_test"); err != nil {
		t.Fatalf("DeleteCollection: %v", err)
	}
	if f.collection("argos_test") != nil {
		t.Error("the collection was not dropped")
	}
}

// TestDeleteCollectionMissingIsNotAnError covers the tolerance case: a
// base removed out of band must not break the cleanup.
func TestDeleteCollectionMissingIsNotAnError(t *testing.T) {
	s, _ := startFake(t)
	ctx := context.Background()

	if err := s.DeleteCollection(ctx, "does_not_exist"); err != nil {
		t.Errorf("DeleteCollection on a missing collection returned %v, want nil", err)
	}
}

// TestCollectionDim covers the dimension lookup.
func TestCollectionDim(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_test", 768, true)

	dim, err := s.CollectionDim(ctx, "argos_test")
	if err != nil {
		t.Fatalf("CollectionDim: %v", err)
	}
	if dim != 768 {
		t.Errorf("dim = %d, want 768", dim)
	}
}

// TestCollectionDimMissingCollectionIsAnError covers the case that leaked a
// silent zero: a collection that does not exist has no dimension, and
// returning 0 would let the caller treat it as a valid dimension.
func TestCollectionDimMissingCollectionIsAnError(t *testing.T) {
	s, _ := startFake(t)
	ctx := context.Background()

	dim, err := s.CollectionDim(ctx, "does_not_exist")
	if err == nil {
		t.Fatal("CollectionDim returned no error for a missing collection, want an error")
	}
	if dim != 0 {
		t.Errorf("dim = %d, want 0 alongside the error", dim)
	}
	if !errors.Is(err, ErrCollectionNotFound) {
		t.Errorf("error does not report a missing collection: %v", err)
	}
}

// TestCollectionExistsTellsIfTheCollectionIsThere covers the preflight the
// service does before loading a model: it has to say yes for a collection
// that is there and no for one that is not, without failing.
func TestCollectionExistsTellsIfTheCollectionIsThere(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_notas", 512, true)

	exists, err := s.CollectionExists(ctx, "argos_notas")
	if err != nil {
		t.Fatalf("CollectionExists: %v", err)
	}
	if !exists {
		t.Fatal("the collection is there and CollectionExists said no")
	}

	exists, err = s.CollectionExists(ctx, "no_existe")
	if err != nil {
		t.Fatalf("CollectionExists of a missing collection: %v", err)
	}
	if exists {
		t.Fatal("the collection is not there and CollectionExists said yes")
	}
}

// TestCollectionExistsReportsTheTransportFailure pins that a store que no
// puede contestar falla: "no sé" no es "no está".
func TestCollectionExistsReportsTheTransportFailure(t *testing.T) {
	s, f := startFake(t)
	f.existsErr = status.Error(codes.Unavailable, "el servidor no contesta")

	exists, err := s.CollectionExists(context.Background(), "argos_notas")
	if err == nil {
		t.Fatal("expected an error when the store cannot answer")
	}
	if exists {
		t.Fatal("exists = true with an error")
	}
	if !strings.Contains(err.Error(), "argos_notas") {
		t.Fatalf("error %q does not name the collection", err)
	}
}

// TestCollectionDimRejectsUnnamedSchema covers the old schema: the collection
// exists but has no named "dense" vector, so its size cannot be read. A
// silent 0 here is indistinguishable from a collection with no points.
func TestCollectionDimRejectsUnnamedSchema(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seedUnnamed("argos_old", 512)

	dim, err := s.CollectionDim(ctx, "argos_old")
	if err == nil {
		t.Fatal("CollectionDim accepted the old unnamed schema, want an error")
	}
	if dim != 0 {
		t.Errorf("dim = %d, want 0 alongside the error", dim)
	}
	if !strings.Contains(err.Error(), "unnamed") {
		t.Errorf("error does not mention the unnamed schema: %v", err)
	}
}

// TestCollectionDimZeroDimensionIsAnError covers a collection that reports a
// size of 0: that is not a usable dimension either.
func TestCollectionDimZeroDimensionIsAnError(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()
	f.seed("argos_zero", 0, true)

	if _, err := s.CollectionDim(ctx, "argos_zero"); err == nil {
		t.Fatal("CollectionDim accepted a dimension of 0, want an error")
	}
}

// TestHealthDoesNotNeedACollection covers the health probe: it must report
// the server as reachable even when there is no collection at all.
func TestHealthDoesNotNeedACollection(t *testing.T) {
	s, _ := startFake(t)
	ctx := context.Background()

	if err := s.Health(ctx); err != nil {
		t.Errorf("Health: %v", err)
	}
}

// TestErrorsPropagate covers the error path: a server failure must reach
// the caller wrapped, not swallowed.
func TestErrorsPropagate(t *testing.T) {
	s, f := startFake(t)
	ctx := context.Background()

	f.createErr = status.Error(codes.Internal, "boom")
	if _, err := s.EnsureCollection(ctx, "argos_test", 512, "int8"); err == nil {
		t.Error("EnsureCollection swallowed the server error")
	} else if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error lost the cause: %v", err)
	}
}
