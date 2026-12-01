package qdrant

// This file is test-only: an in-process Qdrant that speaks the real gRPC
// protocol. Tests point a real Store at it, so every assertion goes through
// proto serialization instead of a hand-written interface double.
//
// It implements only the RPCs the Store uses. Everything else stays
// Unimplemented on purpose: if production code starts calling a new RPC, the
// test fails loudly instead of silently passing against a stub.

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeCollection struct {
	dim      uint64
	sparse   bool
	unnamed  bool
	distance qdrant.Distance
	modifier qdrant.Modifier
	points   map[string]*qdrant.PointStruct
	indexes  map[string]string
}

type fakeQdrant struct {
	mu sync.Mutex

	collections  map[string]*fakeCollection
	createReqs   []*qdrant.CreateCollection
	indexReqs    []*qdrant.CreateFieldIndexCollection
	upsertReqs   []*qdrant.UpsertPoints
	deleteReqs   []*qdrant.DeletePoints
	queryReqs    []*qdrant.QueryPoints
	countReqs    []*qdrant.CountPoints
	payloadReqs  []*qdrant.SetPayloadPoints
	existsChecks []string

	// Injected failures, consumed by the matching RPC.
	getErr     error
	createErr  error
	deleteErr  error
	existsErr  error
	indexErr   error
	listErr    error
	upsertErr  error
	queryErr   error
	countErr   error
	payloadErr error

	// queryHits is returned verbatim by Query, in order.
	queryHits []*qdrant.ScoredPoint
}

func newFakeQdrant() *fakeQdrant {
	return &fakeQdrant{collections: map[string]*fakeCollection{}}
}

func (f *fakeQdrant) seed(name string, dim uint64, sparse bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collections[name] = &fakeCollection{
		dim:      dim,
		sparse:   sparse,
		distance: qdrant.Distance_Cosine,
		modifier: qdrant.Modifier_Idf,
		points:   map[string]*qdrant.PointStruct{},
		indexes:  map[string]string{},
	}
}

// seedWithMetric seeds a collection whose dense vector uses another
// distance, the way a collection made by another tool would.
func (f *fakeQdrant) seedWithMetric(name string, dim uint64, distance qdrant.Distance) {
	f.seed(name, dim, true)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collections[name].distance = distance
}

// seedWithoutIDF seeds a collection whose sparse vector has no modifier.
func (f *fakeQdrant) seedWithoutIDF(name string, dim uint64) {
	f.seed(name, dim, true)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collections[name].modifier = qdrant.Modifier_None
}

// seedUnnamed creates a collection using the pre-Argos single-vector schema.
func (f *fakeQdrant) seedUnnamed(name string, dim uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collections[name] = &fakeCollection{
		dim:      dim,
		unnamed:  true,
		distance: qdrant.Distance_Cosine,
		modifier: qdrant.Modifier_Idf,
		points:   map[string]*qdrant.PointStruct{},
		indexes:  map[string]string{},
	}
}

func (f *fakeQdrant) collection(name string) *fakeCollection {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.collections[name]
}

func (f *fakeQdrant) pointCount(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.collections[name]
	if c == nil {
		return 0
	}
	return len(c.points)
}

// --- Collections service ---

type fakeCollections struct {
	qdrant.UnimplementedCollectionsServer
	f *fakeQdrant
}

func (s *fakeCollections) Get(_ context.Context, req *qdrant.GetCollectionInfoRequest) (*qdrant.GetCollectionInfoResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.getErr != nil {
		return nil, s.f.getErr
	}
	c := s.f.collections[req.GetCollectionName()]
	if c == nil {
		return nil, status.Errorf(codes.NotFound, "Collection `%s` doesn't exist!", req.GetCollectionName())
	}
	params := &qdrant.CollectionParams{}
	if c.unnamed {
		params.VectorsConfig = &qdrant.VectorsConfig{
			Config: &qdrant.VectorsConfig_Params{Params: &qdrant.VectorParams{Size: c.dim, Distance: qdrant.Distance_Cosine}},
		}
	} else {
		params.VectorsConfig = qdrant.NewVectorsConfigMap(map[string]*qdrant.VectorParams{
			"dense": {Size: c.dim, Distance: c.distance},
		})
	}
	if c.sparse {
		params.SparseVectorsConfig = qdrant.NewSparseVectorsConfig(map[string]*qdrant.SparseVectorParams{
			"sparse": {Modifier: ptr(c.modifier)},
		})
	}
	return &qdrant.GetCollectionInfoResponse{
		Result: &qdrant.CollectionInfo{Config: &qdrant.CollectionConfig{Params: params}},
	}, nil
}

func (s *fakeCollections) Create(_ context.Context, req *qdrant.CreateCollection) (*qdrant.CollectionOperationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.createErr != nil {
		return nil, s.f.createErr
	}
	s.f.createReqs = append(s.f.createReqs, req)
	c := &fakeCollection{
		distance: qdrant.Distance_Cosine,
		modifier: qdrant.Modifier_Idf,
		points:   map[string]*qdrant.PointStruct{},
		indexes:  map[string]string{},
	}
	if pm := req.GetVectorsConfig().GetParamsMap(); pm != nil {
		c.dim = pm.GetMap()["dense"].GetSize()
		c.distance = pm.GetMap()["dense"].GetDistance()
	} else {
		c.unnamed = true
		c.dim = req.GetVectorsConfig().GetParams().GetSize()
	}
	if sp := req.GetSparseVectorsConfig().GetMap(); len(sp) > 0 {
		c.sparse = true
		if m := sp["sparse"].GetModifier(); m != qdrant.Modifier_None {
			c.modifier = m
		}
	}
	s.f.collections[req.GetCollectionName()] = c
	return &qdrant.CollectionOperationResponse{Result: true}, nil
}

func (s *fakeCollections) List(_ context.Context, _ *qdrant.ListCollectionsRequest) (*qdrant.ListCollectionsResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.listErr != nil {
		return nil, s.f.listErr
	}
	out := make([]*qdrant.CollectionDescription, 0, len(s.f.collections))
	for name := range s.f.collections {
		out = append(out, &qdrant.CollectionDescription{Name: name})
	}
	return &qdrant.ListCollectionsResponse{Collections: out}, nil
}

func (s *fakeCollections) Delete(_ context.Context, req *qdrant.DeleteCollection) (*qdrant.CollectionOperationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.deleteErr != nil {
		return nil, s.f.deleteErr
	}
	if _, ok := s.f.collections[req.GetCollectionName()]; !ok {
		return nil, status.Errorf(codes.NotFound, "Collection `%s` doesn't exist!", req.GetCollectionName())
	}
	delete(s.f.collections, req.GetCollectionName())
	return &qdrant.CollectionOperationResponse{Result: true}, nil
}

func (s *fakeCollections) CollectionExists(_ context.Context, req *qdrant.CollectionExistsRequest) (*qdrant.CollectionExistsResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.existsChecks = append(s.f.existsChecks, req.GetCollectionName())
	if s.f.existsErr != nil {
		return nil, s.f.existsErr
	}
	_, ok := s.f.collections[req.GetCollectionName()]
	return &qdrant.CollectionExistsResponse{Result: &qdrant.CollectionExists{Exists: ok}}, nil
}

// --- Points service ---

type fakePoints struct {
	qdrant.UnimplementedPointsServer
	f *fakeQdrant
}

func (s *fakePoints) Upsert(_ context.Context, req *qdrant.UpsertPoints) (*qdrant.PointsOperationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.upsertErr != nil {
		return nil, s.f.upsertErr
	}
	s.f.upsertReqs = append(s.f.upsertReqs, req)
	for _, p := range req.GetPoints() {
		if err := validPointID(p.GetId()); err != nil {
			return nil, err
		}
	}
	if c := s.f.collections[req.GetCollectionName()]; c != nil {
		for _, p := range req.GetPoints() {
			c.points[p.GetId().GetUuid()] = p
		}
	}
	return &qdrant.PointsOperationResponse{Result: &qdrant.UpdateResult{Status: qdrant.UpdateStatus_Completed}}, nil
}

func (s *fakePoints) Delete(_ context.Context, req *qdrant.DeletePoints) (*qdrant.PointsOperationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.deleteErr != nil {
		return nil, s.f.deleteErr
	}
	s.f.deleteReqs = append(s.f.deleteReqs, req)
	c := s.f.collections[req.GetCollectionName()]
	if c == nil {
		return &qdrant.PointsOperationResponse{Result: &qdrant.UpdateResult{Status: qdrant.UpdateStatus_Completed}}, nil
	}
	sel := req.GetPoints()
	if ids := sel.GetPoints(); ids != nil {
		for _, id := range ids.GetIds() {
			if err := validPointID(id); err != nil {
				return nil, err
			}
			delete(c.points, id.GetUuid())
		}
	}
	if flt := sel.GetFilter(); flt != nil {
		for id, p := range c.points {
			if matchesFilter(p.GetPayload(), flt) {
				delete(c.points, id)
			}
		}
	}
	return &qdrant.PointsOperationResponse{Result: &qdrant.UpdateResult{Status: qdrant.UpdateStatus_Completed}}, nil
}

func (s *fakePoints) Count(_ context.Context, req *qdrant.CountPoints) (*qdrant.CountResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.countErr != nil {
		return nil, s.f.countErr
	}
	s.f.countReqs = append(s.f.countReqs, req)
	c := s.f.collections[req.GetCollectionName()]
	if c == nil {
		return &qdrant.CountResponse{Result: &qdrant.CountResult{}}, nil
	}
	var n uint64
	for _, p := range c.points {
		if req.GetFilter() == nil || matchesFilter(p.GetPayload(), req.GetFilter()) {
			n++
		}
	}
	return &qdrant.CountResponse{Result: &qdrant.CountResult{Count: n}}, nil
}

func (s *fakePoints) Query(_ context.Context, req *qdrant.QueryPoints) (*qdrant.QueryResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.queryErr != nil {
		return nil, s.f.queryErr
	}
	s.f.queryReqs = append(s.f.queryReqs, req)
	out := s.f.queryHits
	// The limit is an unsigned number on the wire: a negative one arrives
	// as 18446744073709551615. The comparison has to be unsigned too, or
	// the conversion to int wraps and the slice panics.
	if lim := req.GetLimit(); lim < uint64(len(out)) {
		out = out[:lim]
	}
	return &qdrant.QueryResponse{Result: out}, nil
}

func (s *fakePoints) CreateFieldIndex(_ context.Context, req *qdrant.CreateFieldIndexCollection) (*qdrant.PointsOperationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.indexReqs = append(s.f.indexReqs, req)
	if s.f.indexErr != nil {
		return nil, s.f.indexErr
	}
	c := s.f.collections[req.GetCollectionName()]
	if c != nil {
		if _, ok := c.indexes[req.GetFieldName()]; ok {
			return nil, status.Errorf(codes.AlreadyExists, "Index for field `%s` already exists", req.GetFieldName())
		}
		c.indexes[req.GetFieldName()] = req.GetFieldType().String()
	}
	return &qdrant.PointsOperationResponse{Result: &qdrant.UpdateResult{Status: qdrant.UpdateStatus_Completed}}, nil
}

// OverwritePayload replaces the payload of the selected points: the keys that
// are not in the new payload disappear, which is what an overwrite means.
func (s *fakePoints) OverwritePayload(_ context.Context, req *qdrant.SetPayloadPoints) (*qdrant.PointsOperationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if s.f.payloadErr != nil {
		return nil, s.f.payloadErr
	}
	s.f.payloadReqs = append(s.f.payloadReqs, req)
	c := s.f.collections[req.GetCollectionName()]
	if c == nil {
		return &qdrant.PointsOperationResponse{Result: &qdrant.UpdateResult{Status: qdrant.UpdateStatus_Completed}}, nil
	}
	for _, id := range req.GetPointsSelector().GetPoints().GetIds() {
		p, ok := c.points[id.GetUuid()]
		if !ok {
			continue
		}
		p.Payload = req.GetPayload()
		c.points[id.GetUuid()] = p
	}
	return &qdrant.PointsOperationResponse{Result: &qdrant.UpdateResult{Status: qdrant.UpdateStatus_Completed}}, nil
}

// matchesFilter implements the subset of Qdrant filtering the Store emits:
// a conjunction of matches, each of them either a field match or a nested
// group of alternatives.
func matchesFilter(payload map[string]*qdrant.Value, flt *qdrant.Filter) bool {
	for _, cond := range flt.GetMust() {
		if !matchesCondition(payload, cond) {
			return false
		}
	}
	return true
}

// matchesCondition reports whether one condition holds for the payload. A
// nested group holds when any of its alternatives holds.
func matchesCondition(payload map[string]*qdrant.Value, cond *qdrant.Condition) bool {
	if group := cond.GetFilter(); group != nil {
		for _, alt := range group.GetShould() {
			if matchesCondition(payload, alt) {
				return true
			}
		}
		return false
	}
	fc := cond.GetField()
	if fc == nil {
		return true
	}
	v := payload[fc.GetKey()]
	if v == nil {
		return false
	}
	if m, ok := fc.GetMatch().GetMatchValue().(*qdrant.Match_Integer); ok {
		// An integer match only hits an integer payload: a keyword match
		// against the same field returns nothing, and that mismatch is
		// exactly what this fake used to hide.
		return v.GetIntegerValue() == m.Integer
	}
	want := fc.GetMatch().GetKeyword()
	switch {
	case v.GetStringValue() != "" || v.GetKind() == nil:
		return v.GetStringValue() == want
	case v.GetListValue() != nil:
		for _, item := range v.GetListValue().GetValues() {
			if item.GetStringValue() == want {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// --- harness ---

// startFake boots the fake on a loopback port and returns a Store wired to it.
func startFake(t *testing.T) (*Store, *fakeQdrant) {
	t.Helper()
	f := newFakeQdrant()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	qdrant.RegisterCollectionsServer(srv, &fakeCollections{f: f})
	qdrant.RegisterPointsServer(srv, &fakePoints{f: f})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	_, portStr, err := net.SplitHostPort(lis.Addr().String())
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("port: %v", err)
	}
	s, err := New("127.0.0.1", port)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, f
}

func mustCollection(t *testing.T, f *fakeQdrant, name string) *fakeCollection {
	t.Helper()
	c := f.collection(name)
	if c == nil {
		t.Fatalf("collection %q was not created", name)
	}
	return c
}

func strPtr(v string) *string { return &v }

// validPointID rejects the point ids the real Qdrant rejects. The server
// parses the id as a UUID and answers InvalidArgument when it cannot, so a
// double that accepted "id-1" would let the whole suite pass green with ids
// that no production upsert could ever store.
func validPointID(id *qdrant.PointId) error {
	if id.GetNum() != 0 {
		return nil
	}
	if _, err := uuid.Parse(id.GetUuid()); err != nil {
		return status.Errorf(codes.InvalidArgument, "Unable to parse UUID: %s", id.GetUuid())
	}
	return nil
}

var _ = fmt.Sprintf
