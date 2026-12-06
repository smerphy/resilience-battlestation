export type AttestationStatus = "current" | "expired" | "unattested";

export interface Attestation {
  status: AttestationStatus;
  attested_by?: string;
  attested_at?: string;
  expires_at?: string;
}

export interface Entity {
  id: string;
  version_id: string;
  kind: string;
  pillar: string;
  name: string;
  description?: string;
  attributes: Record<string, unknown>;
  source: string;
  confidence: number;
  attestation: Attestation;
}

export interface Relationship {
  id: string;
  version_id: string;
  type: string;
  source_id: string;
  target_id: string;
  propagates_failure: boolean;
  dependency_mode: "hard" | "soft";
  criticality: "critical" | "high" | "medium" | "low";
  substitutability: "none" | "manual" | "automatic";
  failover_seconds?: number;
  attributes: Record<string, unknown>;
  source: string;
  confidence: number;
  attestation: Attestation;
}

export interface GraphResponse {
  valid_at: string;
  known_at: string;
  entities: Entity[];
  relationships: Relationship[];
}

export interface MapNode {
  entity: Entity;
  role: "focus" | "upstream" | "downstream";
  depth: number;
  hard_path: boolean;
}

export interface MapResponse {
  nodes: MapNode[];
  relationships: Relationship[];
}

export type DecisionStatus = "proposed" | "approved" | "rejected" | "withdrawn";

export interface Decision {
  status: DecisionStatus;
  proposed_by: string;
  proposed_at: string;
  decided_by?: string;
  decided_at?: string;
  decision_note?: string;
  in_force_from?: string;
}

export interface Designation extends Decision {
  id: string;
  rationale: string;
  accountable_executive_id?: string;
  accountable_executive_name?: string;
}

export interface Tolerance extends Decision {
  id: string;
  metric: string;
  metric_label: string;
  unit: string;
  threshold: number;
  rationale: string;
}

export interface RegistryEntry {
  service_id: string;
  service_name: string;
  service_description?: string;
  designation: Designation | null;
  proposed_designation: Designation | null;
  tolerances: Tolerance[];
  proposed_tolerances: Tolerance[];
  gaps: string[];
}

export interface Taxonomy {
  entity_kinds: { code: string; label: string; pillar: string }[];
  relationship_types: { code: string; label: string; propagates_failure: boolean }[];
  tolerance_metrics: { code: string; label: string; unit: string }[];
}

export interface Me {
  subject: string;
  email?: string;
  name: string;
  roles: string[];
}

export interface UIConfig {
  auth_mode: "oidc" | "dev-token";
  oidc_issuer?: string;
  oidc_client_id?: string;
  oidc_scopes?: string;
}

export type Severity = "critical" | "high" | "medium" | "low";

export interface FindingImpact {
  service_id: string;
  service_name: string;
  path: { id: string; name: string; kind: string }[];
  tolerance_seconds?: number;
}

export interface Finding {
  id: string;
  type: string;
  severity: Severity;
  title: string;
  detail: string;
  entity_id?: string;
  entity_name?: string;
  entity_kind?: string;
  impacts: FindingImpact[];
  customer_segments: string[];
}

export interface AnalysisResponse {
  valid_at: string;
  findings: Finding[];
  by_severity: Record<Severity, number>;
  by_type: Record<string, number>;
  services_analysed: number;
}

export interface ConnectorRun {
  id: string;
  status: "running" | "succeeded" | "failed";
  started_at: string;
  started_by: string;
  finished_at?: string;
  error?: string;
  stats: {
    entities_observed: number;
    relationships_observed: number;
    observations_recorded: number;
    drift_opened: number;
    drift_cleared: number;
    auto_applied: number;
    drift_open: number;
  };
}

export interface Connector {
  id: string;
  name: string;
  kind: string;
  mode: "review" | "auto";
  enabled: boolean;
  interval_seconds?: number;
  last_run: ConnectorRun | null;
  open_drift: number;
}

export type DriftType =
  | "entity_new"
  | "entity_match"
  | "entity_changed"
  | "entity_missing"
  | "relationship_new"
  | "relationship_missing";

export type DriftStatus = "open" | "accepted" | "dismissed" | "cleared";

interface DriftEntityRef {
  id: string;
  name: string;
  kind?: string;
}

export interface DriftItem {
  id: string;
  connector_id: string;
  connector_name: string;
  type: DriftType;
  subject_key: string;
  entity_id?: string;
  relationship_id?: string;
  detail: {
    observed?: { external_id: string; kind: string; name: string; description?: string; attributes: Record<string, unknown> };
    current?: { name: string; description?: string; attributes: Record<string, unknown> };
    candidates?: DriftEntityRef[];
    relationship?: { type: string; source: DriftEntityRef; target: DriftEntityRef };
    last_seen_at?: string;
  };
  status: DriftStatus;
  detected_at: string;
  resolved_at?: string;
  resolved_by?: string;
  note?: string;
  affected_services: string[];
}

export type OutcomeStatus = "breach" | "undetermined" | "within_tolerance" | "degraded" | "unaffected";

export interface PathStep {
  id: string;
  name: string;
  kind: string;
}

export interface SimulationOutcome {
  service_id: string;
  service_name: string;
  status: OutcomeStatus;
  disruption_seconds?: number;
  tolerance_seconds?: number;
  path: PathStep[];
  customer_segments: string[];
  notes: string[];
}

export interface SimulationResult {
  failed: PathStep[];
  outcomes: SimulationOutcome[];
  by_status: Partial<Record<OutcomeStatus, number>>;
  entities_down: number;
}

export type TestType = "simulation" | "desktop_exercise" | "live_test";

export interface ScenarioTestSummary {
  id: string;
  scenario_id: string;
  scenario_name: string;
  scenario_revision: number;
  test_type: TestType;
  valid_at: string;
  performed_at: string;
  performed_by: string;
  worst_status: OutcomeStatus;
}

export interface ScenarioTest extends ScenarioTestSummary {
  notes: string;
  evidence_uri?: string;
  result: SimulationResult;
}

export interface Scenario {
  id: string;
  name: string;
  category: string;
  description: string;
  entity_ids: string[];
  assumed_outage_seconds?: number;
  revision: number;
  updated_at: string;
  updated_by: string;
  archived_at?: string;
  last_test: ScenarioTestSummary | null;
  entities: PathStep[];
  missing_entities: number;
}

export interface SimulationResponse {
  valid_at: string;
  result: SimulationResult;
}

export type RemediationStatus = "open" | "in_progress" | "done" | "risk_accepted";

export interface Remediation {
  id: string;
  subject_type: "vulnerability" | "scenario_test" | "incident";
  subject_ref: string;
  subject_title: string;
  service_id?: string;
  service_name?: string;
  title: string;
  description: string;
  owner: string;
  due_date: string;
  status: RemediationStatus;
  status_note: string;
  overdue: boolean;
  created_at: string;
  created_by: string;
  updated_at: string;
  updated_by: string;
  closed_at?: string;
}

export type ClockState = "breached" | "approaching" | "no_tolerance" | "within" | "degraded";

export interface Clock {
  service_id: string;
  service_name: string;
  state: ClockState;
  confirmed: boolean;
  ongoing: boolean;
  elapsed_seconds: number;
  tolerance_seconds?: number;
  remaining_seconds?: number;
  breach_at?: string;
  disrupted_since?: string;
  restored_at?: string;
  customer_segments: string[];
  path: PathStep[];
  notes: string[];
}

export interface IncidentPosition {
  at: string;
  clocks: Clock[];
  worst?: ClockState;
  worst_predicted?: ClockState;
}

export type IncidentStatus = "open" | "resolved" | "closed";
export type NotificationPhase = "initial" | "intermediate" | "final";

export interface Incident {
  id: string;
  source: string;
  external_id?: string;
  external_url?: string;
  title: string;
  description: string;
  severity: "sev1" | "sev2" | "sev3" | "sev4";
  status: IncidentStatus;
  started_at: string;
  detected_at: string;
  resolved_at?: string;
  closed_at?: string;
  root_cause: string;
  lessons: string;
  reportability: "undetermined" | "reportable" | "not_reportable";
  reportability_decided_at?: string;
  reportability_decided_by?: string;
  reportability_note: string;
  position: IncidentPosition;
}

export interface IncidentNotification {
  id: string;
  phase: NotificationPhase;
  content: string;
  generated_at: string;
  generated_by: string;
  sent_at?: string;
  sent_by?: string;
  sent_to?: string;
}

export interface IncidentDetail extends Incident {
  entities: { id: string; name: string; kind: string; added_at: string; added_by: string }[];
  impacts: { id: string; service_id: string; level: "disrupted" | "degraded"; started_at: string; ended_at?: string }[];
  events: { id: string; at: string; actor: string; kind: string; detail: Record<string, unknown> }[];
  notifications: IncidentNotification[];
  deadlines: { initial_due_at?: string; initial_sent_at?: string; final_due_at?: string; final_sent_at?: string };
}

export type Level = "critical" | "warning" | "good" | "none";

export interface Signal {
  level: Level;
  label: string;
  detail?: string;
}

export interface ChainItem {
  id: string;
  name: string;
  kind: string;
  depth: number;
  hard_path: boolean;
  attestation: AttestationStatus;
  level: Level;
  notes: string[];
  failing: boolean;
}

export interface ChainStage {
  code: string;
  label: string;
  items: ChainItem[];
}

export interface ServiceTest {
  test_id: string;
  scenario_id: string;
  scenario_name: string;
  test_type: TestType;
  performed_at: string;
  status: OutcomeStatus;
  disruption_seconds?: number;
  tolerance_seconds?: number;
}

export interface ServiceIncident {
  id: string;
  title: string;
  severity: Incident["severity"];
  clock: Clock;
}

export type SignalColumn = "tolerance" | "testing" | "mapping" | "vulnerabilities" | "remediation" | "incidents";

export interface ServicePosture {
  registry: RegistryEntry;
  tolerance_seconds?: number;
  customer_segments: string[];
  overall: Level;
  signals: Record<SignalColumn, Signal>;
  chain: ChainStage[];
  mapped: number;
  attested: number;
  findings: (Finding & { actions: Remediation[] })[];
  tests: ServiceTest[];
  actions: Remediation[];
  incidents: ServiceIncident[];
}

export interface SharedDependency {
  id: string;
  name: string;
  kind: string;
  level: Level;
  notes: string[];
  services: string[];
}

export interface Posture {
  valid_at: string;
  services: ServicePosture[];
  not_designated: { id: string; name: string }[];
  shared_dependencies: SharedDependency[];
}

export interface FirmProfile {
  legal_name: string;
  lei: string;
  country: string;
  entity_type: string;
  competent_authority: string;
  reporting_currency: string;
  total_assets: number | null;
  frn: string;
  group_frn: string;
  updated_at?: string;
  updated_by?: string;
}

export type Outcome = "not_done" | "satisfactory" | "non_satisfactory" | "ongoing";

/** Everything about an arrangement a person can change. Dates are YYYY-MM-DD, or empty. */
export interface ArrangementDetail {
  title: string;
  description: string;
  arrangement_type: "standalone" | "overarching" | "subsequent";
  overarching_reference: string;
  outsourcing: boolean;
  intragroup: boolean;
  ict_service: boolean;
  ict_service_type: string;
  material: boolean;
  materiality_rationale: string;
  last_assessed: string;
  start_date: string;
  end_date: string;
  next_review: string;
  notice_days_firm: number | null;
  notice_days_provider: number | null;
  governing_law_country: string;
  service_countries: string[];
  stores_data: boolean;
  data_countries: string[];
  data_sensitivity: "not_assessed" | "low" | "medium" | "high";
  reliance: "not_assessed" | "not_significant" | "low" | "material" | "full";
  substitutability: "not_assessed" | "easy" | "medium" | "highly_complex" | "not_substitutable";
  substitutability_note: string;
  alternative_providers: "not_assessed" | "yes" | "no";
  alternative_provider_names: string;
  reintegration: "not_assessed" | "easy" | "difficult" | "highly_complex" | "impossible";
  discontinuation_impact: "not_assessed" | "low" | "medium" | "high";
  exit_plan: "none" | "documented" | "tested";
  exit_plan_tested_on: string;
  last_audit: string;
  annual_cost: number | null;
  currency: string;
  owner: string;
  status: "active" | "terminated";
  termination_reason: string;
  service_type: string;
  cloud_deployment: "non_cloud" | "public" | "private" | "hybrid";
  service_start_date: string;
  materiality_reasons: string[];
  function_category: string;
  core_to_service: boolean;
  risk_assessment_date: string;
  risk_assessment_outcome: Outcome;
  risk_assessment_note: string;
  audit_outcome: Outcome;
  financial_dd_date: string;
  financial_dd_outcome: Outcome;
  cyber_dd_date: string;
  cyber_dd_outcome: Outcome;
  compliant: boolean;
  compliance_note: string;
  smf_signed_off: boolean;
  governance_committee: string;
  governance_approved: string;
}

export interface Arrangement extends ArrangementDetail {
  id: string;
  reference: string;
  provider_entity_id: string;
  updated_at: string;
  updated_by: string;
}

export interface RegisterGap {
  id: string;
  type: string;
  severity: Severity;
  title: string;
  detail: string;
  provider_id: string;
  provider_name: string;
  arrangement_id?: string;
  reference?: string;
}

export interface ServiceLink {
  id: string;
  name: string;
  hard_path: boolean;
  depth: number;
}

export interface EntityRef {
  id: string;
  name: string;
  kind: string;
}

export interface ProviderRow {
  id: string;
  name: string;
  service: string;
  lei: string;
  country: string;
  parent: string;
  designated_ctp: boolean;
  attestation: AttestationStatus;
  direct: boolean;
  supplies: EntityRef[];
  services: ServiceLink[];
  subcontractors: { id: string; name: string; rank: number; via: string }[];
  used_by: EntityRef[];
  arrangements: Arrangement[];
  gaps: RegisterGap[];
  level: Level;
}

export interface ThirdParties {
  valid_at: string;
  summary: {
    providers: number;
    fourth_parties: number;
    active_arrangements: number;
    material: number;
    designated_ctps: number;
    services_exposed: number;
    services_total: number;
    critical: number;
    high: number;
    medium: number;
    low: number;
  };
  providers: ProviderRow[];
  gaps: RegisterGap[];
  ctp_exposure: { provider_id: string; provider_name: string; services: ServiceLink[]; through: EntityRef[]; share: number }[];
  countries: { country: string; service: number; data: number; governing_law: number }[];
}

export interface ThirdPartyReference {
  service_types: string[];
  materiality_reasons: string[];
  function_categories: string[];
  ict_service_types: { code: string; label: string }[];
  financial_entity_types: { code: string; label: string }[];
  countries: { code: string; name: string }[];
}

export interface ExportIssue {
  row: string;
  field: string;
  message: string;
}

export interface ExportCheck {
  rows?: unknown[][];
  tables?: { code: string; rows: unknown[][] }[];
  issues: ExportIssue[];
  blocking?: boolean;
}

export interface ReportFormField {
  number: number;
  section: string;
  name: string;
  requirement: "required" | "optional" | "conditional" | "not_applicable" | "automatic";
  value: string;
  state: "filled" | "suggested" | "to_complete" | "not_applicable";
  note?: string;
}

export interface ReportForm {
  phase: NotificationPhase;
  generated_at: string;
  fields: ReportFormField[];
  outstanding: number;
}
