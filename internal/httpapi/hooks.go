package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/smerphy/resilience-battlestation/internal/store"
)

// IncidentHooks holds the signing secrets of the inbound incident webhooks.
// An endpoint with no secret answers 404.
type IncidentHooks struct {
	PagerDutySecret string
	GenericSecret   string
}

// SetIncidentHooks configures the inbound incident webhooks.
func (a *API) SetIncidentHooks(h IncidentHooks) { a.hooks = h }

const maxHookBody = 1 << 20

// pagerDutyAttribute is the entity attribute that holds a PagerDuty service id.
const pagerDutyAttribute = "pagerduty_service_id"

var eventKindPattern = regexp.MustCompile(`[^a-z0-9_]+`)

// readSignedBody reads the body and checks it against the signatures offered.
// Each candidate is a hex HMAC-SHA256 of the body under the secret.
func (a *API) readSignedBody(w http.ResponseWriter, r *http.Request, secret string, candidates []string) ([]byte, bool) {
	if secret == "" {
		writeError(w, http.StatusNotFound, "not found")
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxHookBody))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "the body is too large")
		return nil, false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, candidate := range candidates {
		got, err := hex.DecodeString(strings.TrimSpace(candidate))
		if err == nil && hmac.Equal(got, want) {
			return body, true
		}
	}
	writeError(w, http.StatusUnauthorized, "the signature does not match")
	return nil, false
}

// signatures pulls the values with the given prefix out of a header that
// lists signatures separated by commas, such as "v1=abc,v1=def".
func signatures(header, prefix string) []string {
	var out []string
	for _, part := range strings.Split(header, ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), prefix); ok {
			out = append(out, v)
		}
	}
	return out
}

func (a *API) applyHookEvent(w http.ResponseWriter, r *http.Request, ev store.ExternalIncidentEvent, refs, attributes []string) {
	ev.Kind = strings.Trim(eventKindPattern.ReplaceAllString(strings.ToLower(ev.Kind), "_"), "_")
	if ev.ExternalID == "" || len(ev.ExternalID) > 200 || ev.Kind == "" || len(ev.Kind) > 60 || len(ev.EventID) > 200 {
		writeError(w, http.StatusUnprocessableEntity, "the event needs an incident id and an event type")
		return
	}
	ids, unmatched, err := a.store.ResolveIncidentEntities(r.Context(), a.tenantID, refs, attributes)
	if err != nil {
		a.internalError(w, r, "resolve incident entities", err)
		return
	}
	ev.EntityIDs = ids
	if len(ids) == 0 && len(unmatched) > 0 {
		// Kept on the timeline so someone can see why nothing was linked.
		ev.Detail["unmatched"] = unmatched
	}
	result, err := a.store.ApplyExternalIncidentEvent(r.Context(), a.tenantID, ev)
	if err != nil {
		a.writeStoreError(w, r, "apply incident event", err)
		return
	}
	a.log.Info("incident webhook", "source", ev.Source, "kind", ev.Kind, "outcome", result.Outcome, "incident", result.IncidentID)
	writeJSON(w, http.StatusAccepted, result)
}

// handlePagerDutyHook receives PagerDuty V3 webhook events.
func (a *API) handlePagerDutyHook(w http.ResponseWriter, r *http.Request) {
	body, ok := a.readSignedBody(w, r, a.hooks.PagerDutySecret, signatures(r.Header.Get("X-PagerDuty-Signature"), "v1="))
	if !ok {
		return
	}
	var envelope struct {
		Event struct {
			ID         string    `json:"id"`
			EventType  string    `json:"event_type"`
			OccurredAt time.Time `json:"occurred_at"`
			Data       struct {
				ID        string     `json:"id"`
				Type      string     `json:"type"`
				HTMLURL   string     `json:"html_url"`
				Number    int        `json:"number"`
				Title     string     `json:"title"`
				Status    string     `json:"status"`
				Urgency   string     `json:"urgency"`
				CreatedAt *time.Time `json:"created_at"`
				Service   struct {
					ID      string `json:"id"`
					Summary string `json:"summary"`
				} `json:"service"`
				Priority *struct {
					Summary string `json:"summary"`
				} `json:"priority"`
			} `json:"data"`
		} `json:"event"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		writeError(w, http.StatusBadRequest, "the body is not valid JSON")
		return
	}
	e := envelope.Event
	kind, isIncident := strings.CutPrefix(e.EventType, "incident.")
	// Other events, such as notes, describe something other than the incident itself.
	if !isIncident || e.Data.Type != "incident" {
		writeJSON(w, http.StatusAccepted, store.ExternalIncidentResult{Outcome: "ignored"})
		return
	}
	severity := "sev3"
	if e.Data.Urgency == "high" {
		severity = "sev2"
	}
	if e.Data.Priority != nil {
		switch strings.ToUpper(strings.TrimSpace(e.Data.Priority.Summary)) {
		case "P1":
			severity = "sev1"
		case "P2":
			severity = "sev2"
		case "P3":
			severity = "sev3"
		case "P4", "P5":
			severity = "sev4"
		}
	}
	started := e.OccurredAt
	if e.Data.CreatedAt != nil {
		started = *e.Data.CreatedAt
	}
	a.applyHookEvent(w, r, store.ExternalIncidentEvent{
		Source: "pagerduty", ExternalID: e.Data.ID, EventID: e.ID, Kind: kind, Opens: kind != "resolved",
		Title: e.Data.Title, Severity: severity, URL: httpURL(e.Data.HTMLURL), StartedAt: started,
		Detail: map[string]any{"status": e.Data.Status, "service": e.Data.Service.Summary, "number": e.Data.Number},
	}, []string{e.Data.Service.ID, e.Data.Service.Summary}, []string{pagerDutyAttribute})
}

// handleGenericIncidentHook receives incident events from any tool that can
// post signed JSON.
func (a *API) handleGenericIncidentHook(w http.ResponseWriter, r *http.Request) {
	body, ok := a.readSignedBody(w, r, a.hooks.GenericSecret, signatures(r.Header.Get("X-Battlestation-Signature"), "sha256="))
	if !ok {
		return
	}
	var event struct {
		Source      string     `json:"source"`
		ExternalID  string     `json:"external_id"`
		EventID     string     `json:"event_id"`
		Event       string     `json:"event"`
		Title       string     `json:"title"`
		Description string     `json:"description"`
		Severity    string     `json:"severity"`
		URL         string     `json:"url"`
		StartedAt   *time.Time `json:"started_at"`
		Entities    []string   `json:"entities"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		writeError(w, http.StatusBadRequest, "the body is not valid JSON")
		return
	}
	source := strings.Trim(eventKindPattern.ReplaceAllString(strings.ToLower(event.Source), "_"), "_")
	if source == "" || source == store.SourceManual || len(source) > 40 || len(event.Entities) > 200 {
		writeError(w, http.StatusUnprocessableEntity, "the event needs a source naming the sending tool")
		return
	}
	if event.Event == "" {
		event.Event = "triggered"
	}
	ev := store.ExternalIncidentEvent{
		Source: source, ExternalID: event.ExternalID, EventID: event.EventID, Kind: event.Event, Opens: event.Event != "resolved",
		Title: event.Title, Description: event.Description, Severity: event.Severity, URL: httpURL(event.URL),
		Detail: map[string]any{},
	}
	if event.StartedAt != nil {
		ev.StartedAt = *event.StartedAt
	}
	a.applyHookEvent(w, r, ev, event.Entities, nil)
}

// httpURL returns raw if it is an http or https URL, so that a link shown in
// the UI cannot carry another scheme.
func httpURL(raw string) string {
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		return raw
	}
	return ""
}
