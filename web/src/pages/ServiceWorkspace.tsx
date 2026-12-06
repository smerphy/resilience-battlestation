import { useEffect, useMemo, useState } from "react";
import { useApp } from "../api";
import { LevelIcon, LoadState } from "../components";
import { formatDate, formatDuration, formatThreshold, humanise } from "../format";
import { usePosture } from "../posture";
import type { ChainItem, Level, OutcomeStatus, ServiceIncident, ServicePosture } from "../types";
import { ActionList, PlanRemediationDialog, type RemediationSubject } from "./Remediation";
import { ServiceMap } from "./ServiceMap";

type ChainView = "chain" | "graph";

const outcomeText: Record<OutcomeStatus, { level: Level; label: string }> = {
  breach: { level: "critical", label: "Tolerance exceeded" },
  undetermined: { level: "warning", label: "Could not be determined" },
  within_tolerance: { level: "good", label: "Within tolerance" },
  degraded: { level: "good", label: "Degraded, still delivered" },
  unaffected: { level: "none", label: "Unaffected" },
};

const severityLevel: Record<string, Level> = { critical: "critical", high: "critical", medium: "warning", low: "warning" };

/** Whole minutes, so a running clock does not show seconds it cannot keep. */
function span(seconds: number): string {
  return formatDuration(Math.max(0, Math.floor(seconds / 60) * 60));
}

export function ServiceWorkspace(props: { serviceId: string }) {
  const posture = usePosture();
  const service = posture.data?.services.find((s) => s.registry.service_id === props.serviceId);
  const notDesignated = posture.data?.not_designated.find((s) => s.id === props.serviceId);

  if (!posture.data) return <LoadState loading={posture.loading} error={posture.error} />;
  if (notDesignated) {
    return (
      <div className="card">
        <h1>{notDesignated.name}</h1>
        <p>
          This business service has no approved designation, so it is not analysed. Decide it under{" "}
          <a href="#/registry">Designations and tolerances</a>, or see <a href={`#/map/${notDesignated.id}`}>its map</a>.
        </p>
      </div>
    );
  }
  if (!service) {
    return (
      <p className="card">
        There is no important business service here at this point in time. Go to the <a href="#/posture">posture board</a>.
      </p>
    );
  }
  return <Workspace key={props.serviceId} service={service} reload={posture.reload} />;
}

function Workspace(props: { service: ServicePosture; reload: () => void }) {
  const { live, can, taxonomy } = useApp();
  const { service: s } = props;
  const entry = s.registry;
  const [view, setView] = useState<ChainView>("chain");
  const [weakOnly, setWeakOnly] = useState(false);
  const [planning, setPlanning] = useState<RemediationSubject | null>(null);
  const kindLabels = useMemo(() => new Map(taxonomy.entity_kinds.map((k) => [k.code, k.label])), [taxonomy]);

  useEffect(() => {
    document.title = `${entry.service_name} · Resilience Battlestation`;
    return () => {
      document.title = "Resilience Battlestation";
    };
  }, [entry.service_name]);

  // Attestation is evidence about the map, not a weakness in the service, so it does not count here.
  const isWeak = (item: ChainItem) => item.failing || item.level === "critical" || item.level === "warning";
  const weakCount = s.chain.reduce((n, stage) => n + stage.items.filter(isWeak).length, 0);
  const stages = s.chain
    .map((stage) => ({ ...stage, items: weakOnly ? stage.items.filter(isWeak) : stage.items }))
    .filter((stage) => stage.items.length > 0);

  return (
    <>
      <div className="page-head page-head-row">
        <div>
          <p className="eyebrow">Important business service</p>
          <h1>{entry.service_name}</h1>
          <p className="muted">
            {entry.service_description ? `${entry.service_description}. ` : ""}
            {s.customer_segments.length > 0 ? `Used by ${s.customer_segments.join(", ").toLowerCase()}.` : "No customers are mapped to it."}
            {entry.designation?.accountable_executive_name && ` Accountable: ${entry.designation.accountable_executive_name}.`}
          </p>
        </div>
        <div className="row-actions">
          <a className="button" href="#/scenarios">
            Test a scenario
          </a>
          <a className="button" href="#/registry">
            Designation and tolerances
          </a>
        </div>
      </div>

      {s.incidents.map((i) => (
        <IncidentClock key={i.id} incident={i} />
      ))}

      <section className="workspace-section">
        <div className="section-head">
          <h2>Delivery chain</h2>
          <div className="toolbar chain-toolbar">
            {view === "chain" && (
              <label className="check">
                <input type="checkbox" checked={weakOnly} onChange={(e) => setWeakOnly(e.target.checked)} />
                Only weak points ({weakCount} of {s.mapped})
              </label>
            )}
            <div className="segmented" role="group" aria-label="Delivery chain view">
              <button aria-pressed={view === "chain"} onClick={() => setView("chain")}>
                Chain
              </button>
              <button aria-pressed={view === "graph"} onClick={() => setView("graph")}>
                Graph
              </button>
            </div>
          </div>
        </div>
        {view === "graph" ? (
          <ServiceMap entityId={entry.service_id} embedded />
        ) : s.mapped === 0 ? (
          <p className="card">Nothing is recorded as supporting this service. Import or discover its dependencies.</p>
        ) : stages.length === 0 ? (
          <p className="card">No weak points: nothing this service relies on has a finding against it.</p>
        ) : (
          <div className="chain" role="list" aria-label="What the service relies on, by kind of resource">
            {stages.map((stage) => (
              <div className="chain-stage card" role="listitem" key={stage.code}>
                <h3>
                  {stage.label} <span className="muted">{stage.items.length}</span>
                </h3>
                <ul>
                  {stage.items.map((item) => (
                    <ChainLink key={item.id} item={item} kindLabel={kindLabels.get(item.kind) ?? humanise(item.kind)} />
                  ))}
                </ul>
              </div>
            ))}
          </div>
        )}
      </section>

      <div className="panel-grid">
        <section className="card">
          <div className="section-head">
            <h2>Weak points</h2>
            <a href="#/findings">All vulnerabilities</a>
          </div>
          {s.findings.length === 0 ? (
            <p className="muted">No vulnerabilities found on this service's map.</p>
          ) : (
            <ul className="row-list">
              {s.findings.map((f) => (
                <li key={f.id}>
                  <LevelIcon level={severityLevel[f.severity] ?? "warning"} />
                  <span>
                    <strong>{f.title}</strong>
                    <span className="muted signal-detail">
                      {humanise(f.severity)}. {f.detail}
                    </span>
                    {f.actions.length > 0 ? (
                      <ActionList actions={f.actions} />
                    ) : (
                      live &&
                      can("editor") && (
                        <button
                          className="button small"
                          onClick={() =>
                            setPlanning({ type: "vulnerability", ref: f.id, title: f.title, serviceId: entry.service_id, serviceName: entry.service_name })
                          }
                        >
                          Plan remediation
                        </button>
                      )
                    )}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </section>

        <section className="card">
          <div className="section-head">
            <h2>Scenario tests</h2>
            <a href="#/scenarios">Scenario library</a>
          </div>
          {s.tests.length === 0 ? (
            <p className="muted">No recorded scenario test disrupts this service, so its tolerance is not yet proven.</p>
          ) : (
            <ul className="row-list">
              {s.tests.map((t) => (
                <li key={t.test_id}>
                  <LevelIcon level={outcomeText[t.status].level} />
                  <span>
                    <strong>{t.scenario_name}</strong>
                    <span className="muted signal-detail">
                      {outcomeText[t.status].label}
                      {t.disruption_seconds !== undefined && `: down for ${formatDuration(t.disruption_seconds)}`}
                      {t.disruption_seconds !== undefined && t.tolerance_seconds !== undefined && ` against ${formatDuration(t.tolerance_seconds)}`}
                      . {humanise(t.test_type)}, {formatDate(t.performed_at)}.
                    </span>
                  </span>
                </li>
              ))}
            </ul>
          )}
        </section>

        <section className="card">
          <div className="section-head">
            <h2>Tolerances and evidence</h2>
            <a href="#/attestations">Attestations</a>
          </div>
          <ul className="row-list">
            {entry.tolerances.map((t) => (
              <li key={t.id}>
                <LevelIcon level="good" />
                <span>
                  <strong>
                    {t.metric_label}: {formatThreshold(t.unit, t.threshold)}
                  </strong>
                  <span className="muted signal-detail">Approved{t.decided_by ? ` by ${t.decided_by}` : ""}</span>
                </span>
              </li>
            ))}
            {entry.proposed_tolerances.map((t) => (
              <li key={t.id}>
                <LevelIcon level="warning" />
                <span>
                  <strong>
                    {t.metric_label}: {formatThreshold(t.unit, t.threshold)}
                  </strong>
                  <span className="muted signal-detail">Proposed by {t.proposed_by}, awaiting approval</span>
                </span>
              </li>
            ))}
            {entry.tolerances.length === 0 && entry.proposed_tolerances.length === 0 && (
              <li>
                <LevelIcon level="critical" />
                <strong>No impact tolerance is set</strong>
              </li>
            )}
            <li>
              <LevelIcon level={s.signals.mapping.level} />
              <span>
                <strong>
                  {s.attested} of {s.mapped} mapped items attested
                </strong>
                {entry.gaps.map((gap) => (
                  <span className="muted signal-detail" key={gap}>
                    {gap}
                  </span>
                ))}
              </span>
            </li>
          </ul>
        </section>

        {s.actions.length > 0 && (
          <section className="card">
            <div className="section-head">
              <h2>Open remediation</h2>
              <a href="#/remediation">All actions</a>
            </div>
            <ActionList actions={s.actions} />
          </section>
        )}
      </div>

      {planning && <PlanRemediationDialog subject={planning} onClose={() => setPlanning(null)} onDone={props.reload} />}
    </>
  );
}

function ChainLink(props: { item: ChainItem; kindLabel: string }) {
  const { item } = props;
  const level: Level = item.failing ? "critical" : item.level === "none" && item.attestation === "current" ? "good" : item.level;
  const notes = [
    ...(item.failing ? ["Failing in an open incident"] : []),
    ...item.notes,
    ...(item.attestation === "expired" ? ["Attestation expired"] : item.attestation === "unattested" ? ["Not attested"] : []),
  ];
  return (
    <li>
      <a className={`chain-item${level === "critical" ? " level-bg-critical" : ""}`} href={`#/map/${item.id}`}>
        <LevelIcon level={level} />
        <span>
          <strong>{item.name}</strong>
          <span className="muted signal-detail">
            {props.kindLabel}
            {!item.hard_path && ", soft dependency"}
          </span>
          {notes.map((note) => (
            <span className="signal-detail" key={note}>
              {note}
            </span>
          ))}
        </span>
      </a>
    </li>
  );
}

function IncidentClock(props: { incident: ServiceIncident }) {
  const { incident, incident: { clock: c } } = props;
  const tolerance = c.tolerance_seconds;
  const used = tolerance ? Math.min(1, c.elapsed_seconds / tolerance) : 0;
  const timed = c.state !== "degraded";
  const urgent = c.confirmed && (c.state === "breached" || c.state === "approaching");

  let reading: string;
  if (!timed) reading = c.confirmed ? "Confirmed degraded. The service is still delivered, so the clock is not running." : "The map predicts this service is degraded.";
  else if (!c.confirmed) reading = `The map predicts this service is disrupted. Nobody has confirmed it. ${span(c.elapsed_seconds)} since the incident started.`;
  else if (tolerance === undefined) reading = `Disrupted for ${span(c.elapsed_seconds)}. No tolerance is approved to measure against.`;
  else if (c.elapsed_seconds > tolerance) reading = `Disrupted for ${span(c.elapsed_seconds)}. Tolerance of ${formatDuration(tolerance)} breached.`;
  else reading = `Disrupted for ${span(c.elapsed_seconds)}. ${span(tolerance - c.elapsed_seconds)} left of the ${formatDuration(tolerance)} tolerance.`;

  return (
    <section className={`card incident-clock${urgent ? " level-bg-critical" : ""}${c.confirmed ? "" : " predicted"}`} aria-label="Open incident">
      <div className="section-head">
        <span className="signal">
          <LevelIcon level={urgent ? "critical" : "warning"} />
          <strong>{reading}</strong>
        </span>
        <a href={`#/incidents/${incident.id}`}>Incident: {incident.title}</a>
      </div>
      {timed && tolerance !== undefined && (
        <div
          className={`meter meter-${c.state}`}
          role="meter"
          aria-label="Share of the impact tolerance used"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(used * 100)}
        >
          <span style={{ width: `${used * 100}%` }} />
        </div>
      )}
    </section>
  );
}
