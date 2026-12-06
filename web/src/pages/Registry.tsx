import { useState } from "react";
import { request, useApp, useLoad } from "../api";
import { DecisionBadge, Dialog, Field, LoadState } from "../components";
import { formatDate, formatThreshold } from "../format";
import type { Designation, Entity, RegistryEntry, Tolerance } from "../types";

const gapText: Record<string, string> = {
  no_duration_tolerance: "No approved maximum tolerable duration",
  no_accountable_executive: "No accountable executive",
};

type Target = "designations" | "tolerances";
type Action = "approve" | "reject" | "withdraw" | "end";

type Open =
  | { kind: "designate"; entry: RegistryEntry }
  | { kind: "tolerance"; entry: RegistryEntry }
  | { kind: "decide"; target: Target; action: Action; id: string; subject: string };

const actionText: Record<Action, { title: string; submit: string; danger?: boolean; noteRequired?: boolean }> = {
  approve: { title: "Approve", submit: "Approve" },
  reject: { title: "Reject", submit: "Reject", danger: true, noteRequired: true },
  withdraw: { title: "Withdraw", submit: "Withdraw" },
  end: { title: "End", submit: "End now", danger: true },
};

export function Registry() {
  const { live } = useApp();
  const registry = useLoad<{ services: RegistryEntry[] }>("/v1/registry");
  const [open, setOpen] = useState<Open | null>(null);

  const services = registry.data?.services ?? [];
  const designated = services.filter((s) => s.designation).length;
  const awaiting = services.reduce((n, s) => n + (s.proposed_designation ? 1 : 0) + s.proposed_tolerances.length, 0);
  const gaps = services.reduce((n, s) => n + s.gaps.length, 0);

  return (
    <>
      <div className="page-head">
        <h1>Designations and tolerances</h1>
        <p className="muted">Business services, their designation as important business services, and impact tolerances.</p>
      </div>
      <LoadState loading={registry.loading && !registry.data} error={registry.error} />
      {registry.data && (
        <>
          <div className="tiles">
            <Tile value={designated} label="Important business services" />
            <Tile value={awaiting} label="Proposals awaiting approval" />
            <Tile value={gaps} label="Gaps to close" />
          </div>
          {services.length === 0 && <p className="muted">No business services exist at this point in time.</p>}
          {services.map((entry) => (
            <ServiceCard key={entry.service_id} entry={entry} live={live} onOpen={setOpen} />
          ))}
        </>
      )}
      {open?.kind === "designate" && <DesignateDialog entry={open.entry} onClose={() => setOpen(null)} onDone={registry.reload} />}
      {open?.kind === "tolerance" && <ToleranceDialog entry={open.entry} onClose={() => setOpen(null)} onDone={registry.reload} />}
      {open?.kind === "decide" && <DecideDialog open={open} onClose={() => setOpen(null)} onDone={registry.reload} />}
    </>
  );
}

function Tile(props: { value: number; label: string }) {
  return (
    <div className="tile">
      <span className="tile-value">{props.value}</span>
      <span className="tile-label">{props.label}</span>
    </div>
  );
}

function ServiceCard(props: { entry: RegistryEntry; live: boolean; onOpen: (open: Open) => void }) {
  const { entry, live, onOpen } = props;
  const { can } = useApp();
  const canPropose = live && can("editor");

  return (
    <section className="card service">
      <div className="service-head">
        <div>
          <h2>{entry.service_name}</h2>
          {entry.service_description && <p className="muted">{entry.service_description}</p>}
        </div>
        <div className="service-head-actions">
          {entry.designation ? (
            <span className="badge ibs">Important business service</span>
          ) : (
            <span className="badge neutral">Not designated</span>
          )}
          <a className="button small" href={`#/map/${entry.service_id}`}>
            Open map
          </a>
        </div>
      </div>

      {entry.gaps.length > 0 && (
        <ul className="gaps">
          {entry.gaps.map((gap) => (
            <li key={gap}>
              <span aria-hidden="true">⚠</span> {gapText[gap] ?? gap}
            </li>
          ))}
        </ul>
      )}

      {entry.designation && (
        <DesignationBlock d={entry.designation} live={live} subject={entry.service_name} onOpen={onOpen} />
      )}
      {entry.proposed_designation && (
        <DesignationBlock d={entry.proposed_designation} live={live} subject={entry.service_name} onOpen={onOpen} />
      )}
      {canPropose && !entry.proposed_designation && (
        <button className="button small" onClick={() => onOpen({ kind: "designate", entry })}>
          {entry.designation ? "Propose revised designation" : "Propose designation"}
        </button>
      )}

      <h3>Impact tolerances</h3>
      {entry.tolerances.length + entry.proposed_tolerances.length === 0 ? (
        <p className="muted">None set.</p>
      ) : (
        <table className="table">
          <thead>
            <tr>
              <th>Measure</th>
              <th>Threshold</th>
              <th>Rationale</th>
              <th>Status</th>
              <th>
                <span className="visually-hidden">Actions</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {[...entry.tolerances, ...entry.proposed_tolerances].map((t) => (
              <ToleranceRow key={t.id} t={t} live={live} subject={`${t.metric_label} for ${entry.service_name}`} onOpen={onOpen} />
            ))}
          </tbody>
        </table>
      )}
      {canPropose && (
        <button className="button small" onClick={() => onOpen({ kind: "tolerance", entry })}>
          Propose tolerance
        </button>
      )}
    </section>
  );
}

function DecisionLine(props: { d: Designation | Tolerance }) {
  const { d } = props;
  if (d.status === "approved") {
    return (
      <span className="muted">
        Approved by {d.decided_by} on {formatDate(d.decided_at)}
      </span>
    );
  }
  return (
    <span className="muted">
      Proposed by {d.proposed_by} on {formatDate(d.proposed_at)}
    </span>
  );
}

function Actions(props: {
  d: Designation | Tolerance;
  target: Target;
  subject: string;
  live: boolean;
  onOpen: (open: Open) => void;
}) {
  const { can } = useApp();
  if (!props.live) return null;
  const actions: Action[] =
    props.d.status === "proposed"
      ? [...(can("approver") ? (["approve", "reject"] as const) : []), ...(can("editor") ? (["withdraw"] as const) : [])]
      : can("approver")
        ? ["end"]
        : [];
  return (
    <span className="row-actions">
      {actions.map((action) => (
        <button
          key={action}
          className="button small"
          onClick={() => props.onOpen({ kind: "decide", target: props.target, action, id: props.d.id, subject: props.subject })}
        >
          {actionText[action].title}
        </button>
      ))}
    </span>
  );
}

function DesignationBlock(props: { d: Designation; live: boolean; subject: string; onOpen: (open: Open) => void }) {
  const { d } = props;
  return (
    <div className={`designation ${d.status}`}>
      <div className="designation-head">
        <strong>{d.status === "approved" ? "Designation" : "Proposed designation"}</strong>
        <DecisionBadge status={d.status} />
        <DecisionLine d={d} />
        <Actions d={d} target="designations" subject={`designation of ${props.subject}`} live={props.live} onOpen={props.onOpen} />
      </div>
      <p>{d.rationale}</p>
      <p className="muted">Accountable executive: {d.accountable_executive_name ?? "not set"}</p>
    </div>
  );
}

function ToleranceRow(props: { t: Tolerance; live: boolean; subject: string; onOpen: (open: Open) => void }) {
  const { t } = props;
  return (
    <tr>
      <td>{t.metric_label}</td>
      <td className="numeric">{formatThreshold(t.unit, t.threshold)}</td>
      <td>{t.rationale}</td>
      <td>
        <DecisionBadge status={t.status} />
        <br />
        <DecisionLine d={t} />
      </td>
      <td>
        <Actions d={t} target="tolerances" subject={props.subject} live={props.live} onOpen={props.onOpen} />
      </td>
    </tr>
  );
}

function DesignateDialog(props: { entry: RegistryEntry; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const roles = useLoad<{ entities: Entity[] }>("/v1/entities?kind=role");
  const [rationale, setRationale] = useState(props.entry.designation?.rationale ?? "");
  const [executive, setExecutive] = useState(props.entry.designation?.accountable_executive_id ?? "");

  return (
    <Dialog
      title={`Propose designation: ${props.entry.service_name}`}
      submitLabel="Submit for approval"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, "/v1/designations", {
          method: "POST",
          body: { service_id: props.entry.service_id, rationale, accountable_executive_id: executive || null },
        });
        props.onDone();
      }}
    >
      <Field label="Why would disruption cause intolerable harm?" hint="Shown to the approver and in the self-assessment.">
        <textarea value={rationale} onChange={(e) => setRationale(e.target.value)} rows={4} required />
      </Field>
      <Field label="Accountable executive">
        <select value={executive} onChange={(e) => setExecutive(e.target.value)}>
          <option value="">Not set</option>
          {(roles.data?.entities ?? []).map((role) => (
            <option key={role.id} value={role.id}>
              {role.name}
            </option>
          ))}
        </select>
      </Field>
      <p className="muted">Someone other than you must approve this before it takes effect.</p>
    </Dialog>
  );
}

const durationUnits = [
  { label: "minutes", seconds: 60 },
  { label: "hours", seconds: 3600 },
  { label: "days", seconds: 86400 },
];

function ToleranceDialog(props: { entry: RegistryEntry; onClose: () => void; onDone: () => void }) {
  const { session, taxonomy } = useApp();
  const [metric, setMetric] = useState(taxonomy.tolerance_metrics.find((m) => m.code === "max_duration")?.code ?? "");
  const [amount, setAmount] = useState("");
  const [unitSeconds, setUnitSeconds] = useState(3600);
  const [rationale, setRationale] = useState("");

  const selected = taxonomy.tolerance_metrics.find((m) => m.code === metric);
  const isDuration = selected?.unit === "seconds";
  const inForce = props.entry.tolerances.find((t) => t.metric === metric);

  return (
    <Dialog
      title={`Propose tolerance: ${props.entry.service_name}`}
      submitLabel="Submit for approval"
      onClose={props.onClose}
      onSubmit={async () => {
        const threshold = Number(amount) * (isDuration ? unitSeconds : 1);
        await request(session, "/v1/tolerances", {
          method: "POST",
          body: { service_id: props.entry.service_id, metric, threshold, rationale },
        });
        props.onDone();
      }}
    >
      <Field label="Measure">
        <select value={metric} onChange={(e) => setMetric(e.target.value)} required>
          {taxonomy.tolerance_metrics.map((m) => (
            <option key={m.code} value={m.code}>
              {m.label}
            </option>
          ))}
        </select>
      </Field>
      <Field label={isDuration ? "Threshold" : `Threshold (${selected?.unit ?? ""})`}>
        <span className="inline">
          <input type="number" min="0" step="any" value={amount} onChange={(e) => setAmount(e.target.value)} required />
          {isDuration && (
            <select value={unitSeconds} onChange={(e) => setUnitSeconds(Number(e.target.value))} aria-label="Unit">
              {durationUnits.map((u) => (
                <option key={u.seconds} value={u.seconds}>
                  {u.label}
                </option>
              ))}
            </select>
          )}
        </span>
      </Field>
      <Field label="Rationale">
        <textarea value={rationale} onChange={(e) => setRationale(e.target.value)} rows={3} required />
      </Field>
      {inForce && (
        <p className="muted">
          The tolerance in force ({formatThreshold(inForce.unit, inForce.threshold)}) stays in force until this proposal is approved.
        </p>
      )}
    </Dialog>
  );
}

function DecideDialog(props: { open: Extract<Open, { kind: "decide" }>; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const { target, action, id, subject } = props.open;
  const text = actionText[action];
  const [note, setNote] = useState("");

  return (
    <Dialog
      title={`${text.title} ${subject}`}
      submitLabel={text.submit}
      danger={text.danger}
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/${target}/${id}/${action}`, { method: "POST", body: { note } });
        props.onDone();
      }}
    >
      {action === "end" && <p>This stops it being in force from now. The history is kept.</p>}
      <Field label={text.noteRequired ? "Reason" : "Note (optional)"}>
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} required={text.noteRequired} />
      </Field>
    </Dialog>
  );
}
