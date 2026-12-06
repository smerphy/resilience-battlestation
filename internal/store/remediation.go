package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Remediation statuses.
const (
	RemediationOpen         = "open"
	RemediationInProgress   = "in_progress"
	RemediationDone         = "done"
	RemediationRiskAccepted = "risk_accepted"
)

// Remediation subjects.
const (
	SubjectVulnerability = "vulnerability"
	SubjectScenarioTest  = "scenario_test"
	SubjectIncident      = "incident"
)

// Remediation is an action to fix, or a decision to accept, a weakness found
// by analysis or by a scenario test.
type Remediation struct {
	ID           string  `json:"id"`
	SubjectType  string  `json:"subject_type"`
	SubjectRef   string  `json:"subject_ref"`
	SubjectTitle string  `json:"subject_title"`
	ServiceID    *string `json:"service_id,omitempty"`
	ServiceName  *string `json:"service_name,omitempty"`
	Title        string  `json:"title"`
	Description  string  `json:"description"`
	Owner        string  `json:"owner"`
	// DueDate is a calendar date, YYYY-MM-DD.
	DueDate    string     `json:"due_date"`
	Status     string     `json:"status"`
	StatusNote string     `json:"status_note"`
	Overdue    bool       `json:"overdue"`
	CreatedAt  time.Time  `json:"created_at"`
	CreatedBy  string     `json:"created_by"`
	UpdatedAt  time.Time  `json:"updated_at"`
	UpdatedBy  string     `json:"updated_by"`
	ClosedAt   *time.Time `json:"closed_at,omitempty"`
}

// RemediationInput is what a person supplies to raise an action.
type RemediationInput struct {
	SubjectType  string
	SubjectRef   string
	SubjectTitle string
	ServiceID    string
	Title        string
	Description  string
	Owner        string
	DueDate      string
}

// RemediationUpdate changes the progress of an action. Empty fields are kept.
type RemediationUpdate struct {
	Status     string
	StatusNote string
	Owner      string
	DueDate    string
}

func parseDueDate(raw string) (time.Time, error) {
	due, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return due, fmt.Errorf("%w: the due date must be a date, YYYY-MM-DD", ErrInvalid)
	}
	return due, nil
}

// CreateRemediation raises an action against a vulnerability or a test.
func (s *Store) CreateRemediation(ctx context.Context, tenantID uuid.UUID, actor string, in RemediationInput) (string, error) {
	in.Title, in.Owner, in.Description = strings.TrimSpace(in.Title), strings.TrimSpace(in.Owner), strings.TrimSpace(in.Description)
	in.SubjectRef, in.SubjectTitle = strings.TrimSpace(in.SubjectRef), strings.TrimSpace(in.SubjectTitle)
	switch {
	case in.SubjectType != SubjectVulnerability && in.SubjectType != SubjectScenarioTest && in.SubjectType != SubjectIncident:
		return "", fmt.Errorf("%w: unknown subject type", ErrInvalid)
	case in.SubjectRef == "" || len(in.SubjectRef) > 300:
		return "", fmt.Errorf("%w: say what this action addresses", ErrInvalid)
	case in.Title == "" || len(in.Title) > 300:
		return "", fmt.Errorf("%w: an action needs a short title", ErrInvalid)
	case in.Owner == "" || len(in.Owner) > 200:
		return "", fmt.Errorf("%w: an action needs an owner", ErrInvalid)
	case len(in.Description) > 10000 || len(in.SubjectTitle) > 500:
		return "", fmt.Errorf("%w: the description is too long", ErrInvalid)
	}
	due, err := parseDueDate(in.DueDate)
	if err != nil {
		return "", err
	}
	var serviceID *string
	if in.ServiceID != "" {
		serviceID = &in.ServiceID
	}

	var id string
	err = s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if in.SubjectType == SubjectScenarioTest {
			// The title comes from the test record, not from the caller.
			err := tx.QueryRow(ctx, `select scenario ->> 'name' from scenario_test where id::text = $1`, in.SubjectRef).Scan(&in.SubjectTitle)
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: that scenario test does not exist", ErrInvalid)
			}
			if err != nil {
				return fmt.Errorf("check scenario test: %w", err)
			}
		}
		if in.SubjectType == SubjectIncident {
			err := tx.QueryRow(ctx, `select title from incident where id::text = $1`, in.SubjectRef).Scan(&in.SubjectTitle)
			if errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("%w: that incident does not exist", ErrInvalid)
			}
			if err != nil {
				return fmt.Errorf("check incident: %w", err)
			}
		}
		if serviceID != nil {
			var isService bool
			err := tx.QueryRow(ctx, `select kind = 'business_service' from entity where id = $1`, *serviceID).Scan(&isService)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && !isService) {
				return fmt.Errorf("%w: that is not a business service", ErrInvalid)
			}
			if err != nil {
				return fmt.Errorf("check service: %w", err)
			}
		}
		if in.SubjectTitle == "" {
			in.SubjectTitle = in.SubjectRef
		}
		if err := tx.QueryRow(ctx, `
			insert into remediation_action (tenant_id, subject_type, subject_ref, subject_title, service_id,
			                                title, description, owner, due_date, created_by, updated_by)
			values ($1, $2::remediation_subject, $3, $4, $5, $6, $7, $8, $9, $10, $10)
			returning id::text`,
			tenantID.String(), in.SubjectType, in.SubjectRef, in.SubjectTitle, serviceID,
			in.Title, in.Description, in.Owner, due, actor).Scan(&id); err != nil {
			return fmt.Errorf("insert remediation: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "remediation.create", "remediation_action", id, map[string]any{
			"subject_type": in.SubjectType, "subject_ref": in.SubjectRef, "owner": in.Owner, "due_date": in.DueDate,
		})
	})
	return id, err
}

// UpdateRemediation moves an action on. canAcceptRisk says whether the caller
// may close it by accepting the risk instead of fixing it.
func (s *Store) UpdateRemediation(ctx context.Context, tenantID uuid.UUID, actor, id string, in RemediationUpdate, canEdit, canAcceptRisk bool) error {
	in.StatusNote, in.Owner = strings.TrimSpace(in.StatusNote), strings.TrimSpace(in.Owner)
	switch in.Status {
	case "", RemediationOpen, RemediationInProgress, RemediationDone, RemediationRiskAccepted:
	default:
		return fmt.Errorf("%w: unknown status", ErrInvalid)
	}
	if len(in.StatusNote) > 5000 || len(in.Owner) > 200 {
		return fmt.Errorf("%w: the note or owner is too long", ErrInvalid)
	}
	var due *time.Time
	if in.DueDate != "" {
		parsed, err := parseDueDate(in.DueDate)
		if err != nil {
			return err
		}
		due = &parsed
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var current, createdBy string
		err := tx.QueryRow(ctx, `select status::text, created_by from remediation_action where id = $1 for update`, id).Scan(&current, &createdBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load remediation: %w", err)
		}
		status := in.Status
		if status == "" {
			status = current
		}
		// An approver who is not an editor decides on the risk and nothing else.
		decidesRisk := (status == RemediationRiskAccepted) != (current == RemediationRiskAccepted)
		if !canEdit && (!decidesRisk || in.Owner != "" || due != nil) {
			return fmt.Errorf("%w: only an editor can change an action", ErrForbidden)
		}
		if status == RemediationRiskAccepted && current != RemediationRiskAccepted {
			switch {
			case !canAcceptRisk:
				return fmt.Errorf("%w: only an approver can accept a risk", ErrForbidden)
			case createdBy == actor:
				return fmt.Errorf("%w: you raised this action, so someone else must accept the risk", ErrForbidden)
			case in.StatusNote == "":
				return fmt.Errorf("%w: say why the risk is being accepted", ErrInvalid)
			}
		}
		if current == RemediationRiskAccepted && status != current && !canAcceptRisk {
			return fmt.Errorf("%w: only an approver can reopen an accepted risk", ErrForbidden)
		}
		closed := status == RemediationDone || status == RemediationRiskAccepted
		if _, err := tx.Exec(ctx, `
			update remediation_action
			set status = $2::remediation_status,
			    status_note = case when $3 <> '' then $3 else status_note end,
			    owner = case when $4 <> '' then $4 else owner end,
			    due_date = coalesce($5::date, due_date),
			    closed_at = case when not $6 then null when closed_at is null then now() else closed_at end,
			    updated_at = now(), updated_by = $7
			where id = $1`, id, status, in.StatusNote, in.Owner, due, closed, actor); err != nil {
			return fmt.Errorf("update remediation: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "remediation.update", "remediation_action", id, map[string]any{
			"from": current, "to": status, "note": in.StatusNote, "owner": in.Owner, "due_date": in.DueDate,
		})
	})
}

// ListRemediations returns the actions raised by asOf, open ones first by due
// date. Each carries its present status; overdue is judged at asOf.
func (s *Store) ListRemediations(ctx context.Context, tenantID uuid.UUID, asOf time.Time) ([]Remediation, error) {
	actions := []Remediation{}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select a.id::text, a.subject_type::text, a.subject_ref, a.subject_title, a.service_id::text,
			       (select c.name from entity_current c where c.id = a.service_id),
			       a.title, a.description, a.owner, to_char(a.due_date, 'YYYY-MM-DD'), a.status::text, a.status_note,
			       a.closed_at is null and a.due_date < ($1::timestamptz at time zone 'UTC')::date,
			       a.created_at, a.created_by, a.updated_at, a.updated_by, a.closed_at
			from remediation_action a
			where a.created_at <= $1
			order by a.closed_at is not null, a.due_date, a.created_at`, asOf)
		if err != nil {
			return fmt.Errorf("list remediations: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var a Remediation
			if err := rows.Scan(&a.ID, &a.SubjectType, &a.SubjectRef, &a.SubjectTitle, &a.ServiceID, &a.ServiceName,
				&a.Title, &a.Description, &a.Owner, &a.DueDate, &a.Status, &a.StatusNote, &a.Overdue,
				&a.CreatedAt, &a.CreatedBy, &a.UpdatedAt, &a.UpdatedBy, &a.ClosedAt); err != nil {
				return fmt.Errorf("read remediation: %w", err)
			}
			actions = append(actions, a)
		}
		return rows.Err()
	})
	return actions, err
}
