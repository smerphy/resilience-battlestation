import { useState } from "react";
import { at, download, useApp, useLoad } from "../api";
import { ActionList, PlanRemediationDialog } from "./Remediation";
import { LoadState } from "../components";
import { formatDuration } from "../format";
import type { AnalysisResponse, Finding, Remediation, Severity } from "../types";

const severities: { code: Severity; label: string; icon: string }[] = [
  { code: "critical", label: "Critical", icon: "✕" },
  { code: "high", label: "High", icon: "▲" },
  { code: "medium", label: "Medium", icon: "◆" },
  { code: "low", label: "Low", icon: "○" },
];

const typeLabels: Record<string, string> = {
  single_point_of_failure: "Single point of failure",
  key_person_dependency: "Key-person dependency",
  recovery_exceeds_tolerance: "Recovery slower than tolerance",
  failover_exceeds_tolerance: "Failover slower than tolerance",
  recovery_not_demonstrated: "Recovery objective missed in test",
  no_recovery_objective: "No recovery objective",
  concentration: "Concentration",
  unattested_map: "Map not attested",
};

/** Severity is always an icon and a label, never colour alone. */
function SeverityBadge(props: { severity: Severity }) {
  const { label, icon } = severities.find((s) => s.code === props.severity)!;
  return (
    <span className={`badge severity-${props.severity}`}>
      <span aria-hidden="true">{icon}</span>
      {label}
    </span>
  );
}

export function Findings() {
  const { session, validAt, live, can } = useApp();
  const remediations = useLoad<{ remediations: Remediation[] }>("/v1/remediations");
  const [planning, setPlanning] = useState<Finding | null>(null);
  const [action, setAction] = useState("");
  const analysis = useLoad<AnalysisResponse>("/v1/analysis");
  const [severity, setSeverity] = useState("");
  const [type, setType] = useState("");
  const [service, setService] = useState("");
  const [exporting, setExporting] = useState(false);
  const [exportError, setExportError] = useState<string | null>(null);

  const findings = analysis.data?.findings ?? [];
  const types = [...new Set(findings.map((f) => f.type))].sort((a, b) => label(a).localeCompare(label(b)));
  const services = [...new Set(findings.flatMap((f) => f.impacts.map((i) => i.service_name)))].sort();
  const actionsFor = (f: Finding) =>
    (remediations.data?.remediations ?? []).filter((a) => a.subject_type === "vulnerability" && a.subject_ref === f.id);
  const visible = findings.filter(
    (f) =>
      (!action || (actionsFor(f).length > 0) === (action === "with")) &&
      (!severity || f.severity === severity) &&
      (!type || f.type === type) &&
      (!service || f.impacts.some((i) => i.service_name === service)),
  );

  const exportAssessment = async () => {
    setExporting(true);
    setExportError(null);
    try {
      await download(session, at("/v1/self-assessment", validAt));
    } catch (e) {
      setExportError(e instanceof Error ? e.message : String(e));
    } finally {
      setExporting(false);
    }
  };

  return (
    <>
      <div className="page-head page-head-row">
        <div>
          <h1>Vulnerabilities</h1>
          <p className="muted">
            Found by checking each important business service's map against its impact tolerance and recovery objectives.
          </p>
        </div>
        <div>
          <button className="button primary" onClick={() => void exportAssessment()} disabled={exporting || !analysis.data}>
            {exporting ? "Generating…" : "Export self-assessment draft"}
          </button>
          {exportError && (
            <p className="error" role="alert">
              {exportError}
            </p>
          )}
        </div>
      </div>
      <LoadState loading={analysis.loading && !analysis.data} error={analysis.error} />
      {analysis.data && (
        <>
          <div className="tiles">
            {severities.map((s) => (
              <div className="tile" key={s.code}>
                <span className="tile-value">{analysis.data!.by_severity[s.code] ?? 0}</span>
                <span className="tile-label">{s.label}</span>
              </div>
            ))}
          </div>

          {analysis.data.services_analysed === 0 ? (
            <p className="card">
              No important business services are approved, so there is nothing to analyse. Approve a designation in the{" "}
              <a href="#/registry">service registry</a>.
            </p>
          ) : (
            <>
              <div className="toolbar">
                <Filter label="Severity" value={severity} onChange={setSeverity} options={severities.map((s) => [s.code, s.label])} />
                <Filter label="Type" value={type} onChange={setType} options={types.map((t) => [t, label(t)])} />
                <Filter label="Service" value={service} onChange={setService} options={services.map((s) => [s, s])} />
                <Filter
                  label="Remediation"
                  value={action}
                  onChange={setAction}
                  options={[
                    ["with", "Has an action"],
                    ["without", "No action"],
                  ]}
                />
                <span className="spacer" />
                <span className="muted">
                  {visible.length} of {findings.length} shown
                </span>
              </div>
              {visible.length === 0 && <p className="muted">No vulnerabilities match these filters.</p>}
              {visible.map((f) => (
                <FindingCard
                  key={f.id}
                  finding={f}
                  actions={actionsFor(f)}
                  onPlan={live && can("editor") ? () => setPlanning(f) : undefined}
                />
              ))}
            </>
          )}
        </>
      )}
      {planning && (
        <PlanRemediationDialog
          subject={{
            type: "vulnerability",
            ref: planning.id,
            title: planning.title,
            serviceId: planning.impacts.length === 1 ? planning.impacts[0]!.service_id : undefined,
            serviceName: planning.impacts.length === 1 ? planning.impacts[0]!.service_name : undefined,
          }}
          onClose={() => setPlanning(null)}
          onDone={remediations.reload}
        />
      )}
    </>
  );
}

function label(type: string): string {
  return typeLabels[type] ?? type;
}

function Filter(props: { label: string; value: string; onChange: (v: string) => void; options: string[][] }) {
  return (
    <label className="inline">
      <span>{props.label}</span>
      <select value={props.value} onChange={(e) => props.onChange(e.target.value)}>
        <option value="">All</option>
        {props.options.map(([value, text]) => (
          <option key={value} value={value}>
            {text}
          </option>
        ))}
      </select>
    </label>
  );
}

function FindingCard(props: { finding: Finding; actions: Remediation[]; onPlan?: () => void }) {
  const f = props.finding;
  return (
    <article className="card finding">
      <div className="finding-head">
        <SeverityBadge severity={f.severity} />
        <h2>{f.title}</h2>
        <span className="finding-type">{label(f.type)}</span>
        <span className="spacer" />
        {props.onPlan && (
          <button className="button small" onClick={props.onPlan}>
            Plan remediation
          </button>
        )}
      </div>
      <p>{f.detail}</p>
      <ul className="finding-impacts">
        {f.impacts.map((impact) => (
          <li key={impact.service_id}>
            <a href={`#/map/${impact.service_id}`}>{impact.service_name}</a>
            {impact.tolerance_seconds !== undefined && <> · tolerance {formatDuration(impact.tolerance_seconds)}</>}
            {impact.path.length > 1 && <div className="finding-path">{impact.path.map((step) => step.name).join(" → ")}</div>}
          </li>
        ))}
      </ul>
      {f.customer_segments.length > 0 && <p className="muted">Customers affected: {f.customer_segments.join(", ")}</p>}
      <ActionList actions={props.actions} />
    </article>
  );
}
