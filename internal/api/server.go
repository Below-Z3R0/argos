// Package api exposes the engine over HTTP.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Below-Z3R0/argos/internal/service"
)

// Engine is the subset of the service the HTTP layer uses.
type Engine interface {
	Search(ctx context.Context, req service.SearchRequest) (service.SearchResponse, error)
	Status(ctx context.Context) service.Status
	Metrics() string
	Ready(ctx context.Context) error
	Load(ctx context.Context, kind string) error
	LoadModel(ctx context.Context, id string) error
	Unload(kind string)
	UnloadModel(id string) error
}

// Server wires the handlers.
type Server struct {
	engine Engine
}

// logger receives the panic reports of the recovery middleware. It is the
// standard logger, the same one the daemon uses, so a panic lands in the same
// stream. It is a package variable so the tests can capture it.
var logger = log.Default()

// New returns a server.
func New(e Engine) *Server { return &Server{engine: e} }

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/search", s.search)
	mux.HandleFunc("/v1/status", s.status)
	mux.HandleFunc("/v1/models/load", s.load)
	mux.HandleFunc("/v1/models/unload", s.unload)
	mux.HandleFunc("/metrics", s.metrics)
	mux.HandleFunc("/readyz", s.readyz)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		fmt.Fprintln(w, "ok")
	})
	return recoverMiddleware(mux)
}

// recoverMiddleware turns a panic inside a handler into a 500 with a neutral
// message. net/http already recovers per connection, so the process survives,
// but the connection dies without a response and the client sees a transport
// error (EOF or connection reset) instead of a status code. See bugs.md,
// BUG-001.
func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		guard := &writerGuard{ResponseWriter: w}
		defer func() {
			if p := recover(); p != nil {
				logger.Printf("api: panic en %s %s: %v\n%s", r.Method, r.URL.Path, p, debug.Stack())
				if !guard.wrote {
					writeError(guard, http.StatusInternalServerError, codeInternalError, "error interno del servidor")
				}
			}
		}()
		next.ServeHTTP(guard, r)
	})
}

// writerGuard remembers whether the handler already wrote a response, so the
// recovery path does not try to send a second status line.
type writerGuard struct {
	http.ResponseWriter
	wrote bool
}

func (g *writerGuard) WriteHeader(code int) {
	g.wrote = true
	g.ResponseWriter.WriteHeader(code)
}

func (g *writerGuard) Write(b []byte) (int, error) {
	g.wrote = true
	return g.ResponseWriter.Write(b)
}

// requireMethod answers 405 and returns false when the request method is not
// the one the route serves. Every route in this module is either POST (it
// writes) or GET (it reads): no route takes a write method on a read-only
// path. See bugs.md, BUG-007.
func requireMethod(w http.ResponseWriter, r *http.Request, want string) bool {
	if r.Method == want {
		return true
	}
	w.Header().Set("Allow", want)
	writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "método no permitido")
	return false
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	defer r.Body.Close()
	var req searchRequest
	if err := decodeJSON(w, r, 1<<20, &req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, decodeError(err))
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, "query vacía")
		return
	}
	// path_prefix is the CLI's --path-prefix: an exact match on "dirs" (the
	// ancestors stored per chunk) restricts the search to that subtree.
	if p := strings.Trim(req.PathPrefix, "/"); p != "" {
		if req.Filter == nil {
			req.Filter = map[string]string{}
		}
		req.Filter["dirs"] = p
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	resp, err := s.engine.Search(ctx, req.SearchRequest)
	if err != nil {
		status, code := statusForError(err)
		writeError(w, status, code, err.Error())
		return
	}
	writeJSON(w, resp)
}

// searchRequest is the body of POST /v1/search: the service contract plus
// path_prefix, which the handler turns into the "dirs" filter.
type searchRequest struct {
	service.SearchRequest
	PathPrefix string `json:"path_prefix,omitempty"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, s.engine.Status(r.Context()))
}

// errTrailingJSON is what decodeJSON returns when the body holds more than
// one JSON value.
var errTrailingJSON = errors.New("el cuerpo tiene más de un valor JSON")

// errorBody is the JSON envelope of an error response. The code is the
// stable, machine-readable name of the failure and the message is what the
// person reads.
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// The codes of the error contract. They are part of the API: a client
// branches on the code, not on the message.
const (
	codeInvalidRequest     = "invalid_request"
	codeCollectionNotFound = "collection_not_found"
	codeMethodNotAllowed   = "method_not_allowed"
	codeInternalError      = "internal_error"
	codeStoreUnavailable   = "store_unavailable"
	codeModelUnavailable   = "model_unavailable"
	codeTimeout            = "timeout"
	codeNotReady           = "not_ready"
)

// writeError answers with the error envelope: the code, the message and the
// status. The body is JSON in every error of the API, so a client parses it
// the same way whatever the failure was.
func writeError(w http.ResponseWriter, status int, code, message string) {
	var body errorBody
	body.Error.Code = code
	body.Error.Message = message
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// statusForError maps an error of the engine to the status and the code of
// the answer. The order is the contract: the most specific failure wins.
func statusForError(err error) (int, string) {
	switch {
	case errors.Is(err, service.ErrInvalidRequest):
		return http.StatusBadRequest, codeInvalidRequest
	case errors.Is(err, service.ErrCollectionNotFound):
		return http.StatusNotFound, codeCollectionNotFound
	case errors.Is(err, service.ErrModelUnavailable):
		return http.StatusServiceUnavailable, codeModelUnavailable
	case errors.Is(err, service.ErrStoreUnavailable):
		return http.StatusBadGateway, codeStoreUnavailable
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, codeTimeout
	default:
		return http.StatusInternalServerError, codeInternalError
	}
}

// decodeJSON decodes EXACTLY ONE JSON value from the request body.
//
// json.Decoder.Decode reads one value and leaves the rest of the stream
// untouched, so a body like `{"query":"x"} <basura>` used to be accepted with
// 200 and the garbage was dropped on the floor. The second Decode must hit
// io.EOF; anything else means there is more data than one value (BUG-006).
func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra json.RawMessage
	err := dec.Decode(&extra)
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return err
	default:
		return errTrailingJSON
	}
}

// decodeError explains why a body could not be decoded. A body over the
// limit is not invalid JSON: the JSON was fine, it was just huge, and the
// client has to shrink it, not fix the syntax. The status code stays 400 for
// both (a 413 would change the contract; see bugs.md, BUG-003).
func decodeError(err error) string {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return "cuerpo demasiado grande: " + err.Error()
	}
	return "JSON inválido: " + err.Error()
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprint(w, s.engine.Metrics())
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.engine.Ready(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, codeNotReady, "no listo: "+err.Error())
		return
	}
	fmt.Fprintln(w, "ready")
}

type modelAction struct {
	Model string `json:"model"`
}

// statusForLoad maps an error from a model load to an HTTP status.
//
// ErrInvalidRequest means the client asked for something that does not exist
// (a catalogue id that is not there, or a model that is neither an embedder
// nor a reranker): 400, "do not retry". Before this mapping EVERY load error
// answered 503, so a client with exponential backoff retried a bad id forever.
//
// The precedence is the same as the search table (ErrInvalidRequest first,
// then ErrModelUnavailable) and the same the engine uses: a catalogue miss
// comes back as a pure ErrInvalidRequest, unwrapped
// (internal/service/engine.go:737). Anything else is the model not being
// available: 503.
func statusForLoad(err error) int {
	if errors.Is(err, service.ErrInvalidRequest) {
		return http.StatusBadRequest
	}
	return http.StatusServiceUnavailable
}

func (s *Server) load(w http.ResponseWriter, r *http.Request) {
	s.modelAction(w, r, true)
}

func (s *Server) unload(w http.ResponseWriter, r *http.Request) {
	s.modelAction(w, r, false)
}

func (s *Server) modelAction(w http.ResponseWriter, r *http.Request, load bool) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	defer r.Body.Close()
	var req modelAction
	if err := decodeJSON(w, r, 1<<16, &req); err != nil {
		writeError(w, http.StatusBadRequest, codeInvalidRequest, decodeError(err))
		return
	}
	// The model is trimmed before anything else: a client that sends only
	// whitespace means "all", and a real id with padding around it has to
	// reach the catalogue without the padding. See bugs.md, BUG-010.
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		req.Model = "all"
	}
	if load {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		var err error
		switch req.Model {
		case "embed", "rerank", "all":
			err = s.engine.Load(ctx, req.Model)
		default:
			err = s.engine.LoadModel(ctx, req.Model)
		}
		if err != nil {
			status := statusForLoad(err)
			code := codeModelUnavailable
			if status == http.StatusBadRequest {
				code = codeInvalidRequest
			}
			writeError(w, status, code, err.Error())
			return
		}
	} else {
		switch req.Model {
		case "embed", "rerank", "all":
			s.engine.Unload(req.Model)
		default:
			if err := s.engine.UnloadModel(req.Model); err != nil {
				writeError(w, http.StatusBadRequest, codeInvalidRequest, err.Error())
				return
			}
		}
	}
	writeJSON(w, map[string]any{"model": req.Model, "loaded": load})
}
