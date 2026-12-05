package discovery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/configservice"
)

func relationshipKeys(snap Snapshot) []string {
	keys := make([]string, len(snap.Relationships))
	for i, r := range snap.Relationships {
		keys[i] = r.Key()
	}
	return keys
}

func entityByID(t *testing.T, snap Snapshot, id string) ObservedEntity {
	t.Helper()
	for _, e := range snap.Entities {
		if e.ExternalID == id {
			return e
		}
	}
	t.Fatalf("no entity %s in %v", id, snap.Entities)
	return ObservedEntity{}
}

func TestBackstageReadsTheSyntheticCatalog(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "data", "synthetic-bank", "discovery", "backstage-catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatal(err)
	}

	// Serve the catalog three items at a time to exercise paging.
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RawQuery)
		if r.URL.Path != "/api/catalog/entities/by-query" || r.Header.Get("Authorization") != "Bearer s3cret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		start := 0
		if cursor := r.URL.Query().Get("cursor"); cursor != "" {
			if r.URL.Query().Has("filter") {
				http.Error(w, "filter with cursor", http.StatusBadRequest)
				return
			}
			start = int(cursor[0] - 'a')
		}
		end := min(start+3, len(catalog.Items))
		page := map[string]any{"items": catalog.Items[start:end], "pageInfo": map[string]any{}}
		if end < len(catalog.Items) {
			page["pageInfo"] = map[string]any{"nextCursor": string(rune('a' + end))}
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	defer server.Close()

	connector, err := Build(KindBackstage, json.RawMessage(`{"base_url":"`+server.URL+`/"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	connector.(*backstage).token = "s3cret"
	snap, err := connector.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.normalise(); err != nil {
		t.Fatal(err)
	}

	if len(requests) != 3 || !strings.Contains(requests[0], "filter=kind%3Dcomponent") {
		t.Errorf("requests = %v", requests)
	}
	// The library is skipped; the API is not an entity.
	if len(snap.Entities) != 6 {
		t.Fatalf("entities = %d, want 6: %+v", len(snap.Entities), snap.Entities)
	}
	gateway := entityByID(t, snap, "component:default/payments-gateway")
	if gateway.Kind != "application" || gateway.Name != "Payments gateway" || gateway.Attributes["lifecycle"] != "production" {
		t.Errorf("gateway = %+v", gateway)
	}
	if queue := entityByID(t, snap, "resource:default/notifications-queue"); queue.Kind != "datastore" {
		t.Errorf("queue kind = %s", queue.Kind)
	}
	if group := entityByID(t, snap, "group:default/payments-operations"); group.Kind != "team" {
		t.Errorf("group kind = %s", group.Kind)
	}
	want := []string{
		"depends_on component:default/mobile-banking-api component:default/payments-gateway", // through the API
		"depends_on component:default/payment-notifications resource:default/notifications-queue",
		"depends_on component:default/payments-gateway component:default/payment-notifications",
		"owned_by component:default/payment-notifications group:default/payments-operations",
		"owned_by component:default/payments-gateway group:default/payments-operations",
	}
	if got := relationshipKeys(snap); !reflect.DeepEqual(got, want) {
		t.Errorf("relationships:\n got %q\nwant %q", got, want)
	}
}

func TestBackstageRejectsBadConfigAndFailures(t *testing.T) {
	for _, config := range []string{`{}`, `{"base_url":"ftp://x"}`, `{"base_url":"https://x","surprise":1}`} {
		if _, err := Build(KindBackstage, json.RawMessage(config), ""); err == nil {
			t.Errorf("config %s was accepted", config)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
	}))
	defer server.Close()
	connector, _ := Build(KindBackstage, json.RawMessage(`{"base_url":"`+server.URL+`"}`), "")
	if _, err := connector.Discover(context.Background()); err == nil || !strings.Contains(err.Error(), "status 302") {
		t.Errorf("a redirect was followed or not reported: %v", err)
	}
}

type fakeConfig struct {
	pages      [][]string
	aggregator string
	expression string
	calls      int
}

func (f *fakeConfig) next(token *string) ([]string, *string) {
	page := 0
	if token != nil {
		page = int((*token)[0] - '0')
	}
	f.calls++
	if page+1 < len(f.pages) {
		return f.pages[page], aws.String(string(rune('0' + page + 1)))
	}
	return f.pages[page], nil
}

func (f *fakeConfig) SelectResourceConfig(_ context.Context, in *configservice.SelectResourceConfigInput, _ ...func(*configservice.Options)) (*configservice.SelectResourceConfigOutput, error) {
	f.expression = *in.Expression
	results, token := f.next(in.NextToken)
	return &configservice.SelectResourceConfigOutput{Results: results, NextToken: token}, nil
}

func (f *fakeConfig) SelectAggregateResourceConfig(_ context.Context, in *configservice.SelectAggregateResourceConfigInput, _ ...func(*configservice.Options)) (*configservice.SelectAggregateResourceConfigOutput, error) {
	f.aggregator, f.expression = *in.ConfigurationAggregatorName, *in.Expression
	results, token := f.next(in.NextToken)
	return &configservice.SelectAggregateResourceConfigOutput{Results: results, NextToken: token}, nil
}

func TestAWSConfigMapsTheInventory(t *testing.T) {
	fake := &fakeConfig{pages: [][]string{
		{
			`{"resourceId":"vpc-1","resourceType":"AWS::EC2::VPC","accountId":"111","awsRegion":"eu-west-2","tags":[{"key":"Name","value":"prod-vpc"}]}`,
			`{"resourceId":"i-1","resourceType":"AWS::EC2::Instance","accountId":"111","awsRegion":"eu-west-2","availabilityZone":"eu-west-2a",
			  "arn":"arn:aws:ec2:eu-west-2:111:instance/i-1",
			  "tags":[{"key":"Name","value":"ledger-proxy"},{"key":"service","value":"payments"},{"key":"build","value":"8841"}],
			  "relationships":[{"relationshipName":"Is contained in Vpc","resourceId":"vpc-1","resourceType":"AWS::EC2::VPC"},
			                   {"relationshipName":"Is associated with SecurityGroup","resourceId":"sg-1","resourceType":"AWS::EC2::SecurityGroup"}]}`,
		},
		{
			`{"resourceId":"db-ABC","resourceType":"AWS::RDS::DBInstance","resourceName":"payments-db","accountId":"222","awsRegion":"eu-west-1","availabilityZone":"Not Applicable"}`,
			`{"resourceId":"assets","resourceType":"AWS::S3::Bucket","resourceName":"assets","accountId":"111","awsRegion":"eu-west-2","availabilityZone":"Regional"}`,
			`{"resourceId":"x","resourceType":"AWS::IAM::Role","accountId":"111","awsRegion":"global"}`,
		},
	}}
	connector, err := Build(KindAWSConfig, json.RawMessage(`{"region":"eu-west-2","aggregator":"org","tag_attributes":["service"]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	connector.(*awsConfig).client = fake
	snap, err := connector.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := snap.normalise(); err != nil {
		t.Fatal(err)
	}

	if fake.aggregator != "org" || fake.calls != 2 || !strings.Contains(fake.expression, "'AWS::RDS::DBInstance'") {
		t.Errorf("aggregator %q, calls %d, expression %q", fake.aggregator, fake.calls, fake.expression)
	}
	// Four resources, two regions and the provider. The IAM role is not read.
	if len(snap.Entities) != 7 {
		t.Fatalf("entities = %d, want 7: %+v", len(snap.Entities), snap.Entities)
	}
	instance := entityByID(t, snap, "111/eu-west-2/AWS::EC2::Instance/i-1")
	wantAttrs := map[string]any{
		"resource_type": "AWS::EC2::Instance", "account_id": "111", "region": "eu-west-2",
		"availability_zone": "eu-west-2a", "arn": "arn:aws:ec2:eu-west-2:111:instance/i-1", "tag:service": "payments",
	}
	if instance.Kind != "compute" || instance.Name != "ledger-proxy" || !reflect.DeepEqual(instance.Attributes, wantAttrs) {
		t.Errorf("instance = %+v", instance)
	}
	if db := entityByID(t, snap, "222/eu-west-1/AWS::RDS::DBInstance/db-ABC"); db.Kind != "datastore" || db.Name != "payments-db" || db.Attributes["availability_zone"] != nil {
		t.Errorf("database = %+v", db)
	}
	if provider := entityByID(t, snap, "aws"); provider.Kind != "third_party" {
		t.Errorf("provider = %+v", provider)
	}
	want := []string{
		"runs_on 111/eu-west-2/AWS::EC2::Instance/i-1 111/eu-west-2/AWS::EC2::VPC/vpc-1",
		"runs_on 111/eu-west-2/AWS::EC2::Instance/i-1 region/eu-west-2",
		"runs_on 111/eu-west-2/AWS::EC2::VPC/vpc-1 region/eu-west-2",
		"runs_on 111/eu-west-2/AWS::S3::Bucket/assets region/eu-west-2",
		"runs_on 222/eu-west-1/AWS::RDS::DBInstance/db-ABC region/eu-west-1",
		"supplied_by region/eu-west-1 aws",
		"supplied_by region/eu-west-2 aws",
	}
	if got := relationshipKeys(snap); !reflect.DeepEqual(got, want) {
		t.Errorf("relationships:\n got %q\nwant %q", got, want)
	}

	if _, err := Build(KindAWSConfig, json.RawMessage(`{}`), ""); err == nil {
		t.Error("aws_config without a region was accepted")
	}
	if _, err := Build(KindAWSConfig, json.RawMessage(`{"region":"eu-west-2"}`), "env:X"); err == nil {
		t.Error("aws_config with a secret_ref was accepted")
	}
}

func TestSnapshotNormalise(t *testing.T) {
	snap := Snapshot{
		Entities: []ObservedEntity{
			{ExternalID: "b", Kind: "application", Name: " B "},
			{ExternalID: "a", Kind: "application", Name: "A"},
			{ExternalID: "a", Kind: "application", Name: "A again"},
		},
		Relationships: []ObservedRelationship{
			{Type: "depends_on", Source: "b", Target: "a"},
			{Type: "depends_on", Source: "b", Target: "a"},
			{Type: "depends_on", Source: "b", Target: "gone"},
			{Type: "depends_on", Source: "a", Target: "a"},
		},
	}
	if err := snap.normalise(); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entities) != 2 || snap.Entities[0].ExternalID != "a" || snap.Entities[1].Name != "B" || snap.Entities[0].Attributes == nil {
		t.Errorf("entities = %+v", snap.Entities)
	}
	if len(snap.Relationships) != 1 {
		t.Errorf("relationships = %+v", snap.Relationships)
	}
	bad := Snapshot{Entities: []ObservedEntity{{ExternalID: "x", Kind: "application"}}}
	if err := bad.normalise(); err == nil {
		t.Error("an entity without a name was accepted")
	}
}

func TestResolveSecret(t *testing.T) {
	t.Setenv("DISCOVERY_TEST_TOKEN", "from-env")
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]string{"": "", "env:DISCOVERY_TEST_TOKEN": "from-env", "file:" + file: "from-file"} {
		if got, err := resolveSecret(ref); err != nil || got != want {
			t.Errorf("resolveSecret(%q) = %q, %v", ref, got, err)
		}
	}
	for _, ref := range []string{"env:DISCOVERY_TEST_UNSET", "file:/does/not/exist", "vault:x", "plain-token"} {
		if _, err := resolveSecret(ref); err == nil {
			t.Errorf("resolveSecret(%q) succeeded", ref)
		}
	}
}

func TestLoadDefinitions(t *testing.T) {
	defs, err := LoadDefinitions(filepath.Join("..", "..", "data", "synthetic-bank", "discovery", "connectors.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 2 || defs[0].Name != "backstage" || !defs[0].Enabled || *defs[0].IntervalSeconds != 6*3600 ||
		defs[1].Kind != KindAWSConfig || defs[1].SecretRef != "" {
		t.Errorf("definitions = %+v", defs)
	}
	for _, d := range defs {
		if _, err := Build(d.Kind, d.Config, ""); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
}
