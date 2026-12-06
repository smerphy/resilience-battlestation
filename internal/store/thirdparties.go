package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/smerphy/resilience-battlestation/internal/regdata"
)

// Arrangement statuses.
const (
	ArrangementActive     = "active"
	ArrangementTerminated = "terminated"
)

// NotAssessed is the value of an assessment nobody has made yet.
const NotAssessed = "not_assessed"

// OutcomeNotDone is the outcome of a check that has not been carried out.
const OutcomeNotDone = "not_done"

var outcomes = []string{OutcomeNotDone, "satisfactory", "non_satisfactory", "ongoing"}

// listed checks an optional value against a regulator's list.
func listed(field, value string, list []string) error {
	if value != "" && !slices.Contains(list, value) {
		return fmt.Errorf("%w: %q is not on the register's list for %s", ErrInvalid, value, field)
	}
	return nil
}

const thirdPartyKind = "third_party"

// FirmProfile is how the firm identifies itself in regulatory returns.
type FirmProfile struct {
	LegalName          string     `json:"legal_name"`
	LEI                string     `json:"lei"`
	Country            string     `json:"country"`
	EntityType         string     `json:"entity_type"`
	CompetentAuthority string     `json:"competent_authority"`
	ReportingCurrency  string     `json:"reporting_currency"`
	TotalAssets        *float64   `json:"total_assets"`
	FRN                string     `json:"frn"`
	GroupFRN           string     `json:"group_frn"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
	UpdatedBy          string     `json:"updated_by,omitempty"`
}

// ArrangementDetail is everything about an arrangement a person can change.
// Dates are calendar dates, YYYY-MM-DD, and empty when not set.
type ArrangementDetail struct {
	Title       string `json:"title"`
	Description string `json:"description"`

	ArrangementType      string `json:"arrangement_type"`
	OverarchingReference string `json:"overarching_reference"`
	Outsourcing          bool   `json:"outsourcing"`
	Intragroup           bool   `json:"intragroup"`
	ICTService           bool   `json:"ict_service"`
	ICTServiceType       string `json:"ict_service_type"`

	Material             bool   `json:"material"`
	MaterialityRationale string `json:"materiality_rationale"`
	LastAssessed         string `json:"last_assessed"`

	StartDate          string `json:"start_date"`
	EndDate            string `json:"end_date"`
	NextReview         string `json:"next_review"`
	NoticeDaysFirm     *int   `json:"notice_days_firm"`
	NoticeDaysProvider *int   `json:"notice_days_provider"`

	GoverningLawCountry string   `json:"governing_law_country"`
	ServiceCountries    []string `json:"service_countries"`
	StoresData          bool     `json:"stores_data"`
	DataCountries       []string `json:"data_countries"`
	DataSensitivity     string   `json:"data_sensitivity"`

	Reliance                 string `json:"reliance"`
	Substitutability         string `json:"substitutability"`
	SubstitutabilityNote     string `json:"substitutability_note"`
	AlternativeProviders     string `json:"alternative_providers"`
	AlternativeProviderNames string `json:"alternative_provider_names"`
	Reintegration            string `json:"reintegration"`
	DiscontinuationImpact    string `json:"discontinuation_impact"`
	ExitPlan                 string `json:"exit_plan"`
	ExitPlanTestedOn         string `json:"exit_plan_tested_on"`
	LastAudit                string `json:"last_audit"`

	AnnualCost *float64 `json:"annual_cost"`
	Currency   string   `json:"currency"`
	Owner      string   `json:"owner"`

	Status            string `json:"status"`
	TerminationReason string `json:"termination_reason"`

	// The fields below follow the UK register of material third-party
	// arrangements.
	ServiceType           string   `json:"service_type"`
	CloudDeployment       string   `json:"cloud_deployment"`
	ServiceStartDate      string   `json:"service_start_date"`
	MaterialityReasons    []string `json:"materiality_reasons"`
	FunctionCategory      string   `json:"function_category"`
	CoreToService         bool     `json:"core_to_service"`
	RiskAssessmentDate    string   `json:"risk_assessment_date"`
	RiskAssessmentOutcome string   `json:"risk_assessment_outcome"`
	RiskAssessmentNote    string   `json:"risk_assessment_note"`
	AuditOutcome          string   `json:"audit_outcome"`
	FinancialDDDate       string   `json:"financial_dd_date"`
	FinancialDDOutcome    string   `json:"financial_dd_outcome"`
	CyberDDDate           string   `json:"cyber_dd_date"`
	CyberDDOutcome        string   `json:"cyber_dd_outcome"`
	Compliant             bool     `json:"compliant"`
	ComplianceNote        string   `json:"compliance_note"`
	SMFSignedOff          bool     `json:"smf_signed_off"`
	GovernanceCommittee   string   `json:"governance_committee"`
	GovernanceApproved    string   `json:"governance_approved"`
}

// Arrangement is one contract with a third-party provider.
type Arrangement struct {
	ID               string `json:"id"`
	Reference        string `json:"reference"`
	ProviderEntityID string `json:"provider_entity_id"`
	ArrangementDetail
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

var (
	referencePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)
	leiPattern       = regexp.MustCompile(`^[A-Z0-9]{18}[0-9]{2}$`)
	countryPattern   = regexp.MustCompile(`^[A-Z]{2}$`)
	currencyPattern  = regexp.MustCompile(`^[A-Z]{3}$`)
	frnPattern       = regexp.MustCompile(`^[0-9]{6,7}$`)
	ictTypePattern   = regexp.MustCompile(`^S(0[1-9]|1[0-9])$`)
)

// ValidLEI reports whether s has the form of a Legal Entity Identifier.
func ValidLEI(s string) bool { return leiPattern.MatchString(s) }

func optionalDate(field, raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	d, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %s must be a date, YYYY-MM-DD", ErrInvalid, field)
	}
	return &d, nil
}

func normaliseCountries(field string, in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, c := range in {
		c = strings.ToUpper(strings.TrimSpace(c))
		if c == "" {
			continue
		}
		if !countryPattern.MatchString(c) {
			return nil, fmt.Errorf("%w: %s must be two-letter country codes, such as GB", ErrInvalid, field)
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) > 60 {
		return nil, fmt.Errorf("%w: too many countries in %s", ErrInvalid, field)
	}
	slices.Sort(out)
	return out, nil
}

func oneOf(field, value string, allowed ...string) error {
	if !slices.Contains(allowed, value) {
		return fmt.Errorf("%w: %s must be one of: %s", ErrInvalid, field, strings.Join(allowed, ", "))
	}
	return nil
}

// arrangementDates are the parsed dates of an arrangement.
type arrangementDates struct {
	lastAssessed, start, end, nextReview, exitTested, lastAudit *time.Time
	serviceStart, riskAssessed, financialDD, cyberDD, approved  *time.Time
}

// normalise trims, applies defaults and checks the detail. It returns the
// parsed dates.
func (d *ArrangementDetail) normalise() (arrangementDates, error) {
	var dates arrangementDates
	for _, s := range []*string{
		&d.Title, &d.Description, &d.OverarchingReference, &d.MaterialityRationale, &d.SubstitutabilityNote,
		&d.AlternativeProviderNames, &d.Owner, &d.TerminationReason,
		&d.ServiceType, &d.FunctionCategory, &d.RiskAssessmentNote, &d.ComplianceNote, &d.GovernanceCommittee,
	} {
		*s = strings.TrimSpace(*s)
	}
	d.GoverningLawCountry = strings.ToUpper(strings.TrimSpace(d.GoverningLawCountry))
	d.Currency = strings.ToUpper(strings.TrimSpace(d.Currency))
	d.ICTServiceType = strings.ToUpper(strings.TrimSpace(d.ICTServiceType))
	for dst, fallback := range map[*string]string{
		&d.ArrangementType: "standalone", &d.DataSensitivity: NotAssessed, &d.Reliance: NotAssessed,
		&d.Substitutability: NotAssessed, &d.AlternativeProviders: NotAssessed, &d.Reintegration: NotAssessed,
		&d.DiscontinuationImpact: NotAssessed, &d.ExitPlan: "none", &d.Currency: "GBP", &d.Status: ArrangementActive,
		&d.CloudDeployment: "non_cloud", &d.RiskAssessmentOutcome: OutcomeNotDone, &d.AuditOutcome: OutcomeNotDone,
		&d.FinancialDDOutcome: OutcomeNotDone, &d.CyberDDOutcome: OutcomeNotDone,
	} {
		if *dst == "" {
			*dst = fallback
		}
	}
	if !d.ICTService {
		d.ICTServiceType = ""
	}

	switch {
	case d.Title == "" || len(d.Title) > 300:
		return dates, fmt.Errorf("%w: an arrangement needs a short title", ErrInvalid)
	case d.Owner == "" || len(d.Owner) > 200:
		return dates, fmt.Errorf("%w: an arrangement needs an owner", ErrInvalid)
	case len(d.Description) > 10000 || len(d.MaterialityRationale) > 5000 || len(d.SubstitutabilityNote) > 5000 ||
		len(d.AlternativeProviderNames) > 2000 || len(d.TerminationReason) > 2000 || len(d.RiskAssessmentNote) > 5000 ||
		len(d.ComplianceNote) > 5000 || len(d.GovernanceCommittee) > 300:
		return dates, fmt.Errorf("%w: a text field is too long", ErrInvalid)
	case (d.ArrangementType == "subsequent") != (d.OverarchingReference != ""):
		return dates, fmt.Errorf("%w: a subsequent arrangement names its overarching arrangement, and only a subsequent one does", ErrInvalid)
	case d.OverarchingReference != "" && !referencePattern.MatchString(d.OverarchingReference):
		return dates, fmt.Errorf("%w: the overarching reference is not a valid reference", ErrInvalid)
	case d.ICTService && !ictTypePattern.MatchString(d.ICTServiceType):
		return dates, fmt.Errorf("%w: an ICT service needs its type, S01 to S19", ErrInvalid)
	case d.Material && d.MaterialityRationale == "":
		return dates, fmt.Errorf("%w: say why the arrangement is material", ErrInvalid)
	case d.GoverningLawCountry != "" && !countryPattern.MatchString(d.GoverningLawCountry):
		return dates, fmt.Errorf("%w: governing law must be a two-letter country code, such as GB", ErrInvalid)
	case !currencyPattern.MatchString(d.Currency):
		return dates, fmt.Errorf("%w: currency must be a three-letter code, such as GBP", ErrInvalid)
	case d.AnnualCost != nil && *d.AnnualCost < 0:
		return dates, fmt.Errorf("%w: the annual cost cannot be negative", ErrInvalid)
	case (d.NoticeDaysFirm != nil && (*d.NoticeDaysFirm < 0 || *d.NoticeDaysFirm > 3650)) ||
		(d.NoticeDaysProvider != nil && (*d.NoticeDaysProvider < 0 || *d.NoticeDaysProvider > 3650)):
		return dates, fmt.Errorf("%w: a notice period is a number of days", ErrInvalid)
	case d.Status == ArrangementTerminated && d.TerminationReason == "":
		return dates, fmt.Errorf("%w: say why the arrangement was terminated", ErrInvalid)
	}
	for _, check := range []error{
		oneOf("arrangement_type", d.ArrangementType, "standalone", "overarching", "subsequent"),
		oneOf("data_sensitivity", d.DataSensitivity, NotAssessed, "low", "medium", "high"),
		oneOf("reliance", d.Reliance, NotAssessed, "not_significant", "low", "material", "full"),
		oneOf("substitutability", d.Substitutability, NotAssessed, "easy", "medium", "highly_complex", "not_substitutable"),
		oneOf("alternative_providers", d.AlternativeProviders, NotAssessed, "yes", "no"),
		oneOf("reintegration", d.Reintegration, NotAssessed, "easy", "difficult", "highly_complex", "impossible"),
		oneOf("cloud_deployment", d.CloudDeployment, "non_cloud", "public", "private", "hybrid"),
		oneOf("risk_assessment_outcome", d.RiskAssessmentOutcome, outcomes...),
		oneOf("audit_outcome", d.AuditOutcome, outcomes...),
		oneOf("financial_dd_outcome", d.FinancialDDOutcome, outcomes...),
		oneOf("cyber_dd_outcome", d.CyberDDOutcome, outcomes...),
		listed("service_type", d.ServiceType, regdata.ServiceTypes),
		listed("function_category", d.FunctionCategory, regdata.FunctionCategories),
		oneOf("discontinuation_impact", d.DiscontinuationImpact, NotAssessed, "low", "medium", "high"),
		oneOf("exit_plan", d.ExitPlan, "none", "documented", "tested"),
		oneOf("status", d.Status, ArrangementActive, ArrangementTerminated),
	} {
		if check != nil {
			return dates, check
		}
	}

	var err error
	if d.ServiceCountries, err = normaliseCountries("service_countries", d.ServiceCountries); err != nil {
		return dates, err
	}
	if d.DataCountries, err = normaliseCountries("data_countries", d.DataCountries); err != nil {
		return dates, err
	}
	if !d.StoresData {
		d.DataCountries = []string{}
	}
	if d.ExitPlan != "tested" {
		d.ExitPlanTestedOn = ""
	}
	for _, f := range []struct {
		name string
		raw  string
		dst  **time.Time
	}{
		{"last_assessed", d.LastAssessed, &dates.lastAssessed}, {"start_date", d.StartDate, &dates.start},
		{"end_date", d.EndDate, &dates.end}, {"next_review", d.NextReview, &dates.nextReview},
		{"exit_plan_tested_on", d.ExitPlanTestedOn, &dates.exitTested}, {"last_audit", d.LastAudit, &dates.lastAudit},
		{"service_start_date", d.ServiceStartDate, &dates.serviceStart}, {"risk_assessment_date", d.RiskAssessmentDate, &dates.riskAssessed},
		{"financial_dd_date", d.FinancialDDDate, &dates.financialDD}, {"cyber_dd_date", d.CyberDDDate, &dates.cyberDD},
		{"governance_approved", d.GovernanceApproved, &dates.approved},
	} {
		if *f.dst, err = optionalDate(f.name, f.raw); err != nil {
			return dates, err
		}
	}
	switch {
	case dates.start == nil:
		return dates, fmt.Errorf("%w: an arrangement needs a start date", ErrInvalid)
	case dates.end != nil && dates.end.Before(*dates.start):
		return dates, fmt.Errorf("%w: the end date is before the start date", ErrInvalid)
	}
	for _, pair := range []struct {
		name    string
		outcome string
		date    *time.Time
	}{
		{"risk assessment", d.RiskAssessmentOutcome, dates.riskAssessed}, {"audit", d.AuditOutcome, dates.lastAudit},
		{"financial due diligence", d.FinancialDDOutcome, dates.financialDD}, {"cyber due diligence", d.CyberDDOutcome, dates.cyberDD},
	} {
		if (pair.outcome == OutcomeNotDone) != (pair.date == nil) {
			return dates, fmt.Errorf("%w: the %s needs both a date and an outcome, or neither", ErrInvalid, pair.name)
		}
	}
	reasons := make([]string, 0, len(d.MaterialityReasons))
	for _, r := range d.MaterialityReasons {
		r = strings.TrimSpace(r)
		if r == "" || slices.Contains(reasons, r) {
			continue
		}
		if !slices.Contains(regdata.MaterialityReasons, r) {
			return dates, fmt.Errorf("%w: %q is not a reason for materiality on the register's list", ErrInvalid, r)
		}
		reasons = append(reasons, r)
	}
	d.MaterialityReasons = reasons
	return dates, nil
}

func (d *ArrangementDetail) args(dates arrangementDates) []any {
	return []any{
		d.Title, d.Description, d.ArrangementType, d.OverarchingReference, d.Outsourcing, d.Intragroup,
		d.ICTService, d.ICTServiceType, d.Material, d.MaterialityRationale, dates.lastAssessed,
		dates.start, dates.end, dates.nextReview, d.NoticeDaysFirm, d.NoticeDaysProvider,
		d.GoverningLawCountry, d.ServiceCountries, d.StoresData, d.DataCountries, d.DataSensitivity,
		d.Reliance, d.Substitutability, d.SubstitutabilityNote, d.AlternativeProviders,
		d.AlternativeProviderNames, d.Reintegration, d.DiscontinuationImpact, d.ExitPlan,
		dates.exitTested, dates.lastAudit, d.AnnualCost, d.Currency, d.Owner, d.Status, d.TerminationReason,
		d.ServiceType, d.CloudDeployment, dates.serviceStart, d.MaterialityReasons, d.FunctionCategory,
		d.CoreToService, dates.riskAssessed, d.RiskAssessmentOutcome, d.RiskAssessmentNote,
		d.AuditOutcome, dates.financialDD, d.FinancialDDOutcome, dates.cyberDD, d.CyberDDOutcome,
		d.Compliant, d.ComplianceNote, d.SMFSignedOff, d.GovernanceCommittee, dates.approved,
	}
}

// detailColumns lists the columns args fills, in order.
const detailColumns = `title, description, arrangement_type, overarching_reference, outsourcing, intragroup,
	ict_service, ict_service_type, material, materiality_rationale, last_assessed,
	start_date, end_date, next_review, notice_days_firm, notice_days_provider,
	governing_law_country, service_countries, stores_data, data_countries, data_sensitivity,
	reliance, substitutability, substitutability_note, alternative_providers,
	alternative_provider_names, reintegration, discontinuation_impact, exit_plan,
	exit_plan_tested_on, last_audit, annual_cost, currency, owner, status, termination_reason,
	service_type, cloud_deployment, service_start_date, materiality_reasons, function_category,
	core_to_service, risk_assessment_date, risk_assessment_outcome, risk_assessment_note,
	audit_outcome, financial_dd_date, financial_dd_outcome, cyber_dd_date, cyber_dd_outcome,
	compliant, compliance_note, smf_signed_off, governance_committee, governance_approved`

const detailColumnCount = 55

func placeholders(from, n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf("$%d", from+i)
	}
	return strings.Join(parts, ", ")
}

func auditDetail(reference string, d ArrangementDetail) map[string]any {
	return map[string]any{
		"reference": reference, "status": d.Status, "material": d.Material, "exit_plan": d.ExitPlan,
		"substitutability": d.Substitutability, "end_date": d.EndDate, "owner": d.Owner,
	}
}

// CreateArrangement adds an arrangement with a provider to the register.
func (s *Store) CreateArrangement(ctx context.Context, tenantID uuid.UUID, actor, reference, providerEntityID string, d ArrangementDetail) (string, error) {
	reference = strings.TrimSpace(reference)
	if !referencePattern.MatchString(reference) {
		return "", fmt.Errorf("%w: a reference is letters, digits, dots, dashes and slashes, up to 64 characters", ErrInvalid)
	}
	dates, err := d.normalise()
	if err != nil {
		return "", err
	}
	var id string
	err = s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		id, err = insertArrangement(ctx, tx, tenantID, actor, reference, providerEntityID, d, dates)
		return err
	})
	return id, err
}

func insertArrangement(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, reference, providerEntityID string, d ArrangementDetail, dates arrangementDates) (string, error) {
	kind, err := currentEntityKind(ctx, tx, providerEntityID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && kind != thirdPartyKind) {
		return "", fmt.Errorf("%w: the provider must be a third party in the map", ErrInvalid)
	}
	if err != nil {
		return "", err
	}
	var exists bool
	if err := tx.QueryRow(ctx, `select exists (select from third_party_arrangement where reference = $1)`, reference).Scan(&exists); err != nil {
		return "", fmt.Errorf("check reference: %w", err)
	}
	if exists {
		return "", fmt.Errorf("%w: an arrangement with that reference already exists", ErrConflict)
	}
	var id string
	args := append([]any{tenantID.String(), reference, providerEntityID, actor}, d.args(dates)...)
	if err := tx.QueryRow(ctx, `
		insert into third_party_arrangement (tenant_id, reference, provider_entity_id, created_by, updated_by, `+detailColumns+`)
		values ($1, $2, $3, $4, $4, `+placeholders(5, detailColumnCount)+`)
		returning id::text`, args...).Scan(&id); err != nil {
		return "", fmt.Errorf("insert arrangement: %w", err)
	}
	return id, audit(ctx, tx, tenantID, actor, "arrangement.create", "third_party_arrangement", id, auditDetail(reference, d))
}

// UpdateArrangement replaces the detail of an arrangement. The reference and
// the provider do not change.
func (s *Store) UpdateArrangement(ctx context.Context, tenantID uuid.UUID, actor, id string, d ArrangementDetail) error {
	dates, err := d.normalise()
	if err != nil {
		return err
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return replaceArrangement(ctx, tx, tenantID, actor, id, d, dates)
	})
}

func replaceArrangement(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, id string, d ArrangementDetail, dates arrangementDates) error {
	var reference, previous string
	err := tx.QueryRow(ctx, `select reference, status from third_party_arrangement where id = $1 for update`, id).Scan(&reference, &previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("load arrangement: %w", err)
	}
	args := append([]any{id, actor}, d.args(dates)...)
	if _, err := tx.Exec(ctx, `
		update third_party_arrangement
		set (`+detailColumns+`) = (`+placeholders(3, detailColumnCount)+`), updated_at = now(), updated_by = $2
		where id = $1`, args...); err != nil {
		return fmt.Errorf("update arrangement: %w", err)
	}
	detail := auditDetail(reference, d)
	detail["previous_status"] = previous
	return audit(ctx, tx, tenantID, actor, "arrangement.update", "third_party_arrangement", id, detail)
}

// UpsertArrangementTx creates the arrangement with this reference, or
// replaces its detail when it differs. It is for imports, which must be
// repeatable, and runs in the caller's transaction.
func UpsertArrangementTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor, reference, providerEntityID string, d ArrangementDetail) (created, updated bool, err error) {
	if !referencePattern.MatchString(reference) {
		return false, false, fmt.Errorf("%w: %q is not a valid reference", ErrInvalid, reference)
	}
	dates, err := d.normalise()
	if err != nil {
		return false, false, err
	}
	existing, err := listArrangements(ctx, tx)
	if err != nil {
		return false, false, err
	}
	for _, a := range existing {
		if a.Reference != reference {
			continue
		}
		if a.ProviderEntityID != providerEntityID {
			return false, false, fmt.Errorf("%w: arrangement %s is with a different provider", ErrConflict, reference)
		}
		if arrangementDetailEqual(a.ArrangementDetail, d) {
			return false, false, nil
		}
		return false, true, replaceArrangement(ctx, tx, tenantID, actor, a.ID, d, dates)
	}
	_, err = insertArrangement(ctx, tx, tenantID, actor, reference, providerEntityID, d, dates)
	return err == nil, false, err
}

func arrangementDetailEqual(a, b ArrangementDetail) bool {
	intsEqual := func(x, y *int) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	floatsEqual := func(x, y *float64) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	if !slices.Equal(a.ServiceCountries, b.ServiceCountries) || !slices.Equal(a.DataCountries, b.DataCountries) ||
		!slices.Equal(a.MaterialityReasons, b.MaterialityReasons) ||
		!intsEqual(a.NoticeDaysFirm, b.NoticeDaysFirm) || !intsEqual(a.NoticeDaysProvider, b.NoticeDaysProvider) ||
		!floatsEqual(a.AnnualCost, b.AnnualCost) {
		return false
	}
	a.ServiceCountries, a.DataCountries, a.MaterialityReasons, a.NoticeDaysFirm, a.NoticeDaysProvider, a.AnnualCost = nil, nil, nil, nil, nil, nil
	b.ServiceCountries, b.DataCountries, b.MaterialityReasons, b.NoticeDaysFirm, b.NoticeDaysProvider, b.AnnualCost = nil, nil, nil, nil, nil, nil
	return fmt.Sprintf("%#v", a) == fmt.Sprintf("%#v", b)
}

// ListArrangements returns the register, active arrangements first, by
// reference.
func (s *Store) ListArrangements(ctx context.Context, tenantID uuid.UUID) ([]Arrangement, error) {
	var out []Arrangement
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = listArrangements(ctx, tx)
		return err
	})
	return out, err
}

func listArrangements(ctx context.Context, tx pgx.Tx) ([]Arrangement, error) {
	out := []Arrangement{}
	day := func(col string) string { return "coalesce(to_char(" + col + ", 'YYYY-MM-DD'), '')" }
	{
		rows, err := tx.Query(ctx, `
			select id::text, reference, provider_entity_id::text, created_at, created_by, updated_at, updated_by,
			       title, description, arrangement_type, overarching_reference, outsourcing, intragroup,
			       ict_service, ict_service_type, material, materiality_rationale, `+day("last_assessed")+`,
			       `+day("start_date")+`, `+day("end_date")+`, `+day("next_review")+`, notice_days_firm, notice_days_provider,
			       governing_law_country, service_countries, stores_data, data_countries, data_sensitivity,
			       reliance, substitutability, substitutability_note, alternative_providers,
			       alternative_provider_names, reintegration, discontinuation_impact, exit_plan,
			       `+day("exit_plan_tested_on")+`, `+day("last_audit")+`, annual_cost::float8, currency, owner, status, termination_reason,
			       service_type, cloud_deployment, `+day("service_start_date")+`, materiality_reasons, function_category,
			       core_to_service, `+day("risk_assessment_date")+`, risk_assessment_outcome, risk_assessment_note,
			       audit_outcome, `+day("financial_dd_date")+`, financial_dd_outcome, `+day("cyber_dd_date")+`, cyber_dd_outcome,
			       compliant, compliance_note, smf_signed_off, governance_committee, `+day("governance_approved")+`
			from third_party_arrangement
			order by status <> 'active', reference`)
		if err != nil {
			return nil, fmt.Errorf("list arrangements: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var a Arrangement
			d := &a.ArrangementDetail
			if err := rows.Scan(&a.ID, &a.Reference, &a.ProviderEntityID, &a.CreatedAt, &a.CreatedBy, &a.UpdatedAt, &a.UpdatedBy,
				&d.Title, &d.Description, &d.ArrangementType, &d.OverarchingReference, &d.Outsourcing, &d.Intragroup,
				&d.ICTService, &d.ICTServiceType, &d.Material, &d.MaterialityRationale, &d.LastAssessed,
				&d.StartDate, &d.EndDate, &d.NextReview, &d.NoticeDaysFirm, &d.NoticeDaysProvider,
				&d.GoverningLawCountry, &d.ServiceCountries, &d.StoresData, &d.DataCountries, &d.DataSensitivity,
				&d.Reliance, &d.Substitutability, &d.SubstitutabilityNote, &d.AlternativeProviders,
				&d.AlternativeProviderNames, &d.Reintegration, &d.DiscontinuationImpact, &d.ExitPlan,
				&d.ExitPlanTestedOn, &d.LastAudit, &d.AnnualCost, &d.Currency, &d.Owner, &d.Status, &d.TerminationReason,
				&d.ServiceType, &d.CloudDeployment, &d.ServiceStartDate, &d.MaterialityReasons, &d.FunctionCategory,
				&d.CoreToService, &d.RiskAssessmentDate, &d.RiskAssessmentOutcome, &d.RiskAssessmentNote,
				&d.AuditOutcome, &d.FinancialDDDate, &d.FinancialDDOutcome, &d.CyberDDDate, &d.CyberDDOutcome,
				&d.Compliant, &d.ComplianceNote, &d.SMFSignedOff, &d.GovernanceCommittee, &d.GovernanceApproved); err != nil {
				return nil, fmt.Errorf("read arrangement: %w", err)
			}
			out = append(out, a)
		}
		return out, rows.Err()
	}
}

// GetFirmProfile returns the firm's profile. Before one is saved it is the
// tenant's name and nothing else.
func (s *Store) GetFirmProfile(ctx context.Context, tenantID uuid.UUID) (FirmProfile, error) {
	var p FirmProfile
	err := s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			select legal_name, lei, country, entity_type, competent_authority, reporting_currency,
			       total_assets::float8, frn, group_frn, updated_at, updated_by
			from firm_profile where tenant_id = $1`, tenantID.String()).
			Scan(&p.LegalName, &p.LEI, &p.Country, &p.EntityType, &p.CompetentAuthority, &p.ReportingCurrency,
				&p.TotalAssets, &p.FRN, &p.GroupFRN, &p.UpdatedAt, &p.UpdatedBy)
		if errors.Is(err, pgx.ErrNoRows) {
			p.ReportingCurrency = "GBP"
			return tx.QueryRow(ctx, `select name from tenant where id = $1`, tenantID.String()).Scan(&p.LegalName)
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, fmt.Errorf("get firm profile: %w", err)
	}
	return p, nil
}

// SaveFirmProfile sets how the firm identifies itself in returns.
func (s *Store) SaveFirmProfile(ctx context.Context, tenantID uuid.UUID, actor string, p FirmProfile) error {
	if err := p.normalise(); err != nil {
		return err
	}
	return s.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return SaveFirmProfileTx(ctx, tx, tenantID, actor, p)
	})
}

func (p *FirmProfile) normalise() error {
	p.LegalName, p.EntityType, p.CompetentAuthority = strings.TrimSpace(p.LegalName), strings.TrimSpace(p.EntityType), strings.TrimSpace(p.CompetentAuthority)
	p.LEI = strings.ToUpper(strings.TrimSpace(p.LEI))
	p.FRN, p.GroupFRN = strings.TrimSpace(p.FRN), strings.TrimSpace(p.GroupFRN)
	p.Country = strings.ToUpper(strings.TrimSpace(p.Country))
	p.ReportingCurrency = strings.ToUpper(strings.TrimSpace(p.ReportingCurrency))
	if p.ReportingCurrency == "" {
		p.ReportingCurrency = "GBP"
	}
	switch {
	case p.LegalName == "" || len(p.LegalName) > 300:
		return fmt.Errorf("%w: the firm needs its legal name", ErrInvalid)
	case p.LEI != "" && !ValidLEI(p.LEI):
		return fmt.Errorf("%w: an LEI is 20 characters: 18 letters or digits, then two check digits", ErrInvalid)
	case p.Country != "" && !countryPattern.MatchString(p.Country):
		return fmt.Errorf("%w: country must be a two-letter code, such as GB", ErrInvalid)
	case (p.FRN != "" && !frnPattern.MatchString(p.FRN)) || (p.GroupFRN != "" && !frnPattern.MatchString(p.GroupFRN)):
		return fmt.Errorf("%w: a Firm Reference Number is six or seven digits", ErrInvalid)
	case !currencyPattern.MatchString(p.ReportingCurrency):
		return fmt.Errorf("%w: currency must be a three-letter code, such as GBP", ErrInvalid)
	case p.TotalAssets != nil && *p.TotalAssets < 0:
		return fmt.Errorf("%w: total assets cannot be negative", ErrInvalid)
	case len(p.EntityType) > 200 || len(p.CompetentAuthority) > 200:
		return fmt.Errorf("%w: a text field is too long", ErrInvalid)
	}
	return nil
}

// SaveFirmProfileTx is SaveFirmProfile inside the caller's transaction.
func SaveFirmProfileTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actor string, p FirmProfile) error {
	if err := p.normalise(); err != nil {
		return err
	}
	{
		if _, err := tx.Exec(ctx, `
			insert into firm_profile (tenant_id, legal_name, lei, country, entity_type, competent_authority,
			                          reporting_currency, total_assets, updated_by, frn, group_frn)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			on conflict (tenant_id) do update
			set legal_name = excluded.legal_name, lei = excluded.lei, country = excluded.country,
			    entity_type = excluded.entity_type, competent_authority = excluded.competent_authority,
			    reporting_currency = excluded.reporting_currency, total_assets = excluded.total_assets,
			    frn = excluded.frn, group_frn = excluded.group_frn,
			    updated_at = now(), updated_by = excluded.updated_by`,
			tenantID.String(), p.LegalName, p.LEI, p.Country, p.EntityType, p.CompetentAuthority,
			p.ReportingCurrency, p.TotalAssets, actor, p.FRN, p.GroupFRN); err != nil {
			return fmt.Errorf("save firm profile: %w", err)
		}
		return audit(ctx, tx, tenantID, actor, "firm_profile.update", "tenant", tenantID.String(), map[string]any{
			"legal_name": p.LegalName, "lei": p.LEI, "country": p.Country,
		})
	}
}
