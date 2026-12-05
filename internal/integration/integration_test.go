// Package integration exercises migrations, import, point-in-time reads and
// the HTTP API against a real PostgreSQL server.
//
// Set BATTLESTATION_TEST_ADMIN_URL to a superuser connection string, for
// example postgres://postgres@localhost:5432/postgres. Tests are skipped
// without it. Each test creates and drops its own database.
package integration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/smerphy/resilience-battlestation/db"
	"github.com/smerphy/resilience-battlestation/internal/auth"
	"github.com/smerphy/resilience-battlestation/internal/graph"
	"github.com/smerphy/resilience-battlestation/internal/httpapi"
	"github.com/smerphy/resilience-battlestation/internal/importer"
	"github.com/smerphy/resilience-battlestation/internal/store"
)

const (
	loginRole     = "battlestation_test_login"
	loginPassword = "test-only"
	devToken      = "integration-test-token-0123456789abcdef"
)

// newStore creates a migrated database and returns a store connected as a
// login role that only has the application's privileges.
func newStore(t *testing.T) *store.Store {
	t.Helper()
	adminURL := os.Getenv("BATTLESTATION_TEST_ADMIN_URL")
	if adminURL == "" {
		t.Skip("BATTLESTATION_TEST_ADMIN_URL not set")
	}
	ctx := context.Background()

	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	dbName := "bs_test_" + hex.EncodeToString(suffix)

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	if _, err := admin.Exec(ctx, "create database "+dbName); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "drop database if exists "+dbName+" with (force)")
		_ = admin.Close(ctx)
	})

	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + dbName
	migrateURL := parsed.String()

	applied, err := store.Migrate(ctx, migrateURL, db.Migrations, "migrations")
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(applied) < 3 {
		t.Fatalf("applied %v, want at least three migrations", applied)
	}
	again, err := store.Migrate(ctx, migrateURL, db.Migrations, "migrations")
	if err != nil || len(again) != 0 {
		t.Fatalf("second migrate applied %v (err %v), want nothing", again, err)
	}

	// Roles are cluster-wide, so parallel test databases share this one.
	_, err = admin.Exec(ctx, "create role "+loginRole+" login password '"+loginPassword+"' in role battlestation_app")
	var pgErr *pgconn.PgError
	if err != nil && !(errors.As(err, &pgErr) && (pgErr.Code == "42710" || pgErr.Code == "23505")) {
		t.Fatalf("create login role: %v", err)
	}

	parsed.User = url.UserPassword(loginRole, loginPassword)
	st, err := store.Open(ctx, parsed.String())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

func newTenant(t *testing.T, st *store.Store, slug string) uuid.UUID {
	t.Helper()
	tenant, err := st.CreateTenant(context.Background(), store.Tenant{Slug: slug, Name: slug})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	return tenant.ID
}

func loadBank(t *testing.T) *importer.Document {
	t.Helper()
	f, err := os.Open("../../data/synthetic-bank/bank.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := importer.LoadYAML(f)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func apply(t *testing.T, st *store.Store, tenantID uuid.UUID, doc *importer.Document) importer.Result {
	t.Helper()
	result, err := importer.Apply(context.Background(), st, tenantID, "test", doc)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return result
}

func entityIDByKey(t *testing.T, st *store.Store, tenantID uuid.UUID, key string) string {
	t.Helper()
	var id string
	err := st.InTenantTx(context.Background(), tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(),
			`select entity_id::text from entity_external_ref where external_id = $1`, key).Scan(&id)
	})
	if err != nil {
		t.Fatalf("look up %s: %v", key, err)
	}
	return id
}

func count(t *testing.T, st *store.Store, tenantID uuid.UUID, sql string) int {
	t.Helper()
	var n int
	err := st.InTenantTx(context.Background(), tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), sql).Scan(&n)
	})
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func project(t *testing.T, st *store.Store, tenantID uuid.UUID, validAt, knownAt time.Time) *graph.Projection {
	t.Helper()
	p, err := st.LoadProjection(context.Background(), tenantID, validAt, knownAt)
	if err != nil {
		t.Fatalf("load projection: %v", err)
	}
	return p
}

// tick returns a timestamp strictly between two database transactions.
func tick() time.Time {
	time.Sleep(25 * time.Millisecond)
	now := time.Now()
	time.Sleep(25 * time.Millisecond)
	return now
}

func TestImportIsIdempotentAndBitemporal(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	doc := loadBank(t)

	beforeImport := tick()
	first := apply(t, st, tenantID, doc)
	if first.Entities.Created != len(doc.Entities) || first.Relationships.Created != len(doc.Relationships) {
		t.Fatalf("first import: %+v", first)
	}
	if first.ImportantBusinessServices.Created != 4 || first.ImpactTolerances.Created != 6 || first.RecoveryObjectives.Created != 9 {
		t.Fatalf("first import regulatory facts: %+v", first)
	}

	second := apply(t, st, tenantID, doc)
	if second.Changed() {
		t.Fatalf("second import changed data: %+v", second)
	}
	if second.Entities.Unchanged != len(doc.Entities) || second.Relationships.Unchanged != len(doc.Relationships) {
		t.Fatalf("second import: %+v", second)
	}
	versions := count(t, st, tenantID, `select count(*) from entity_version`)
	if versions != len(doc.Entities) {
		t.Fatalf("%d entity versions after a no-op import, want %d", versions, len(doc.Entities))
	}

	afterImport := tick()

	// A real-world change: the gateway is renamed, the HSM gains a manual
	// substitute, a tolerance tightens and a recovery objective improves.
	changed := loadBank(t)
	for i := range changed.Entities {
		if changed.Entities[i].Key == "app-payments-gateway" {
			changed.Entities[i].Name = "Payments gateway v2"
		}
	}
	for i := range changed.Relationships {
		r := &changed.Relationships[i]
		if r.Source == "app-payments-gateway" && r.Target == "app-payments-hsm" {
			failover := importer.Duration(45 * time.Minute)
			r.Substitutability, r.FailoverTime = "manual", &failover
		}
	}
	for i := range changed.ImpactTolerances {
		tol := &changed.ImpactTolerances[i]
		if tol.Service == "svc-outbound-payments" && tol.Metric == "max_duration" {
			tol.Threshold = 7200
		}
	}
	for i := range changed.RecoveryObjectives {
		if changed.RecoveryObjectives[i].Entity == "app-payments-hsm" {
			rto := importer.Duration(4 * time.Hour)
			changed.RecoveryObjectives[i].RTO = &rto
		}
	}

	third := apply(t, st, tenantID, changed)
	if third.Entities.Updated != 1 || third.Relationships.Updated != 1 || third.ImpactTolerances.Updated != 1 ||
		third.RecoveryObjectives.Updated != 1 || third.Entities.Created+third.Relationships.Created != 0 {
		t.Fatalf("third import: %+v", third)
	}
	time.Sleep(25 * time.Millisecond)
	now := time.Now()

	gatewayID := entityIDByKey(t, st, tenantID, "app-payments-gateway")
	hsmID := entityIDByKey(t, st, tenantID, "app-payments-hsm")

	nameAt := func(validAt, knownAt time.Time) string {
		e, ok := project(t, st, tenantID, validAt, knownAt).Entity(gatewayID)
		if !ok {
			return ""
		}
		return e.Name
	}
	cases := []struct {
		name             string
		validAt, knownAt time.Time
		want             string
	}{
		{"now", now, now, "Payments gateway v2"},
		{"the past as known now", afterImport, now, "Payments gateway"},
		{"the past as known then", afterImport, afterImport, "Payments gateway"},
		{"before the first import", beforeImport, now, ""},
		{"now as known before the change", now, afterImport, "Payments gateway"},
	}
	for _, tc := range cases {
		if got := nameAt(tc.validAt, tc.knownAt); got != tc.want {
			t.Errorf("%s: gateway name %q, want %q", tc.name, got, tc.want)
		}
	}

	substitutabilityAt := func(validAt time.Time) string {
		for _, r := range project(t, st, tenantID, validAt, now).Relationships() {
			if r.SourceID == gatewayID && r.TargetID == hsmID && r.Type == "depends_on" {
				return r.Substitutability
			}
		}
		return ""
	}
	if got := substitutabilityAt(afterImport); got != "none" {
		t.Errorf("HSM substitutability before change = %q, want none", got)
	}
	if got := substitutabilityAt(now); got != "manual" {
		t.Errorf("HSM substitutability after change = %q, want manual", got)
	}

	if got := len(project(t, st, tenantID, beforeImport, now).Entities()); got != 0 {
		t.Errorf("%d entities before the first import, want 0", got)
	}

	toleranceAt := func(validAt time.Time) float64 {
		services, err := st.ListImportantBusinessServices(context.Background(), tenantID, validAt)
		if err != nil {
			t.Fatal(err)
		}
		for _, svc := range services {
			if svc.ServiceName == "Make a payment" {
				for _, tol := range svc.ImpactTolerances {
					if tol.Metric == "max_duration" {
						return tol.Threshold
					}
				}
			}
		}
		return 0
	}
	if got := toleranceAt(afterImport); got != 14400 {
		t.Errorf("tolerance before change = %v, want 14400", got)
	}
	if got := toleranceAt(now); got != 7200 {
		t.Errorf("tolerance after change = %v, want 7200", got)
	}

	// The audit chain holds one linked entry per import.
	if n := count(t, st, tenantID, `select count(*) from audit_log where action = 'import.apply'`); n != 3 {
		t.Errorf("%d audit entries, want 3", n)
	}
	if broken := count(t, st, tenantID, `
		select count(*) from (
			select prev_hash, lag(hash) over (order by seq) as expected from audit_log
		) c where prev_hash is distinct from expected`); broken != 0 {
		t.Errorf("%d audit entries do not link to the previous hash", broken)
	}
}

func TestCSVImportAndCrossSourceIsolation(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))

	entities, err := os.Open("../../data/synthetic-bank/entities.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer entities.Close()
	relationships, err := os.Open("../../data/synthetic-bank/relationships.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer relationships.Close()

	doc, err := importer.LoadCSV("synthetic-bank-csv", entities, relationships)
	if err != nil {
		t.Fatal(err)
	}
	result := apply(t, st, tenantID, doc)
	if result.Entities.Created != 3 || result.Relationships.Created != 2 {
		t.Fatalf("csv import: %+v", result)
	}
	if again := apply(t, st, tenantID, doc); again.Changed() {
		t.Fatalf("second csv import changed data: %+v", again)
	}

	// Keys are scoped to their source: this one belongs to the YAML source.
	bad, err := importer.LoadCSV("synthetic-bank-csv", nil,
		strings.NewReader("type,source,target\ndepends_on,app-statement-renderer,app-core-ledger\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Apply(context.Background(), st, tenantID, "test", bad); err == nil ||
		!strings.Contains(err.Error(), `"app-core-ledger" is not a known entity key`) {
		t.Fatalf("cross-source reference: got %v, want unknown key error", err)
	}
}

func TestInvalidImportWritesNothing(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")

	doc, err := importer.LoadYAML(strings.NewReader(`
source: broken
entities:
  - {key: app, kind: application, name: App}
relationships:
  - {type: depends_on, source: app, target: nowhere}
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Apply(context.Background(), st, tenantID, "test", doc); err == nil {
		t.Fatal("expected an error")
	}
	for _, table := range []string{"entity", "connector", "audit_log"} {
		if n := count(t, st, tenantID, "select count(*) from "+table); n != 0 {
			t.Errorf("%s has %d rows after a failed import, want 0", table, n)
		}
	}
}

func TestTenantIsolationAndLeastPrivilege(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	tenantA := newTenant(t, st, "bank-a")
	tenantB := newTenant(t, st, "bank-b")
	apply(t, st, tenantA, loadBank(t))

	now := time.Now().Add(time.Second)
	if n := len(project(t, st, tenantB, now, now).Entities()); n != 0 {
		t.Fatalf("tenant B sees %d of tenant A's entities", n)
	}
	if _, err := st.CreateTenant(ctx, store.Tenant{Slug: "bank-a", Name: "dup"}); !errors.Is(err, store.ErrTenantExists) {
		t.Errorf("duplicate slug: got %v, want ErrTenantExists", err)
	}
	if _, err := st.GetTenant(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown tenant: got %v, want ErrNotFound", err)
	}

	// The same keys import independently into another tenant.
	if result := apply(t, st, tenantB, loadBank(t)); result.Entities.Unchanged != 0 {
		t.Fatalf("tenant B import matched tenant A data: %+v", result)
	}

	// The application role cannot rewrite history or the audit log.
	denied := []string{
		`update entity_version set name = 'tampered'`,
		`delete from entity_version`,
		`delete from entity`,
		`update audit_log set actor = 'tampered'`,
		`delete from audit_log`,
		`update tenant set name = 'tampered'`,
	}
	for _, sql := range denied {
		err := st.InTenantTx(ctx, tenantA, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql)
			return err
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%q: got %v, want permission denied", sql, err)
		}
	}
}

func TestHTTPAPI(t *testing.T) {
	st := newStore(t)
	tenantID := newTenant(t, st, "halden-vale")
	apply(t, st, tenantID, loadBank(t))
	time.Sleep(25 * time.Millisecond)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(httpapi.New(st, tenantID, auth.NewDevToken(devToken), log).Handler())
	defer server.Close()

	get := func(path, token string, out any) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
		return resp.StatusCode
	}

	for path, want := range map[string]int{
		"/healthz":        http.StatusOK,
		"/readyz":         http.StatusOK,
		"/v1/graph":       http.StatusUnauthorized,
		"/v1/entities":    http.StatusUnauthorized,
		"/v1/nonexistent": http.StatusUnauthorized,
	} {
		if got := get(path, "", nil); got != want {
			t.Errorf("GET %s without token: %d, want %d", path, got, want)
		}
	}
	if got := get("/v1/graph", "wrong-token", nil); got != http.StatusUnauthorized {
		t.Errorf("wrong token: %d, want 401", got)
	}

	var services struct {
		Entities []graph.Entity `json:"entities"`
	}
	if got := get("/v1/entities?kind=business_service", devToken, &services); got != http.StatusOK || len(services.Entities) != 5 {
		t.Fatalf("business services: status %d, %d entities, want 200 and 5", got, len(services.Entities))
	}

	var whole struct {
		Entities      []graph.Entity       `json:"entities"`
		Relationships []graph.Relationship `json:"relationships"`
	}
	doc := loadBank(t)
	if got := get("/v1/graph", devToken, &whole); got != http.StatusOK ||
		len(whole.Entities) != len(doc.Entities) || len(whole.Relationships) != len(doc.Relationships) {
		t.Fatalf("graph: status %d, %d entities, %d relationships", got, len(whole.Entities), len(whole.Relationships))
	}

	hsmID := entityIDByKey(t, st, tenantID, "app-payments-hsm")
	type traversal struct {
		Entity  graph.Entity    `json:"entity"`
		Reached []graph.Reached `json:"reached"`
	}

	// Infrastructure-up: which customers are harmed if the HSM fails?
	var harmed traversal
	if got := get("/v1/entities/"+hsmID+"/dependents?kind=customer_segment", devToken, &harmed); got != http.StatusOK {
		t.Fatalf("dependents: status %d", got)
	}
	if harmed.Entity.Name != "Payments HSM" || len(harmed.Reached) != 3 {
		t.Fatalf("HSM dependents: %+v", harmed)
	}
	for _, r := range harmed.Reached {
		if !r.HardPath || r.Depth != 4 {
			t.Errorf("%s: depth %d hard %v, want depth 4 over a hard path", r.Entity.Name, r.Depth, r.HardPath)
		}
	}

	// Customer-down: everything beneath a service, limited by depth.
	paymentsID := entityIDByKey(t, st, tenantID, "svc-outbound-payments")
	var beneath traversal
	if got := get("/v1/entities/"+paymentsID+"/dependencies?max_depth=1", devToken, &beneath); got != http.StatusOK || len(beneath.Reached) != 4 {
		t.Fatalf("dependencies depth 1: status %d, %d reached, want 4", got, len(beneath.Reached))
	}
	for _, r := range beneath.Reached {
		if r.Entity.Kind == "role" {
			t.Error("ownership edge was followed as a dependency")
		}
	}

	var ibs struct {
		Services []store.ImportantBusinessService `json:"important_business_services"`
	}
	if got := get("/v1/important-business-services", devToken, &ibs); got != http.StatusOK || len(ibs.Services) != 4 {
		t.Fatalf("important business services: status %d, %d services", got, len(ibs.Services))
	}
	for _, svc := range ibs.Services {
		if svc.ServiceName == "" || len(svc.ImpactTolerances) == 0 {
			t.Errorf("service %+v lacks a name or tolerances", svc)
		}
	}

	past := url.QueryEscape(time.Now().Add(-time.Hour).Format(time.RFC3339))
	var earlier struct {
		Entities []graph.Entity `json:"entities"`
	}
	if got := get("/v1/entities?valid_at="+past, devToken, &earlier); got != http.StatusOK || len(earlier.Entities) != 0 {
		t.Errorf("an hour ago: status %d, %d entities, want 200 and 0", got, len(earlier.Entities))
	}

	for path, want := range map[string]int{
		"/v1/entities?valid_at=yesterday":                   http.StatusBadRequest,
		"/v1/entities/not-a-uuid":                           http.StatusBadRequest,
		"/v1/entities/" + uuid.NewString():                  http.StatusNotFound,
		"/v1/entities/" + hsmID + "?valid_at=" + past:       http.StatusNotFound,
		"/v1/entities/" + hsmID + "/dependents?max_depth=0": http.StatusBadRequest,
		"/v1/important-business-services?known_at=" + past:  http.StatusBadRequest,
		"/v1/nonexistent":                                   http.StatusNotFound,
		"/v1/entities/" + hsmID:                             http.StatusOK,
	} {
		if got := get(path, devToken, nil); got != want {
			t.Errorf("GET %s: %d, want %d", path, got, want)
		}
	}
}
