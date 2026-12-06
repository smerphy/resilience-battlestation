package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Incident statuses.
const (
	IncidentOpen     = "open"
	IncidentResolved = "resolved"
	IncidentClosed   = "closed"
)

// IncidentSeverities are the severities an incident can have, worst first.
var IncidentSeverities = []string{"sev1", "sev2", "sev3", "sev4"}

// SourceManual marks an incident opened by a person in this system.
const SourceManual = "manual"

// clockSkew is how far ahead of the server a reported time may be.
const clockSkew = 5 * time.Minute

// Incident is a disruption being managed, or one that has been.
type Incident struct {
	ID          string  `json:"id"`
	Source      string  `json:"source"`
	ExternalID  *string `json:"external_id,omitempty"`
	ExternalURL *string `json:"external_url,omitempty"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Severity    string  `json:"severity"`
	Status      string  `json:"status"`

	StartedAt  time.Time  `json:"started_at"`
	DetectedAt time.Time  `json:"detected_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	ClosedAt   *time.Time `json:"closed_at,omitempty"`
	RootCause  string     `json:"root_cause"`
	Lessons    string     `json:"lessons"`

	Reportability          string     `json:"reportability"`
	ReportabilityDecidedAt *time.Time `json:"reportability_decided_at,omitempty"`
	ReportabilityDecidedBy *string    `json:"reportability_decided_by,omitempty"`
	ReportabilityNote      string     `json:"reportability_note"`

	// FinalPosition is the tolerance position stored when it was resolved.
	FinalPosition json.RawMessage `json:"-"`

	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// IncidentEntity is something reported to be failing.
type IncidentEntity struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	AddedAt time.Time `json:"added_at"`
	AddedBy string    `json:"added_by"`
}

// IncidentImpact is one confirmed period of impact on a business service.
type IncidentImpact struct {
	ID          string     `json:"id"`
	ServiceID   string     `json:"service_id"`
	ServiceName string     `json:"service_name"`
	Level       string     `json:"level"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	DeclaredBy  string     `json:"declared_by"`
	EndedBy     *string    `json:"ended_by,omitempty"`
	Note        string     `json:"note"`
}

// IncidentEvent is one entry in the timeline.
type IncidentEvent struct {
	ID     string          `json:"id"`
	At     time.Time       `json:"at"`
	Actor  string          `json:"actor"`
	Kind   string          `json:"kind"`
	Detail json.RawMessage `json:"detail"`
}

// IncidentNotification is a drafted regulatory notification.
type IncidentNotification struct {
	ID          string     `json:"id"`
	Phase       string     `json:"phase"`
	Content     string     `json:"content"`
	GeneratedAt time.Time  `json:"generated_at"`
	GeneratedBy string     `json:"generated_by"`
	SentAt      *time.Time `json:"sent_at,omitempty"`
	SentBy      *string    `json:"sent_by,omitempty"`
	SentTo      *string    `json:"sent_to,omitempty"`
}

// IncidentDetail is an incident with everything recorded against it.
type IncidentDetail struct {
	Incident
	Entities      []IncidentEntity       `json:"entities"`
	Impacts       []IncidentImpact       `json:"impacts"`
	Events        []IncidentEvent        `json:"events"`
	Notifications []IncidentNotification `json:"notifications"`
}

const incidentColumns = `
	i.id::text, i.source, i.external_id, i.external_url, i.title, i.description, i.severity::text, i.status::text,
	i.started_at, i.detected_at, i.resolved_at, i.closed_at, i.root_cause, i.lessons,
	i.reportability::text, i.reportability_decided_at, i.reportability_decided_by, i.reportability_note,
	i.final_position, i.created_at, i.created_by, i.updated_at, i.updated_by`

func scanIncident(row pgx.Row) (Incident, error) {
	var i Incident
	var position []byte
	err := row.Scan(&i.ID, &i.Source, &i.ExternalID, &i.ExternalURL, &i.Title, &i.Description, &i.Severity, &i.Status,
		&i.StartedAt, &i.DetectedAt, &i.ResolvedAt, &i.ClosedAt, &i.RootCause, &i.Lessons,
		&i.Reportability, &i.ReportabilityDecidedAt, &i.ReportabilityDecidedBy, &i.ReportabilityNote,
		&position, &i.CreatedAt, &i.CreatedBy, &i.UpdatedAt, &i.UpdatedBy)
	i.FinalPosition = position
	return i, err
}

// ListIncidents returns incidents that started by asOf, open ones first and
// then the most recent. status narrows to one status when set.
func (s *Store) ListIncidents(ctx context.Context, tenantID uuid.UUID, status string, asOf time.Time) ([]Incident, error) {
	switch status {
	case "", IncidentOpen, IncidentResolved, IncidentClosed:
	default:
		return nil, fmt.Errorf("%w: unknown incident status", ErrInvalid)
	}
	incidents := []Incident{}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `select`+incidentColumns+`
			from incident i
			where ($1 = '' or i.status::text = $1) and i.created_at <= $2
			order by i.status, i.started_at desc`, status, asOf)
		if err != nil {
			return fmt.Errorf("list incidents: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			i, err := scanIncident(rows)
			if err != nil {
				return fmt.Errorf("scan incident: %w", err)
			}
			incidents = append(incidents, i)
		}
		return rows.Err()
	})
	return incidents, err
}

// GetIncident returns one incident with its entities, impacts, timeline and
// notification drafts.
func (s *Store) GetIncident(ctx context.Context, tenantID uuid.UUID, id string) (IncidentDetail, error) {
	d := IncidentDetail{Entities: []IncidentEntity{}, Impacts: []IncidentImpact{}, Events: []IncidentEvent{}, Notifications: []IncidentNotification{}}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		d.Incident, err = scanIncident(tx.QueryRow(ctx, `select`+incidentColumns+` from incident i where i.id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load incident: %w", err)
		}

		rows, err := tx.Query(ctx, `
			select ie.entity_id::text, coalesce(c.name, '(no longer in the map)'), e.kind, ie.added_at, ie.added_by
			from incident_entity ie
			join entity e on e.id = ie.entity_id
			left join entity_current c on c.id = ie.entity_id
			where ie.incident_id = $1 and ie.removed_at is null
			order by 2`, id)
		if err != nil {
			return fmt.Errorf("load incident entities: %w", err)
		}
		d.Entities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (IncidentEntity, error) {
			var e IncidentEntity
			return e, row.Scan(&e.ID, &e.Name, &e.Kind, &e.AddedAt, &e.AddedBy)
		})
		if err != nil {
			return fmt.Errorf("scan incident entities: %w", err)
		}

		rows, err = tx.Query(ctx, `
			select m.id::text, m.service_id::text, coalesce(c.name, '(no longer in the map)'), m.level::text,
			       m.started_at, m.ended_at, m.declared_by, m.ended_by, m.note
			from incident_service_impact m
			left join entity_current c on c.id = m.service_id
			where m.incident_id = $1
			order by m.started_at, m.declared_at`, id)
		if err != nil {
			return fmt.Errorf("load incident impacts: %w", err)
		}
		d.Impacts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (IncidentImpact, error) {
			var m IncidentImpact
			return m, row.Scan(&m.ID, &m.ServiceID, &m.ServiceName, &m.Level, &m.StartedAt, &m.EndedAt, &m.DeclaredBy, &m.EndedBy, &m.Note)
		})
		if err != nil {
			return fmt.Errorf("scan incident impacts: %w", err)
		}

		rows, err = tx.Query(ctx, `
			select id::text, at, actor, kind, detail from incident_event where incident_id = $1 order by at, id`, id)
		if err != nil {
			return fmt.Errorf("load incident events: %w", err)
		}
		d.Events, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (IncidentEvent, error) {
			var e IncidentEvent
			var detail []byte
			err := row.Scan(&e.ID, &e.At, &e.Actor, &e.Kind, &detail)
			e.Detail = detail
			return e, err
		})
		if err != nil {
			return fmt.Errorf("scan incident events: %w", err)
		}

		rows, err = tx.Query(ctx, `
			select id::text, phase::text, content, generated_at, generated_by, sent_at, sent_by, sent_to
			from incident_notification where incident_id = $1 order by generated_at desc`, id)
		if err != nil {
			return fmt.Errorf("load incident notifications: %w", err)
		}
		d.Notifications, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (IncidentNotification, error) {
			var n IncidentNotification
			return n, row.Scan(&n.ID, &n.Phase, &n.Content, &n.GeneratedAt, &n.GeneratedBy, &n.SentAt, &n.SentBy, &n.SentTo)
		})
		if err != nil {
			return fmt.Errorf("scan incident notifications: %w", err)
		}
		return nil
	})
	return d, err
}

// IncidentInput is what a person supplies to open or describe an incident.
type IncidentInput struct {
	Title       string
	Description string
	Severity    string
	// StartedAt is when disruption began. Zero means now when opening and
	// unchanged when updating.
	StartedAt time.Time
	EntityIDs []string
}

func (in *IncidentInput) validate(now time.Time) error {
	in.Title, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Description)
	if in.Severity == "" {
		in.Severity = "sev3"
	}
	valid := false
	for _, s := range IncidentSeverities {
		valid = valid || s == in.Severity
	}
	switch {
	case in.Title == "" || len(in.Title) > 300:
		return fmt.Errorf("%w: an incident needs a short title", ErrInvalid)
	case len(in.Description) > 10000:
		return fmt.Errorf("%w: the description is too long", ErrInvalid)
	case !valid:
		return fmt.Errorf("%w: unknown severity", ErrInvalid)
	case in.StartedAt.After(now.Add(clockSkew)):
		return fmt.Errorf("%w: an incident cannot start in the future", ErrInvalid)
	case len(in.EntityIDs) > 200:
		return fmt.Errorf("%w: too many entities", ErrInvalid)
	}
	return nil
}

// recordIncident writes a timeline entry and the matching audit entry.
func recordIncident(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, incidentID, kind string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	body, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("encode incident event: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		insert into incident_event (tenant_id, incident_id, actor, kind, detail) values ($1, $2, $3, $4, $5::jsonb)`,
		tenantID.String(), incidentID, actor, kind, string(body)); err != nil {
		return fmt.Errorf("write incident event: %w", err)
	}
	return audit(ctx, tx, tenantID, actor, "incident."+kind, "incident", incidentID, detail)
}

// addIncidentEntity marks an entity as failing. It reports false if it
// already was.
func addIncidentEntity(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, incidentID, entityID string) (string, bool, error) {
	var name string
	err := tx.QueryRow(ctx, `select name from entity_current where id = $1`, entityID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, fmt.Errorf("%w: entity %s is not in the map", ErrInvalid, entityID)
	}
	if err != nil {
		return "", false, fmt.Errorf("check entity: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		insert into incident_entity (tenant_id, incident_id, entity_id, added_by) values ($1, $2, $3, $4)
		on conflict (tenant_id, incident_id, entity_id) where removed_at is null do nothing`,
		tenantID.String(), incidentID, entityID, actor)
	if err != nil {
		return "", false, fmt.Errorf("add incident entity: %w", err)
	}
	return name, tag.RowsAffected() == 1, nil
}

// CreateIncident opens an incident by hand.
func (s *Store) CreateIncident(ctx context.Context, tenantID uuid.UUID, actor string, in IncidentInput) (string, error) {
	now := time.Now()
	if err := in.validate(now); err != nil {
		return "", err
	}
	if in.StartedAt.IsZero() {
		in.StartedAt = now
	}
	var id string
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			insert into incident (tenant_id, title, description, severity, started_at, created_by, updated_by)
			values ($1, $2, $3, $4::incident_severity, $5, $6, $6) returning id::text`,
			tenantID.String(), in.Title, in.Description, in.Severity, in.StartedAt, actor).Scan(&id); err != nil {
			return fmt.Errorf("insert incident: %w", err)
		}
		names := []string{}
		for _, entityID := range in.EntityIDs {
			name, added, err := addIncidentEntity(ctx, tx, tenantID, actor, id, entityID)
			if err != nil {
				return err
			}
			if added {
				names = append(names, name)
			}
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "opened", map[string]any{
			"title": in.Title, "severity": in.Severity, "started_at": in.StartedAt, "failing": names,
		})
	})
	return id, err
}

// lockIncident loads an incident's status for update and refuses a closed one.
func lockIncident(ctx context.Context, tx pgx.Tx, id string) (status string, started time.Time, err error) {
	err = tx.QueryRow(ctx, `select status::text, started_at from incident where id = $1 for update`, id).Scan(&status, &started)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", started, ErrNotFound
	}
	if err != nil {
		return "", started, fmt.Errorf("load incident: %w", err)
	}
	if status == IncidentClosed {
		return status, started, fmt.Errorf("%w: the incident is closed", ErrConflict)
	}
	return status, started, nil
}

func requireOpenIncident(status string) error {
	if status != IncidentOpen {
		return fmt.Errorf("%w: the incident is resolved; reopen it first", ErrConflict)
	}
	return nil
}

// UpdateIncident changes how an incident is described.
func (s *Store) UpdateIncident(ctx context.Context, tenantID uuid.UUID, actor, id string, in IncidentInput) error {
	if err := in.validate(time.Now()); err != nil {
		return err
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, _, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		var started *time.Time
		if !in.StartedAt.IsZero() {
			if err := requireOpenIncident(status); err != nil {
				return err
			}
			started = &in.StartedAt
		}
		if _, err := tx.Exec(ctx, `
			update incident set title = $2, description = $3, severity = $4::incident_severity,
			       started_at = coalesce($5, started_at), updated_at = now(), updated_by = $6
			where id = $1`, id, in.Title, in.Description, in.Severity, started, actor); err != nil {
			return fmt.Errorf("update incident: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "updated", map[string]any{
			"title": in.Title, "severity": in.Severity, "started_at": started,
		})
	})
}

// AddIncidentEntity records that an entity is failing.
func (s *Store) AddIncidentEntity(ctx context.Context, tenantID uuid.UUID, actor, id, entityID string) error {
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, _, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := requireOpenIncident(status); err != nil {
			return err
		}
		name, added, err := addIncidentEntity(ctx, tx, tenantID, actor, id, entityID)
		if err != nil {
			return err
		}
		if !added {
			return fmt.Errorf("%w: %s is already recorded as failing", ErrConflict, name)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "entity_added", map[string]any{"entity_id": entityID, "name": name})
	})
}

// RemoveIncidentEntity records that an entity is not, or is no longer, failing.
func (s *Store) RemoveIncidentEntity(ctx context.Context, tenantID uuid.UUID, actor, id, entityID string) error {
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, _, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := requireOpenIncident(status); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			update incident_entity set removed_at = now(), removed_by = $3
			where incident_id = $1 and entity_id = $2 and removed_at is null`, id, entityID, actor)
		if err != nil {
			return fmt.Errorf("remove incident entity: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		var name string
		_ = tx.QueryRow(ctx, `select name from entity_current where id = $1`, entityID).Scan(&name)
		return recordIncident(ctx, tx, tenantID, actor, id, "entity_removed", map[string]any{"entity_id": entityID, "name": name})
	})
}

// DeclareImpact confirms that a business service is disrupted or degraded
// from at. A service already impacted at the other level moves to the new
// one at that moment.
func (s *Store) DeclareImpact(ctx context.Context, tenantID uuid.UUID, actor, id, serviceID, level string, at time.Time, note string) error {
	now := time.Now()
	note = strings.TrimSpace(note)
	switch {
	case level != "disrupted" && level != "degraded":
		return fmt.Errorf("%w: the level is disrupted or degraded", ErrInvalid)
	case at.After(now.Add(clockSkew)):
		return fmt.Errorf("%w: the time cannot be in the future", ErrInvalid)
	case len(note) > 5000:
		return fmt.Errorf("%w: the note is too long", ErrInvalid)
	}
	if at.IsZero() {
		at = now
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, _, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := requireOpenIncident(status); err != nil {
			return err
		}
		if err := requireBusinessService(ctx, tx, serviceID); err != nil {
			return err
		}
		var openID, openLevel string
		var openStart time.Time
		err = tx.QueryRow(ctx, `
			select id::text, level::text, started_at from incident_service_impact
			where incident_id = $1 and service_id = $2 and ended_at is null`, id, serviceID).Scan(&openID, &openLevel, &openStart)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return fmt.Errorf("load open impact: %w", err)
		case openLevel == level:
			return fmt.Errorf("%w: the service is already recorded as %s", ErrConflict, level)
		case !at.After(openStart):
			return fmt.Errorf("%w: the change must come after the service became %s", ErrInvalid, openLevel)
		default:
			if _, err := tx.Exec(ctx, `update incident_service_impact set ended_at = $2, ended_by = $3 where id = $1`, openID, at, actor); err != nil {
				return fmt.Errorf("end earlier impact: %w", err)
			}
		}
		// A new period cannot overlap one already recorded.
		var overlaps bool
		if err := tx.QueryRow(ctx, `
			select exists (select 1 from incident_service_impact
			               where incident_id = $1 and service_id = $2 and ended_at > $3)`, id, serviceID, at).Scan(&overlaps); err != nil {
			return fmt.Errorf("check impact overlap: %w", err)
		}
		if overlaps {
			return fmt.Errorf("%w: the service already has an impact recorded after that time", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `
			insert into incident_service_impact (tenant_id, incident_id, service_id, level, started_at, declared_by, note)
			values ($1, $2, $3, $4::incident_impact_level, $5, $6, $7)`,
			tenantID.String(), id, serviceID, level, at, actor, note); err != nil {
			return fmt.Errorf("insert impact: %w", err)
		}
		var name string
		_ = tx.QueryRow(ctx, `select name from entity_current where id = $1`, serviceID).Scan(&name)
		return recordIncident(ctx, tx, tenantID, actor, id, "service_"+level, map[string]any{
			"service_id": serviceID, "service": name, "from": at, "note": note,
		})
	})
}

// RestoreService records that a business service was restored at at.
func (s *Store) RestoreService(ctx context.Context, tenantID uuid.UUID, actor, id, serviceID string, at time.Time, note string) error {
	now := time.Now()
	note = strings.TrimSpace(note)
	if at.After(now.Add(clockSkew)) {
		return fmt.Errorf("%w: the time cannot be in the future", ErrInvalid)
	}
	if at.IsZero() {
		at = now
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, _, err := lockIncident(ctx, tx, id); err != nil {
			return err
		}
		var impactID string
		var started time.Time
		err := tx.QueryRow(ctx, `
			select id::text, started_at from incident_service_impact
			where incident_id = $1 and service_id = $2 and ended_at is null`, id, serviceID).Scan(&impactID, &started)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: the service has no impact in progress", ErrConflict)
		}
		if err != nil {
			return fmt.Errorf("load open impact: %w", err)
		}
		if !at.After(started) {
			return fmt.Errorf("%w: the service cannot be restored before it was impacted", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `update incident_service_impact set ended_at = $2, ended_by = $3 where id = $1`, impactID, at, actor); err != nil {
			return fmt.Errorf("end impact: %w", err)
		}
		var name string
		_ = tx.QueryRow(ctx, `select name from entity_current where id = $1`, serviceID).Scan(&name)
		return recordIncident(ctx, tx, tenantID, actor, id, "service_restored", map[string]any{
			"service_id": serviceID, "service": name, "at": at, "note": note,
		})
	})
}

// AddIncidentNote adds a free-text entry to the timeline.
func (s *Store) AddIncidentNote(ctx context.Context, tenantID uuid.UUID, actor, id, text string) error {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 5000 {
		return fmt.Errorf("%w: a note needs some text", ErrInvalid)
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, _, err := lockIncident(ctx, tx, id); err != nil {
			return err
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "note", map[string]any{"text": text})
	})
}

// DecideReportability records whether the incident meets a regulatory
// reporting threshold. The decision can be revised; each one is on the
// timeline.
func (s *Store) DecideReportability(ctx context.Context, tenantID uuid.UUID, actor, id, decision, note string) error {
	note = strings.TrimSpace(note)
	switch {
	case decision != "reportable" && decision != "not_reportable":
		return fmt.Errorf("%w: the decision is reportable or not_reportable", ErrInvalid)
	case note == "" || len(note) > 5000:
		return fmt.Errorf("%w: say why", ErrInvalid)
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, _, err := lockIncident(ctx, tx, id); err != nil {
			return err
		}
		// The time of the first decision to report starts the deadline, so a
		// repeated "reportable" does not move it.
		if _, err := tx.Exec(ctx, `
			update incident
			set reportability_decided_at = case when reportability::text = $2 then reportability_decided_at else now() end,
			    reportability = $2::incident_reportability, reportability_decided_by = $3, reportability_note = $4,
			    updated_at = now(), updated_by = $3
			where id = $1`, id, decision, actor, note); err != nil {
			return fmt.Errorf("record reportability: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "reportability_decided", map[string]any{"decision": decision, "note": note})
	})
}

// ResolveIncident records that disruption has ended. Every service impact
// must have been ended first. position is the tolerance position to keep.
func (s *Store) ResolveIncident(ctx context.Context, tenantID uuid.UUID, actor, id string, at time.Time, position json.RawMessage) error {
	now := time.Now()
	if at.After(now.Add(clockSkew)) {
		return fmt.Errorf("%w: the time cannot be in the future", ErrInvalid)
	}
	if at.IsZero() {
		at = now
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, started, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if status != IncidentOpen {
			return fmt.Errorf("%w: the incident is already resolved", ErrConflict)
		}
		var open int
		var lastEnd *time.Time
		if err := tx.QueryRow(ctx, `
			select count(*) filter (where ended_at is null), max(ended_at)
			from incident_service_impact where incident_id = $1`, id).Scan(&open, &lastEnd); err != nil {
			return fmt.Errorf("check impacts: %w", err)
		}
		switch {
		case open > 0:
			return fmt.Errorf("%w: %d business services are still recorded as impacted; restore them first", ErrConflict, open)
		case at.Before(started):
			return fmt.Errorf("%w: an incident cannot be resolved before it started", ErrInvalid)
		case lastEnd != nil && at.Before(*lastEnd):
			return fmt.Errorf("%w: an incident cannot be resolved before its last service was restored", ErrInvalid)
		}
		if _, err := tx.Exec(ctx, `
			update incident set status = 'resolved', resolved_at = $2, final_position = $3::jsonb, updated_at = now(), updated_by = $4
			where id = $1`, id, at, string(position), actor); err != nil {
			return fmt.Errorf("resolve incident: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "resolved", map[string]any{"at": at})
	})
}

// ReopenIncident returns a resolved incident to open, when disruption recurs.
func (s *Store) ReopenIncident(ctx context.Context, tenantID uuid.UUID, actor, id, note string) error {
	note = strings.TrimSpace(note)
	if note == "" || len(note) > 5000 {
		return fmt.Errorf("%w: say why the incident is being reopened", ErrInvalid)
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, _, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if status != IncidentResolved {
			return fmt.Errorf("%w: the incident is not resolved", ErrConflict)
		}
		if _, err := tx.Exec(ctx, `
			update incident set status = 'open', resolved_at = null, final_position = null, updated_at = now(), updated_by = $2
			where id = $1`, id, actor); err != nil {
			return fmt.Errorf("reopen incident: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "reopened", map[string]any{"note": note})
	})
}

// CloseIncident ends the review of a resolved incident with its root cause
// and lessons. A closed incident does not change.
func (s *Store) CloseIncident(ctx context.Context, tenantID uuid.UUID, actor, id, rootCause, lessons string) error {
	rootCause, lessons = strings.TrimSpace(rootCause), strings.TrimSpace(lessons)
	switch {
	case rootCause == "" || lessons == "":
		return fmt.Errorf("%w: closing needs the root cause and the lessons learned", ErrInvalid)
	case len(rootCause) > 10000 || len(lessons) > 10000:
		return fmt.Errorf("%w: the text is too long", ErrInvalid)
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status, _, err := lockIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		if status != IncidentResolved {
			return fmt.Errorf("%w: resolve the incident before closing it", ErrConflict)
		}
		if _, err := tx.Exec(ctx, `
			update incident set status = 'closed', closed_at = now(), root_cause = $2, lessons = $3, updated_at = now(), updated_by = $4
			where id = $1`, id, rootCause, lessons, actor); err != nil {
			return fmt.Errorf("close incident: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "closed", map[string]any{"root_cause": rootCause, "lessons": lessons})
	})
}

// SaveNotification stores a drafted notification.
func (s *Store) SaveNotification(ctx context.Context, tenantID uuid.UUID, actor, id, phase, content string) (string, error) {
	var notificationID string
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from incident where id = $1)`, id).Scan(&exists); err != nil {
			return fmt.Errorf("check incident: %w", err)
		}
		if !exists {
			return ErrNotFound
		}
		if err := tx.QueryRow(ctx, `
			insert into incident_notification (tenant_id, incident_id, phase, content, generated_by)
			values ($1, $2, $3::incident_notification_phase, $4, $5) returning id::text`,
			tenantID.String(), id, phase, content, actor).Scan(&notificationID); err != nil {
			return fmt.Errorf("insert notification: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "notification_drafted", map[string]any{"phase": phase, "notification_id": notificationID})
	})
	return notificationID, err
}

// MarkNotificationSent records that a draft was sent, outside this system.
func (s *Store) MarkNotificationSent(ctx context.Context, tenantID uuid.UUID, actor, id, notificationID, sentTo string, at time.Time) error {
	now := time.Now()
	sentTo = strings.TrimSpace(sentTo)
	switch {
	case sentTo == "" || len(sentTo) > 500:
		return fmt.Errorf("%w: say who it was sent to", ErrInvalid)
	case at.After(now.Add(clockSkew)):
		return fmt.Errorf("%w: the time cannot be in the future", ErrInvalid)
	}
	if at.IsZero() {
		at = now
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var phase string
		var sent bool
		err := tx.QueryRow(ctx, `
			select phase::text, sent_at is not null from incident_notification where id = $1 and incident_id = $2 for update`,
			notificationID, id).Scan(&phase, &sent)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load notification: %w", err)
		}
		if sent {
			return fmt.Errorf("%w: this draft is already recorded as sent", ErrConflict)
		}
		if _, err := tx.Exec(ctx, `update incident_notification set sent_at = $2, sent_by = $3, sent_to = $4 where id = $1`,
			notificationID, at, actor, sentTo); err != nil {
			return fmt.Errorf("mark notification sent: %w", err)
		}
		return recordIncident(ctx, tx, tenantID, actor, id, "notification_sent", map[string]any{
			"phase": phase, "notification_id": notificationID, "sent_to": sentTo, "at": at,
		})
	})
}

// ExternalIncidentEvent is one event from an incident tool.
type ExternalIncidentEvent struct {
	Source     string
	ExternalID string
	// EventID identifies the delivery, so a repeat is ignored. May be empty.
	EventID string
	// Kind is what happened, in the tool's own words.
	Kind string
	// Opens is true when the event should open the incident if it is unknown.
	Opens       bool
	Title       string
	Description string
	Severity    string
	URL         string
	StartedAt   time.Time
	EntityIDs   []string
	Detail      map[string]any
}

// ExternalIncidentResult says what an external event did.
type ExternalIncidentResult struct {
	IncidentID string `json:"incident_id,omitempty"`
	// Outcome is created, updated, duplicate or ignored.
	Outcome string `json:"outcome"`
}

// ApplyExternalIncidentEvent opens an incident from a tool's event or adds
// the event to its timeline. It never resolves or closes an incident: people
// confirm when services are restored.
func (s *Store) ApplyExternalIncidentEvent(ctx context.Context, tenantID uuid.UUID, ev ExternalIncidentEvent) (ExternalIncidentResult, error) {
	actor := ev.Source + "-webhook"
	in := IncidentInput{Title: ev.Title, Description: ev.Description, Severity: ev.Severity, StartedAt: ev.StartedAt}
	if len(in.Title) > 300 {
		in.Title = in.Title[:300]
	}
	now := time.Now()
	if in.StartedAt.After(now) {
		in.StartedAt = now
	}
	result := ExternalIncidentResult{Outcome: "ignored"}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var status string
		err := tx.QueryRow(ctx, `
			select id::text, status::text from incident where source = $1 and external_id = $2 for update`,
			ev.Source, ev.ExternalID).Scan(&result.IncidentID, &status)
		switch {
		case errors.Is(err, pgx.ErrNoRows) && !ev.Opens:
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			if err := in.validate(now); err != nil {
				return err
			}
			if in.StartedAt.IsZero() {
				in.StartedAt = now
			}
			var url *string
			if ev.URL != "" {
				url = &ev.URL
			}
			if err := tx.QueryRow(ctx, `
				insert into incident (tenant_id, source, external_id, external_url, title, description, severity, started_at, created_by, updated_by)
				values ($1, $2, $3, $4, $5, $6, $7::incident_severity, $8, $9, $9) returning id::text`,
				tenantID.String(), ev.Source, ev.ExternalID, url, in.Title, in.Description, in.Severity, in.StartedAt, actor).Scan(&result.IncidentID); err != nil {
				return fmt.Errorf("insert incident: %w", err)
			}
			result.Outcome, status = "created", IncidentOpen
		case err != nil:
			return fmt.Errorf("find incident: %w", err)
		default:
			result.Outcome = "updated"
		}

		detail := map[string]any{}
		for k, v := range ev.Detail {
			detail[k] = v
		}
		if result.Outcome == "created" {
			detail["title"], detail["severity"], detail["started_at"] = in.Title, in.Severity, in.StartedAt
		}
		body, err := json.Marshal(detail)
		if err != nil {
			return fmt.Errorf("encode incident event: %w", err)
		}
		var eventID *string
		if ev.EventID != "" {
			eventID = &ev.EventID
		}
		tag, err := tx.Exec(ctx, `
			insert into incident_event (tenant_id, incident_id, actor, kind, detail, external_event_id)
			values ($1, $2, $3, $4, $5::jsonb, $6)
			on conflict (tenant_id, incident_id, external_event_id) where external_event_id is not null do nothing`,
			tenantID.String(), result.IncidentID, actor, "source_"+ev.Kind, string(body), eventID)
		if err != nil {
			return fmt.Errorf("write incident event: %w", err)
		}
		if tag.RowsAffected() == 0 {
			result.Outcome = "duplicate"
			return nil
		}
		if status == IncidentOpen {
			for _, entityID := range ev.EntityIDs {
				if _, _, err := addIncidentEntity(ctx, tx, tenantID, actor, result.IncidentID, entityID); err != nil {
					return err
				}
			}
		}
		return audit(ctx, tx, tenantID, actor, "incident.source_"+ev.Kind, "incident", result.IncidentID, detail)
	})
	return result, err
}

// ResolveIncidentEntities finds entities in the present map for an incident
// tool's references. A reference matches an entity's name, the key it was
// imported or discovered under, or the value of one of the given attributes.
// References that match nothing are returned as unmatched.
func (s *Store) ResolveIncidentEntities(ctx context.Context, tenantID uuid.UUID, refs, attributes []string) (ids, unmatched []string, err error) {
	ids, unmatched = []string{}, []string{}
	err = s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		seen := map[string]bool{}
		for _, ref := range refs {
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			rows, err := tx.Query(ctx, `
				select distinct c.id::text
				from entity_current c
				where lower(c.name) = lower($1)
				   or exists (select 1 from entity_external_ref x where x.entity_id = c.id and x.external_id = $1)
				   or exists (select 1 from unnest($2::text[]) a where c.attributes ->> a = $1)`, ref, attributes)
			if err != nil {
				return fmt.Errorf("resolve incident entity: %w", err)
			}
			found, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return fmt.Errorf("scan incident entity: %w", err)
			}
			if len(found) == 0 {
				unmatched = append(unmatched, ref)
			}
			for _, id := range found {
				if !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
		return nil
	})
	return ids, unmatched, err
}
