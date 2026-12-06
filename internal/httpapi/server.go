// Package httpapi serves the read API over the point-in-time graph.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/discovery"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/store"
	"github.com/smerphy/resilience-battlestation/internal/webui"
)

// UIConfig is what the web UI needs to sign users in. It is public.
type UIConfig struct {
	AuthMode     string `json:"auth_mode"`
	OIDCIssuer   string `json:"oidc_issuer,omitempty"`
	OIDCClientID string `json:"oidc_client_id,omitempty"`
	OIDCScopes   string `json:"oidc_scopes,omitempty"`
}

// API holds handler dependencies.
type API struct {
	store    *store.Store
	tenantID uuid.UUID
	auth     auth.Authenticator
	ui       UIConfig
	log      *slog.Logger
	now      func() time.Time

	discovery *discovery.Service
	hooks     IncidentHooks
}

// New builds the API. Every /v1 route requires authentication and a role.
func New(st *store.Store, tenantID uuid.UUID, authenticator auth.Authenticator, ui UIConfig, log *slog.Logger) *API {
	return &API{
		store: st, tenantID: tenantID, auth: authenticator, ui: ui, log: log, now: time.Now,
		discovery: discovery.NewService(st, tenantID, log, ""),
	}
}

// Discovery returns the service that runs connectors, for the caller to
// configure and schedule.
func (a *API) Discovery() *discovery.Service { return a.discovery }

// Handler returns the routed, instrumented handler.
func (a *API) Handler() http.Handler {
	v1 := http.NewServeMux()
	route := func(pattern, role string, h http.HandlerFunc) {
		v1.HandleFunc(pattern, requireRole(role, h))
	}

	// Any authenticated caller may ask who they are, even with no role.
	v1.HandleFunc("GET /v1/me", a.handleMe)

	route("GET /v1/taxonomy", auth.RoleViewer, a.handleTaxonomy)
	route("GET /v1/graph", auth.RoleViewer, a.handleGraph)
	route("GET /v1/entities", auth.RoleViewer, a.handleListEntities)
	route("GET /v1/entities/{id}", auth.RoleViewer, a.handleGetEntity)
	route("GET /v1/entities/{id}/dependencies", auth.RoleViewer, a.handleTraverse(graph.Dependencies))
	route("GET /v1/entities/{id}/dependents", auth.RoleViewer, a.handleTraverse(graph.Dependents))
	route("GET /v1/entities/{id}/map", auth.RoleViewer, a.handleMap)
	route("GET /v1/registry", auth.RoleViewer, a.handleRegistry)
	route("GET /v1/analysis", auth.RoleViewer, a.handleAnalysis)
	route("GET /v1/posture", auth.RoleViewer, a.handlePosture)
	route("POST /v1/self-assessment", auth.RoleViewer, a.handleSelfAssessment)

	route("GET /v1/connectors", auth.RoleViewer, a.handleListConnectors)
	route("POST /v1/connectors/{id}/run", auth.RoleEditor, a.handleRunConnector)
	route("GET /v1/drift", auth.RoleViewer, a.handleListDrift)
	route("POST /v1/drift/{id}/accept", auth.RoleEditor, a.handleAcceptDrift)
	route("POST /v1/drift/{id}/dismiss", auth.RoleEditor, a.handleDismissDrift)

	route("GET /v1/scenarios", auth.RoleViewer, a.handleListScenarios)
	route("POST /v1/scenarios", auth.RoleEditor, a.handleSaveScenario)
	route("PUT /v1/scenarios/{id}", auth.RoleEditor, a.handleSaveScenario)
	route("POST /v1/scenarios/{id}/archive", auth.RoleEditor, a.handleArchiveScenario)
	route("POST /v1/scenarios/{id}/simulate", auth.RoleViewer, a.handleSimulateScenario)
	route("POST /v1/scenarios/{id}/tests", auth.RoleEditor, a.handleRecordScenarioTest)
	route("GET /v1/scenario-tests", auth.RoleViewer, a.handleListScenarioTests)
	route("GET /v1/scenario-tests/{id}", auth.RoleViewer, a.handleGetScenarioTest)
	route("GET /v1/remediations", auth.RoleViewer, a.handleListRemediations)
	route("POST /v1/remediations", auth.RoleEditor, a.handleCreateRemediation)
	// Editors change an action; approvers accept or reopen a risk. The handler tells them apart.
	route("PATCH /v1/remediations/{id}", auth.RoleViewer, a.handleUpdateRemediation)

	a.incidentRoutes(route)
	a.thirdPartyRoutes(route)

	route("POST /v1/designations", auth.RoleEditor, a.handleProposeDesignation)
	route("POST /v1/tolerances", auth.RoleEditor, a.handleProposeTolerance)
	route("POST /v1/attestations", auth.RoleEditor, a.handleAttest)
	for action, role := range map[store.DecisionAction]string{
		store.ActionApprove:  auth.RoleApprover,
		store.ActionReject:   auth.RoleApprover,
		store.ActionEnd:      auth.RoleApprover,
		store.ActionWithdraw: auth.RoleEditor,
	} {
		route("POST /v1/designations/{id}/"+string(action), role, a.handleDecide(action, a.store.DecideDesignation))
		route("POST /v1/tolerances/{id}/"+string(action), role, a.handleDecide(action, a.store.DecideTolerance))
	}

	requireAuth := auth.Middleware(a.auth, func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
	})

	issuerOrigin := ""
	if u, err := url.Parse(a.ui.OIDCIssuer); err == nil && u.Host != "" {
		issuerOrigin = u.Scheme + "://" + u.Host
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.HandleFunc("GET /readyz", a.handleReady)
	root.HandleFunc("GET /config.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, a.ui)
	})
	// Incident tools authenticate by signing the body, not with a bearer token.
	root.HandleFunc("POST /hooks/incidents/pagerduty", a.handlePagerDutyHook)
	root.HandleFunc("POST /hooks/incidents/generic", a.handleGenericIncidentHook)
	root.Handle("/v1/", requireAuth(recordPrincipal(v1)))
	root.Handle("/", webui.Handler(issuerOrigin))

	return a.logRequests(root)
}

func requireRole(role string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if p, ok := auth.PrincipalFrom(r.Context()); !ok || !p.Can(role) {
			writeError(w, http.StatusForbidden, "your account does not have the "+role+" role")
			return
		}
		next(w, r)
	}
}

// actor returns the name recorded against the caller's writes.
func actor(r *http.Request) string {
	p, _ := auth.PrincipalFrom(r.Context())
	return p.Name()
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
	p, err := a.store.LoadProjection(r.Context(), a.tenantID, tp.ValidAt, tp.KnownAt)
	if err != nil {
		a.internalError(w, r, "load projection", err)
		return nil, tp, false
	}
	return p, tp, true
}

func (a *API) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.store.Ping(ctx); err != nil {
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

func (a *API) handleMap(w http.ResponseWriter, r *http.Request) {
	id, ok := entityID(w, r)
	if !ok {
		return
	}
	p, tp, ok := a.loadProjection(w, r)
	if !ok {
		return
	}
	nodes, relationships, found := p.Map(id)
	if !found {
		writeError(w, http.StatusNotFound, "entity not found at this point in time")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		timePoint
		Nodes         []graph.MapNode      `json:"nodes"`
		Relationships []graph.Relationship `json:"relationships"`
	}{tp, nodes, relationships})
}

func (a *API) handleMe(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	if p.Roles == nil {
		p.Roles = []string{}
	}
	writeJSON(w, http.StatusOK, struct {
		auth.Principal
		Name string `json:"name"`
	}{p, p.Name()})
}

func (a *API) handleTaxonomy(w http.ResponseWriter, r *http.Request) {
	tax, err := a.store.LoadTaxonomy(r.Context())
	if err != nil {
		a.internalError(w, r, "load taxonomy", err)
		return
	}
	writeJSON(w, http.StatusOK, tax)
}

func (a *API) handleRegistry(w http.ResponseWriter, r *http.Request) {
	tp, err := a.parseTimePoint(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.URL.Query().Has("known_at") {
		writeError(w, http.StatusBadRequest, "known_at is not supported here: designations and tolerances record valid time only")
		return
	}
	services, err := a.store.LoadRegistry(r.Context(), a.tenantID, tp.ValidAt)
	if err != nil {
		a.internalError(w, r, "load registry", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ValidAt  time.Time             `json:"valid_at"`
		Services []store.RegistryEntry `json:"services"`
	}{tp.ValidAt, services})
}

func (a *API) handleProposeDesignation(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ServiceID              string  `json:"service_id"`
		Rationale              string  `json:"rationale"`
		AccountableExecutiveID *string `json:"accountable_executive_id"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	serviceID, ok := parseUUID(w, "service_id", body.ServiceID)
	if !ok {
		return
	}
	in := store.DesignationProposal{ServiceID: serviceID, Rationale: body.Rationale}
	if body.AccountableExecutiveID != nil && *body.AccountableExecutiveID != "" {
		executiveID, ok := parseUUID(w, "accountable_executive_id", *body.AccountableExecutiveID)
		if !ok {
			return
		}
		in.AccountableExecutiveID = &executiveID
	}
	id, err := a.store.ProposeDesignation(r.Context(), a.tenantID, actor(r), in)
	if err != nil {
		a.writeStoreError(w, r, "propose designation", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "status": store.StatusProposed})
}

func (a *API) handleProposeTolerance(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ServiceID string  `json:"service_id"`
		Metric    string  `json:"metric"`
		Threshold float64 `json:"threshold"`
		Rationale string  `json:"rationale"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	serviceID, ok := parseUUID(w, "service_id", body.ServiceID)
	if !ok {
		return
	}
	id, err := a.store.ProposeTolerance(r.Context(), a.tenantID, actor(r), store.ToleranceProposal{
		ServiceID: serviceID, Metric: body.Metric, Threshold: body.Threshold, Rationale: body.Rationale,
	})
	if err != nil {
		a.writeStoreError(w, r, "propose tolerance", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "status": store.StatusProposed})
}

type decideFunc func(ctx context.Context, tenantID uuid.UUID, actor, id string, action store.DecisionAction, note string) error

func (a *API) handleDecide(action store.DecisionAction, decide decideFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := entityID(w, r)
		if !ok {
			return
		}
		var body struct {
			Note string `json:"note"`
		}
		if r.ContentLength != 0 && !readJSON(w, r, &body) {
			return
		}
		if err := decide(r.Context(), a.tenantID, actor(r), id, action, body.Note); err != nil {
			a.writeStoreError(w, r, string(action), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

const defaultAttestationDays = 90

func (a *API) handleAttest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Items     []store.AttestationTarget `json:"items"`
		Note      string                    `json:"note"`
		ValidDays int                       `json:"valid_days"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.ValidDays == 0 {
		body.ValidDays = defaultAttestationDays
	}
	validFor := time.Duration(body.ValidDays) * 24 * time.Hour
	if err := a.store.Attest(r.Context(), a.tenantID, actor(r), body.Items, body.Note, validFor); err != nil {
		a.writeStoreError(w, r, "attest", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int{"attested": len(body.Items)})
}

const maxBodyBytes = 1 << 20

// readJSON decodes a JSON request body, rejecting unknown fields.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "request body must be valid JSON with known fields only")
		return false
	}
	return true
}

func parseUUID(w http.ResponseWriter, field, raw string) (string, bool) {
	id, err := uuid.Parse(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, field+" must be a UUID")
		return "", false
	}
	return id.String(), true
}

// writeStoreError maps store errors to responses. The store writes these
// messages for end users, so they are returned as they are.
func (a *API) writeStoreError(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusUnprocessableEntity, userMessage(err, store.ErrInvalid))
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, userMessage(err, store.ErrConflict))
	case errors.Is(err, store.ErrForbidden):
		writeError(w, http.StatusForbidden, userMessage(err, store.ErrForbidden))
	case errors.Is(err, store.ErrSelfApproval):
		writeError(w, http.StatusForbidden, err.Error())
	default:
		a.internalError(w, r, op, err)
	}
}

// userMessage strips the sentinel prefix from a wrapped store error.
func userMessage(err, sentinel error) string {
	return strings.TrimPrefix(err.Error(), sentinel.Error()+": ")
}

func entityID(w http.ResponseWriter, r *http.Request) (string, bool) {
	return parseUUID(w, "id", r.PathValue("id"))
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
