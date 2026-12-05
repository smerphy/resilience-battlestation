package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/smerphy/resilience-battlestation/internal/store"
)

// Drift statuses.
const (
	StatusOpen      = "open"
	StatusAccepted  = "accepted"
	StatusDismissed = "dismissed"
	StatusCleared   = "cleared"
)

const maxListedDrift = 1000

// ListDrift returns drift items with the given status, newest first.
func (s *Service) ListDrift(ctx context.Context, status string) ([]Item, error) {
	switch status {
	case StatusOpen, StatusAccepted, StatusDismissed, StatusCleared:
	default:
		return nil, fmt.Errorf("%w: status must be open, accepted, dismissed or cleared", store.ErrInvalid)
	}
	items := []Item{}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select d.id::text, d.connector_id::text, c.name, d.type::text, d.subject_key, d.entity_id::text,
			       d.relationship_id::text, d.detail, d.status::text, d.detected_at, d.resolved_at, d.resolved_by, d.note
			from drift_item d join connector c on c.id = d.connector_id
			where d.status = $1::drift_status
			order by coalesce(d.resolved_at, d.detected_at) desc, d.type, d.subject_key
			limit $2`, status, maxListedDrift)
		if err != nil {
			return fmt.Errorf("list drift: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var it Item
			var detail []byte
			if err := rows.Scan(&it.ID, &it.ConnectorID, &it.ConnectorName, &it.Type, &it.SubjectKey, &it.EntityID,
				&it.RelationshipID, &detail, &it.Status, &it.DetectedAt, &it.ResolvedAt, &it.ResolvedBy, &it.Note); err != nil {
				return fmt.Errorf("read drift item: %w", err)
			}
			if err := json.Unmarshal(detail, &it.Detail); err != nil {
				return fmt.Errorf("decode drift detail: %w", err)
			}
			items = append(items, it)
		}
		return rows.Err()
	})
	return items, err
}

// Accept applies an open drift item to the graph.
func (s *Service) Accept(ctx context.Context, itemID, actor string, opts AcceptOptions) error {
	return s.resolve(ctx, itemID, actor, func(w *graphWriter, it Item) error {
		if err := w.accept(it.ID, it.Type, it.SubjectKey, it.EntityID, it.RelationshipID, it.Detail, opts); err != nil {
			return err
		}
		return store.Audit(ctx, w.tx, s.TenantID, actor, "drift.accept", "drift_item", it.ID, map[string]any{
			"type": it.Type, "connector": it.ConnectorName, "subject": it.SubjectKey,
		})
	})
}

// Dismiss records that the graph is right and the source is not. The item is
// raised again only if what the source reports changes.
func (s *Service) Dismiss(ctx context.Context, itemID, actor, note string) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return fmt.Errorf("%w: say why this is being dismissed", store.ErrInvalid)
	}
	return s.resolve(ctx, itemID, actor, func(w *graphWriter, it Item) error {
		if _, err := w.tx.Exec(ctx, `
			update drift_item set status = 'dismissed', resolved_at = now(), resolved_by = $2, note = $3
			where id = $1`, it.ID, actor, note); err != nil {
			return fmt.Errorf("dismiss drift item: %w", err)
		}
		return store.Audit(ctx, w.tx, s.TenantID, actor, "drift.dismiss", "drift_item", it.ID, map[string]any{
			"type": it.Type, "connector": it.ConnectorName, "subject": it.SubjectKey, "note": note,
		})
	})
}

func (s *Service) resolve(ctx context.Context, itemID, actor string, fn func(*graphWriter, Item) error) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		var it Item
		var detail []byte
		err := tx.QueryRow(ctx, `
			select d.id::text, d.connector_id::text, c.name, d.type::text, d.subject_key, d.entity_id::text,
			       d.relationship_id::text, d.detail, d.status::text
			from drift_item d join connector c on c.id = d.connector_id
			where d.id = $1 for update of d`, itemID).
			Scan(&it.ID, &it.ConnectorID, &it.ConnectorName, &it.Type, &it.SubjectKey, &it.EntityID, &it.RelationshipID, &detail, &it.Status)
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load drift item: %w", err)
		}
		if it.Status != StatusOpen {
			return fmt.Errorf("%w: this item is already %s", store.ErrConflict, it.Status)
		}
		if err := json.Unmarshal(detail, &it.Detail); err != nil {
			return fmt.Errorf("decode drift detail: %w", err)
		}
		return fn(&graphWriter{ctx: ctx, tx: tx, tenantID: s.TenantID.String(), connectorID: it.ConnectorID, actor: actor}, it)
	})
}

// accept applies one drift item and marks it accepted.
func (w *graphWriter) accept(itemID, driftType, key string, entityID, relationshipID *string, d Detail, opts AcceptOptions) error {
	malformed := fmt.Errorf("drift item %s has no usable detail", itemID)
	switch driftType {
	case DriftEntityNew:
		if d.Observed == nil {
			return malformed
		}
		id, err := w.createEntity(*d.Observed)
		if err != nil {
			return err
		}
		entityID = &id

	case DriftEntityMatch:
		if d.Observed == nil {
			return malformed
		}
		if opts.CreateNew {
			id, err := w.createEntity(*d.Observed)
			if err != nil {
				return err
			}
			entityID = &id
			break
		}
		if opts.EntityID == "" {
			return fmt.Errorf("%w: choose the existing record this is, or record it as new", store.ErrInvalid)
		}
		var kind string
		var linked bool
		err := w.tx.QueryRow(w.ctx, `
			select c.kind, exists (select from entity_external_ref x where x.entity_id = c.id and x.connector_id = $2)
			from entity_current c where c.id = $1`, opts.EntityID, w.connectorID).Scan(&kind, &linked)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("%w: that record does not exist", store.ErrInvalid)
		case err != nil:
			return fmt.Errorf("check match: %w", err)
		case kind != d.Observed.Kind:
			return fmt.Errorf("%w: that record is a different kind of thing", store.ErrInvalid)
		case linked:
			return fmt.Errorf("%w: that record is already linked to something else from this connector", store.ErrConflict)
		}
		if err := w.linkEntity(key, opts.EntityID); err != nil {
			return err
		}
		entityID = &opts.EntityID

	case DriftEntityChanged:
		if d.Observed == nil || entityID == nil {
			return malformed
		}
		var source string
		err := w.tx.QueryRow(w.ctx, `select source::text from entity_current where id = $1`, *entityID).Scan(&source)
		if err == nil && source != "observed" {
			return fmt.Errorf("%w: this record is now maintained by hand", store.ErrConflict)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("check entity: %w", err)
		}
		if err := w.updateEntity(*entityID, *d.Observed); err != nil {
			return err
		}

	case DriftEntityMissing:
		if entityID == nil {
			return malformed
		}
		if err := w.retireEntity(*entityID); err != nil {
			return err
		}

	case DriftRelationshipNew:
		if d.Relationship == nil {
			return malformed
		}
		var present int
		if err := w.tx.QueryRow(w.ctx, `select count(*) from entity_current where id = any($1::uuid[])`,
			[]string{d.Relationship.Source.ID, d.Relationship.Target.ID}).Scan(&present); err != nil {
			return fmt.Errorf("check relationship ends: %w", err)
		}
		if present != 2 {
			return fmt.Errorf("%w: one end of this relationship is no longer in the map", store.ErrConflict)
		}
		id, err := w.createRelationship(d.Relationship.Type, d.Relationship.Source.ID, d.Relationship.Target.ID)
		if err != nil {
			return err
		}
		relationshipID = &id

	case DriftRelationshipMissing:
		if relationshipID == nil {
			return malformed
		}
		if err := w.retireRelationship(*relationshipID); err != nil {
			return err
		}

	default:
		return fmt.Errorf("unknown drift type %q", driftType)
	}

	if _, err := w.tx.Exec(w.ctx, `
		update drift_item
		set status = 'accepted', resolved_at = now(), resolved_by = $2, note = nullif($3, ''),
		    entity_id = $4, relationship_id = $5
		where id = $1`, itemID, w.actor, strings.TrimSpace(opts.Note), entityID, relationshipID); err != nil {
		return fmt.Errorf("mark drift item accepted: %w", err)
	}
	return nil
}
