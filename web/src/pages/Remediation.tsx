import { useState } from "react";
import { request, useApp, useLoad } from "../api";
import { Dialog, Field, LoadState } from "../components";
import { formatDate, formatDateTime } from "../format";
import type { Remediation as Action, RemediationStatus } from "../types";

const statusText: Record<RemediationStatus, { icon: string; label: string }> = {
  open: { icon: "○", label: "Open" },
  in_progress: { icon: "◔", label: "In progress" },
  done: { icon: "✓", label: "Done" },
  risk_accepted: { icon: "◇", label: "Risk accepted" },
};

const subjectText: Record<Action["subject_type"], string> = {
  vulnerability: "Vulnerability",
  scenario_test: "Scenario test",
  incident: "Incident",
};

/** Status is always an icon and a label, never colour alone. */
export function RemediationBadge(props: { action: Pick<Action, "status" | "overdue"> }) {
  const { icon, label } = statusText[props.action.status];
  return (
    <>
      <span className={`badge remediation-${props.action.status}`}>
        <span aria-hidden="true">{icon}</span>
        {label}
      </span>
      {props.action.overdue && (
        <span className="badge remediation-overdue">
          <span aria-hidden="true">!</span>
          Overdue
        </span>
      )}
    </>
  );
}

/** One line per action, for showing against the thing it remediates. */
export function ActionList(props: { actions: Action[] }) {
  if (props.actions.length === 0) return null;
  return (
    <ul className="action-list">
      {props.actions.map((a) => (
        <li key={a.id}>
          <RemediationBadge action={a} /> <a href="#/remediation">{a.title}</a>
          <span className="muted">
            {" "}
            · {a.owner} · due {formatDate(a.due_date)}
          </span>
        </li>
      ))}
    </ul>
  );
}

export interface RemediationSubject {
  type: Action["subject_type"];
  ref: string;
  /** Shown in the dialog; the server derives the stored title for scenario tests. */
  title: string;
  serviceId?: string;
  serviceName?: string;
}

export function PlanRemediationDialog(props: { subject: RemediationSubject; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const { subject } = props;
  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [owner, setOwner] = useState("");
  const [due, setDue] = useState("");
  return (
    <Dialog
      title="Plan remediation"
      submitLabel="Create action"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, "/v1/remediations", {
          method: "POST",
          body: {
            subject_type: subject.type,
            subject_ref: subject.ref,
            subject_title: subject.title,
            service_id: subject.serviceId,
            title,
            description,
            owner,
            due_date: due,
          },
        });
        props.onDone();
      }}
    >
      <p>
        <span className="muted">{subjectText[subject.type]}:</span> {subject.title}
        {subject.serviceName && <> · {subject.serviceName}</>}
      </p>
      <Field label="Action">
        <input value={title} onChange={(e) => setTitle(e.target.value)} required maxLength={200} autoFocus />
      </Field>
      <Field label="Detail (optional)">
        <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={3} />
      </Field>
      <Field label="Owner" hint="The person or role accountable for delivering it.">
        <input value={owner} onChange={(e) => setOwner(e.target.value)} required maxLength={200} />
      </Field>
      <Field label="Due">
        <input type="date" value={due} onChange={(e) => setDue(e.target.value)} required />
      </Field>
    </Dialog>
  );
}

function UpdateDialog(props: { action: Action; onClose: () => void; onDone: () => void }) {
  const { session, can, me } = useApp();
  const { action } = props;
  const [status, setStatus] = useState<RemediationStatus>(action.status);
  const [note, setNote] = useState(action.status_note);
  const [owner, setOwner] = useState(action.owner);
  const [due, setDue] = useState(action.due_date);
  // Editors change an action. Accepting a risk is an approver's decision, and not the raiser's own.
  const edits = can("editor");
  const mayAccept = can("approver") && action.created_by !== me.name;
  const accepted = action.status === "risk_accepted";
  const options = (Object.keys(statusText) as RemediationStatus[]).filter((s) => {
    if (s === action.status) return true;
    if (s === "risk_accepted") return mayAccept;
    if (accepted) return can("approver");
    return edits;
  });
  return (
    <Dialog
      title={`Update: ${action.title}`}
      submitLabel="Save"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/remediations/${action.id}`, {
          method: "PATCH",
          body: edits ? { status, status_note: note, owner, due_date: due } : { status, status_note: note },
        });
        props.onDone();
      }}
    >
      <Field
        label="Status"
        hint={mayAccept ? undefined : "Accepting the risk needs an approver other than the person who raised the action."}
      >
        <select value={status} onChange={(e) => setStatus(e.target.value as RemediationStatus)}>
          {options.map((s) => (
            <option key={s} value={s}>
              {statusText[s].label}
            </option>
          ))}
        </select>
      </Field>
      <Field label={status === "risk_accepted" ? "Reason for accepting the risk" : "Note"}>
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} required={status === "risk_accepted"} />
      </Field>
      <Field label="Owner">
        <input value={owner} onChange={(e) => setOwner(e.target.value)} required maxLength={200} disabled={!edits} />
      </Field>
      <Field label="Due">
        <input type="date" value={due} onChange={(e) => setDue(e.target.value)} required disabled={!edits} />
      </Field>
    </Dialog>
  );
}

type Show = "open" | "closed" | "all";
const isOpen = (a: Action) => a.status === "open" || a.status === "in_progress";

export function Remediation() {
  const { live, can } = useApp();
  const actions = useLoad<{ remediations: Action[] }>("/v1/remediations");
  const [show, setShow] = useState<Show>("open");
  const [editing, setEditing] = useState<Action | null>(null);
  const canAct = live && (can("editor") || can("approver"));

  const all = actions.data?.remediations ?? [];
  const visible = all.filter((a) => show === "all" || (show === "open") === isOpen(a));
  const tiles = [
    { label: "Open", value: all.filter((a) => a.status === "open").length },
    { label: "In progress", value: all.filter((a) => a.status === "in_progress").length },
    { label: "Overdue", value: all.filter((a) => a.overdue).length },
    { label: "Done", value: all.filter((a) => a.status === "done").length },
    { label: "Risk accepted", value: all.filter((a) => a.status === "risk_accepted").length },
  ];

  return (
    <>
      <div className="page-head">
        <h1>Remediation</h1>
        <p className="muted">
          Actions raised against vulnerabilities, scenario tests and incidents. Each has an owner and a due date, and appears in the
          self-assessment.
        </p>
      </div>
      {!live && <p className="card">Actions are listed as they existed at the viewed time, with their present status.</p>}
      <LoadState loading={actions.loading && !actions.data} error={actions.error} />
      {actions.data && (
        <>
          <div className="tiles">
            {tiles.map((t) => (
              <div className="tile" key={t.label}>
                <span className="tile-value">{t.value}</span>
                <span className="tile-label">{t.label}</span>
              </div>
            ))}
          </div>
          <div className="toolbar">
            <div className="segmented" role="group" aria-label="Show">
              {(["open", "closed", "all"] as Show[]).map((s) => (
                <button key={s} aria-pressed={show === s} onClick={() => setShow(s)}>
                  {s === "open" ? "Open" : s === "closed" ? "Closed" : "All"}
                </button>
              ))}
            </div>
            <span className="spacer" />
            <span className="muted">
              {visible.length} of {all.length} shown
            </span>
          </div>
          {all.length === 0 ? (
            <p className="card">
              No actions yet. Raise one from a <a href="#/findings">vulnerability</a>, a recorded{" "}
              <a href="#/scenarios">scenario test</a> or an <a href="#/incidents">incident</a>.
            </p>
          ) : visible.length === 0 ? (
            <p className="muted">Nothing here.</p>
          ) : (
            <div className="card table-card">
              <table className="table">
                <thead>
                  <tr>
                    <th>Action</th>
                    <th>Raised against</th>
                    <th>Owner</th>
                    <th>Due</th>
                    <th>Status</th>
                    <th className="narrow" />
                  </tr>
                </thead>
                <tbody>
                  {visible.map((a) => (
                    <tr key={a.id}>
                      <td>
                        <strong>{a.title}</strong>
                        {a.description && <div className="muted">{a.description}</div>}
                      </td>
                      <td>
                        {a.subject_title}
                        <div className="muted">
                          {subjectText[a.subject_type]}
                          {a.service_name && ` · ${a.service_name}`}
                        </div>
                      </td>
                      <td>{a.owner}</td>
                      <td className="nowrap">{formatDate(a.due_date)}</td>
                      <td>
                        <RemediationBadge action={a} />
                        {a.status_note && <div className="muted">{a.status_note}</div>}
                        <div className="muted">
                          {a.updated_by}, {formatDateTime(a.updated_at)}
                        </div>
                      </td>
                      <td className="narrow">
                        {canAct && (
                          <button className="button small" onClick={() => setEditing(a)}>
                            Update
                          </button>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
      {editing && <UpdateDialog action={editing} onClose={() => setEditing(null)} onDone={actions.reload} />}
    </>
  );
}
