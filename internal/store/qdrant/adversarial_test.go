package qdrant

// This file attacks the store with the edges the happy path never sees:
// a collection that does not exist, dimensions that do not match, a
// quantization the module does not know, a point id the server rejects, a
// limit of zero or negative, a context that times out, a close that happens
// twice, and the payload kinds that the proto can carry and the store
// cannot.
//
// The fake of fake_test.go is the seam: it speaks the real gRPC protocol, so
// every assertion goes through the serialization the production code does.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestEnsureCollectionWithAnUnknownQuantizationIsCreatedWithoutIt pins what
// happens with a quantization the module does not know.
//
// BUG: only the exact string "int8" turns the quantization on. Every other
// value ("INT8", "int8 ", "none", "fp16") creates the collection *without*
// quantization and without an error, so a typo in the config silently
// doubles the memory of the index and the caller believes it asked for
// int8. When the bug is fixed, invert this test: an unknown quantization
// has to be an error.
func TestEnsureCollectionWithAnUnknownQuantizationIsCreatedWithoutIt(t *testing.T) {
	s, f := startFake(t)
	for _, quant := range []string{"INT8", "int8 ", "none", "fp16", ""} {
		name := "coll_quant_" + strings.NewReplacer(" ", "_", "/", "_").Replace(quant)
		created, err := s.EnsureCollection(context.Background(), name, 8, quant)
		if err != nil {
			t.Fatalf("quantization %q: %v", quant, err)
		}
		if !created {
			t.Fatalf("quantization %q: the collection was not created", quant)
		}
		reqs := f.createReqs
		if len(reqs) == 0 {
			t.Fatalf("quantization %q: no create request", quant)
		}
		last := reqs[len(reqs)-1]
		if last.GetQuantizationConfig() != nil {
			t.Fatalf("quantization %q: the collection was created WITH quantization: %v", quant, last.GetQuantizationConfig())
		}
	}
}

// TestEnsureCollectionOnAMissingCollectionIsCreated pins that a collection
// that does not exist is created, and that the second call finds it and
// does not create it again.
func TestEnsureCollectionOnAMissingCollectionIsCreated(t *testing.T) {
	s, _ := startFake(t)
	created, err := s.EnsureCollection(context.Background(), "nueva", 8, "none")
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("the collection was not created")
	}
	created, err = s.EnsureCollection(context.Background(), "nueva", 8, "none")
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("the second call created the collection again")
	}
}

// TestEnsureCollectionWithANegativeDimension pins what happens with a
// dimension that makes no sense.
//
// BUG: the dimension is cast to uint64 without a check, so a negative one
// arrives at the server as 18446744073709551615 and the store does not
// complain. The real server rejects that value, but the store is the one
// that has to say "a dimension of zero or less is not a dimension". When
// the bug is fixed, invert this test: the store has to reject the value
// itself, before the request.
func TestEnsureCollectionWithANegativeDimension(t *testing.T) {
	s, f := startFake(t)
	created, err := s.EnsureCollection(context.Background(), "negativa", -1, "none")
	if err != nil {
		t.Fatalf("the store rejected the dimension: %v", err)
	}
	if !created {
		t.Fatal("the collection was not created")
	}
	reqs := f.createReqs
	if len(reqs) == 0 {
		t.Fatal("no create request was recorded")
	}
	size := reqs[len(reqs)-1].GetVectorsConfig().GetParamsMap().GetMap()["dense"].GetSize()
	if size < 1<<40 {
		t.Fatalf("the dimension arrived as %d, want the wrapped negative one", size)
	}
}

// TestEnsureCollectionOnACollectionThatDoesNotExistFailsToBeRead pins that
// a dimension of a collection that does not exist is an error and not a
// zero.
func TestEnsureCollectionOnACollectionThatDoesNotExistFailsToBeRead(t *testing.T) {
	s, _ := startFake(t)
	dim, err := s.CollectionDim(context.Background(), "no_existe")
	if err == nil {
		t.Fatal("the dimension of a collection that does not exist was read")
	}
	if !errors.Is(err, ErrCollectionNotFound) {
		t.Fatalf("err = %v, want ErrCollectionNotFound", err)
	}
	if dim != 0 {
		t.Fatalf("dim = %d, want 0", dim)
	}
}

// TestUpsertWithAPointIdTheServerRejects pins that a point id that is not a
// UUID is refused by the server and that the error reaches the caller with
// the collection in the message.
func TestUpsertWithAPointIdTheServerRejects(t *testing.T) {
	s, _ := startFake(t)
	err := s.Upsert(context.Background(), "puntos", []Point{
		{ID: "no-soy-un-uuid", Vector: []float32{1, 0, 0}},
	})
	if err == nil {
		t.Fatal("a point with an invalid id was accepted")
	}
	if !strings.Contains(err.Error(), "puntos") {
		t.Fatalf("err = %v, want the error that names the collection", err)
	}
}

// TestUpsertWithAnEmptyVector pins what happens with a point that has no
// vector at all.
func TestUpsertWithAnEmptyVector(t *testing.T) {
	s, _ := startFake(t)
	err := s.Upsert(context.Background(), "puntos", []Point{
		{ID: "6ba7b810-9dad-11d1-80b4-00c04fd430c8"},
	})
	if err != nil {
		t.Fatalf("a point without a vector failed: %v", err)
	}
}

// TestSearchWithALimitOfZeroOrNegative pins the limits of the search.
//
// BUG: the limit is cast to uint64 without a check. A limit of zero asks
// the server for zero points (an empty answer that looks like "nothing
// matched") and a negative limit asks for 18446744073709551615 points. The
// store does not reject either. When the bug is fixed, invert this test: a
// limit of zero or less has to be an error of the store.
func TestSearchWithALimitOfZeroOrNegative(t *testing.T) {
	s, f := startFake(t)
	f.queryHits = []*qdrant.ScoredPoint{
		{Id: qdrant.NewID("6ba7b810-9dad-11d1-80b4-00c04fd430c8"), Score: 0.5},
	}
	for _, limit := range []int{0, -1} {
		hits, err := s.Search(context.Background(), "puntos", []float32{1, 0, 0}, limit, nil)
		if err != nil {
			t.Fatalf("limit %d: %v", limit, err)
		}
		if limit == 0 && len(hits) != 0 {
			t.Fatalf("limit 0: got %d hits, want none", len(hits))
		}
	}
	reqs := f.queryReqs
	if len(reqs) < 2 {
		t.Fatalf("only %d query requests were recorded", len(reqs))
	}
	// The negative limit arrives at the server as a huge unsigned number.
	last := reqs[len(reqs)-1]
	if last.GetLimit() < 1<<40 {
		t.Fatalf("the negative limit arrived as %d, want the wrapped one", last.GetLimit())
	}
}

// TestSearchHybridWithALimitOfZeroOrNegative pins the same for the hybrid
// path, where the limit goes in three places.
func TestSearchHybridWithALimitOfZeroOrNegative(t *testing.T) {
	s, f := startFake(t)
	f.queryHits = []*qdrant.ScoredPoint{
		{Id: qdrant.NewID("6ba7b810-9dad-11d1-80b4-00c04fd430c8"), Score: 0.5},
	}
	if _, err := s.SearchHybrid(context.Background(), "puntos", []float32{1, 0, 0},
		[]uint32{1}, []float32{0.5}, 0, nil); err != nil {
		t.Fatalf("a limit of zero failed: %v", err)
	}
	reqs := f.queryReqs
	if len(reqs) == 0 {
		t.Fatal("no query request was recorded")
	}
	last := reqs[len(reqs)-1]
	if len(last.GetPrefetch()) != 2 {
		t.Fatalf("the hybrid query has %d prefetches, want 2", len(last.GetPrefetch()))
	}
	if last.GetLimit() != 0 {
		t.Fatalf("the limit of the fusion is %d, want 0", last.GetLimit())
	}
}

// TestSearchWithACancelledContext pins that a context that is already dead
// stops the call and that the error reaches the caller.
func TestSearchWithACancelledContext(t *testing.T) {
	s, _ := startFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Search(ctx, "puntos", []float32{1, 0, 0}, 10, nil)
	if err == nil {
		t.Fatal("a cancelled context was ignored")
	}
	if !errors.Is(err, context.Canceled) && status.Code(err) != codes.Canceled {
		t.Fatalf("err = %v, want the cancellation", err)
	}
}

// TestSearchWithADeadline pins that a context whose deadline passed stops
// the call.
func TestSearchWithADeadline(t *testing.T) {
	s, _ := startFake(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := s.Search(ctx, "puntos", []float32{1, 0, 0}, 10, nil)
	if err == nil {
		t.Fatal("a context whose deadline passed was ignored")
	}
}

// TestCloseTwiceIsSafe pins that closing the store twice does not fail and
// does not release anything twice.
func TestCloseTwiceIsSafe(t *testing.T) {
	s, _ := startFake(t)
	if err := s.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

// TestCountAndDeleteOnACollectionThatDoesNotExist pins that a count of a
// collection that does not exist is not an error of the store: the server
// answers zero and the store says so.
func TestCountAndDeleteOnACollectionThatDoesNotExist(t *testing.T) {
	s, _ := startFake(t)
	n, err := s.Count(context.Background(), "no_existe", nil)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("count = %d, want 0", n)
	}
	if err := s.DeleteCollection(context.Background(), "no_existe"); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

// TestPayloadOfDropsTheKindsTheStoreCannotRepresent pins what happens with
// the payload values that the proto can carry and the store cannot.
//
// BUG: a payload value of a kind the store does not know (a datetime, for
// example) is dropped from the hit *silently*: the key disappears and the
// caller sees a hit with fewer fields, with no error anywhere. When the
// bug is fixed, invert this test: the store has to say which value it
// could not carry.
func TestPayloadOfDropsTheKindsTheStoreCannotRepresent(t *testing.T) {
	payload := map[string]*qdrant.Value{
		"path":    {Kind: &qdrant.Value_StringValue{StringValue: "a.md"}},
		"tokens":  {Kind: &qdrant.Value_IntegerValue{IntegerValue: 42}},
		"ratio":   {Kind: &qdrant.Value_DoubleValue{DoubleValue: 0.5}},
		"checked": {Kind: &qdrant.Value_BoolValue{BoolValue: true}},
		"tags":    {Kind: &qdrant.Value_ListValue{ListValue: &qdrant.ListValue{Values: []*qdrant.Value{{Kind: &qdrant.Value_StringValue{StringValue: "x"}}}}}},
		"empty":   {Kind: &qdrant.Value_NullValue{}},
	}
	out := payloadOf(payload)
	if len(out) != 5 {
		t.Fatalf("the payload has %d keys, want 5: %v", len(out), out)
	}
	if _, ok := out["empty"]; ok {
		t.Fatal("the null value survived the conversion")
	}
	if out["path"] != "a.md" {
		t.Fatalf("path = %v", out["path"])
	}
	if out["tokens"] != int64(42) {
		t.Fatalf("tokens = %v (%T), want int64(42)", out["tokens"], out["tokens"])
	}
	if out["ratio"] != 0.5 {
		t.Fatalf("ratio = %v (%T), want float64(0.5)", out["ratio"], out["ratio"])
	}
	if out["checked"] != true {
		t.Fatalf("checked = %v (%T), want bool(true)", out["checked"], out["checked"])
	}
	list, ok := out["tags"].([]any)
	if !ok || len(list) != 1 || list[0] != "x" {
		t.Fatalf("tags = %v", out["tags"])
	}
}

// TestPayloadOfKeepsAStruct pins that a struct payload keeps its shape.
func TestPayloadOfKeepsAStruct(t *testing.T) {
	payload := map[string]*qdrant.Value{
		"meta": {Kind: &qdrant.Value_StructValue{StructValue: &qdrant.Struct{
			Fields: map[string]*qdrant.Value{
				"a": {Kind: &qdrant.Value_StringValue{StringValue: "x"}},
				"b": {Kind: &qdrant.Value_IntegerValue{IntegerValue: 1}},
			},
		}}},
	}
	out := payloadOf(payload)
	meta, ok := out["meta"].(map[string]any)
	if !ok {
		t.Fatalf("meta = %v (%T), want a map", out["meta"], out["meta"])
	}
	if meta["a"] != "x" || meta["b"] != int64(1) {
		t.Fatalf("meta = %v", meta)
	}
}

// TestPayloadOfDropsTheUnsupportedValuesInsideAList pins what happens with
// a list that holds a value the store cannot represent: the item is
// dropped and the list comes back shorter, with no error.
func TestPayloadOfDropsTheUnsupportedValuesInsideAList(t *testing.T) {
	payload := map[string]*qdrant.Value{
		"tags": {Kind: &qdrant.Value_ListValue{ListValue: &qdrant.ListValue{Values: []*qdrant.Value{
			{Kind: &qdrant.Value_StringValue{StringValue: "x"}},
			{Kind: &qdrant.Value_NullValue{}},
		}}}},
	}
	out := payloadOf(payload)
	list, ok := out["tags"].([]any)
	if !ok {
		t.Fatalf("tags = %v (%T), want a list", out["tags"], out["tags"])
	}
	if len(list) != 1 {
		t.Fatalf("the list has %d items, want 1: %v", len(list), list)
	}
}

// TestDeleteByPayloadWithAnEmptyFieldName pins that a filter with an empty
// field name is sent to the server and not rejected by the store.
func TestDeleteByPayloadWithAnEmptyFieldName(t *testing.T) {
	s, f := startFake(t)
	if err := s.DeleteByPayload(context.Background(), "puntos", "", "x"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(f.deleteReqs) != 1 {
		t.Fatalf("%d delete requests, want 1", len(f.deleteReqs))
	}
}

// TestFilterForWithAnEmptyMapSendsNoFilter pins that an empty filter does
// not become a conjunction that matches nothing.
func TestFilterForWithAnEmptyMapSendsNoFilter(t *testing.T) {
	flt, err := filterFor(nil)
	if err != nil {
		t.Fatal(err)
	}
	if flt != nil {
		t.Fatalf("filter %v, want none", flt)
	}
	flt, err = filterFor(map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	if flt != nil {
		t.Fatalf("filter %v, want none", flt)
	}
}

// TestFilterForWithTwoFieldsIsAConjunction pins that two filters are both
// sent and not one of them.
func TestFilterForWithTwoFieldsIsAConjunction(t *testing.T) {
	flt, err := filterFor(map[string]string{"path": "a.md", "mtime": "42"})
	if err != nil {
		t.Fatal(err)
	}
	if flt == nil || len(flt.GetMust()) != 2 {
		t.Fatalf("filter %v, want two conditions", flt)
	}
}

// TestFilterForWithAValueThatIsNotAnIntegerForAnIntegerField pins the
// error of a filter that cannot be expressed.
func TestFilterForWithAValueThatIsNotAnIntegerForAnIntegerField(t *testing.T) {
	if _, err := filterFor(map[string]string{"mtime": "ayer"}); err == nil {
		t.Fatal("a non-integer value for an integer field was accepted")
	}
}

// TestNewWithRESTKeepsTheConventionalDefaults pins the defaults of the
// endpoint and of the snapshot path.
func TestNewWithRESTKeepsTheConventionalDefaults(t *testing.T) {
	s, err := NewWithREST("", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.host != "127.0.0.1" {
		t.Fatalf("host = %q, want 127.0.0.1", s.host)
	}
	if s.snapshotsPath != "/qdrant/snapshots" {
		t.Fatalf("snapshotsPath = %q", s.snapshotsPath)
	}
	if s.restURL != "" {
		t.Fatalf("restURL = %q, want empty", s.restURL)
	}
	if got := s.restBase(); got != "http://127.0.0.1:6333" {
		t.Fatalf("restBase() = %q", got)
	}
}

// TestNewWithRESTTrimsTheTrailingSlash pins that the endpoints do not end
// with a slash, which would make the REST paths have two.
func TestNewWithRESTTrimsTheTrailingSlash(t *testing.T) {
	s, err := NewWithREST("127.0.0.1", 6334, "http://qdrant:6333/", "/qdrant/snapshots/")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.restURL != "http://qdrant:6333" {
		t.Fatalf("restURL = %q", s.restURL)
	}
	if s.snapshotsPath != "/qdrant/snapshots" {
		t.Fatalf("snapshotsPath = %q", s.snapshotsPath)
	}
	if got := s.restBase(); got != "http://qdrant:6333" {
		t.Fatalf("restBase() = %q", got)
	}
}

// --- Los snapshots (REST) ---

// snapshotServer is a fake of the REST API of Qdrant: it answers the
// endpoints of the snapshots and records what it received.
type snapshotServer struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   []string
	failWith int
}

func (s *snapshotServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := make([]byte, 0)
	if r.Body != nil {
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		body = buf[:n]
	}
	s.mu.Lock()
	s.requests = append(s.requests, r)
	s.bodies = append(s.bodies, string(body))
	fail := s.failWith
	s.mu.Unlock()
	if fail != 0 {
		w.WriteHeader(fail)
		_, _ = w.Write([]byte(`{"status":{"error":"boom"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/snapshots"):
		_, _ = w.Write([]byte(`{"result":{"name":"snap-1","creation_time":"2026-01-01T00:00:00Z","size":42,"checksum":"abc"}}`))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/snapshots"):
		_, _ = w.Write([]byte(`{"result":[{"name":"snap-1","creation_time":"2026-01-01T00:00:00Z","size":42}]}`))
	case r.Method == http.MethodDelete:
		_, _ = w.Write([]byte(`{"result":true}`))
	case r.Method == http.MethodPut:
		_, _ = w.Write([]byte(`{"result":true}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// newSnapshotStore wires a store to the fake REST server.
func newSnapshotStore(t *testing.T, srv *snapshotServer) *Store {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	s, err := NewWithREST("127.0.0.1", 6334, ts.URL, "/qdrant/snapshots")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestCreateSnapshotAsksTheRESTAPI pins that the snapshot is created
// through the REST API, with the name of the collection in the path.
func TestCreateSnapshotAsksTheRESTAPI(t *testing.T) {
	srv := &snapshotServer{}
	s := newSnapshotStore(t, srv)
	snap, err := s.CreateSnapshot(context.Background(), "puntos")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if snap.Name != "snap-1" || snap.Size != 42 || snap.Checksum != "abc" {
		t.Fatalf("snapshot %+v", snap)
	}
	if len(srv.requests) != 1 {
		t.Fatalf("%d requests, want 1", len(srv.requests))
	}
	req := srv.requests[0]
	if req.Method != http.MethodPost {
		t.Fatalf("method = %s, want POST", req.Method)
	}
	if req.URL.Path != "/collections/puntos/snapshots" {
		t.Fatalf("path = %q", req.URL.Path)
	}
}

// TestListSnapshotsAsksTheRESTAPI pins the listing.
func TestListSnapshotsAsksTheRESTAPI(t *testing.T) {
	srv := &snapshotServer{}
	s := newSnapshotStore(t, srv)
	snaps, err := s.ListSnapshots(context.Background(), "puntos")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(snaps) != 1 || snaps[0].Name != "snap-1" {
		t.Fatalf("snapshots %+v", snaps)
	}
	if srv.requests[0].Method != http.MethodGet {
		t.Fatalf("method = %s, want GET", srv.requests[0].Method)
	}
}

// TestDeleteSnapshotAsksTheRESTAPI pins the deletion.
func TestDeleteSnapshotAsksTheRESTAPI(t *testing.T) {
	srv := &snapshotServer{}
	s := newSnapshotStore(t, srv)
	if err := s.DeleteSnapshot(context.Background(), "puntos", "snap-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	req := srv.requests[0]
	if req.Method != http.MethodDelete {
		t.Fatalf("method = %s, want DELETE", req.Method)
	}
	if req.URL.Path != "/collections/puntos/snapshots/snap-1" {
		t.Fatalf("path = %q", req.URL.Path)
	}
}

// TestRestoreSnapshotAsksTheRESTAPI pins the restore and the location it
// sends: the file of the node first, the URL of the collection second.
func TestRestoreSnapshotAsksTheRESTAPI(t *testing.T) {
	srv := &snapshotServer{}
	s := newSnapshotStore(t, srv)
	if err := s.RestoreSnapshot(context.Background(), "puntos", "snap-1"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if len(srv.requests) != 1 {
		t.Fatalf("%d requests, want 1: the file location worked", len(srv.requests))
	}
	req := srv.requests[0]
	if req.Method != http.MethodPut {
		t.Fatalf("method = %s, want PUT", req.Method)
	}
	if req.URL.Path != "/collections/puntos/snapshots/recover" {
		t.Fatalf("path = %q", req.URL.Path)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(srv.bodies[0]), &body); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	loc, _ := body["location"].(string)
	if !strings.HasPrefix(loc, "file://") {
		t.Fatalf("location = %q, want the file of the node first", loc)
	}
	if body["priority"] != "snapshot" {
		t.Fatalf("priority = %v", body["priority"])
	}
}

// TestRestoreSnapshotFallsBackToTheURLOfTheCollection pins the fallback:
// when the file of the node does not work, the collection URL is tried.
func TestRestoreSnapshotFallsBackToTheURLOfTheCollection(t *testing.T) {
	srv := &snapshotServer{failWith: http.StatusNotFound}
	s := newSnapshotStore(t, srv)
	err := s.RestoreSnapshot(context.Background(), "puntos", "snap-1")
	if err == nil {
		t.Fatal("the restore succeeded although both locations failed")
	}
	if len(srv.requests) != 2 {
		t.Fatalf("%d requests, want 2: both locations have to be tried", len(srv.requests))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(srv.bodies[1]), &body); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}
	loc, _ := body["location"].(string)
	if !strings.HasPrefix(loc, "http") {
		t.Fatalf("the second location = %q, want the URL of the collection", loc)
	}
}

// TestSnapshotCallsReportTheFailureOfTheServer pins that the error of the
// server reaches the caller with the status and the message.
func TestSnapshotCallsReportTheFailureOfTheServer(t *testing.T) {
	srv := &snapshotServer{failWith: http.StatusInternalServerError}
	s := newSnapshotStore(t, srv)
	if _, err := s.CreateSnapshot(context.Background(), "puntos"); err == nil {
		t.Fatal("a server that answered 500 did not produce an error")
	} else if !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want the status in the message", err)
	}
	if _, err := s.ListSnapshots(context.Background(), "puntos"); err == nil {
		t.Fatal("a server that answered 500 did not produce an error")
	}
	if err := s.DeleteSnapshot(context.Background(), "puntos", "snap-1"); err == nil {
		t.Fatal("a server that answered 500 did not produce an error")
	}
}

// TestSnapshotCallsWithACancelledContext pins that a cancelled context
// stops the REST call.
func TestSnapshotCallsWithACancelledContext(t *testing.T) {
	srv := &snapshotServer{}
	s := newSnapshotStore(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.CreateSnapshot(ctx, "puntos"); err == nil {
		t.Fatal("a cancelled context was ignored")
	}
	if _, err := s.ListSnapshots(ctx, "puntos"); err == nil {
		t.Fatal("a cancelled context was ignored")
	}
}

// TestSnapshotCallsWithAMalformedAnswer pins that an answer that is not the
// JSON the module expects is an error and not an empty snapshot.
func TestSnapshotCallsWithAMalformedAnswer(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("esto no es JSON"))
	}))
	defer ts.Close()
	s, err := NewWithREST("127.0.0.1", 6334, ts.URL, "/qdrant/snapshots")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.CreateSnapshot(context.Background(), "puntos"); err == nil {
		t.Fatal("an answer that is not JSON did not produce an error")
	}
	if _, err := s.ListSnapshots(context.Background(), "puntos"); err == nil {
		t.Fatal("an answer that is not JSON did not produce an error")
	}
}

// --- La concurrencia ---

// TestConcurrentUpsertsAndSearchesAreSerialized pins that the store can be
// used from several goroutines: the points that go in are the points that
// come out, and no request is lost.
func TestConcurrentUpsertsAndSearchesAreSerialized(t *testing.T) {
	s, f := startFake(t)
	f.seed("puntos", 8, false)
	const workers = 8
	const points = 25
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < points; i++ {
				id := uuidOf(w, i)
				err := s.Upsert(context.Background(), "puntos", []Point{
					{ID: id, Vector: []float32{1, 0, 0}},
				})
				if err != nil {
					t.Errorf("upsert: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	if got := f.pointCount("puntos"); got != workers*points {
		t.Fatalf("the collection has %d points, want %d", got, workers*points)
	}
}

// TestConcurrentDeletesDoNotLosePoints pins that the deletes of several
// goroutines do not lose points.
func TestConcurrentDeletesDoNotLosePoints(t *testing.T) {
	s, f := startFake(t)
	f.seed("puntos", 8, false)
	ids := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		ids = append(ids, uuidOf(0, i))
	}
	if err := s.Upsert(context.Background(), "puntos", pointsOf(ids)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			chunk := ids[w*10 : w*10+10]
			if err := s.DeleteByIDs(context.Background(), "puntos", chunk); err != nil {
				t.Errorf("delete: %v", err)
			}
		}(w)
	}
	wg.Wait()
	if got := f.pointCount("puntos"); got != 10 {
		t.Fatalf("the collection has %d points, want 10", got)
	}
}

// uuidOf builds a deterministic UUID out of two numbers, so the tests can
// name points without a random source. The shape is the one the server
// accepts: 8-4-4-4-12 hex digits.
func uuidOf(a, b int) string {
	return hexN(a, 8) + "-9dad-11d1-80b4-" + hexN(b, 4) + "00c04fd4"
}

// hexN writes a number as n hexadecimal digits.
func hexN(n, width int) string {
	const digits = "0123456789abcdef"
	out := make([]byte, width)
	for i := width - 1; i >= 0; i-- {
		out[i] = digits[n&0xf]
		n >>= 4
	}
	return string(out)
}

// pointsOf builds points with the given ids.
func pointsOf(ids []string) []Point {
	out := make([]Point, 0, len(ids))
	for _, id := range ids {
		out = append(out, Point{ID: id, Vector: []float32{1, 0, 0}})
	}
	return out
}
