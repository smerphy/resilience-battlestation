package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/smerphy/resilience-battlestation/internal/graph"
)

// LoadProjection reads the graph as it was at validAt, according to what the
// system had recorded by knownAt.
func (s *Store) LoadProjection(ctx context.Context, tenantID uuid.UUID, validAt, knownAt time.Time) (*graph.Projection, error) {
	var entities []graph.Entity
	var relationships []graph.Relationship

	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select e.id::text, v.id::text, e.kind, k.pillar, v.name, v.description, v.attributes,
			       v.source::text, v.confidence::float8, a.attested_by, a.attested_at, a.expires_at
			from entity e
			join entity_kind k on k.code = e.kind
			join entity_version v on v.entity_id = e.id
			left join lateral (
				select attested_by, attested_at, expires_at from attestation
				where entity_version_id = v.id and attested_at <= $1::timestamptz
				order by expires_at desc limit 1
			) a on true
			where v.valid_period @> $1::timestamptz
			  and v.recorded_period @> $2::timestamptz`, validAt, knownAt)
		if err != nil {
			return fmt.Errorf("query entities: %w", err)
		}
		entities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (graph.Entity, error) {
			var e graph.Entity
			var attrs []byte
			var attestedBy *string
			var attestedAt, expiresAt *time.Time
			if err := row.Scan(&e.ID, &e.VersionID, &e.Kind, &e.Pillar, &e.Name, &e.Description, &attrs,
				&e.Source, &e.Confidence, &attestedBy, &attestedAt, &expiresAt); err != nil {
				return e, err
			}
			e.Attestation = graph.NewAttestation(validAt, attestedBy, attestedAt, expiresAt)
			return e, json.Unmarshal(attrs, &e.Attributes)
		})
		if err != nil {
			return fmt.Errorf("read entities: %w", err)
		}

		rows, err = tx.Query(ctx, `
			select r.id::text, v.id::text, r.type, r.source_entity_id::text, r.target_entity_id::text,
			       t.propagates_failure, v.dependency_mode::text, v.criticality::text,
			       v.substitutability::text, extract(epoch from v.failover_time)::float8,
			       v.attributes, v.source::text, v.confidence::float8,
			       a.attested_by, a.attested_at, a.expires_at
			from relationship r
			join relationship_type t on t.code = r.type
			join relationship_version v on v.relationship_id = r.id
			left join lateral (
				select attested_by, attested_at, expires_at from attestation
				where relationship_version_id = v.id and attested_at <= $1::timestamptz
				order by expires_at desc limit 1
			) a on true
			where v.valid_period @> $1::timestamptz
			  and v.recorded_period @> $2::timestamptz`, validAt, knownAt)
		if err != nil {
			return fmt.Errorf("query relationships: %w", err)
		}
		relationships, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (graph.Relationship, error) {
			var r graph.Relationship
			var attrs []byte
			var attestedBy *string
			var attestedAt, expiresAt *time.Time
			if err := row.Scan(&r.ID, &r.VersionID, &r.Type, &r.SourceID, &r.TargetID, &r.PropagatesFailure,
				&r.DependencyMode, &r.Criticality, &r.Substitutability, &r.FailoverSeconds,
				&attrs, &r.Source, &r.Confidence, &attestedBy, &attestedAt, &expiresAt); err != nil {
				return r, err
			}
			r.Attestation = graph.NewAttestation(validAt, attestedBy, attestedAt, expiresAt)
			return r, json.Unmarshal(attrs, &r.Attributes)
		})
		if err != nil {
			return fmt.Errorf("read relationships: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return graph.NewProjection(validAt, knownAt, entities, relationships), nil
}

// Taxonomy is the reference data the UI needs to label and build forms.
type Taxonomy struct {
	EntityKinds       []EntityKind       `json:"entity_kinds"`
	RelationshipTypes []RelationshipType `json:"relationship_types"`
	ToleranceMetrics  []ToleranceMetric  `json:"tolerance_metrics"`
}

// EntityKind is one kind of entity and the pillar it belongs to.
type EntityKind struct {
	Code   string `json:"code"`
	Label  string `json:"label"`
	Pillar string `json:"pillar"`
}

// RelationshipType is one type of edge.
type RelationshipType struct {
	Code              string `json:"code"`
	Label             string `json:"label"`
	PropagatesFailure bool   `json:"propagates_failure"`
}

// ToleranceMetric is one way of measuring impact.
type ToleranceMetric struct {
	Code  string `json:"code"`
	Label string `json:"label"`
	Unit  string `json:"unit"`
}

// LoadTaxonomy reads the global reference data.
func (s *Store) LoadTaxonomy(ctx context.Context) (Taxonomy, error) {
	var tax Taxonomy
	rows, err := s.pool.Query(ctx, `select code, label, pillar from entity_kind order by pillar, label`)
	if err != nil {
		return tax, fmt.Errorf("query entity kinds: %w", err)
	}
	if tax.EntityKinds, err = pgx.CollectRows(rows, pgx.RowToStructByPos[EntityKind]); err != nil {
		return tax, fmt.Errorf("read entity kinds: %w", err)
	}
	rows, err = s.pool.Query(ctx, `select code, label, propagates_failure from relationship_type order by label`)
	if err != nil {
		return tax, fmt.Errorf("query relationship types: %w", err)
	}
	if tax.RelationshipTypes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[RelationshipType]); err != nil {
		return tax, fmt.Errorf("read relationship types: %w", err)
	}
	rows, err = s.pool.Query(ctx, `select code, label, unit from tolerance_metric order by label`)
	if err != nil {
		return tax, fmt.Errorf("query tolerance metrics: %w", err)
	}
	if tax.ToleranceMetrics, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ToleranceMetric]); err != nil {
		return tax, fmt.Errorf("read tolerance metrics: %w", err)
	}
	return tax, nil
}
