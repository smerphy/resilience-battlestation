// Package importer loads declarative graph documents (YAML or CSV) and
// applies them to the bitemporal store idempotently.
package importer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/smerphy/resilience-battlestation/internal/store"
)

// Duration is a time.Duration that unmarshals from strings such as "4h" or "15m".
type Duration time.Duration

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var s string
	if err := node.Decode(&s); err != nil {
		return fmt.Errorf("line %d: duration must be a string such as \"4h\"", node.Line)
	}
	parsed, err := ParseDuration(s)
	if err != nil {
		return fmt.Errorf("line %d: %w", node.Line, err)
	}
	*d = parsed
	return nil
}

// ParseDuration parses a non-negative Go duration string.
func ParseDuration(s string) (Duration, error) {
	v, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q", s)
	}
	if v < 0 {
		return 0, fmt.Errorf("duration %q must not be negative", s)
	}
	return Duration(v), nil
}

// Seconds returns the duration in seconds.
func (d Duration) Seconds() float64 { return time.Duration(d).Seconds() }

// Document is one import: a set of entities, relationships and regulatory
// facts from a named source. Keys are stable identifiers chosen by the source
// and are scoped to it.
type Document struct {
	Source                    string             `yaml:"source"`
	Entities                  []EntitySpec       `yaml:"entities"`
	Relationships             []RelationshipSpec `yaml:"relationships"`
	ImportantBusinessServices []IBSSpec          `yaml:"important_business_services"`
	ImpactTolerances          []ToleranceSpec    `yaml:"impact_tolerances"`
	RecoveryObjectives        []RecoverySpec     `yaml:"recovery_objectives"`
	Scenarios                 []ScenarioSpec     `yaml:"scenarios"`
	// Firm is how the firm identifies itself in regulatory returns.
	Firm map[string]any `yaml:"firm"`
	// Arrangements are contracts with third-party providers.
	Arrangements []ArrangementSpec `yaml:"arrangements"`
}

// ArrangementSpec declares one contract with a third-party provider. It is
// identified by its reference. The remaining fields are those of the
// arrangement in the API, by the same names.
type ArrangementSpec struct {
	Reference string         `yaml:"reference"`
	Provider  string         `yaml:"provider"`
	Detail    map[string]any `yaml:",inline"`
}

// decodeFields turns a YAML mapping into a struct by its JSON field names,
// refusing fields the struct does not have. Dates become YYYY-MM-DD.
func decodeFields(fields map[string]any, dst any) error {
	plain := make(map[string]any, len(fields))
	for k, v := range fields {
		if t, ok := v.(time.Time); ok {
			v = t.Format("2006-01-02")
		}
		plain[k] = v
	}
	raw, err := json.Marshal(plain)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

// FirmProfile returns the firm section, or nil when the document has none.
func (d *Document) FirmProfile() (*store.FirmProfile, error) {
	if len(d.Firm) == 0 {
		return nil, nil
	}
	var p store.FirmProfile
	if err := decodeFields(d.Firm, &p); err != nil {
		return nil, fmt.Errorf("firm: %w", err)
	}
	return &p, nil
}

// ArrangementDetail returns the fields of the arrangement.
func (s ArrangementSpec) ArrangementDetail() (store.ArrangementDetail, error) {
	var detail store.ArrangementDetail
	err := decodeFields(s.Detail, &detail)
	return detail, err
}

// ScenarioSpec declares a scenario: entities that fail together. Scenarios
// are identified by name.
type ScenarioSpec struct {
	Name        string `yaml:"name"`
	Category    string `yaml:"category"`
	Description string `yaml:"description"`
	// AssumedOutage is how long the entities stay down. Without it each
	// entity's own recovery time is used.
	AssumedOutage *Duration `yaml:"assumed_outage"`
	Entities      []string  `yaml:"entities"`
}

// EntitySpec declares one entity.
type EntitySpec struct {
	Key         string         `yaml:"key"`
	Kind        string         `yaml:"kind"`
	Name        string         `yaml:"name"`
	Description string         `yaml:"description"`
	Attributes  map[string]any `yaml:"attributes"`
}

// RelationshipSpec declares that Source relies on Target.
type RelationshipSpec struct {
	Type             string         `yaml:"type"`
	Source           string         `yaml:"source"`
	Target           string         `yaml:"target"`
	DependencyMode   string         `yaml:"dependency_mode"`
	Criticality      string         `yaml:"criticality"`
	Substitutability string         `yaml:"substitutability"`
	FailoverTime     *Duration      `yaml:"failover_time"`
	Attributes       map[string]any `yaml:"attributes"`
}

// IBSSpec designates a business service as an important business service.
type IBSSpec struct {
	Service              string     `yaml:"service"`
	Rationale            string     `yaml:"rationale"`
	AccountableExecutive string     `yaml:"accountable_executive"`
	ApprovedBy           string     `yaml:"approved_by"`
	ApprovedAt           *time.Time `yaml:"approved_at"`
}

// ToleranceSpec sets one impact tolerance threshold for a service.
type ToleranceSpec struct {
	Service    string     `yaml:"service"`
	Metric     string     `yaml:"metric"`
	Threshold  float64    `yaml:"threshold"`
	Rationale  string     `yaml:"rationale"`
	ApprovedBy string     `yaml:"approved_by"`
	ApprovedAt *time.Time `yaml:"approved_at"`
}

// RecoverySpec sets recovery objectives for an entity.
type RecoverySpec struct {
	Entity          string     `yaml:"entity"`
	RTO             *Duration  `yaml:"rto"`
	RPO             *Duration  `yaml:"rpo"`
	DemonstratedRTO *Duration  `yaml:"demonstrated_rto"`
	DemonstratedAt  *time.Time `yaml:"demonstrated_at"`
	EvidenceURI     string     `yaml:"evidence_uri"`
}

// Taxonomy is the reference data a document is validated against.
type Taxonomy struct {
	EntityKinds       map[string]struct{}
	RelationshipTypes map[string]struct{}
	ToleranceMetrics  map[string]struct{}
}

const businessServiceKind = "business_service"

var (
	keyPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	sourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

	dependencyModes   = map[string]struct{}{"hard": {}, "soft": {}}
	criticalities     = map[string]struct{}{"critical": {}, "high": {}, "medium": {}, "low": {}}
	substitutabilites = map[string]struct{}{"none": {}, "manual": {}, "automatic": {}}
)

// Normalize trims text and fills defaults. Call it before Validate.
func (d *Document) Normalize() {
	d.Source = strings.TrimSpace(d.Source)
	for i := range d.Entities {
		e := &d.Entities[i]
		e.Key, e.Kind = strings.TrimSpace(e.Key), strings.TrimSpace(e.Kind)
		e.Name, e.Description = strings.TrimSpace(e.Name), strings.TrimSpace(e.Description)
		if e.Attributes == nil {
			e.Attributes = map[string]any{}
		}
	}
	for i := range d.Relationships {
		r := &d.Relationships[i]
		r.Type, r.Source, r.Target = strings.TrimSpace(r.Type), strings.TrimSpace(r.Source), strings.TrimSpace(r.Target)
		r.DependencyMode = defaultString(r.DependencyMode, "hard")
		r.Criticality = defaultString(r.Criticality, "medium")
		r.Substitutability = defaultString(r.Substitutability, "none")
		if r.Attributes == nil {
			r.Attributes = map[string]any{}
		}
	}
	for i := range d.ImportantBusinessServices {
		s := &d.ImportantBusinessServices[i]
		s.Service, s.Rationale = strings.TrimSpace(s.Service), strings.TrimSpace(s.Rationale)
		s.AccountableExecutive, s.ApprovedBy = strings.TrimSpace(s.AccountableExecutive), strings.TrimSpace(s.ApprovedBy)
	}
	for i := range d.ImpactTolerances {
		t := &d.ImpactTolerances[i]
		t.Service, t.Metric = strings.TrimSpace(t.Service), strings.TrimSpace(t.Metric)
		t.Rationale, t.ApprovedBy = strings.TrimSpace(t.Rationale), strings.TrimSpace(t.ApprovedBy)
	}
	for i := range d.RecoveryObjectives {
		r := &d.RecoveryObjectives[i]
		r.Entity, r.EvidenceURI = strings.TrimSpace(r.Entity), strings.TrimSpace(r.EvidenceURI)
	}
}

func defaultString(v, fallback string) string {
	if v = strings.TrimSpace(v); v == "" {
		return fallback
	}
	return v
}

// Validate checks the document against the taxonomy. existingKinds maps keys
// already imported from this source to their entity kind, so a document may
// reference entities loaded by an earlier import. All problems are reported.
func (d *Document) Validate(tax Taxonomy, existingKinds map[string]string) error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if !sourcePattern.MatchString(d.Source) {
		fail("source %q must match %s", d.Source, sourcePattern)
	}

	kinds := make(map[string]string, len(existingKinds)+len(d.Entities))
	for k, v := range existingKinds {
		kinds[k] = v
	}
	declared := make(map[string]struct{}, len(d.Entities))
	for i, e := range d.Entities {
		where := fmt.Sprintf("entities[%d] (%s)", i, e.Key)
		if !keyPattern.MatchString(e.Key) {
			fail("%s: key must match %s", where, keyPattern)
			continue
		}
		if _, dup := declared[e.Key]; dup {
			fail("%s: duplicate key", where)
			continue
		}
		declared[e.Key] = struct{}{}
		if _, ok := tax.EntityKinds[e.Kind]; !ok {
			fail("%s: unknown kind %q", where, e.Kind)
		}
		if prior, ok := existingKinds[e.Key]; ok && prior != e.Kind {
			fail("%s: kind cannot change from %q to %q", where, prior, e.Kind)
		}
		if e.Name == "" {
			fail("%s: name is required", where)
		}
		kinds[e.Key] = e.Kind
	}

	knownKey := func(where, field, key string) bool {
		if _, ok := kinds[key]; !ok {
			fail("%s: %s %q is not a known entity key", where, field, key)
			return false
		}
		return true
	}
	checkApproval := func(where, by string, at *time.Time) {
		if (by == "") != (at == nil) {
			fail("%s: approved_by and approved_at must be set together", where)
		}
	}

	type edge struct{ typ, source, target string }
	edges := make(map[edge]struct{}, len(d.Relationships))
	for i, r := range d.Relationships {
		where := fmt.Sprintf("relationships[%d] (%s %s -> %s)", i, r.Type, r.Source, r.Target)
		if _, ok := tax.RelationshipTypes[r.Type]; !ok {
			fail("%s: unknown type %q", where, r.Type)
		}
		knownKey(where, "source", r.Source)
		knownKey(where, "target", r.Target)
		if r.Source == r.Target {
			fail("%s: source and target must differ", where)
		}
		if _, ok := dependencyModes[r.DependencyMode]; !ok {
			fail("%s: unknown dependency_mode %q", where, r.DependencyMode)
		}
		if _, ok := criticalities[r.Criticality]; !ok {
			fail("%s: unknown criticality %q", where, r.Criticality)
		}
		if _, ok := substitutabilites[r.Substitutability]; !ok {
			fail("%s: unknown substitutability %q", where, r.Substitutability)
		}
		if r.FailoverTime != nil && r.Substitutability == "none" {
			fail("%s: failover_time needs a substitutability other than none", where)
		}
		key := edge{r.Type, r.Source, r.Target}
		if _, dup := edges[key]; dup {
			fail("%s: duplicate relationship", where)
		}
		edges[key] = struct{}{}
	}

	isService := func(where, key string) {
		if knownKey(where, "service", key) && kinds[key] != businessServiceKind {
			fail("%s: %q is a %s, not a %s", where, key, kinds[key], businessServiceKind)
		}
	}

	designated := make(map[string]struct{}, len(d.ImportantBusinessServices))
	for i, s := range d.ImportantBusinessServices {
		where := fmt.Sprintf("important_business_services[%d] (%s)", i, s.Service)
		isService(where, s.Service)
		if _, dup := designated[s.Service]; dup {
			fail("%s: duplicate designation", where)
		}
		designated[s.Service] = struct{}{}
		if s.Rationale == "" {
			fail("%s: rationale is required", where)
		}
		if s.AccountableExecutive != "" {
			knownKey(where, "accountable_executive", s.AccountableExecutive)
		}
		checkApproval(where, s.ApprovedBy, s.ApprovedAt)
	}

	type tolKey struct{ service, metric string }
	tolerances := make(map[tolKey]struct{}, len(d.ImpactTolerances))
	for i, t := range d.ImpactTolerances {
		where := fmt.Sprintf("impact_tolerances[%d] (%s %s)", i, t.Service, t.Metric)
		isService(where, t.Service)
		if _, ok := tax.ToleranceMetrics[t.Metric]; !ok {
			fail("%s: unknown metric %q", where, t.Metric)
		}
		if t.Threshold <= 0 {
			fail("%s: threshold must be greater than zero", where)
		}
		if t.Rationale == "" {
			fail("%s: rationale is required", where)
		}
		key := tolKey{t.Service, t.Metric}
		if _, dup := tolerances[key]; dup {
			fail("%s: duplicate tolerance", where)
		}
		tolerances[key] = struct{}{}
		checkApproval(where, t.ApprovedBy, t.ApprovedAt)
	}

	objectives := make(map[string]struct{}, len(d.RecoveryObjectives))
	for i, r := range d.RecoveryObjectives {
		where := fmt.Sprintf("recovery_objectives[%d] (%s)", i, r.Entity)
		knownKey(where, "entity", r.Entity)
		if _, dup := objectives[r.Entity]; dup {
			fail("%s: duplicate recovery objective", where)
		}
		objectives[r.Entity] = struct{}{}
		if r.RTO == nil {
			fail("%s: rto is required", where)
		}
		if (r.DemonstratedRTO == nil) != (r.DemonstratedAt == nil) {
			fail("%s: demonstrated_rto and demonstrated_at must be set together", where)
		}
	}

	scenarios := make(map[string]struct{}, len(d.Scenarios))
	for i, sc := range d.Scenarios {
		where := fmt.Sprintf("scenarios[%d] (%s)", i, sc.Name)
		if strings.TrimSpace(sc.Name) == "" {
			fail("%s: name is required", where)
		}
		if _, dup := scenarios[sc.Name]; dup {
			fail("%s: duplicate scenario name", where)
		}
		scenarios[sc.Name] = struct{}{}
		if !slices.Contains(store.ScenarioCategories, sc.Category) {
			fail("%s: unknown category %q", where, sc.Category)
		}
		if len(sc.Entities) == 0 {
			fail("%s: entities must list at least one key", where)
		}
		for _, key := range sc.Entities {
			knownKey(where, "entities", key)
		}
		if sc.AssumedOutage != nil && sc.AssumedOutage.Seconds() <= 0 {
			fail("%s: assumed_outage must be longer than zero", where)
		}
	}

	if _, err := d.FirmProfile(); err != nil {
		fail("%v", err)
	}
	references := make(map[string]struct{}, len(d.Arrangements))
	for i, a := range d.Arrangements {
		where := fmt.Sprintf("arrangements[%d] (%s)", i, a.Reference)
		if _, dup := references[a.Reference]; dup {
			fail("%s: duplicate reference", where)
		}
		references[a.Reference] = struct{}{}
		if knownKey(where, "provider", a.Provider) && kinds[a.Provider] != "third_party" {
			fail("%s: provider %q is a %s, not a third_party", where, a.Provider, kinds[a.Provider])
		}
		if _, err := a.ArrangementDetail(); err != nil {
			fail("%s: %v", where, err)
		}
	}

	return errors.Join(errs...)
}
