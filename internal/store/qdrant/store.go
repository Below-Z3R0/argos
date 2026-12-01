// Package qdrant is the only vector store Argos talks to. It is not hidden
// behind a vendor interface on purpose: every method here is a Qdrant concept,
// and an abstraction would only be a worse copy of this API.
package qdrant

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/qdrant/go-client/qdrant"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Below-Z3R0/argos/internal/runtime"
)

// Store is a thin, typed wrapper around the client.
type Store struct {
	client        *qdrant.Client
	host          string
	restURL       string
	snapshotsPath string
}

// Point is the shared point type.
type Point = runtime.Point

// Hit is the shared search result type.
type Hit = runtime.Hit

// New connects to a Qdrant instance over gRPC with the conventional REST
// endpoint (host:6333) and snapshot path (/qdrant/snapshots).
func New(host string, port int) (*Store, error) {
	return NewWithREST(host, port, "", "")
}

// NewWithREST connects and records the REST endpoint and the snapshot
// directory as Qdrant sees it. Empty values keep the conventional defaults;
// a remote or re-mapped Qdrant needs both to restore snapshots.
func NewWithREST(host string, port int, restURL, snapshotsPath string) (*Store, error) {
	if host == "" {
		host = "127.0.0.1"
	}
	if port == 0 {
		port = 6334
	}
	c, err := qdrant.NewClient(&qdrant.Config{Host: host, Port: port, SkipCompatibilityCheck: true})
	if err != nil {
		return nil, fmt.Errorf("qdrant: connect: %w", err)
	}
	if snapshotsPath == "" {
		snapshotsPath = "/qdrant/snapshots"
	}
	return &Store{
		client:        c,
		host:          host,
		restURL:       strings.TrimSuffix(restURL, "/"),
		snapshotsPath: strings.TrimSuffix(snapshotsPath, "/"),
	}, nil
}

// Close releases the connection.
func (s *Store) Close() error { return s.client.Close() }

// EnsureCollection creates the collection when it does not exist and verifies
// that an existing one uses the same dimension. Mixing dimensions in one
// collection is not something Qdrant can recover from, so it fails loudly.
func (s *Store) EnsureCollection(ctx context.Context, name string, dim int, quantization string) (bool, error) {
	info, err := s.client.GetCollectionsClient().Get(ctx, &qdrant.GetCollectionInfoRequest{CollectionName: name})
	if err == nil {
		params := info.GetResult().GetConfig().GetParams()
		vectors := params.GetVectorsConfig().GetParamsMap().GetMap()
		dense, ok := vectors["dense"]
		if !ok {
			// Two different situations end up here: the pre-Argos schema
			// (one unnamed vector) and a named vector that is not called
			// "dense". The second one has nothing old about it, and the
			// message has to say which vector the collection really uses.
			if names := vectorNames(vectors); len(names) > 0 {
				return false, fmt.Errorf("qdrant: collection %s has no %q vector, it uses %s; drop it or use another collection (index.collection)", name, "dense", strings.Join(names, ", "))
			}
			return false, fmt.Errorf("qdrant: collection %s uses the old unnamed schema; drop it or use another collection (index.collection)", name)
		}
		// A dense vector of size 0 is not a usable dimension, and
		// CollectionDim already rejects it. The two methods used to disagree
		// about the same collection: one called it good, the other said it
		// had no dimension.
		size := int(dense.GetSize())
		if size == 0 {
			return false, fmt.Errorf("qdrant: collection %s reports dimension 0; use another collection (index.collection)", name)
		}
		if size != dim {
			return false, fmt.Errorf("qdrant: collection %s has %d dims, this index uses %d; use another collection (index.collection)", name, size, dim)
		}
		// The metric decides what a score means: the whole pipeline assumes
		// cosine (the scores are compared against --min-score, the RRF fusion
		// mixes cosine scores, and the embeddings are trained for cosine).
		// A collection with another metric is accepted silently otherwise,
		// and every result is then meaningless.
		if d := dense.GetDistance(); d != qdrant.Distance_Cosine {
			return false, fmt.Errorf("qdrant: collection %s uses the %s metric, this index needs cosine; use another collection (index.collection)", name, d)
		}
		sparse := params.GetSparseVectorsConfig().GetMap()["sparse"]
		if sparse == nil {
			return false, fmt.Errorf("qdrant: collection %s has no sparse vector; use another collection (index.collection)", name)
		}
		// The sparse modifier changes the scores too: the README says the
		// sparse vector uses the IDF modifier, so a collection without it is
		// not the collection this index describes.
		if m := sparse.GetModifier(); m != qdrant.Modifier_Idf {
			return false, fmt.Errorf("qdrant: collection %s sparse vector uses the %s modifier, this index needs idf; use another collection (index.collection)", name, m)
		}
		return false, nil
	}
	if status.Code(err) != codes.NotFound {
		return false, fmt.Errorf("qdrant: collection %s: %w", name, err)
	}

	create := &qdrant.CreateCollection{
		CollectionName: name,
		VectorsConfig: qdrant.NewVectorsConfigMap(map[string]*qdrant.VectorParams{
			"dense": {Size: uint64(dim), Distance: qdrant.Distance_Cosine},
		}),
		SparseVectorsConfig: qdrant.NewSparseVectorsConfig(map[string]*qdrant.SparseVectorParams{
			"sparse": {Modifier: ptr(qdrant.Modifier_Idf)},
		}),
	}
	if quantization == "int8" {
		create.QuantizationConfig = &qdrant.QuantizationConfig{
			Quantization: &qdrant.QuantizationConfig_Scalar{Scalar: &qdrant.ScalarQuantization{
				Type:      qdrant.QuantizationType_Int8,
				Quantile:  ptr(float32(0.99)),
				AlwaysRam: ptr(true),
			}},
		}
	}
	if err := s.client.CreateCollection(ctx, create); err != nil {
		return false, fmt.Errorf("qdrant: create %s: %w", name, err)
	}
	return true, nil
}

// Health reports whether the server answers, regardless of collections.
// It asks for the list of collections: the answer is not used, but the call
// proves the server can serve the collections API, which a probe of a
// collection that does not exist did not.
func (s *Store) Health(ctx context.Context) error {
	if _, err := s.client.ListCollections(ctx); err != nil {
		return fmt.Errorf("qdrant: health: %w", err)
	}
	return nil
}

// CollectionExists is the cheap preflight: it asks Qdrant whether the
// collection is there without fetching its schema or its dimension.
func (s *Store) CollectionExists(ctx context.Context, name string) (bool, error) {
	exists, err := s.client.CollectionExists(ctx, name)
	if err != nil {
		return false, fmt.Errorf("qdrant: collection %s: %w", name, err)
	}
	return exists, nil
}

// CollectionDim returns the vector size of an existing collection.
// ErrCollectionNotFound marks a collection that does not exist. It is separate
// from a transport error: the store is fine, the collection is not there.
var ErrCollectionNotFound = errors.New("collection not found")

// ErrCollectionSchema marks a collection that EXISTS but does not have the
// schema Argos indexes with: its vector is not named "dense", or it uses the
// old unnamed schema. It is deliberately not ErrCollectionNotFound: the
// collection is there, and a caller that wants to tell "not indexed yet" from
// "indexed with another schema" has to be able to.
var ErrCollectionSchema = errors.New("collection schema mismatch")

// CollectionDim returns the size of the dense vector. A collection that does not
// exist, uses the old unnamed schema, or reports size 0 is an error: returning 0
// would let the caller treat it as a usable dimension.
func (s *Store) CollectionDim(ctx context.Context, name string) (int, error) {
	info, err := s.client.GetCollectionsClient().Get(ctx, &qdrant.GetCollectionInfoRequest{CollectionName: name})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return 0, fmt.Errorf("%w: %s", ErrCollectionNotFound, name)
		}
		return 0, fmt.Errorf("get collection %s: %w", name, err)
	}
	cfg := info.GetResult().GetConfig().GetParams().GetVectorsConfig()
	if cfg.GetParams() != nil {
		return 0, fmt.Errorf("%w: collection %s uses the unnamed vector schema; reindex it with the named one", ErrCollectionSchema, name)
	}
	dense := cfg.GetParamsMap().GetMap()["dense"]
	if dense == nil {
		return 0, fmt.Errorf("%w: %s has no dense vector", ErrCollectionSchema, name)
	}
	if dense.GetSize() == 0 {
		return 0, fmt.Errorf("collection %s reports dimension 0", name)
	}
	return int(dense.GetSize()), nil
}

// EnsurePayloadIndexes creates the indexes the filter paths depend on.
// Qdrant recommends creating them before uploading, not after.
func (s *Store) EnsurePayloadIndexes(ctx context.Context, collection string) error {
	for _, f := range payloadIndexFields {
		_, err := s.client.CreateFieldIndex(ctx, &qdrant.CreateFieldIndexCollection{
			CollectionName: collection,
			FieldName:      f.name,
			FieldType:      f.ftype.Enum(),
			Wait:           ptr(true),
		})
		// The idempotence check reads the gRPC code, not the message: the
		// English text of the error is not a contract, and a server error
		// that happens to contain those words must not be swallowed.
		if err != nil && status.Code(err) != codes.AlreadyExists {
			return fmt.Errorf("qdrant: index %s on %s: %w", f.name, collection, err)
		}
	}
	return nil
}

// Upsert writes points and waits for the change to be applied.
func (s *Store) Upsert(ctx context.Context, collection string, points []Point) error {
	return s.UpsertWithWait(ctx, collection, points, true)
}

// UpsertWithWait controls whether the write blocks until indexing finishes.
// Bulk ingestion uses false and waits once at the end: wait=true is 3–5x slower
// per batch.
func (s *Store) UpsertWithWait(ctx context.Context, collection string, points []Point, wait bool) error {
	if len(points) == 0 {
		return nil
	}
	batch := make([]*qdrant.PointStruct, len(points))
	for i, p := range points {
		vectors := map[string]*qdrant.Vector{
			"dense": {Vector: &qdrant.Vector_Dense{Dense: &qdrant.DenseVector{Data: p.Vector}}},
		}
		if len(p.SparseIndices) > 0 {
			vectors["sparse"] = &qdrant.Vector{Vector: &qdrant.Vector_Sparse{Sparse: &qdrant.SparseVector{
				Indices: p.SparseIndices, Values: p.SparseValues,
			}}}
		}
		// TryValueMap, not NewValueMap: the latter panics when the payload
		// holds a type Qdrant cannot encode, and a panic in the indexer or
		// in the daemon takes the whole process down.
		payload, err := qdrant.TryValueMap(p.Payload)
		if err != nil {
			return fmt.Errorf("qdrant: upsert into %s: payload of point %d: %w", collection, i, err)
		}
		batch[i] = &qdrant.PointStruct{
			Id:      qdrant.NewID(p.ID),
			Vectors: qdrant.NewVectorsMap(vectors),
			Payload: payload,
		}
	}
	_, err := s.client.Upsert(ctx, &qdrant.UpsertPoints{
		CollectionName: collection,
		Wait:           ptr(wait),
		Points:         batch,
	})
	if err != nil {
		return fmt.Errorf("qdrant: upsert into %s: %w", collection, err)
	}
	return nil
}

// SetPayload rewrites the payload of a point without touching its vector.
//
// The write is an overwrite, not a merge: a field that disappeared from the
// payload (a tag that was removed from the frontmatter) has to disappear
// from the point too, or the index keeps answering with the old metadata.
// The payload sent has to be the complete one: an overwrite replaces
// everything the point carried.
func (s *Store) SetPayload(ctx context.Context, collection string, id string, payload map[string]any) error {
	if id == "" {
		return nil
	}
	// TryValueMap, not NewValueMap: the latter panics when the payload
	// holds a type Qdrant cannot encode.
	values, err := qdrant.TryValueMap(payload)
	if err != nil {
		return fmt.Errorf("qdrant: set payload in %s: %w", collection, err)
	}
	_, err = s.client.OverwritePayload(ctx, &qdrant.SetPayloadPoints{
		CollectionName: collection,
		Wait:           ptr(true),
		Payload:        values,
		PointsSelector: qdrant.NewPointsSelectorIDs([]*qdrant.PointId{qdrant.NewID(id)}),
	})
	if err != nil {
		return fmt.Errorf("qdrant: set payload in %s: %w", collection, err)
	}
	return nil
}

// Search returns the closest points to a vector.
func (s *Store) Search(ctx context.Context, collection string, vector []float32, limit int, filter map[string]string) ([]Hit, error) {
	req := &qdrant.QueryPoints{
		CollectionName: collection,
		Query:          qdrant.NewQueryDense(vector),
		Using:          ptr("dense"),
		Limit:          ptr(uint64(limit)),
		WithPayload:    qdrant.NewWithPayload(true),
	}
	flt, err := filterFor(filter)
	if err != nil {
		return nil, fmt.Errorf("qdrant: search %s: %w", collection, err)
	}
	req.Filter = flt
	res, err := s.client.Query(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("qdrant: search %s: %w", collection, err)
	}
	out := make([]Hit, 0, len(res))
	for _, p := range res {
		out = append(out, Hit{ID: p.GetId().GetUuid(), Score: p.GetScore(), Payload: payloadOf(p.GetPayload())})
	}
	return out, nil
}

// SearchHybrid fuses dense and sparse candidates with RRF. With an empty
// sparse vector it falls back to dense-only.
func (s *Store) SearchHybrid(ctx context.Context, collection string, dense []float32, sparseIdx []uint32, sparseVal []float32, limit int, filter map[string]string) ([]Hit, error) {
	if len(sparseIdx) == 0 {
		return s.Search(ctx, collection, dense, limit, filter)
	}
	flt, err := filterFor(filter)
	if err != nil {
		return nil, fmt.Errorf("qdrant: hybrid search %s: %w", collection, err)
	}
	req := &qdrant.QueryPoints{
		CollectionName: collection,
		Prefetch: []*qdrant.PrefetchQuery{
			{Query: qdrant.NewQueryDense(dense), Using: ptr("dense"), Limit: ptr(uint64(limit)), Filter: flt},
			{Query: qdrant.NewQuerySparse(sparseIdx, sparseVal), Using: ptr("sparse"), Limit: ptr(uint64(limit)), Filter: flt},
		},
		Query:       qdrant.NewQueryFusion(qdrant.Fusion_RRF),
		Limit:       ptr(uint64(limit)),
		WithPayload: qdrant.NewWithPayload(true),
		// The filter goes in the three places on purpose: Qdrant applies the
		// filter of the fusion query BEFORE the fusion, so it does not
		// filter the fused result. The prefetches carry it so each leg
		// retrieves only what matches. Removing one of the three changes
		// the result, so all three stay.
		Filter: flt,
	}
	res, err := s.client.Query(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("qdrant: hybrid search %s: %w", collection, err)
	}
	out := make([]Hit, 0, len(res))
	for _, p := range res {
		out = append(out, Hit{ID: p.GetId().GetUuid(), Score: p.GetScore(), Payload: payloadOf(p.GetPayload())})
	}
	return out, nil
}

// DeleteByPayload removes every point whose field matches the value.
func (s *Store) DeleteByPayload(ctx context.Context, collection, field, value string) error {
	flt, err := filterFor(map[string]string{field: value})
	if err != nil {
		return fmt.Errorf("qdrant: delete from %s: %w", collection, err)
	}
	_, err = s.client.Delete(ctx, &qdrant.DeletePoints{
		CollectionName: collection,
		Wait:           ptr(true),
		Points:         qdrant.NewPointsSelectorFilter(flt),
	})
	if err != nil {
		return fmt.Errorf("qdrant: delete from %s: %w", collection, err)
	}
	return nil
}

// DeleteByIDs removes specific points, used when chunk content changes.
func (s *Store) DeleteByIDs(ctx context.Context, collection string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	// gRPC rejects oversized messages; 256 ids per call is well under the limit.
	for start := 0; start < len(ids); start += 256 {
		end := start + 256
		if end > len(ids) {
			end = len(ids)
		}
		if err := s.deleteIDs(ctx, collection, ids[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) deleteIDs(ctx context.Context, collection string, ids []string) error {
	pointIDs := make([]*qdrant.PointId, len(ids))
	for i, id := range ids {
		pointIDs[i] = qdrant.NewID(id)
	}
	_, err := s.client.Delete(ctx, &qdrant.DeletePoints{
		CollectionName: collection,
		Wait:           ptr(true),
		Points:         qdrant.NewPointsSelectorIDs(pointIDs),
	})
	if err != nil {
		return fmt.Errorf("qdrant: delete ids from %s: %w", collection, err)
	}
	return nil
}

// Count returns the number of points matching the filter.
func (s *Store) Count(ctx context.Context, collection string, filter map[string]string) (uint64, error) {
	req := &qdrant.CountPoints{CollectionName: collection, Exact: ptr(true)}
	flt, err := filterFor(filter)
	if err != nil {
		return 0, fmt.Errorf("qdrant: count %s: %w", collection, err)
	}
	req.Filter = flt
	n, err := s.client.Count(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("qdrant: count %s: %w", collection, err)
	}
	return n, nil
}

// DeleteCollection drops a collection and everything in it. A missing
// collection is not an error: the base may have been removed out of band.
func (s *Store) DeleteCollection(ctx context.Context, name string) error {
	err := s.client.DeleteCollection(ctx, name)
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

// payloadIndexFields is the payload schema the store indexes, and it is also
// the schema the filters can express: a field indexed as an integer is
// matched as an integer, because a keyword match against an integer payload
// returns zero results without an error.
var payloadIndexFields = []struct {
	name  string
	ftype qdrant.FieldType
}{
	{"path", qdrant.FieldType_FieldTypeKeyword},
	{"dirs", qdrant.FieldType_FieldTypeKeyword},
	{"file_hash", qdrant.FieldType_FieldTypeKeyword},
	{"mtime", qdrant.FieldType_FieldTypeInteger},
	{"tags", qdrant.FieldType_FieldTypeKeyword},
	{"lang", qdrant.FieldType_FieldTypeKeyword},
}

// fieldTypeOf returns the payload type the store indexes a field with, and
// whether the store knows the field at all. A field the store does not index
// has no known type: the payload may hold it as a string or as a number.
func fieldTypeOf(name string) (qdrant.FieldType, bool) {
	for _, f := range payloadIndexFields {
		if f.name == name {
			return f.ftype, true
		}
	}
	return qdrant.FieldType_FieldTypeKeyword, false
}

// vectorNames lists the named vectors of a collection, so a diagnosis can
// name the one the collection really uses.
func vectorNames(vectors map[string]*qdrant.VectorParams) []string {
	names := make([]string, 0, len(vectors))
	for name := range vectors {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// filterFor turns the string filters into Qdrant conditions.
//
// The type of the field decides the match: a keyword match against an
// integer payload returns zero results and no error, so a filter that
// matches nothing silently is the worst possible outcome. A field the store
// indexes as an integer is matched as an integer, and a value that is not an
// integer is an error. A field the store does not index has no known type, so
// it gets both matches: the payload may hold it as a string or as a number,
// and either one has to be found.
//
// An empty map means no filter at all: Qdrant reads an empty conjunction as
// "match nothing", so there is nothing to send.
func filterFor(fields map[string]string) (*qdrant.Filter, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	must := make([]*qdrant.Condition, 0, len(fields))
	for k, v := range fields {
		cond, err := conditionFor(k, v)
		if err != nil {
			return nil, err
		}
		must = append(must, cond)
	}
	return &qdrant.Filter{Must: must}, nil
}

// conditionFor builds the condition for one field.
func conditionFor(field, value string) (*qdrant.Condition, error) {
	ftype, known := fieldTypeOf(field)
	switch {
	case known && ftype == qdrant.FieldType_FieldTypeInteger:
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("filter on %s: %q is not an integer", field, value)
		}
		return qdrant.NewMatchInt(field, n), nil
	case known:
		return qdrant.NewMatch(field, value), nil
	}
	// Unknown field: the payload may hold it as a string or as a number.
	keyword := qdrant.NewMatch(field, value)
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return keyword, nil
	}
	return &qdrant.Condition{ConditionOneOf: &qdrant.Condition_Filter{Filter: &qdrant.Filter{
		Should: []*qdrant.Condition{keyword, qdrant.NewMatchInt(field, n)},
	}}}, nil
}

// payloadOf keeps the payload types: a token count is an integer, not a
// string, and losing that forces the caller to re-parse everything.
func payloadOf(in map[string]*qdrant.Value) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if val, ok := valueToAny(v); ok {
			out[k] = val
		}
	}
	return out
}

// valueToAny converts one payload value keeping its type. It returns false
// for the kinds the store cannot represent (null, datetime, bytes).
func valueToAny(v *qdrant.Value) (any, bool) {
	if v == nil {
		return nil, false
	}
	switch kind := v.Kind.(type) {
	case *qdrant.Value_StringValue:
		return kind.StringValue, true
	case *qdrant.Value_IntegerValue:
		return kind.IntegerValue, true
	case *qdrant.Value_DoubleValue:
		return kind.DoubleValue, true
	case *qdrant.Value_BoolValue:
		return kind.BoolValue, true
	case *qdrant.Value_ListValue:
		// Tags come back as a list; dropping them silently broke filters.
		// Every item keeps its type: a list of numbers is not a list of
		// empty strings, and the caller cannot guess what was there.
		items := make([]any, 0, len(kind.ListValue.GetValues()))
		for _, item := range kind.ListValue.GetValues() {
			if v, ok := valueToAny(item); ok {
				items = append(items, v)
			}
		}
		return items, true
	case *qdrant.Value_StructValue:
		fields := kind.StructValue.GetFields()
		m := make(map[string]any, len(fields))
		for fk, fv := range fields {
			if v, ok := valueToAny(fv); ok {
				m[fk] = v
			}
		}
		return m, true
	}
	return nil, false
}

func ptr[T any](v T) *T { return &v }
