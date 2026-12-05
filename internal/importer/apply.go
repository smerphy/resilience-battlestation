package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/smerphy/resilience-battlestation/internal/store"
)

// Counts tallies what an import did to one class of record.
type Counts struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
}

// Result summarises an applied import.
type Result struct {
	Entities                  Counts `json:"entities"`
	Relationships             Counts `json:"relationships"`
	ImportantBusinessServices Counts `json:"important_business_services"`
	ImpactTolerances          Counts `json:"impact_tolerances"`
	RecoveryObjectives        Counts `json:"recovery_objectives"`
}

// Changed reports whether the import wrote any new fact.
func (r Result) Changed() bool {
	for _, c := range []Counts{r.Entities, r.Relationships, r.ImportantBusinessServices, r.ImpactTolerances, r.RecoveryObjectives} {
		if c.Created+c.Updated > 0 {
			return true
		}
	}
	return false
}

const (
	connectorKind    = "import"
	provenanceSource = "imported"
)

// Apply validates the document and writes it in a single transaction.
//
// Applying the same document twice changes nothing. A changed entity or
// relationship is treated as a real-world change at import time: the previous
// state keeps its history up to now and the new state is valid from now.
// Records absent from the document are left alone; Apply never retires them.
func Apply(ctx context.Context, st *store.Store, tenantID uuid.UUID, actor string, doc *Document) (Result, error) {
	if actor == "" {
		return Result{}, errors.New("actor is required")
	}
	var result Result
	err := st.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a := applier{ctx: ctx, tx: tx, tenantID: tenantID.String(), actor: actor}
		var err error
		result, err = a.run(doc)
		return err
	})
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

type entityRef struct {
	id   string
	kind string
}

type applier struct {
	ctx         context.Context
	tx          pgx.Tx
	tenantID    string
	actor       string
	connectorID string
	refs        map[string]entityRef
}

func (a *applier) run(doc *Document) (Result, error) {
	var result Result

	// Validate the source before using it as a connector name.
	if !sourcePattern.MatchString(doc.Source) {
		return result, fmt.Errorf("source %q must match %s", doc.Source, sourcePattern)
	}
	var kind string
	if err := a.tx.QueryRow(a.ctx, `
		insert into connector (tenant_id, kind, name) values ($1, $2, $3)
		on conflict (tenant_id, name) do update set name = excluded.name
		returning id::text, kind`, a.tenantID, connectorKind, doc.Source).Scan(&a.connectorID, &kind); err != nil {
		return result, fmt.Errorf("upsert connector: %w", err)
	}
	if kind != connectorKind {
		return result, fmt.Errorf("source %q is already used by a %s connector", doc.Source, kind)
	}

	if err := a.loadRefs(); err != nil {
		return result, err
	}
	tax, err := a.loadTaxonomy()
	if err != nil {
		return result, err
	}
	existingKinds := make(map[string]string, len(a.refs))
	for key, ref := range a.refs {
		existingKinds[key] = ref.kind
	}
	if err := doc.Validate(tax, existingKinds); err != nil {
		return result, fmt.Errorf("invalid document:\n%w", err)
	}

	for _, spec := range doc.Entities {
		if err := a.applyEntity(spec, &result.Entities); err != nil {
			return result, fmt.Errorf("entity %s: %w", spec.Key, err)
		}
	}
	for _, spec := range doc.Relationships {
		if err := a.applyRelationship(spec, &result.Relationships); err != nil {
			return result, fmt.Errorf("relationship %s %s -> %s: %w", spec.Type, spec.Source, spec.Target, err)
		}
	}
	for _, spec := range doc.ImportantBusinessServices {
		if err := a.applyIBS(spec, &result.ImportantBusinessServices); err != nil {
			return result, fmt.Errorf("important business service %s: %w", spec.Service, err)
		}
	}
	for _, spec := range doc.ImpactTolerances {
		if err := a.applyTolerance(spec, &result.ImpactTolerances); err != nil {
			return result, fmt.Errorf("impact tolerance %s %s: %w", spec.Service, spec.Metric, err)
		}
	}
	for _, spec := range doc.RecoveryObjectives {
		if err := a.applyRecovery(spec, &result.RecoveryObjectives); err != nil {
			return result, fmt.Errorf("recovery objective %s: %w", spec.Entity, err)
		}
	}

	detail, err := json.Marshal(result)
	if err != nil {
		return result, err
	}
	if _, err := a.tx.Exec(a.ctx, `
		insert into audit_log (tenant_id, actor, action, subject_type, subject_id, detail)
		values ($1, $2, 'import.apply', 'connector', $3, $4::jsonb)`,
		a.tenantID, a.actor, a.connectorID, string(detail)); err != nil {
		return result, fmt.Errorf("write audit log: %w", err)
	}
	return result, nil
}

func (a *applier) loadRefs() error {
	rows, err := a.tx.Query(a.ctx, `
		select x.external_id, e.id::text, e.kind
		from entity_external_ref x
		join entity e on e.id = x.entity_id
		where x.connector_id = $1`, a.connectorID)
	if err != nil {
		return fmt.Errorf("load external refs: %w", err)
	}
	defer rows.Close()
	a.refs = make(map[string]entityRef)
	for rows.Next() {
		var key string
		var ref entityRef
		if err := rows.Scan(&key, &ref.id, &ref.kind); err != nil {
			return fmt.Errorf("load external refs: %w", err)
		}
		a.refs[key] = ref
	}
	return rows.Err()
}

func (a *applier) loadTaxonomy() (Taxonomy, error) {
	load := func(table string) (map[string]struct{}, error) {
		// table is one of three constants below, never user input.
		rows, err := a.tx.Query(a.ctx, `select code from `+table)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", table, err)
		}
		codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", table, err)
		}
		set := make(map[string]struct{}, len(codes))
		for _, c := range codes {
			set[c] = struct{}{}
		}
		return set, nil
	}
	var tax Taxonomy
	var err error
	if tax.EntityKinds, err = load("entity_kind"); err != nil {
		return tax, err
	}
	if tax.RelationshipTypes, err = load("relationship_type"); err != nil {
		return tax, err
	}
	tax.ToleranceMetrics, err = load("tolerance_metric")
	return tax, err
}

func (a *applier) applyEntity(spec EntitySpec, counts *Counts) error {
	attrs, err := json.Marshal(spec.Attributes)
	if err != nil {
		return fmt.Errorf("encode attributes: %w", err)
	}
	description := nullable(spec.Description)

	const insertVersion = `
		insert into entity_version (tenant_id, entity_id, name, description, attributes, source, recorded_by)
		values ($1, $2, $3, $4, $5::jsonb, $6::provenance_source, $7)`

	ref, exists := a.refs[spec.Key]
	if !exists {
		ref = entityRef{id: uuid.NewString(), kind: spec.Kind}
		if _, err := a.tx.Exec(a.ctx, `
			insert into entity (tenant_id, id, kind, last_observed_at) values ($1, $2, $3, now())`,
			a.tenantID, ref.id, spec.Kind); err != nil {
			return fmt.Errorf("insert entity: %w", err)
		}
		if _, err := a.tx.Exec(a.ctx, insertVersion, a.tenantID, ref.id, spec.Name, description, string(attrs), provenanceSource, a.actor); err != nil {
			return fmt.Errorf("insert version: %w", err)
		}
		if _, err := a.tx.Exec(a.ctx, `
			insert into entity_external_ref (tenant_id, connector_id, external_id, entity_id)
			values ($1, $2, $3, $4)`, a.tenantID, a.connectorID, spec.Key, ref.id); err != nil {
			return fmt.Errorf("insert external ref: %w", err)
		}
		a.refs[spec.Key] = ref
		counts.Created++
		return nil
	}

	if _, err := a.tx.Exec(a.ctx, `update entity set last_observed_at = now() where id = $1`, ref.id); err != nil {
		return fmt.Errorf("touch entity: %w", err)
	}

	var versionID string
	var same bool
	err = a.tx.QueryRow(a.ctx, `
		select id::text,
		       name = $2 and description is not distinct from $3 and attributes = $4::jsonb
		         and source = $5::provenance_source
		from entity_version
		where entity_id = $1 and upper_inf(recorded_period) and upper_inf(valid_period)`,
		ref.id, spec.Name, description, string(attrs), provenanceSource).Scan(&versionID, &same)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Known entity with no open-ended version: start a new one from now.
	case err != nil:
		return fmt.Errorf("read current version: %w", err)
	case same:
		counts.Unchanged++
		return nil
	default:
		if err := a.supersede("entity_version", versionID, `
			insert into entity_version (tenant_id, entity_id, name, description, attributes, source,
			                            confidence, valid_period, recorded_by)
			select tenant_id, entity_id, name, description, attributes, source,
			       confidence, tstzrange(lower(valid_period), now()), $2
			from entity_version where id = $1`); err != nil {
			return err
		}
	}

	if _, err := a.tx.Exec(a.ctx, insertVersion, a.tenantID, ref.id, spec.Name, description, string(attrs), provenanceSource, a.actor); err != nil {
		return fmt.Errorf("insert version: %w", err)
	}
	counts.Updated++
	return nil
}

// supersede stops believing the open version and re-records its content as
// history ending now, using copyHistory ($1 version id, $2 actor). The caller
// then inserts the version that is valid from now.
func (a *applier) supersede(table, versionID, copyHistory string) error {
	// table is a constant chosen by the caller, never user input.
	if _, err := a.tx.Exec(a.ctx, `
		update `+table+` set recorded_period = tstzrange(lower(recorded_period), now())
		where id = $1`, versionID); err != nil {
		return fmt.Errorf("close superseded version: %w", err)
	}
	if _, err := a.tx.Exec(a.ctx, copyHistory, versionID, a.actor); err != nil {
		return fmt.Errorf("record history: %w", err)
	}
	return nil
}

func (a *applier) applyRelationship(spec RelationshipSpec, counts *Counts) error {
	attrs, err := json.Marshal(spec.Attributes)
	if err != nil {
		return fmt.Errorf("encode attributes: %w", err)
	}
	var failover *float64
	if spec.FailoverTime != nil {
		secs := spec.FailoverTime.Seconds()
		failover = &secs
	}
	source, target := a.refs[spec.Source], a.refs[spec.Target]

	var relationshipID string
	if err := a.tx.QueryRow(a.ctx, `
		insert into relationship (tenant_id, type, source_entity_id, target_entity_id, last_observed_at)
		values ($1, $2, $3, $4, now())
		on conflict (tenant_id, type, source_entity_id, target_entity_id)
		do update set last_observed_at = excluded.last_observed_at
		returning id::text`, a.tenantID, spec.Type, source.id, target.id).Scan(&relationshipID); err != nil {
		return fmt.Errorf("upsert relationship: %w", err)
	}

	var versionID string
	var same bool
	err = a.tx.QueryRow(a.ctx, `
		select id::text,
		       dependency_mode = $2::dependency_mode and criticality = $3::criticality
		         and substitutability = $4::substitutability
		         and failover_time is not distinct from make_interval(secs => $5::float8)
		         and attributes = $6::jsonb and source = $7::provenance_source
		from relationship_version
		where relationship_id = $1 and upper_inf(recorded_period) and upper_inf(valid_period)`,
		relationshipID, spec.DependencyMode, spec.Criticality, spec.Substitutability, failover,
		string(attrs), provenanceSource).Scan(&versionID, &same)

	created := false
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		created = true
	case err != nil:
		return fmt.Errorf("read current version: %w", err)
	case same:
		counts.Unchanged++
		return nil
	default:
		if err := a.supersede("relationship_version", versionID, `
			insert into relationship_version (tenant_id, relationship_id, dependency_mode, criticality,
			                                  substitutability, failover_time, attributes, source,
			                                  confidence, valid_period, recorded_by)
			select tenant_id, relationship_id, dependency_mode, criticality,
			       substitutability, failover_time, attributes, source,
			       confidence, tstzrange(lower(valid_period), now()), $2
			from relationship_version where id = $1`); err != nil {
			return err
		}
	}

	if _, err := a.tx.Exec(a.ctx, `
		insert into relationship_version (tenant_id, relationship_id, dependency_mode, criticality,
		                                  substitutability, failover_time, attributes, source, recorded_by)
		values ($1, $2, $3::dependency_mode, $4::criticality, $5::substitutability,
		        make_interval(secs => $6::float8), $7::jsonb, $8::provenance_source, $9)`,
		a.tenantID, relationshipID, spec.DependencyMode, spec.Criticality, spec.Substitutability,
		failover, string(attrs), provenanceSource, a.actor); err != nil {
		return fmt.Errorf("insert version: %w", err)
	}
	if created {
		counts.Created++
	} else {
		counts.Updated++
	}
	return nil
}

func (a *applier) applyIBS(spec IBSSpec, counts *Counts) error {
	serviceID := a.refs[spec.Service].id
	var executive *string
	if spec.AccountableExecutive != "" {
		id := a.refs[spec.AccountableExecutive].id
		executive = &id
	}
	approvedBy := nullable(spec.ApprovedBy)

	var id string
	var same bool
	err := a.tx.QueryRow(a.ctx, `
		select id::text,
		       rationale = $2 and accountable_executive_entity_id is not distinct from $3::uuid
		         and approved_by is not distinct from $4 and approved_at is not distinct from $5::timestamptz
		from important_business_service
		where service_entity_id = $1 and upper_inf(designated_period)`,
		serviceID, spec.Rationale, executive, approvedBy, spec.ApprovedAt).Scan(&id, &same)

	insert, err := a.closeIfChanged(err, same, id, counts,
		`update important_business_service set designated_period = tstzrange(lower(designated_period), now()) where id = $1`)
	if err != nil || !insert {
		return err
	}
	if _, err := a.tx.Exec(a.ctx, `
		insert into important_business_service
		  (tenant_id, service_entity_id, rationale, accountable_executive_entity_id, approved_by, approved_at)
		values ($1, $2, $3, $4, $5, $6)`,
		a.tenantID, serviceID, spec.Rationale, executive, approvedBy, spec.ApprovedAt); err != nil {
		return fmt.Errorf("insert designation: %w", err)
	}
	return nil
}

func (a *applier) applyTolerance(spec ToleranceSpec, counts *Counts) error {
	serviceID := a.refs[spec.Service].id
	approvedBy := nullable(spec.ApprovedBy)

	var id string
	var same bool
	err := a.tx.QueryRow(a.ctx, `
		select id::text,
		       threshold = $3::float8::numeric and rationale = $4
		         and approved_by is not distinct from $5 and approved_at is not distinct from $6::timestamptz
		from impact_tolerance
		where service_entity_id = $1 and metric = $2 and upper_inf(valid_period)`,
		serviceID, spec.Metric, spec.Threshold, spec.Rationale, approvedBy, spec.ApprovedAt).Scan(&id, &same)

	insert, err := a.closeIfChanged(err, same, id, counts,
		`update impact_tolerance set valid_period = tstzrange(lower(valid_period), now()) where id = $1`)
	if err != nil || !insert {
		return err
	}
	if _, err := a.tx.Exec(a.ctx, `
		insert into impact_tolerance (tenant_id, service_entity_id, metric, threshold, rationale, approved_by, approved_at)
		values ($1, $2, $3, $4::float8::numeric, $5, $6, $7)`,
		a.tenantID, serviceID, spec.Metric, spec.Threshold, spec.Rationale, approvedBy, spec.ApprovedAt); err != nil {
		return fmt.Errorf("insert tolerance: %w", err)
	}
	return nil
}

func (a *applier) applyRecovery(spec RecoverySpec, counts *Counts) error {
	entityID := a.refs[spec.Entity].id
	rto := spec.RTO.Seconds()
	rpo := optionalSeconds(spec.RPO)
	demonstrated := optionalSeconds(spec.DemonstratedRTO)
	evidence := nullable(spec.EvidenceURI)

	var id string
	var same bool
	err := a.tx.QueryRow(a.ctx, `
		select id::text,
		       rto = make_interval(secs => $2::float8)
		         and rpo is not distinct from make_interval(secs => $3::float8)
		         and demonstrated_rto is not distinct from make_interval(secs => $4::float8)
		         and demonstrated_at is not distinct from $5::timestamptz
		         and evidence_uri is not distinct from $6
		from recovery_objective
		where entity_id = $1 and upper_inf(valid_period)`,
		entityID, rto, rpo, demonstrated, spec.DemonstratedAt, evidence).Scan(&id, &same)

	insert, err := a.closeIfChanged(err, same, id, counts,
		`update recovery_objective set valid_period = tstzrange(lower(valid_period), now()) where id = $1`)
	if err != nil || !insert {
		return err
	}
	if _, err := a.tx.Exec(a.ctx, `
		insert into recovery_objective (tenant_id, entity_id, rto, rpo, demonstrated_rto, demonstrated_at, evidence_uri)
		values ($1, $2, make_interval(secs => $3::float8), make_interval(secs => $4::float8),
		        make_interval(secs => $5::float8), $6, $7)`,
		a.tenantID, entityID, rto, rpo, demonstrated, spec.DemonstratedAt, evidence); err != nil {
		return fmt.Errorf("insert recovery objective: %w", err)
	}
	return nil
}

// closeIfChanged interprets the lookup of an open regulatory fact and counts
// the outcome. When the fact changed it ends the open row with closeSQL. It
// reports whether the caller should insert a new row.
func (a *applier) closeIfChanged(lookupErr error, same bool, id string, counts *Counts, closeSQL string) (insert bool, err error) {
	switch {
	case errors.Is(lookupErr, pgx.ErrNoRows):
		counts.Created++
		return true, nil
	case lookupErr != nil:
		return false, fmt.Errorf("read open record: %w", lookupErr)
	case same:
		counts.Unchanged++
		return false, nil
	}
	if _, err := a.tx.Exec(a.ctx, closeSQL, id); err != nil {
		return false, fmt.Errorf("close open record: %w", err)
	}
	counts.Updated++
	return true, nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func optionalSeconds(d *Duration) *float64 {
	if d == nil {
		return nil
	}
	secs := d.Seconds()
	return &secs
}
