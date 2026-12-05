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

// ScenarioCategories are the kinds of scenario, in display order.
var ScenarioCategories = []string{
	"technology_failure", "third_party_failure", "cyber_attack",
	"loss_of_premises", "loss_of_people", "data_corruption", "other",
}

// TestTypes are the ways a scenario can be tested.
var TestTypes = []string{"simulation", "desktop_exercise", "live_test"}

const maxScenarioEntities = 200

// Scenario is a severe but plausible scenario: entities that fail together.
type Scenario struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	EntityIDs   []string `json:"entity_ids"`
	// AssumedOutageSeconds is how long the failed entities stay down; nil
	// uses each entity's own recovery time.
	AssumedOutageSeconds *float64   `json:"assumed_outage_seconds,omitempty"`
	Revision             int        `json:"revision"`
	CreatedAt            time.Time  `json:"created_at"`
	CreatedBy            string     `json:"created_by"`
	UpdatedAt            time.Time  `json:"updated_at"`
	UpdatedBy            string     `json:"updated_by"`
	ArchivedAt           *time.Time `json:"archived_at,omitempty"`
	// LastTest is the most recent test of the scenario, if any.
	LastTest *ScenarioTestSummary `json:"last_test"`
}

// ScenarioInput is what a person supplies to create or change a scenario.
type ScenarioInput struct {
	Name                 string
	Category             string
	Description          string
	EntityIDs            []string
	AssumedOutageSeconds *float64
}

// ScenarioTestSummary identifies a test and its headline result.
type ScenarioTestSummary struct {
	ID               string    `json:"id"`
	ScenarioID       string    `json:"scenario_id"`
	ScenarioName     string    `json:"scenario_name"`
	ScenarioRevision int       `json:"scenario_revision"`
	TestType         string    `json:"test_type"`
	ValidAt          time.Time `json:"valid_at"`
	PerformedAt      time.Time `json:"performed_at"`
	PerformedBy      string    `json:"performed_by"`
	WorstStatus      string    `json:"worst_status"`
}

// ScenarioTest is the full, immutable record of one test.
type ScenarioTest struct {
	ScenarioTestSummary
	Notes       string  `json:"notes"`
	EvidenceURI *string `json:"evidence_uri,omitempty"`
	// Scenario is the definition as it was when tested.
	Scenario json.RawMessage `json:"scenario"`
	// Result is the simulation result: an outcome per service.
	Result json.RawMessage `json:"result"`
}

// NewScenarioTest is a test to record.
type NewScenarioTest struct {
	ScenarioID       string
	ScenarioRevision int
	Scenario         any
	TestType         string
	ValidAt          time.Time
	Notes            string
	EvidenceURI      string
	Result           any
	WorstStatus      string
}

func (in *ScenarioInput) validate(ctx context.Context, tx pgx.Tx) error {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	valid := false
	for _, c := range ScenarioCategories {
		valid = valid || c == in.Category
	}
	switch {
	case in.Name == "":
		return fmt.Errorf("%w: a scenario needs a name", ErrInvalid)
	case len(in.Name) > 200:
		return fmt.Errorf("%w: the name is too long", ErrInvalid)
	case !valid:
		return fmt.Errorf("%w: unknown scenario category", ErrInvalid)
	case len(in.EntityIDs) == 0:
		return fmt.Errorf("%w: choose at least one thing that fails", ErrInvalid)
	case len(in.EntityIDs) > maxScenarioEntities:
		return fmt.Errorf("%w: a scenario can fail at most %d entities", ErrInvalid, maxScenarioEntities)
	case in.AssumedOutageSeconds != nil && *in.AssumedOutageSeconds <= 0:
		return fmt.Errorf("%w: the assumed outage must be longer than zero", ErrInvalid)
	}
	seen := map[string]bool{}
	unique := in.EntityIDs[:0]
	for _, id := range in.EntityIDs {
		if _, err := uuid.Parse(id); err != nil {
			return fmt.Errorf("%w: %q is not an entity id", ErrInvalid, id)
		}
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	in.EntityIDs = unique
	var found int
	if err := tx.QueryRow(ctx, `select count(*) from entity_current where id = any($1::uuid[])`, in.EntityIDs).Scan(&found); err != nil {
		return fmt.Errorf("check scenario entities: %w", err)
	}
	if found != len(in.EntityIDs) {
		return fmt.Errorf("%w: some of the chosen entities are not in the current map", ErrInvalid)
	}
	return nil
}

const scenarioColumns = `s.id::text, s.name, s.category::text, s.description, s.entity_ids::text[],
	extract(epoch from s.assumed_outage)::float8, s.revision, s.created_at, s.created_by,
	s.updated_at, s.updated_by, s.archived_at`

func scanScenario(row pgx.Row, extra ...any) (Scenario, error) {
	var s Scenario
	dest := append([]any{&s.ID, &s.Name, &s.Category, &s.Description, &s.EntityIDs, &s.AssumedOutageSeconds,
		&s.Revision, &s.CreatedAt, &s.CreatedBy, &s.UpdatedAt, &s.UpdatedBy, &s.ArchivedAt}, extra...)
	return s, row.Scan(dest...)
}

// ListScenarios returns the scenario library with each scenario's latest test.
func (s *Store) ListScenarios(ctx context.Context, tenantID uuid.UUID, includeArchived bool) ([]Scenario, error) {
	scenarios := []Scenario{}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select `+scenarioColumns+`,
			       t.id::text, t.scenario_revision, t.test_type::text, t.valid_at, t.performed_at, t.performed_by, t.worst_status
			from scenario s
			left join lateral (
				select * from scenario_test t where t.scenario_id = s.id order by performed_at desc limit 1
			) t on true
			where $1 or s.archived_at is null
			order by s.archived_at is not null, s.name`, includeArchived)
		if err != nil {
			return fmt.Errorf("list scenarios: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var testID, testType, performedBy, worst *string
			var revision *int
			var validAt, performedAt *time.Time
			sc, err := scanScenario(rows, &testID, &revision, &testType, &validAt, &performedAt, &performedBy, &worst)
			if err != nil {
				return fmt.Errorf("read scenario: %w", err)
			}
			if testID != nil {
				sc.LastTest = &ScenarioTestSummary{
					ID: *testID, ScenarioID: sc.ID, ScenarioName: sc.Name, ScenarioRevision: *revision, TestType: *testType,
					ValidAt: *validAt, PerformedAt: *performedAt, PerformedBy: *performedBy, WorstStatus: *worst,
				}
			}
			scenarios = append(scenarios, sc)
		}
		return rows.Err()
	})
	return scenarios, err
}

// GetScenario returns one scenario, or ErrNotFound.
func (s *Store) GetScenario(ctx context.Context, tenantID uuid.UUID, id string) (Scenario, error) {
	var sc Scenario
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		sc, err = scanScenario(tx.QueryRow(ctx, `select `+scenarioColumns+` from scenario s where s.id = $1`, id))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return sc, ErrNotFound
	}
	if err != nil {
		return sc, fmt.Errorf("get scenario: %w", err)
	}
	return sc, nil
}

// CreateScenario adds a scenario to the library.
func (s *Store) CreateScenario(ctx context.Context, tenantID uuid.UUID, actor string, in ScenarioInput) (string, error) {
	var id string
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := in.validate(ctx, tx); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
			insert into scenario (tenant_id, name, category, description, entity_ids, assumed_outage, created_by, updated_by)
			values ($1, $2, $3::scenario_category, $4, $5::uuid[], make_interval(secs => $6::float8), $7, $7)
			returning id::text`,
			tenantID.String(), in.Name, in.Category, in.Description, in.EntityIDs, in.AssumedOutageSeconds, actor).Scan(&id)
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: a scenario with this name already exists", ErrConflict)
		}
		if err != nil {
			return fmt.Errorf("insert scenario: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "scenario.create", "scenario", id, map[string]any{"name": in.Name, "entities": len(in.EntityIDs)})
	})
	return id, err
}

// UpdateScenario changes a scenario. Past tests keep the definition they ran.
func (s *Store) UpdateScenario(ctx context.Context, tenantID uuid.UUID, actor, id string, in ScenarioInput) error {
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := in.validate(ctx, tx); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			update scenario
			set name = $2, category = $3::scenario_category, description = $4, entity_ids = $5::uuid[],
			    assumed_outage = make_interval(secs => $6::float8), revision = revision + 1,
			    updated_at = now(), updated_by = $7
			where id = $1 and archived_at is null`,
			id, in.Name, in.Category, in.Description, in.EntityIDs, in.AssumedOutageSeconds, actor)
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: a scenario with this name already exists", ErrConflict)
		}
		if err != nil {
			return fmt.Errorf("update scenario: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, tenantID, actor, "scenario.update", "scenario", id, map[string]any{"name": in.Name, "entities": len(in.EntityIDs)})
	})
}

// ArchiveScenario removes a scenario from the active library. Its tests stay.
func (s *Store) ArchiveScenario(ctx context.Context, tenantID uuid.UUID, actor, id string) error {
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			update scenario set archived_at = now(), updated_at = now(), updated_by = $2
			where id = $1 and archived_at is null`, id, actor)
		if err != nil {
			return fmt.Errorf("archive scenario: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, tenantID, actor, "scenario.archive", "scenario", id, nil)
	})
}

// RecordScenarioTest stores the immutable record of a test.
func (s *Store) RecordScenarioTest(ctx context.Context, tenantID uuid.UUID, actor string, in NewScenarioTest) (string, error) {
	valid := false
	for _, t := range TestTypes {
		valid = valid || t == in.TestType
	}
	in.Notes, in.EvidenceURI = strings.TrimSpace(in.Notes), strings.TrimSpace(in.EvidenceURI)
	switch {
	case !valid:
		return "", fmt.Errorf("%w: unknown test type", ErrInvalid)
	case in.TestType != "simulation" && in.Notes == "":
		return "", fmt.Errorf("%w: describe how the exercise or test was carried out", ErrInvalid)
	case len(in.Notes) > 10000 || len(in.EvidenceURI) > 2000:
		return "", fmt.Errorf("%w: the notes or evidence link are too long", ErrInvalid)
	}
	scenario, err := json.Marshal(in.Scenario)
	if err != nil {
		return "", fmt.Errorf("encode scenario: %w", err)
	}
	result, err := json.Marshal(in.Result)
	if err != nil {
		return "", fmt.Errorf("encode result: %w", err)
	}
	var id string
	err = s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			insert into scenario_test (tenant_id, scenario_id, scenario_revision, scenario, test_type, valid_at,
			                           performed_by, notes, evidence_uri, result, worst_status)
			values ($1, $2, $3, $4::jsonb, $5::scenario_test_type, $6, $7, $8, nullif($9, ''), $10::jsonb, $11)
			returning id::text`,
			tenantID.String(), in.ScenarioID, in.ScenarioRevision, string(scenario), in.TestType, in.ValidAt,
			actor, in.Notes, in.EvidenceURI, string(result), in.WorstStatus).Scan(&id); err != nil {
			return fmt.Errorf("insert scenario test: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "scenario.test", "scenario_test", id, map[string]any{
			"scenario_id": in.ScenarioID, "test_type": in.TestType, "worst_status": in.WorstStatus,
		})
	})
	return id, err
}

const scenarioTestSummaryColumns = `t.id::text, t.scenario_id::text, t.scenario ->> 'name', t.scenario_revision,
	t.test_type::text, t.valid_at, t.performed_at, t.performed_by, t.worst_status`

func (t *ScenarioTestSummary) dest() []any {
	return []any{&t.ID, &t.ScenarioID, &t.ScenarioName, &t.ScenarioRevision, &t.TestType, &t.ValidAt, &t.PerformedAt, &t.PerformedBy, &t.WorstStatus}
}

// ListScenarioTests returns test records, newest first, performed at or
// before asOf. scenarioID is optional.
func (s *Store) ListScenarioTests(ctx context.Context, tenantID uuid.UUID, scenarioID string, asOf time.Time) ([]ScenarioTest, error) {
	tests := []ScenarioTest{}
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			select `+scenarioTestSummaryColumns+`, t.notes, t.evidence_uri, t.scenario, t.result
			from scenario_test t
			where ($1 = '' or t.scenario_id::text = $1) and t.performed_at <= $2
			order by t.performed_at desc
			limit 500`, scenarioID, asOf)
		if err != nil {
			return fmt.Errorf("list scenario tests: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var t ScenarioTest
			var scenario, result []byte
			if err := rows.Scan(append(t.dest(), &t.Notes, &t.EvidenceURI, &scenario, &result)...); err != nil {
				return fmt.Errorf("read scenario test: %w", err)
			}
			t.Scenario, t.Result = scenario, result
			tests = append(tests, t)
		}
		return rows.Err()
	})
	return tests, err
}

// GetScenarioTest returns one test record, or ErrNotFound.
func (s *Store) GetScenarioTest(ctx context.Context, tenantID uuid.UUID, id string) (ScenarioTest, error) {
	var t ScenarioTest
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var scenario, result []byte
		err := tx.QueryRow(ctx, `
			select `+scenarioTestSummaryColumns+`, t.notes, t.evidence_uri, t.scenario, t.result
			from scenario_test t where t.id = $1`, id).Scan(append(t.dest(), &t.Notes, &t.EvidenceURI, &scenario, &result)...)
		t.Scenario, t.Result = scenario, result
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("get scenario test: %w", err)
	}
	return t, nil
}
