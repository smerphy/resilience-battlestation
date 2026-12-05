package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Confidence recorded on versions created from observations. A relationship
// is less certain than an entity: the source system says the link exists but
// not how strong the dependency is.
const (
	observedEntityConfidence       = 0.9
	observedRelationshipConfidence = 0.7
)

// graphWriter applies observed facts to the graph inside one transaction.
type graphWriter struct {
	ctx         context.Context
	tx          pgx.Tx
	tenantID    string
	connectorID string
	// actor is recorded on every version written.
	actor string
}

func (w *graphWriter) insertEntityVersion(entityID string, e ObservedEntity) error {
	attrs, err := json.Marshal(e.Attributes)
	if err != nil {
		return fmt.Errorf("encode attributes: %w", err)
	}
	var description *string
	if e.Description != "" {
		description = &e.Description
	}
	if _, err := w.tx.Exec(w.ctx, `
		insert into entity_version (tenant_id, entity_id, name, description, attributes, source, confidence, recorded_by)
		values ($1, $2, $3, $4, $5::jsonb, 'observed', $6, $7)`,
		w.tenantID, entityID, e.Name, description, string(attrs), observedEntityConfidence, w.actor); err != nil {
		return fmt.Errorf("insert entity version: %w", err)
	}
	return nil
}

// createEntity adds an observed entity and links it to the connector.
func (w *graphWriter) createEntity(e ObservedEntity) (string, error) {
	id := uuid.NewString()
	if _, err := w.tx.Exec(w.ctx, `
		insert into entity (tenant_id, id, kind, last_observed_at) values ($1, $2, $3, now())`,
		w.tenantID, id, e.Kind); err != nil {
		return "", fmt.Errorf("insert entity: %w", err)
	}
	if err := w.insertEntityVersion(id, e); err != nil {
		return "", err
	}
	return id, w.linkEntity(e.ExternalID, id)
}

// linkEntity records that the connector's externalID is this entity.
func (w *graphWriter) linkEntity(externalID, entityID string) error {
	if _, err := w.tx.Exec(w.ctx, `
		insert into entity_external_ref (tenant_id, connector_id, external_id, entity_id, last_seen_at)
		values ($1, $2, $3, $4, now())`, w.tenantID, w.connectorID, externalID, entityID); err != nil {
		return fmt.Errorf("link entity: %w", err)
	}
	if _, err := w.tx.Exec(w.ctx, `update entity set last_observed_at = now() where id = $1`, entityID); err != nil {
		return fmt.Errorf("touch entity: %w", err)
	}
	return nil
}

// updateEntity makes the observed state the entity's state from now. The
// previous state, if any, keeps its history up to now.
func (w *graphWriter) updateEntity(entityID string, e ObservedEntity) error {
	if err := w.endEntity(entityID); err != nil {
		return err
	}
	return w.insertEntityVersion(entityID, e)
}

// endEntity ends the entity's current version now, leaving it in history.
func (w *graphWriter) endEntity(entityID string) error {
	var versionID string
	err := w.tx.QueryRow(w.ctx, `
		select id::text from entity_version
		where entity_id = $1 and upper_inf(recorded_period) and valid_period @> now()`, entityID).Scan(&versionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read current version: %w", err)
	}
	if _, err := w.tx.Exec(w.ctx, `
		update entity_version set recorded_period = tstzrange(lower(recorded_period), now()) where id = $1`,
		versionID); err != nil {
		return fmt.Errorf("close superseded version: %w", err)
	}
	if _, err := w.tx.Exec(w.ctx, `
		insert into entity_version (tenant_id, entity_id, name, description, attributes, source,
		                            confidence, valid_period, recorded_by)
		select tenant_id, entity_id, name, description, attributes, source,
		       confidence, tstzrange(lower(valid_period), now()), $2
		from entity_version where id = $1 and lower(valid_period) < now()`, versionID, w.actor); err != nil {
		return fmt.Errorf("record history: %w", err)
	}
	return nil
}

// retireEntity ends the entity and every relationship that touches it.
func (w *graphWriter) retireEntity(entityID string) error {
	rows, err := w.tx.Query(w.ctx, `
		select id::text from relationship_current where source_entity_id = $1 or target_entity_id = $1`, entityID)
	if err != nil {
		return fmt.Errorf("list relationships: %w", err)
	}
	relationshipIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("list relationships: %w", err)
	}
	for _, id := range relationshipIDs {
		if err := w.retireRelationship(id); err != nil {
			return err
		}
	}
	return w.endEntity(entityID)
}

// createRelationship records an observed relationship. How strong the
// dependency is cannot be observed, so it is recorded at its most cautious:
// hard, with no substitute. An existing relationship is left as it is.
func (w *graphWriter) createRelationship(relType, sourceID, targetID string) (string, error) {
	var id string
	if err := w.tx.QueryRow(w.ctx, `
		insert into relationship (tenant_id, type, source_entity_id, target_entity_id, last_observed_at)
		values ($1, $2, $3, $4, now())
		on conflict (tenant_id, type, source_entity_id, target_entity_id)
		do update set last_observed_at = excluded.last_observed_at
		returning id::text`, w.tenantID, relType, sourceID, targetID).Scan(&id); err != nil {
		return "", fmt.Errorf("upsert relationship: %w", err)
	}
	if _, err := w.tx.Exec(w.ctx, `
		insert into relationship_version (tenant_id, relationship_id, source, confidence, recorded_by)
		select $1, $2, 'observed', $3, $4
		where not exists (select from relationship_current where id = $2)`,
		w.tenantID, id, observedRelationshipConfidence, w.actor); err != nil {
		return "", fmt.Errorf("insert relationship version: %w", err)
	}
	return id, w.sawRelationship(id)
}

// sawRelationship records that the connector reported the relationship now.
func (w *graphWriter) sawRelationship(relationshipID string) error {
	if _, err := w.tx.Exec(w.ctx, `
		insert into relationship_external_ref (tenant_id, connector_id, relationship_id)
		values ($1, $2, $3)
		on conflict (tenant_id, connector_id, relationship_id) do update set last_seen_at = now()`,
		w.tenantID, w.connectorID, relationshipID); err != nil {
		return fmt.Errorf("record relationship sighting: %w", err)
	}
	return nil
}

// retireRelationship ends the relationship's current version now.
func (w *graphWriter) retireRelationship(relationshipID string) error {
	var versionID string
	err := w.tx.QueryRow(w.ctx, `
		select id::text from relationship_version
		where relationship_id = $1 and upper_inf(recorded_period) and valid_period @> now()`, relationshipID).Scan(&versionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read current relationship version: %w", err)
	}
	if _, err := w.tx.Exec(w.ctx, `
		update relationship_version set recorded_period = tstzrange(lower(recorded_period), now()) where id = $1`,
		versionID); err != nil {
		return fmt.Errorf("close superseded relationship version: %w", err)
	}
	if _, err := w.tx.Exec(w.ctx, `
		insert into relationship_version (tenant_id, relationship_id, dependency_mode, criticality,
		                                  substitutability, failover_time, attributes, source,
		                                  confidence, valid_period, recorded_by)
		select tenant_id, relationship_id, dependency_mode, criticality,
		       substitutability, failover_time, attributes, source,
		       confidence, tstzrange(lower(valid_period), now()), $2
		from relationship_version where id = $1 and lower(valid_period) < now()`, versionID, w.actor); err != nil {
		return fmt.Errorf("record relationship history: %w", err)
	}
	return nil
}
