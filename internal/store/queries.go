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
			select e.id::text, e.kind, k.pillar, v.name, v.description, v.attributes,
			       v.source::text, v.confidence::float8
			from entity e
			join entity_kind k on k.code = e.kind
			join entity_version v on v.entity_id = e.id
			where v.valid_period @> $1::timestamptz
			  and v.recorded_period @> $2::timestamptz`, validAt, knownAt)
		if err != nil {
			return fmt.Errorf("query entities: %w", err)
		}
		entities, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (graph.Entity, error) {
			var e graph.Entity
			var attrs []byte
			if err := row.Scan(&e.ID, &e.Kind, &e.Pillar, &e.Name, &e.Description, &attrs, &e.Source, &e.Confidence); err != nil {
				return e, err
			}
			return e, json.Unmarshal(attrs, &e.Attributes)
		})
		if err != nil {
			return fmt.Errorf("read entities: %w", err)
		}

		rows, err = tx.Query(ctx, `
			select r.id::text, r.type, r.source_entity_id::text, r.target_entity_id::text,
			       t.propagates_failure, v.dependency_mode::text, v.criticality::text,
			       v.substitutability::text, extract(epoch from v.failover_time)::float8,
			       v.attributes, v.source::text, v.confidence::float8
			from relationship r
			join relationship_type t on t.code = r.type
			join relationship_version v on v.relationship_id = r.id
			where v.valid_period @> $1::timestamptz
			  and v.recorded_period @> $2::timestamptz`, validAt, knownAt)
		if err != nil {
			return fmt.Errorf("query relationships: %w", err)
		}
		relationships, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (graph.Relationship, error) {
			var r graph.Relationship
			var attrs []byte
			if err := row.Scan(&r.ID, &r.Type, &r.SourceID, &r.TargetID, &r.PropagatesFailure,
				&r.DependencyMode, &r.Criticality, &r.Substitutability, &r.FailoverSeconds,
				&attrs, &r.Source, &r.Confidence); err != nil {
				return r, err
			}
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

// ImpactTolerance is one approved or draft threshold for a service.
type ImpactTolerance struct {
	Metric     string     `json:"metric"`
	Unit       string     `json:"unit"`
	Threshold  float64    `json:"threshold"`
	Rationale  string     `json:"rationale"`
	ApprovedBy *string    `json:"approved_by,omitempty"`
	ApprovedAt *time.Time `json:"approved_at,omitempty"`
}

// ImportantBusinessService is a designated service with its tolerances.
type ImportantBusinessService struct {
	ServiceID            string            `json:"service_id"`
	ServiceName          string            `json:"service_name"`
	Rationale            string            `json:"rationale"`
	AccountableExecutive *string           `json:"accountable_executive_id,omitempty"`
	ApprovedBy           *string           `json:"approved_by,omitempty"`
	ApprovedAt           *time.Time        `json:"approved_at,omitempty"`
	DesignatedFrom       time.Time         `json:"designated_from"`
	ImpactTolerances     []ImpactTolerance `json:"impact_tolerances"`
}

// ListImportantBusinessServices returns services designated at validAt, with
// the tolerances in force at that time. Service names are as currently known.
func (s *Store) ListImportantBusinessServices(ctx context.Context, tenantID uuid.UUID, validAt time.Time) ([]ImportantBusinessService, error) {
	var services []ImportantBusinessService

	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select i.service_entity_id::text, coalesce(v.name, ''), i.rationale,
			       i.accountable_executive_entity_id::text, i.approved_by, i.approved_at,
			       lower(i.designated_period)
			from important_business_service i
			left join entity_version v
			  on v.entity_id = i.service_entity_id
			 and v.valid_period @> $1::timestamptz
			 and upper_inf(v.recorded_period)
			where i.designated_period @> $1::timestamptz
			order by 2, 1`, validAt)
		if err != nil {
			return fmt.Errorf("query important business services: %w", err)
		}
		services, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ImportantBusinessService, error) {
			svc := ImportantBusinessService{ImpactTolerances: []ImpactTolerance{}}
			err := row.Scan(&svc.ServiceID, &svc.ServiceName, &svc.Rationale, &svc.AccountableExecutive,
				&svc.ApprovedBy, &svc.ApprovedAt, &svc.DesignatedFrom)
			return svc, err
		})
		if err != nil {
			return fmt.Errorf("read important business services: %w", err)
		}

		index := make(map[string]int, len(services))
		for i, svc := range services {
			index[svc.ServiceID] = i
		}

		rows, err = tx.Query(ctx, `
			select t.service_entity_id::text, t.metric, m.unit, t.threshold::float8,
			       t.rationale, t.approved_by, t.approved_at
			from impact_tolerance t
			join tolerance_metric m on m.code = t.metric
			where t.valid_period @> $1::timestamptz
			order by t.metric`, validAt)
		if err != nil {
			return fmt.Errorf("query impact tolerances: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var serviceID string
			var tol ImpactTolerance
			if err := rows.Scan(&serviceID, &tol.Metric, &tol.Unit, &tol.Threshold, &tol.Rationale, &tol.ApprovedBy, &tol.ApprovedAt); err != nil {
				return fmt.Errorf("read impact tolerances: %w", err)
			}
			if i, ok := index[serviceID]; ok {
				services[i].ImpactTolerances = append(services[i].ImpactTolerances, tol)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if services == nil {
		services = []ImportantBusinessService{}
	}
	return services, nil
}
