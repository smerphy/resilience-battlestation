import { useEffect, useState } from "react";
import { request, useApp, useLoad } from "../api";
import { Dialog, Field, LoadState } from "../components";
import { formatDateTime, formatDuration, humanise } from "../format";
import type { Connector, ConnectorRun, DriftItem, DriftStatus, DriftType } from "../types";

const typeLabels: Record<DriftType, string> = {
  entity_new: "New entity",
  entity_match: "Possible match",
  entity_changed: "Changed at source",
  entity_missing: "No longer reported",
  relationship_new: "New relationship",
  relationship_missing: "Relationship no longer reported",
};

const statuses: { code: DriftStatus; label: string }[] = [
  { code: "open", label: "To review" },
  { code: "accepted", label: "Accepted" },
  { code: "dismissed", label: "Dismissed" },
  { code: "cleared", label: "Cleared" },
];

const kindLabels: Record<string, string> = { backstage: "Backstage catalogue", aws_config: "AWS Config" };

const runText: Record<ConnectorRun["status"], { icon: string; label: string; className: string }> = {
  running: { icon: "…", label: "Running", className: "" },
  succeeded: { icon: "✓", label: "Succeeded", className: "run-succeeded" },
  failed: { icon: "✕", label: "Failed", className: "run-failed" },
};

type Open = { kind: "accept"; item: DriftItem } | { kind: "dismiss"; item: DriftItem };

export function Discovery() {
  const { session, live, can } = useApp();
  const connectors = useLoad<{ connectors: Connector[] }>("/v1/connectors");
  const [status, setStatus] = useState<DriftStatus>("open");
  const [type, setType] = useState("");
  const drift = useLoad<{ items: DriftItem[] }>(`/v1/drift?status=${status}`);
  const [open, setOpen] = useState<Open | null>(null);
  const [runError, setRunError] = useState<string | null>(null);
  const canAct = live && can("editor");

  // Follow a run to its end, then show what it found.
  const running = connectors.data?.connectors.some((c) => c.last_run?.status === "running") ?? false;
  const reloadConnectors = connectors.reload;
  const reloadDrift = drift.reload;
  useEffect(() => {
    if (!running) return;
    const timer = setInterval(reloadConnectors, 2000);
    return () => {
      clearInterval(timer);
      reloadDrift();
    };
  }, [running, reloadConnectors, reloadDrift]);

  const run = async (connector: Connector) => {
    setRunError(null);
    try {
      await request(session, `/v1/connectors/${connector.id}/run`, { method: "POST" });
    } catch (e) {
      setRunError(e instanceof Error ? e.message : String(e));
    }
    connectors.reload();
  };

  const done = () => {
    drift.reload();
    connectors.reload();
  };
  const items = drift.data?.items ?? [];
  const types = [...new Set(items.map((i) => i.type))];
  const visible = items.filter((i) => !type || i.type === type);

  return (
    <>
      <div className="page-head">
        <h1>Discovery</h1>
        <p className="muted">
          Connectors read source systems and compare them with the map. Each difference waits here until someone accepts it into
          the map or dismisses it.
        </p>
      </div>
      {!live && <p className="card">Discovery always shows the present, whatever point in time is being viewed.</p>}

      <h2 className="section-title">Connectors</h2>
      <LoadState loading={connectors.loading && !connectors.data} error={connectors.error} />
      {runError && (
        <p className="error" role="alert">
          {runError}
        </p>
      )}
      {connectors.data && connectors.data.connectors.length === 0 && (
        <p className="card">
          No connectors are configured. An operator adds them with <code>battlestation connectors-apply</code>.
        </p>
      )}
      {connectors.data && connectors.data.connectors.length > 0 && (
        <div className="card table-card">
          <table className="table">
            <thead>
              <tr>
                <th>Connector</th>
                <th>Applies changes</th>
                <th>Schedule</th>
                <th>Last run</th>
                <th className="numeric">To review</th>
                <th className="narrow" />
              </tr>
            </thead>
            <tbody>
              {connectors.data.connectors.map((c) => (
                <tr key={c.id}>
                  <td>
                    <strong>{c.name}</strong>
                    <div className="muted">{kindLabels[c.kind] ?? humanise(c.kind)}</div>
                  </td>
                  <td>{c.mode === "auto" ? "Automatically, where safe" : "After review"}</td>
                  <td>{!c.enabled ? "Disabled" : c.interval_seconds ? `Every ${formatDuration(c.interval_seconds)}` : "On demand"}</td>
                  <td>
                    <RunSummary run={c.last_run} />
                  </td>
                  <td className="numeric">{c.open_drift}</td>
                  <td className="narrow">
                    {canAct && c.enabled && (
                      <button className="button small" onClick={() => void run(c)} disabled={c.last_run?.status === "running"}>
                        Run now
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <h2 className="section-title">Differences</h2>
      <div className="toolbar">
        <div className="segmented" role="group" aria-label="Status">
          {statuses.map((s) => (
            <button
              key={s.code}
              aria-pressed={status === s.code}
              onClick={() => {
                setStatus(s.code);
                setType("");
              }}
            >
              {s.label}
            </button>
          ))}
        </div>
        <label className="inline">
          <span>Type</span>
          <select value={type} onChange={(e) => setType(e.target.value)}>
            <option value="">All</option>
            {types.map((t) => (
              <option key={t} value={t}>
                {typeLabels[t]}
              </option>
            ))}
          </select>
        </label>
        <span className="spacer" />
        {drift.data && <span className="muted">{visible.length} shown</span>}
      </div>
      <LoadState loading={drift.loading && !drift.data} error={drift.error} />
      {drift.data && visible.length === 0 && (
        <p className="muted">{status === "open" ? "Nothing to review. The map agrees with its sources." : "Nothing here."}</p>
      )}
      {visible.map((item) => (
        <DriftCard key={item.id} item={item} canAct={canAct} onOpen={setOpen} />
      ))}

      {open?.kind === "accept" && <AcceptDialog item={open.item} onClose={() => setOpen(null)} onDone={done} />}
      {open?.kind === "dismiss" && <DismissDialog item={open.item} onClose={() => setOpen(null)} onDone={done} />}
    </>
  );
}

function RunSummary(props: { run: ConnectorRun | null }) {
  const { run } = props;
  if (!run) return <span className="muted">Never run</span>;
  const { icon, label, className } = runText[run.status];
  return (
    <>
      <span className={`badge ${className}`}>
        <span aria-hidden="true">{icon}</span>
        {label}
      </span>{" "}
      <span className="muted">{formatDateTime(run.finished_at ?? run.started_at)}</span>
      {run.status === "failed" && <div className="error">{run.error}</div>}
      {run.status === "succeeded" && (
        <div className="muted">
          {run.stats.entities_observed} entities, {run.stats.relationships_observed} relationships read
          {run.stats.auto_applied > 0 && `, ${run.stats.auto_applied} applied`}
        </div>
      )}
    </>
  );
}

function subject(item: DriftItem): string {
  const d = item.detail;
  if (d.relationship) return `${d.relationship.source.name} → ${d.relationship.target.name}`;
  return d.observed?.name ?? d.current?.name ?? item.subject_key;
}

function describe(item: DriftItem, kindLabel: (code: string) => string, typeLabel: (code: string) => string): string {
  const d = item.detail;
  const source = item.connector_name;
  switch (item.type) {
    case "entity_new":
      return `${source} reports this ${kindLabel(d.observed!.kind).toLowerCase()}. It is not in the map.`;
    case "entity_match":
      return `${source} reports this ${kindLabel(d.observed!.kind).toLowerCase()}. The map has a record with the same name that is not linked to it.`;
    case "entity_changed":
      return d.current
        ? `${source} now reports this differently from the map.`
        : `${source} reports this again. It was retired from the map.`;
    case "entity_missing":
      return `${source} no longer reports this. It is still in the map.`;
    case "relationship_new":
      return `${source} reports this relationship (${typeLabel(d.relationship!.type).toLowerCase()}). It is not in the map.`;
    case "relationship_missing":
      return `${source} no longer reports this relationship (${typeLabel(d.relationship!.type).toLowerCase()}). It is still in the map.`;
  }
}

/** Lists the fields that differ between the map and the source. */
function changes(item: DriftItem): { field: string; before: string; after: string }[] {
  const { current, observed } = item.detail;
  if (item.type !== "entity_changed" || !current || !observed) return [];
  const rows: { field: string; before: string; after: string }[] = [];
  const add = (field: string, before: unknown, after: unknown) => {
    const a = before === undefined || before === "" ? "" : String(before);
    const b = after === undefined || after === "" ? "" : String(after);
    if (a !== b) rows.push({ field, before: a || "(none)", after: b || "(none)" });
  };
  add("Name", current.name, observed.name);
  add("Description", current.description, observed.description);
  for (const key of new Set([...Object.keys(current.attributes ?? {}), ...Object.keys(observed.attributes ?? {})])) {
    add(humanise(key), current.attributes?.[key], observed.attributes?.[key]);
  }
  return rows;
}

function DriftCard(props: { item: DriftItem; canAct: boolean; onOpen: (open: Open) => void }) {
  const { item } = props;
  const { taxonomy } = useApp();
  const kindLabel = (code: string) => taxonomy.entity_kinds.find((k) => k.code === code)?.label ?? humanise(code);
  const typeLabel = (code: string) => taxonomy.relationship_types.find((t) => t.code === code)?.label ?? humanise(code);
  const diff = changes(item);

  return (
    <article className="card finding">
      <div className="finding-head">
        <span className="badge">{typeLabels[item.type]}</span>
        <h2>{subject(item)}</h2>
        <span className="finding-type">
          {item.connector_name} · found {formatDateTime(item.detected_at)}
        </span>
        <span className="spacer" />
        {props.canAct && item.status === "open" && (
          <span className="row-actions">
            <button className="button small" onClick={() => props.onOpen({ kind: "accept", item })}>
              {item.type === "entity_match" ? "Resolve" : "Accept"}
            </button>
            <button className="button small" onClick={() => props.onOpen({ kind: "dismiss", item })}>
              Dismiss
            </button>
          </span>
        )}
      </div>
      <p>{describe(item, kindLabel, typeLabel)}</p>
      {diff.length > 0 && (
        <table className="table diff">
          <thead>
            <tr>
              <th>Field</th>
              <th>In the map</th>
              <th>At the source</th>
            </tr>
          </thead>
          <tbody>
            {diff.map((row) => (
              <tr key={row.field}>
                <td>{row.field}</td>
                <td>{row.before}</td>
                <td>{row.after}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {item.affected_services.length > 0 && (
        <p>
          <span className="muted">Business services that rely on it:</span> {item.affected_services.join(", ")}
        </p>
      )}
      {item.status !== "open" && (
        <p className="muted">
          {humanise(item.status)}
          {item.resolved_by && ` by ${item.resolved_by}`}
          {item.resolved_at && `, ${formatDateTime(item.resolved_at)}`}
          {item.note && `: ${item.note}`}
        </p>
      )}
    </article>
  );
}

const acceptText: Record<DriftType, { title: string; effect: string; submit: string; danger?: boolean }> = {
  entity_new: { title: "Add to the map", effect: "This is added to the map as observed. It will need attesting.", submit: "Add to map" },
  entity_match: { title: "Resolve possible match", effect: "", submit: "Confirm" },
  entity_changed: {
    title: "Update the map",
    effect: "The map takes the source's version from now. The earlier version stays in history and the new one will need attesting.",
    submit: "Update map",
  },
  entity_missing: {
    title: "Retire from the map",
    effect: "This and every relationship to or from it are ended now. They stay in history.",
    submit: "Retire",
    danger: true,
  },
  relationship_new: {
    title: "Add to the map",
    effect:
      "The relationship is added as a hard dependency with no substitute, the most cautious reading. Correct its strength through an import if that is wrong.",
    submit: "Add to map",
  },
  relationship_missing: {
    title: "Retire from the map",
    effect: "The relationship is ended now. It stays in history.",
    submit: "Retire",
    danger: true,
  },
};

function AcceptDialog(props: { item: DriftItem; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const { item } = props;
  const text = acceptText[item.type];
  const candidates = item.detail.candidates ?? [];
  const [choice, setChoice] = useState(candidates.length === 1 ? candidates[0]!.id : "");
  const [note, setNote] = useState("");

  return (
    <Dialog
      title={`${text.title}: ${subject(item)}`}
      submitLabel={text.submit}
      danger={text.danger}
      onClose={props.onClose}
      onSubmit={async () => {
        const body: Record<string, unknown> = { note };
        if (item.type === "entity_match") {
          if (!choice) throw new Error("Choose the record this is, or record it as new.");
          if (choice === "new") body.create_new = true;
          else body.entity_id = choice;
        }
        await request(session, `/v1/drift/${item.id}/accept`, { method: "POST", body });
        props.onDone();
      }}
    >
      {item.type === "entity_match" ? (
        <fieldset className="choices">
          <legend>What is this?</legend>
          {candidates.map((c) => (
            <label key={c.id} className="check">
              <input type="radio" name="match" checked={choice === c.id} onChange={() => setChoice(c.id)} />
              The existing record “{c.name}”. Link them and keep the record as it is.
            </label>
          ))}
          <label className="check">
            <input type="radio" name="match" checked={choice === "new"} onChange={() => setChoice("new")} />
            Something else. Add it to the map as a new record.
          </label>
        </fieldset>
      ) : (
        <p>{text.effect}</p>
      )}
      <Field label="Note (optional)">
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} />
      </Field>
    </Dialog>
  );
}

function DismissDialog(props: { item: DriftItem; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [note, setNote] = useState("");
  return (
    <Dialog
      title={`Dismiss: ${subject(props.item)}`}
      submitLabel="Dismiss"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/drift/${props.item.id}/dismiss`, { method: "POST", body: { note } });
        props.onDone();
      }}
    >
      <p>The map stays as it is. This is raised again only if what the source reports changes.</p>
      <Field label="Reason">
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} required />
      </Field>
    </Dialog>
  );
}
