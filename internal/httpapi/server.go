// Package httpapi serves the read API over the point-in-time graph.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

// Graph is the storage the API needs.
type Graph interface {
	Ping(ctx context.Context) error
	LoadProjection(ctx context.Context, tenantID uuid.UUID, validAt, knownAt time.Time) (*graph.Projection, error)
	ListImportantBusinessServices(ctx context.Context, tenantID uuid.UUID, validAt time.Time) ([]store.ImportantBusinessService, error)
}

// API holds handler dependencies.
type API struct {
	graph    Graph
	tenantID uuid.UUID
	auth     auth.Authenticator
	log      *slog.Logger
	now      func() time.Time
}

// New builds the API. Every /v1 route requires authentication.
func New(g Graph, tenantID uuid.UUID, authenticator auth.Authenticator, log *slog.Logger) *API {
	return &API{graph: g, tenantID: tenantID, auth: authenticator, log: log, now: time.Now}
}

// Handler returns the routed, instrumented handler.
func (a *API) Handler() http.Handler {
	v1 := http.NewServeMux()
	v1.HandleFunc("GET /v1/graph", a.handleGraph)
	v1.HandleFunc("GET /v1/entities", a.handleListEntities)
	v1.HandleFunc("GET /v1/entities/{id}", a.handleGetEntity)
	v1.HandleFunc("GET /v1/entities/{id}/dependencies", a.handleTraverse(graph.Dependencies))
	v1.HandleFunc("GET /v1/entities/{id}/dependents", a.handleTraverse(graph.Dependents))
	v1.HandleFunc("GET /v1/important-business-services", a.handleListIBS)

	requireAuth := auth.Middleware(a.auth, func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
	})

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.HandleFunc("GET /readyz", a.handleReady)
	root.Handle("/v1/", requireAuth(recordPrincipal(v1)))

	return a.logRequests(root)
}

// timePoint is the bitemporal coordinate of a read.
type timePoint struct {
	ValidAt time.Time `json:"valid_at"`
	KnownAt time.Time `json:"known_at"`
}

func (a *API) parseTimePoint(r *http.Request) (timePoint, error) {
	now := a.now().UTC()
	tp := timePoint{ValidAt: now, KnownAt: now}
	for name, dst := range map[string]*time.Time{"valid_at": &tp.ValidAt, "known_at": &tp.KnownAt} {
		raw := r.URL.Query().Get(name)
		if raw == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return tp, fmt.Errorf("%s must be an RFC 3339 timestamp", name)
		}
		*dst = t.UTC()
	}
	return tp, nil
}

func (a *API) loadProjection(w http.ResponseWriter, r *http.Request) (*graph.Projection, timePoint, bool) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, tp, false
	}
	p, err := a.graph.LoadProjection(r.Context(), a.tenantID, tp.ValidAt, tp.KnownAt)
	if err != nil {
		a.internalError(w, r, "load projection", err)
		return nil, tp, false
	}
	return p, tp, true
}

func (a *API) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.graph.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (a *API) handleGraph(w http.ResponseWriter, r *http.Request) {
	p, tp, ok := a.loadProjection(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		timePoint
		Entities      []graph.Entity       `json:"entities"`
		Relationships []graph.Relationship `json:"relationships"`
	}{tp, p.Entities(), emptyIfNil(p.Relationships())})
}

func (a *API) handleListEntities(w http.ResponseWriter, r *http.Request) {
	p, tp, ok := a.loadProjection(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	entities := make([]graph.Entity, 0)
	for _, e := range p.Entities() {
		if kind == "" || e.Kind == kind {
			entities = append(entities, e)
		}
	}
	writeJSON(w, http.StatusOK, struct {
		timePoint
		Entities []graph.Entity `json:"entities"`
	}{tp, entities})
}

func (a *API) handleGetEntity(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	p, tp, ok := a.loadProjection(w, r)
	if !ok {
		return
	}
	e, found := p.Entity(id)
	if !found {
		writeError(w, http.StatusNotFound, "entity not found at this point in time")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		timePoint
		Entity graph.Entity `json:"entity"`
	}{tp, e})
}

const maxTraversalDepth = 64

func (a *API) handleTraverse(dir graph.Direction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := entityID(w, r)
		if !ok {
			return
		}
		depth := 0
		if raw := r.URL.Query().Get("max_depth"); raw != "" {
			var err error
			if depth, err = strconv.Atoi(raw); err != nil || depth < 1 || depth > maxTraversalDepth {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("max_depth must be between 1 and %d", maxTraversalDepth))
				return
			}
		}
		p, tp, ok := a.loadProjection(w, r)
		if !ok {
			return
		}
		start, found := p.Entity(id)
		if !found {
			writeError(w, http.StatusNotFound, "entity not found at this point in time")
			return
		}
		kind := r.URL.Query().Get("kind")
		reached := make([]graph.Reached, 0)
		for _, item := range p.Traverse(id, dir, depth) {
			if kind == "" || item.Entity.Kind == kind {
				reached = append(reached, item)
			}
		}
		writeJSON(w, http.StatusOK, struct {
			timePoint
			Entity  graph.Entity    `json:"entity"`
			Reached []graph.Reached `json:"reached"`
		}{tp, start, reached})
	}
}

func (a *API) handleListIBS(w http.ResponseWriter, r *http.Request) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.URL.Query().Has("known_at") {
		writeError(w, http.StatusBadRequest, "known_at is not supported here: designations and tolerances record valid time only")
		return
	}
	services, err := a.graph.ListImportantBusinessServices(r.Context(), a.tenantID, tp.ValidAt)
	if err != nil {
		a.internalError(w, r, "list important business services", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ValidAt  time.Time                        `json:"valid_at"`
		Services []store.ImportantBusinessService `json:"important_business_services"`
	}{tp.ValidAt, services})
}

func entityID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "entity id must be a UUID")
		return "", false
	}
	return id.String(), true
}

func emptyIfNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (a *API) internalError(w http.ResponseWriter, r *http.Request, op string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	a.log.ErrorContext(r.Context(), "request failed", "op", op, "error", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// requestInfo carries facts learned inside the handler chain back out to the
// access log.
type requestInfo struct {
	subject string
}

type requestInfoKey struct{}

func recordPrincipal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if info, ok := r.Context().Value(requestInfoKey{}).(*requestInfo); ok {
			if p, ok := auth.PrincipalFrom(r.Context()); ok {
				info.subject = p.Subject
			}
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// logRequests writes one access-log line per API request, including who made
// it. The map is sensitive, so reads are attributable.
func (a *API) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		info := &requestInfo{}
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), requestInfoKey{}, info)))
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			return
		}
		a.log.InfoContext(r.Context(), "request",
			"method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
			"status", rec.status, "subject", info.subject,
			"duration_ms", time.Since(start).Milliseconds())
	})
}
