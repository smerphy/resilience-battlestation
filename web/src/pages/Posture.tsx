import { useState } from "react";
import { at, download, useApp } from "../api";
import { LevelIcon, LoadState, SignalText } from "../components";
import { formatDuration, humanise } from "../format";
import { usePosture } from "../posture";
import type { Level, ServicePosture, Signal, SignalColumn } from "../types";

const columns: { key: SignalColumn; label: string }[] = [
  { key: "tolerance", label: "Impact tolerance" },
  { key: "testing", label: "Proven in testing" },
  { key: "mapping", label: "Mapping" },
  { key: "vulnerabilities", label: "Vulnerabilities" },
  { key: "remediation", label: "Remediation" },
  { key: "incidents", label: "Incidents" },
];

const rank: Record<Level, number> = { critical: 0, warning: 1, good: 2, none: 3 };

/** Where a cell leads: the place that signal is worked on. */
function cellHref(service: ServicePosture, column: SignalColumn): string {
  const id = service.registry.service_id;
  if (column === "tolerance") return "#/registry";
  if (column === "incidents" && service.incidents.length > 0) return `#/incidents/${service.incidents[0]!.id}`;
  return `#/service/${id}`;
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

export function PosturePage() {
  const { session, validAt, taxonomy } = useApp();
  const posture = usePosture();
  const [exporting, setExporting] = useState(false);
  const [exportError, setExportError] = useState<string | null>(null);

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

  const data = posture.data;
  const services = data?.services ?? [];
  const critical = services.filter((s) => s.overall === "critical").length;
  const disrupted = services.flatMap((s) => s.incidents.filter((i) => i.clock.confirmed).map((i) => ({ service: s, incident: i })));
  const attention = services
    .flatMap((s) =>
      columns
        .map((c) => ({ service: s, column: c, signal: s.signals[c.key] }))
        .filter((x) => x.signal.level === "critical" || x.signal.level === "warning"),
    )
    .sort((a, b) => rank[a.signal.level] - rank[b.signal.level])
    .slice(0, 8);
  const kindLabel = (code: string) => taxonomy.entity_kinds.find((k) => k.code === code)?.label ?? humanise(code);

  return (
    <>
      <div className="page-head page-head-row">
        <div>
          <h1>Resilience posture</h1>
          {data && (
            <p className="muted">
              {plural(services.length, "important business service", "important business services")}.{" "}
              {critical === 0 ? "None has a critical gap." : `${critical} ${critical === 1 ? "has" : "have"} a critical gap.`}
              {data.not_designated.length > 0 && ` ${plural(data.not_designated.length, "business service is", "business services are")} not designated.`}
            </p>
          )}
        </div>
        <div>
          <button className="button primary" onClick={() => void exportAssessment()} disabled={exporting || !data}>
            {exporting ? "Generating…" : "Export self-assessment draft"}
          </button>
          {exportError && (
            <p className="error" role="alert">
              {exportError}
            </p>
          )}
        </div>
      </div>
      <LoadState loading={posture.loading && !data} error={posture.error} />

      {disrupted.map(({ service, incident }) => (
        <a key={`${incident.id}:${service.registry.service_id}`} className="alert-row" href={`#/incidents/${incident.id}`}>
          <LevelIcon level="critical" />
          <span>
            <strong>{incident.title}.</strong> {service.registry.service_name}{" "}
            {incident.clock.state === "degraded" ? "is degraded" : `has been disrupted for ${formatDuration(Math.floor(incident.clock.elapsed_seconds / 60) * 60)}`}
            {incident.clock.tolerance_seconds !== undefined &&
              incident.clock.state !== "degraded" &&
              ` against a tolerance of ${formatDuration(incident.clock.tolerance_seconds)}`}
            .
          </span>
          <span className="alert-row-action">Go to incident</span>
        </a>
      ))}

      {data && services.length === 0 && (
        <p className="card">
          No important business services are approved yet. Propose and approve a designation under{" "}
          <a href="#/registry">Designations and tolerances</a>.
        </p>
      )}

      {services.length > 0 && (
        <div className="table-scroll card">
          <table className="table matrix">
            <thead>
              <tr>
                <th scope="col">Important business service</th>
                {columns.map((c) => (
                  <th scope="col" key={c.key}>
                    {c.label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {services.map((s) => (
                <tr key={s.registry.service_id}>
                  <th scope="row">
                    <a href={`#/service/${s.registry.service_id}`}>{s.registry.service_name}</a>
                    <span className="muted signal-detail">{s.customer_segments.join(", ") || "No customers mapped"}</span>
                  </th>
                  {columns.map((c) => (
                    <MatrixCell key={c.key} signal={s.signals[c.key]} href={cellHref(s, c.key)} />
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {data && (
        <div className="panel-grid">
          {attention.length > 0 && (
            <section className="card">
              <h2>Needs attention</h2>
              <ul className="row-list">
                {attention.map((x) => (
                  <li key={`${x.service.registry.service_id}:${x.column.key}`}>
                    <LevelIcon level={x.signal.level} />
                    <span>
                      <a href={cellHref(x.service, x.column.key)}>
                        <strong>{x.service.registry.service_name}</strong>
                      </a>
                      <span className="muted signal-detail">
                        {x.column.label}: {x.signal.label}
                        {x.signal.detail ? `. ${x.signal.detail}` : ""}
                      </span>
                    </span>
                  </li>
                ))}
              </ul>
            </section>
          )}
          {data.shared_dependencies.length > 0 && (
            <section className="card">
              <h2>Shared dependencies</h2>
              <p className="muted">What several important business services rely on.</p>
              <ul className="row-list">
                {data.shared_dependencies.map((d) => (
                  <li key={d.id}>
                    <LevelIcon level={d.level} />
                    <span>
                      <a href={`#/map/${d.id}`}>
                        <strong>{d.name}</strong>
                      </a>
                      <span className="muted signal-detail">
                        {kindLabel(d.kind)}. {d.services.length} of {services.length} services
                        {d.notes.length > 0 ? `. ${d.notes[0]}` : ""}
                      </span>
                    </span>
                  </li>
                ))}
              </ul>
            </section>
          )}
          {data.not_designated.length > 0 && (
            <section className="card">
              <h2>Not designated</h2>
              <p className="muted">
                Business services with no approved designation. They are not analysed. Decide them under{" "}
                <a href="#/registry">Designations and tolerances</a>.
              </p>
              <ul className="row-list">
                {data.not_designated.map((s) => (
                  <li key={s.id}>
                    <LevelIcon level="none" />
                    <a href={`#/map/${s.id}`}>{s.name}</a>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>
      )}
    </>
  );
}

function MatrixCell(props: { signal: Signal; href: string }) {
  return (
    <td className={`matrix-cell level-bg-${props.signal.level}`}>
      <a href={props.href}>
        <SignalText signal={props.signal} />
      </a>
    </td>
  );
}
