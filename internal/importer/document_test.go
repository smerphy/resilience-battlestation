package importer

import (
	"os"
	"strings"
	"testing"
)

func testTaxonomy() Taxonomy {
	set := func(v ...string) map[string]struct{} {
		m := make(map[string]struct{}, len(v))
		for _, s := range v {
			m[s] = struct{}{}
		}
		return m
	}
	return Taxonomy{
		EntityKinds: set("customer_segment", "business_service", "channel", "process", "team", "role", "person",
			"application", "datastore", "compute", "network_device", "network_segment", "facility", "data_asset", "third_party"),
		RelationshipTypes: set("consumes", "delivered_by", "depends_on", "runs_on", "operated_by", "supplied_by", "flows_to", "owned_by"),
		ToleranceMetrics:  set("max_duration", "customers_affected", "vulnerable_customers", "transaction_value", "transaction_volume"),
	}
}

func TestSyntheticBankIsValid(t *testing.T) {
	f, err := os.Open("../../data/synthetic-bank/bank.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	doc, err := LoadYAML(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(testTaxonomy(), nil); err != nil {
		t.Fatalf("dataset invalid:\n%v", err)
	}
	if len(doc.Entities) < 50 || len(doc.Relationships) < 100 {
		t.Fatalf("dataset unexpectedly small: %d entities, %d relationships", len(doc.Entities), len(doc.Relationships))
	}
}

func TestLoadYAMLDefaultsAndDurations(t *testing.T) {
	doc, err := LoadYAML(strings.NewReader(`
source: test
entities:
  - {key: a, kind: application, name: "  A  "}
  - {key: b, kind: datastore, name: B}
relationships:
  - {type: depends_on, source: a, target: b}
  - {type: runs_on, source: b, target: a, substitutability: manual, failover_time: 90m}
`))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Entities[0].Name != "A" {
		t.Errorf("name not trimmed: %q", doc.Entities[0].Name)
	}
	r := doc.Relationships[0]
	if r.DependencyMode != "hard" || r.Criticality != "medium" || r.Substitutability != "none" {
		t.Errorf("defaults not applied: %+v", r)
	}
	if got := doc.Relationships[1].FailoverTime.Seconds(); got != 5400 {
		t.Errorf("failover_time = %v seconds, want 5400", got)
	}
	if err := doc.Validate(testTaxonomy(), nil); err != nil {
		t.Errorf("unexpected validation error: %v", err)
	}
}

func TestLoadYAMLRejectsUnknownFieldsAndBadDurations(t *testing.T) {
	cases := map[string]string{
		"unknown field":     "source: test\nentities:\n  - {key: a, kind: application, name: A, nmae: typo}\n",
		"bad duration":      "source: test\nrecovery_objectives:\n  - {entity: a, rto: soon}\n",
		"negative duration": "source: test\nrecovery_objectives:\n  - {entity: a, rto: -1h}\n",
		"empty":             "",
	}
	for name, input := range cases {
		if _, err := LoadYAML(strings.NewReader(input)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	doc, err := LoadYAML(strings.NewReader(`
source: Bad Source
entities:
  - {key: svc, kind: business_service, name: Service}
  - {key: app, kind: application, name: App}
  - {key: app, kind: application, name: Duplicate}
  - {key: widget, kind: gizmo, name: Unknown kind}
  - {key: nameless, kind: application}
  - {key: existing, kind: datastore, name: Was an application}
relationships:
  - {type: depends_on, source: svc, target: ghost}
  - {type: teleports_to, source: svc, target: app}
  - {type: depends_on, source: app, target: app}
  - {type: depends_on, source: svc, target: app, failover_time: 5m}
  - {type: depends_on, source: svc, target: app, dependency_mode: squishy}
important_business_services:
  - {service: app, rationale: Not a service}
  - {service: svc, rationale: ""}
  - {service: svc, rationale: Half approved, approved_by: Board}
impact_tolerances:
  - {service: svc, metric: vibes, threshold: 1, rationale: x}
  - {service: svc, metric: max_duration, threshold: 0, rationale: x}
recovery_objectives:
  - {entity: app}
  - {entity: svc, rto: 1h, demonstrated_rto: 30m}
`))
	if err != nil {
		t.Fatal(err)
	}
	err = doc.Validate(testTaxonomy(), map[string]string{"existing": "application"})
	if err == nil {
		t.Fatal("expected validation errors")
	}
	for _, want := range []string{
		`source "Bad Source" must match`,
		"duplicate key",
		`unknown kind "gizmo"`,
		"name is required",
		`kind cannot change from "application" to "datastore"`,
		`target "ghost" is not a known entity key`,
		`unknown type "teleports_to"`,
		"source and target must differ",
		"failover_time needs a substitutability other than none",
		`unknown dependency_mode "squishy"`,
		"duplicate relationship",
		`"app" is a application, not a business_service`,
		"rationale is required",
		"duplicate designation",
		"approved_by and approved_at must be set together",
		`unknown metric "vibes"`,
		"threshold must be greater than zero",
		"rto is required",
		"demonstrated_rto and demonstrated_at must be set together",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing error %q in:\n%v", want, err)
		}
	}
}

func TestValidateAcceptsReferencesToEarlierImports(t *testing.T) {
	doc, err := LoadYAML(strings.NewReader(`
source: test
entities:
  - {key: app, kind: application, name: App}
relationships:
  - {type: depends_on, source: app, target: earlier}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(testTaxonomy(), map[string]string{"earlier": "datastore"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLoadCSV(t *testing.T) {
	entities := "\xef\xbb\xbfkey,kind,name,attr.region,attr.owner\napp,application, App ,uk-south,\ndb,datastore,DB,,data\n"
	relationships := "type,source,target,substitutability,failover_time,attr.note\ndepends_on,app,db,manual,45m,\"primary, read-write\"\n"

	doc, err := LoadCSV("csv-test", strings.NewReader(entities), strings.NewReader(relationships))
	if err != nil {
		t.Fatal(err)
	}
	if err := doc.Validate(testTaxonomy(), nil); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	app := doc.Entities[0]
	if app.Key != "app" || app.Name != "App" || app.Attributes["region"] != "uk-south" {
		t.Errorf("entity parsed wrongly: %+v", app)
	}
	if _, present := app.Attributes["owner"]; present {
		t.Error("blank attribute cell should be omitted")
	}
	r := doc.Relationships[0]
	if r.DependencyMode != "hard" || r.FailoverTime.Seconds() != 2700 || r.Attributes["note"] != "primary, read-write" {
		t.Errorf("relationship parsed wrongly: %+v", r)
	}
}

func TestLoadCSVErrors(t *testing.T) {
	cases := map[string]string{
		"missing required column": "key,name\na,A\n",
		"unknown column":          "key,kind,name,colour\na,application,A,red\n",
		"duplicate column":        "key,kind,name,name\na,application,A,A\n",
		"empty file":              "",
	}
	for name, input := range cases {
		if _, err := LoadCSV("csv-test", strings.NewReader(input), nil); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := LoadCSV("csv-test", nil, strings.NewReader("type,source,target,failover_time\ndepends_on,a,b,later\n")); err == nil {
		t.Error("bad failover_time: expected an error")
	}
}
