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
