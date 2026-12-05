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
	"github.com/jackc/pgx/v5/pgconn"
)

// Errors returned by registry and attestation writes. Their messages are
// written for end users and are safe to return from the API.
var (
	// ErrInvalid means the request can never succeed as written.
	ErrInvalid = errors.New("invalid")
	// ErrConflict means the request does not fit the current state.
	ErrConflict = errors.New("conflict")
	// ErrForbidden means the caller may not do this, whatever the input.
	ErrForbidden = errors.New("forbidden")
	// ErrSelfApproval means the approver is the person who made the proposal.
	ErrSelfApproval = errors.New("You cannot approve your own proposal. Ask another approver.")
)

// Decision statuses.
const (
	StatusProposed  = "proposed"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusWithdrawn = "withdrawn"
)

// Decision is the proposal and approval state shared by designations and
// tolerances.
type Decision struct {
	Status       string     `json:"status"`
	ProposedBy   string     `json:"proposed_by"`
	ProposedAt   time.Time  `json:"proposed_at"`
	DecidedBy    *string    `json:"decided_by,omitempty"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	DecisionNote *string    `json:"decision_note,omitempty"`
	// InForceFrom is set for approved records.
	InForceFrom *time.Time `json:"in_force_from,omitempty"`
}

// Designation marks a business service as an important business service.
type Designation struct {
	ID                       string  `json:"id"`
	Rationale                string  `json:"rationale"`
	AccountableExecutiveID   *string `json:"accountable_executive_id,omitempty"`
	AccountableExecutiveName *string `json:"accountable_executive_name,omitempty"`
	Decision
}

// Tolerance is one impact tolerance threshold.
type Tolerance struct {
	ID          string  `json:"id"`
	Metric      string  `json:"metric"`
	MetricLabel string  `json:"metric_label"`
	Unit        string  `json:"unit"`
	Threshold   float64 `json:"threshold"`
	Rationale   string  `json:"rationale"`
	Decision
}

// Registry gaps.
const (
	GapNoDurationTolerance    = "no_duration_tolerance"
	GapNoAccountableExecutive = "no_accountable_executive"
)

const durationMetric = "max_duration"

// RegistryEntry is one business service with its regulatory position.
type RegistryEntry struct {
	ServiceID           string       `json:"service_id"`
	ServiceName         string       `json:"service_name"`
	ServiceDescription  *string      `json:"service_description,omitempty"`
	Designation         *Designation `json:"designation"`
	ProposedDesignation *Designation `json:"proposed_designation"`
	Tolerances          []Tolerance  `json:"tolerances"`
	ProposedTolerances  []Tolerance  `json:"proposed_tolerances"`
	// Gaps lists what an important business service is missing.
	Gaps []string `json:"gaps"`
}

// LoadRegistry returns every business service that existed at validAt, with
// the designation and tolerances in force then. Open proposals are always the
// current ones: they are workflow state, not history.
func (s *Store) LoadRegistry(ctx context.Context, tenantID uuid.UUID, validAt time.Time) ([]RegistryEntry, error) {
	entries := []RegistryEntry{}

	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select e.id::text, v.name, v.description
			from entity e
			join entity_version v on v.entity_id = e.id
			where e.kind = 'business_service'
			  and v.valid_period @> $1::timestamptz and upper_inf(v.recorded_period)
			order by v.name, e.id`, validAt)
		if err != nil {
			return fmt.Errorf("query services: %w", err)
		}
		entries, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (RegistryEntry, error) {
			e := RegistryEntry{Tolerances: []Tolerance{}, ProposedTolerances: []Tolerance{}, Gaps: []string{}}
			return e, row.Scan(&e.ServiceID, &e.ServiceName, &e.ServiceDescription)
		})
		if err != nil {
			return fmt.Errorf("read services: %w", err)
		}
		index := make(map[string]*RegistryEntry, len(entries))
		for i := range entries {
			index[entries[i].ServiceID] = &entries[i]
		}

		rows, err = tx.Query(ctx, `
			select i.service_entity_id::text, i.id::text, i.rationale,
			       i.accountable_executive_entity_id::text, x.name,
			       i.status::text, i.proposed_by, i.created_at, i.decided_by, i.decided_at, i.decision_note,
			       lower(i.designated_period)
			from important_business_service i
			left join entity_version x
			  on x.entity_id = i.accountable_executive_entity_id
			 and upper_inf(x.recorded_period) and upper_inf(x.valid_period)
			where (i.status = 'approved' and i.designated_period @> $1::timestamptz)
			   or i.status = 'proposed'`, validAt)
		if err != nil {
			return fmt.Errorf("query designations: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var serviceID string
			var d Designation
			var periodStart time.Time
			if err := rows.Scan(&serviceID, &d.ID, &d.Rationale, &d.AccountableExecutiveID, &d.AccountableExecutiveName,
				&d.Status, &d.ProposedBy, &d.ProposedAt, &d.DecidedBy, &d.DecidedAt, &d.DecisionNote, &periodStart); err != nil {
				return fmt.Errorf("read designations: %w", err)
			}
			entry, ok := index[serviceID]
			if !ok {
				continue
			}
			if d.Status == StatusApproved {
				d.InForceFrom = &periodStart
				entry.Designation = &d
			} else {
				entry.ProposedDesignation = &d
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("read designations: %w", err)
		}

		rows, err = tx.Query(ctx, `
			select t.service_entity_id::text, t.id::text, t.metric, m.label, m.unit, t.threshold::float8, t.rationale,
			       t.status::text, t.proposed_by, t.created_at, t.decided_by, t.decided_at, t.decision_note,
			       lower(t.valid_period)
			from impact_tolerance t
			join tolerance_metric m on m.code = t.metric
			where (t.status = 'approved' and t.valid_period @> $1::timestamptz)
			   or t.status = 'proposed'
			order by m.label`, validAt)
		if err != nil {
			return fmt.Errorf("query tolerances: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var serviceID string
			var t Tolerance
			var periodStart time.Time
			if err := rows.Scan(&serviceID, &t.ID, &t.Metric, &t.MetricLabel, &t.Unit, &t.Threshold, &t.Rationale,
				&t.Status, &t.ProposedBy, &t.ProposedAt, &t.DecidedBy, &t.DecidedAt, &t.DecisionNote, &periodStart); err != nil {
				return fmt.Errorf("read tolerances: %w", err)
			}
			entry, ok := index[serviceID]
			if !ok {
				continue
			}
			if t.Status == StatusApproved {
				t.InForceFrom = &periodStart
				entry.Tolerances = append(entry.Tolerances, t)
			} else {
				entry.ProposedTolerances = append(entry.ProposedTolerances, t)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}

	for i := range entries {
		e := &entries[i]
		if e.Designation == nil {
			continue
		}
		hasDuration := false
		for _, t := range e.Tolerances {
			hasDuration = hasDuration || t.Metric == durationMetric
		}
		if !hasDuration {
			e.Gaps = append(e.Gaps, GapNoDurationTolerance)
		}
		if e.Designation.AccountableExecutiveID == nil {
			e.Gaps = append(e.Gaps, GapNoAccountableExecutive)
		}
	}
	return entries, nil
}

// DesignationProposal is the input to ProposeDesignation.
type DesignationProposal struct {
	ServiceID              string
	Rationale              string
	AccountableExecutiveID *string
}

// ProposeDesignation records a proposal to designate a business service. It
// returns the new proposal's ID.
func (s *Store) ProposeDesignation(ctx context.Context, tenantID uuid.UUID, actor string, in DesignationProposal) (string, error) {
	in.Rationale = strings.TrimSpace(in.Rationale)
	if in.Rationale == "" {
		return "", fmt.Errorf("%w: rationale is required", ErrInvalid)
	}
	id := uuid.NewString()
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := requireBusinessService(ctx, tx, in.ServiceID); err != nil {
			return err
		}
		if in.AccountableExecutiveID != nil {
			if _, err := currentEntityKind(ctx, tx, *in.AccountableExecutiveID); err != nil {
				return fmt.Errorf("%w: accountable executive does not exist", ErrInvalid)
			}
		}
		_, err := tx.Exec(ctx, `
			insert into important_business_service
			  (tenant_id, id, service_entity_id, rationale, accountable_executive_entity_id, proposed_by)
			values ($1, $2, $3, $4, $5, $6)`,
			tenantID.String(), id, in.ServiceID, in.Rationale, in.AccountableExecutiveID, actor)
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: this service already has an open designation proposal", ErrConflict)
		}
		if err != nil {
			return fmt.Errorf("insert designation: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "designation.propose", "important_business_service", id,
			map[string]any{"service_id": in.ServiceID})
	})
	return id, err
}

// ToleranceProposal is the input to ProposeTolerance.
type ToleranceProposal struct {
	ServiceID string
	Metric    string
	Threshold float64
	Rationale string
}

// ProposeTolerance records a proposed impact tolerance and returns its ID.
func (s *Store) ProposeTolerance(ctx context.Context, tenantID uuid.UUID, actor string, in ToleranceProposal) (string, error) {
	in.Rationale = strings.TrimSpace(in.Rationale)
	if in.Rationale == "" {
		return "", fmt.Errorf("%w: rationale is required", ErrInvalid)
	}
	if !(in.Threshold > 0) || in.Threshold > 1e15 {
		return "", fmt.Errorf("%w: threshold must be greater than zero", ErrInvalid)
	}
	id := uuid.NewString()
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := requireBusinessService(ctx, tx, in.ServiceID); err != nil {
			return err
		}
		var known bool
		if err := tx.QueryRow(ctx, `select exists (select from tolerance_metric where code = $1)`, in.Metric).Scan(&known); err != nil {
			return fmt.Errorf("check metric: %w", err)
		}
		if !known {
			return fmt.Errorf("%w: unknown metric %q", ErrInvalid, in.Metric)
		}
		_, err := tx.Exec(ctx, `
			insert into impact_tolerance (tenant_id, id, service_entity_id, metric, threshold, rationale, proposed_by)
			values ($1, $2, $3, $4, $5::float8::numeric, $6, $7)`,
			tenantID.String(), id, in.ServiceID, in.Metric, in.Threshold, in.Rationale, actor)
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: this service already has an open proposal for that metric", ErrConflict)
		}
		if err != nil {
			return fmt.Errorf("insert tolerance: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "tolerance.propose", "impact_tolerance", id,
			map[string]any{"service_id": in.ServiceID, "metric": in.Metric, "threshold": in.Threshold})
	})
	return id, err
}

// DecisionAction is something done to a designation or tolerance.
type DecisionAction string

// Decision actions.
const (
	ActionApprove  DecisionAction = "approve"
	ActionReject   DecisionAction = "reject"
	ActionWithdraw DecisionAction = "withdraw"
	// ActionEnd stops an approved record being in force.
	ActionEnd DecisionAction = "end"
)

// lifecycleTable describes one table governed by the decision lifecycle. All
// fields are compile-time constants.
type lifecycleTable struct {
	name      string
	periodCol string
	// subjectCols identify what a record is about; two approved records with
	// the same subject cannot be in force together.
	subjectCols string
	auditPrefix string
	noun        string
}

var (
	designationTable = lifecycleTable{
		name: "important_business_service", periodCol: "designated_period",
		subjectCols: "service_entity_id", auditPrefix: "designation", noun: "designation",
	}
	toleranceTable = lifecycleTable{
		name: "impact_tolerance", periodCol: "valid_period",
		subjectCols: "service_entity_id, metric", auditPrefix: "tolerance", noun: "tolerance",
	}
)

// DecideDesignation applies an action to a designation. Ending a designation
// also ends the service's tolerances and withdraws its open tolerance
// proposals: a tolerance only has meaning for an important business service.
func (s *Store) DecideDesignation(ctx context.Context, tenantID uuid.UUID, actor, id string, action DecisionAction, note string) error {
	return s.decide(ctx, tenantID, actor, id, action, note, designationTable, nil, func(tx pgx.Tx) error {
		const service = `(select service_entity_id from important_business_service where id = $1)`
		if _, err := tx.Exec(ctx, `
			update impact_tolerance set valid_period = tstzrange(lower(valid_period), now())
			where status = 'approved' and upper_inf(valid_period) and service_entity_id = `+service, id); err != nil {
			return fmt.Errorf("end tolerances: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			update impact_tolerance set status = 'withdrawn', decided_by = $2, decided_at = now(),
			       decision_note = 'Designation ended'
			where status = 'proposed' and service_entity_id = `+service, id, actor); err != nil {
			return fmt.Errorf("withdraw tolerance proposals: %w", err)
		}
		return nil
	})
}

// DecideTolerance applies an action to a tolerance. A tolerance can only be
// approved for a service whose designation is approved and in force.
func (s *Store) DecideTolerance(ctx context.Context, tenantID uuid.UUID, actor, id string, action DecisionAction, note string) error {
	return s.decide(ctx, tenantID, actor, id, action, note, toleranceTable, func(tx pgx.Tx) error {
		var designated bool
		err := tx.QueryRow(ctx, `
			select exists (
				select from important_business_service i
				join impact_tolerance t on t.service_entity_id = i.service_entity_id
				where t.id = $1 and i.status = 'approved' and upper_inf(i.designated_period))`, id).Scan(&designated)
		if err != nil {
			return fmt.Errorf("check designation: %w", err)
		}
		if !designated {
			return fmt.Errorf("%w: approve the service's designation as an important business service first", ErrConflict)
		}
		return nil
	}, nil)
}

func (s *Store) decide(ctx context.Context, tenantID uuid.UUID, actor, id string, action DecisionAction, note string,
	t lifecycleTable, beforeApprove, afterEnd func(tx pgx.Tx) error) error {
	note = strings.TrimSpace(note)
	if action == ActionReject && note == "" {
		return fmt.Errorf("%w: a note explaining the rejection is required", ErrInvalid)
	}
	var noteArg *string
	if note != "" {
		noteArg = &note
	}

	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var status, proposedBy string
		var open bool
		err := tx.QueryRow(ctx, `
			select status::text, proposed_by, upper_inf(`+t.periodCol+`)
			from `+t.name+` where id = $1 for update`, id).Scan(&status, &proposedBy, &open)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", t.noun, err)
		}

		requireProposed := func() error {
			if status != StatusProposed {
				return fmt.Errorf("%w: this %s is already %s", ErrConflict, t.noun, status)
			}
			return nil
		}

		switch action {
		case ActionApprove:
			if err := requireProposed(); err != nil {
				return err
			}
			if proposedBy == actor {
				return ErrSelfApproval
			}
			if beforeApprove != nil {
				if err := beforeApprove(tx); err != nil {
					return err
				}
			}
			// The record this one replaces stops being in force now.
			if _, err := tx.Exec(ctx, `
				update `+t.name+` set `+t.periodCol+` = tstzrange(lower(`+t.periodCol+`), now())
				where status = 'approved' and upper_inf(`+t.periodCol+`)
				  and (`+t.subjectCols+`) = (select `+t.subjectCols+` from `+t.name+` where id = $1)`, id); err != nil {
				return fmt.Errorf("supersede %s in force: %w", t.noun, err)
			}
			if _, err := tx.Exec(ctx, `
				update `+t.name+` set status = 'approved', decided_by = $2, decided_at = now(),
				       decision_note = $3, `+t.periodCol+` = tstzrange(now(), null)
				where id = $1`, id, actor, noteArg); err != nil {
				return fmt.Errorf("approve %s: %w", t.noun, err)
			}

		case ActionReject, ActionWithdraw:
			if err := requireProposed(); err != nil {
				return err
			}
			newStatus := StatusRejected
			if action == ActionWithdraw {
				newStatus = StatusWithdrawn
			}
			if _, err := tx.Exec(ctx, `
				update `+t.name+` set status = $2::decision_status, decided_by = $3, decided_at = now(), decision_note = $4
				where id = $1`, id, newStatus, actor, noteArg); err != nil {
				return fmt.Errorf("%s %s: %w", action, t.noun, err)
			}

		case ActionEnd:
			if status != StatusApproved || !open {
				return fmt.Errorf("%w: only an approved %s that is in force can be ended", ErrConflict, t.noun)
			}
			if _, err := tx.Exec(ctx, `
				update `+t.name+` set `+t.periodCol+` = tstzrange(lower(`+t.periodCol+`), now()) where id = $1`, id); err != nil {
				return fmt.Errorf("end %s: %w", t.noun, err)
			}
			if afterEnd != nil {
				if err := afterEnd(tx); err != nil {
					return err
				}
			}

		default:
			return fmt.Errorf("%w: unknown action %q", ErrInvalid, action)
		}

		return audit(ctx, tx, tenantID, actor, t.auditPrefix+"."+string(action), t.name, id, map[string]any{"note": note})
	})
}

// Attestation subject types.
const (
	SubjectEntity       = "entity"
	SubjectRelationship = "relationship"
)

// AttestationTarget names one version being attested.
type AttestationTarget struct {
	Type      string `json:"type"`
	VersionID string `json:"version_id"`
}

// MaxAttestationTargets bounds one attestation request.
const MaxAttestationTargets = 500

// Attest records that actor confirms each version is accurate until validFor
// has passed. Every target must be the current version of its entity or
// relationship; if any has since changed, nothing is recorded.
func (s *Store) Attest(ctx context.Context, tenantID uuid.UUID, actor string, targets []AttestationTarget, note string, validFor time.Duration) error {
	if len(targets) == 0 || len(targets) > MaxAttestationTargets {
		return fmt.Errorf("%w: attest between 1 and %d items at a time", ErrInvalid, MaxAttestationTargets)
	}
	if validFor < 24*time.Hour || validFor > 366*24*time.Hour {
		return fmt.Errorf("%w: an attestation lasts between 1 and 366 days", ErrInvalid)
	}
	ids := map[string][]string{SubjectEntity: {}, SubjectRelationship: {}}
	seen := make(map[AttestationTarget]struct{}, len(targets))
	for _, t := range targets {
		parsed, err := uuid.Parse(t.VersionID)
		if _, known := ids[t.Type]; !known || err != nil {
			return fmt.Errorf("%w: each item needs a type of entity or relationship and a version_id", ErrInvalid)
		}
		t.VersionID = parsed.String()
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		ids[t.Type] = append(ids[t.Type], t.VersionID)
	}
	note = strings.TrimSpace(note)
	var noteArg *string
	if note != "" {
		noteArg = &note
	}

	subjects := []struct {
		kind, versionTable, column string
	}{
		{SubjectEntity, "entity_version", "entity_version_id"},
		{SubjectRelationship, "relationship_version", "relationship_version_id"},
	}

	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, subject := range subjects {
			versionIDs := ids[subject.kind]
			if len(versionIDs) == 0 {
				continue
			}
			var current int
			if err := tx.QueryRow(ctx, `
				select count(*) from `+subject.versionTable+`
				where id = any($1::text[]::uuid[]) and upper_inf(recorded_period) and valid_period @> now()`,
				versionIDs).Scan(&current); err != nil {
				return fmt.Errorf("check versions: %w", err)
			}
			if current != len(versionIDs) {
				return fmt.Errorf("%w: %d of the selected items changed since you loaded them; reload and review them again",
					ErrConflict, len(versionIDs)-current)
			}
			if _, err := tx.Exec(ctx, `
				insert into attestation (tenant_id, `+subject.column+`, attested_by, expires_at, note)
				select $1, v, $2, now() + make_interval(secs => $3::float8), $4
				from unnest($5::text[]::uuid[]) as v`,
				tenantID.String(), actor, validFor.Seconds(), noteArg, versionIDs); err != nil {
				return fmt.Errorf("insert attestations: %w", err)
			}
		}
		return audit(ctx, tx, tenantID, actor, "attestation.create", "attestation", "batch", map[string]any{
			"entity_versions":       ids[SubjectEntity],
			"relationship_versions": ids[SubjectRelationship],
			"valid_days":            validFor.Hours() / 24,
		})
	})
}

func requireBusinessService(ctx context.Context, tx pgx.Tx, id string) error {
	kind, err := currentEntityKind(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: service does not exist", ErrInvalid)
	}
	if err != nil {
		return err
	}
	if kind != "business_service" {
		return fmt.Errorf("%w: only a business service can be designated or given a tolerance", ErrInvalid)
	}
	return nil
}

// currentEntityKind returns the kind of an entity that exists now.
func currentEntityKind(ctx context.Context, tx pgx.Tx, id string) (string, error) {
	var kind string
	err := tx.QueryRow(ctx, `
		select e.kind from entity e
		where e.id = $1 and exists (
			select from entity_version v
			where v.entity_id = e.id and upper_inf(v.recorded_period) and v.valid_period @> now())`, id).Scan(&kind)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("read entity: %w", err)
	}
	return kind, err
}

func audit(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, action, subjectType, subjectID string, detail map[string]any) error {
	body, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("encode audit detail: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		insert into audit_log (tenant_id, actor, action, subject_type, subject_id, detail)
		values ($1, $2, $3, $4, $5, $6::jsonb)`,
		tenantID.String(), actor, action, subjectType, subjectID, string(body)); err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// Audit appends one entry to the audit log inside the caller's transaction.
func Audit(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, action, subjectType, subjectID string, detail map[string]any) error {
	return audit(ctx, tx, tenantID, actor, action, subjectType, subjectID, detail)
}

// RecordAudit appends one entry to the tenant's audit log, for events that
// change nothing else, such as generating evidence.
func (s *Store) RecordAudit(ctx context.Context, tenantID uuid.UUID, actor, action, subjectType, subjectID string, detail map[string]any) error {
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return audit(ctx, tx, tenantID, actor, action, subjectType, subjectID, detail)
	})
}

// RecoveryObjective is the recovery target and test result for one entity.
type RecoveryObjective struct {
	RTOSeconds          float64
	RPOSeconds          *float64
	DemonstratedSeconds *float64
	DemonstratedAt      *time.Time
	EvidenceURI         *string
}

// LoadRecoveryObjectives returns the objectives in force at validAt, keyed by
// entity ID.
func (s *Store) LoadRecoveryObjectives(ctx context.Context, tenantID uuid.UUID, validAt time.Time) (map[string]RecoveryObjective, error) {
	out := map[string]RecoveryObjective{}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select entity_id::text, extract(epoch from rto)::float8, extract(epoch from rpo)::float8,
			       extract(epoch from demonstrated_rto)::float8, demonstrated_at, evidence_uri
			from recovery_objective
			where valid_period @> $1::timestamptz`, validAt)
		if err != nil {
			return fmt.Errorf("query recovery objectives: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var r RecoveryObjective
			if err := rows.Scan(&id, &r.RTOSeconds, &r.RPOSeconds, &r.DemonstratedSeconds, &r.DemonstratedAt, &r.EvidenceURI); err != nil {
				return fmt.Errorf("read recovery objectives: %w", err)
			}
			out[id] = r
		}
		return rows.Err()
	})
	return out, err
}
