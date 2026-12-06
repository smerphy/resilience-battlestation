import { useEffect, useMemo, useState } from "react";
import { request, useApp, useLoad } from "../api";
import { Dialog, Field, LoadState } from "../components";
import { ReportFormPanel } from "./ReportForm";
import { formatDateTime, formatDuration, humanise } from "../format";
import type {
  Clock,
  ClockState,
  GraphResponse,
  Incident,
  IncidentDetail,
  IncidentNotification,
  IncidentStatus,
  NotificationPhase,
  Remediation,
} from "../types";
import { ActionList, PlanRemediationDialog } from "./Remediation";

const stateText: Record<ClockState, { icon: string; label: string }> = {
  breached: { icon: "✕", label: "Tolerance breached" },
  approaching: { icon: "▲", label: "Approaching tolerance" },
  no_tolerance: { icon: "?", label: "No tolerance set" },
  within: { icon: "✓", label: "Within tolerance" },
  degraded: { icon: "◆", label: "Degraded" },
};

const statusText: Record<IncidentStatus, { icon: string; label: string }> = {
  open: { icon: "●", label: "Open" },
  resolved: { icon: "◔", label: "Resolved, under review" },
  closed: { icon: "✓", label: "Closed" },
};

const severityLabels: Record<Incident["severity"], string> = { sev1: "Sev 1", sev2: "Sev 2", sev3: "Sev 3", sev4: "Sev 4" };
const sourceLabels: Record<string, string> = { pagerduty: "PagerDuty" };
const sourceLabel = (source: string) => sourceLabels[source] ?? humanise(source);
const phaseLabels: Record<NotificationPhase, string> = { initial: "Initial", intermediate: "Intermediate", final: "Final" };

/** Status is always an icon and a label, never colour alone. */
function StateBadge(props: { state: ClockState; predicted?: boolean }) {
  const { icon, label } = stateText[props.state];
  return (
    <span className={`badge clock-${props.state}`}>
      <span aria-hidden="true">{icon}</span>
      {label}
      {props.predicted && " (predicted)"}
    </span>
  );
}

function StatusBadge(props: { status: IncidentStatus }) {
  const { icon, label } = statusText[props.status];
  return (
    <span className={`badge incident-${props.status}`}>
      <span aria-hidden="true">{icon}</span>
      {label}
    </span>
  );
}

/** The current time, refreshed every second while mounted. */
function useNow(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [active]);
  return now;
}

/** A length of time to the minute, or to the second under an hour. */
function span(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return `${s} s`;
  return formatDuration(s < 3600 ? s : s - (s % 60));
}

/** Converts a datetime-local value to ISO, or undefined when empty. */
function iso(local: string): string | undefined {
  return local ? new Date(local).toISOString() : undefined;
}

function WhenField(props: { label: string; value: string; onChange: (v: string) => void }) {
  return (
    <Field label={props.label} hint="Leave empty for now.">
      <input type="datetime-local" value={props.value} onChange={(e) => props.onChange(e.target.value)} />
    </Field>
  );
}

export function Incidents(props: { incidentId?: string }) {
  return props.incidentId ? <IncidentPage id={props.incidentId} /> : <IncidentList />;
}

function IncidentList() {
  const { live, can } = useApp();
  const incidents = useLoad<{ incidents: Incident[] }>("/v1/incidents");
  const [opening, setOpening] = useState(false);
  const list = incidents.data?.incidents ?? [];
  const open = list.filter((i) => i.status === "open");
  const reload = incidents.reload;
  useEffect(() => {
    if (!live) return;
    const timer = setInterval(reload, 30000);
    return () => clearInterval(timer);
  }, [live, reload]);

  return (
    <>
      <div className="page-head page-head-row">
        <div>
          <h1>Incidents</h1>
          <p className="muted">
            During an incident, each important business service is timed against its impact tolerance. The map predicts which
            services are at risk; people confirm what is disrupted.
          </p>
        </div>
        {live && can("editor") && (
          <button className="button primary" onClick={() => setOpening(true)}>
            Open incident
          </button>
        )}
      </div>
      {!live && <p className="card">Incidents are listed as recorded by the viewed time, with their present state.</p>}
      <LoadState loading={incidents.loading && !incidents.data} error={incidents.error} />
      {incidents.data && list.length === 0 && (
        <p className="card">No incidents recorded. Open one here, or connect an incident tool so they arrive on their own.</p>
      )}
      {incidents.data && list.length > 0 && open.length === 0 && <p className="muted">No incident is open.</p>}
      {list.length > 0 && (
        <div className="card table-card">
          <table className="table">
            <thead>
              <tr>
                <th>Incident</th>
                <th>Status</th>
                <th>Started</th>
                <th>Tolerance position</th>
                <th>Regulatory reporting</th>
              </tr>
            </thead>
            <tbody>
              {list.map((i) => {
                const confirmed = i.position.clocks.filter((c) => c.confirmed).length;
                const predicted = i.position.clocks.length - confirmed;
                return (
                  <tr key={i.id}>
                    <td>
                      <a href={`#/incidents/${i.id}`}>
                        <strong>{i.title}</strong>
                      </a>
                      <div className="muted">
                        {severityLabels[i.severity]}
                        {i.source !== "manual" && ` · from ${sourceLabel(i.source)}`}
                      </div>
                    </td>
                    <td>
                      <StatusBadge status={i.status} />
                    </td>
                    <td className="nowrap">{formatDateTime(i.started_at)}</td>
                    <td>
                      {i.position.worst && <StateBadge state={i.position.worst} />}
                      {!i.position.worst && i.position.worst_predicted && (
                        <StateBadge state={i.position.worst_predicted} predicted />
                      )}
                      <div className="muted">
                        {confirmed} confirmed{predicted > 0 && `, ${predicted} predicted`}
                      </div>
                    </td>
                    <td>{humanise(i.reportability)}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {opening && (
        <IncidentDialog
          incident={null}
          onClose={() => setOpening(false)}
          onDone={(id) => {
            if (id) location.hash = `#/incidents/${id}`;
          }}
        />
      )}
    </>
  );
}

type Open =
  | { kind: "impact"; clock: Clock; level: "disrupted" | "degraded" }
  | { kind: "restore"; clock: Clock }
  | { kind: "service" }
  | { kind: "entity" }
  | { kind: "edit" }
  | { kind: "reportability" }
  | { kind: "resolve" }
  | { kind: "reopen" }
  | { kind: "close" }
  | { kind: "sent"; notification: IncidentNotification }
  | { kind: "remediate" };

function IncidentPage(props: { id: string }) {
  const { session, live, can } = useApp();
  const incident = useLoad<IncidentDetail>(`/v1/incidents/${props.id}`);
  const remediations = useLoad<{ remediations: Remediation[] }>("/v1/remediations");
  const [open, setOpen] = useState<Open | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [shown, setShown] = useState<string | null>(null);
  const [note, setNote] = useState("");
  const d = incident.data;
  const canAct = live && can("editor");
  const running = d?.status === "open";
  const now = useNow(Boolean(running));

  // Keep up with other people's changes and with webhooks while it is open.
  const reload = incident.reload;
  useEffect(() => {
    if (!running || !live) return;
    const timer = setInterval(reload, 15000);
    return () => clearInterval(timer);
  }, [running, live, reload]);

  const act = async (path: string, body?: unknown, method = "POST") => {
    setError(null);
    try {
      await request(session, `/v1/incidents/${props.id}${path}`, { method, body });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    incident.reload();
  };

  const draft = async (phase: NotificationPhase) => {
    setError(null);
    try {
      const made = await request<{ id: string }>(session, `/v1/incidents/${props.id}/notifications`, {
        method: "POST",
        body: { phase },
      });
      setShown(made.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    incident.reload();
  };

  if (!d) {
    return (
      <>
        <p>
          <a href="#/incidents">← Incidents</a>
        </p>
        <LoadState loading={incident.loading} error={incident.error} />
      </>
    );
  }
  const actions = (remediations.data?.remediations ?? []).filter((a) => a.subject_type === "incident" && a.subject_ref === d.id);
  const confirmed = d.position.clocks.filter((c) => c.confirmed);
  const predicted = d.position.clocks.filter((c) => !c.confirmed);
  const isOpen = d.status === "open";
  const closed = d.status === "closed";

  return (
    <>
      <p>
        <a href="#/incidents">← Incidents</a>
      </p>
      <div className="page-head page-head-row">
        <div>
          <h1>{d.title}</h1>
          <p>
            <StatusBadge status={d.status} /> <span className="badge">{severityLabels[d.severity]}</span>{" "}
            <span className="muted">
              Started {formatDateTime(d.started_at)}
              {d.resolved_at && ` · resolved ${formatDateTime(d.resolved_at)}`}
              {d.source !== "manual" && ` · from ${sourceLabel(d.source)}`}
            </span>
            {d.external_url && (
              <>
                {" "}
                <a href={d.external_url} target="_blank" rel="noreferrer noopener">
                  Open in {sourceLabel(d.source)}
                </a>
              </>
            )}
          </p>
          {d.description && <p>{d.description}</p>}
        </div>
        {canAct && !closed && (
          <span className="row-actions">
            <button className="button" onClick={() => setOpen({ kind: "edit" })}>
              Edit
            </button>
            {isOpen ? (
              <button className="button primary" onClick={() => setOpen({ kind: "resolve" })}>
                Resolve
              </button>
            ) : (
              <>
                <button className="button" onClick={() => setOpen({ kind: "reopen" })}>
                  Reopen
                </button>
                <button className="button primary" onClick={() => setOpen({ kind: "close" })}>
                  Close review
                </button>
              </>
            )}
          </span>
        )}
      </div>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}

      <div className="section-head">
        <h2 className="section-title">Impact tolerance</h2>
        {canAct && isOpen && (
          <button className="button small" onClick={() => setOpen({ kind: "service" })}>
            Add a service
          </button>
        )}
      </div>
      {d.position.clocks.length === 0 && (
        <p className="card">
          {d.entities.length === 0
            ? "Nothing is recorded as failing, so the map cannot say which services are at risk. Add what is failing below, or add a service here."
            : "The map shows no important business service relying on what is failing, and none has been confirmed as impacted."}
        </p>
      )}
      {confirmed.map((c) => (
        <ClockCard key={c.service_id} clock={c} at={d.position.at} now={now} canAct={canAct && !closed} isOpen={isOpen} onOpen={setOpen} />
      ))}
      {predicted.length > 0 && (
        <>
          <p className="muted predicted-head">
            {isOpen
              ? "Predicted by the map and not confirmed. Each is timed from the start of the incident, as if disrupted throughout."
              : "Predicted by the map and never confirmed as impacted."}
          </p>
          {predicted.map((c) => (
            <ClockCard key={c.service_id} clock={c} at={d.position.at} now={now} canAct={canAct} isOpen={isOpen} onOpen={setOpen} />
          ))}
        </>
      )}

      <div className="section-head">
        <h2 className="section-title">What is failing</h2>
        {canAct && isOpen && (
          <button className="button small" onClick={() => setOpen({ kind: "entity" })}>
            Add
          </button>
        )}
      </div>
      <div className="card">
        {d.entities.length === 0 && <span className="muted">Nothing recorded.</span>}
        <p className="picked">
          {d.entities.map((e) => (
            <span key={e.id} className="chip static">
              <a href={`#/map/${e.id}`}>{e.name}</a> <span className="muted">· {humanise(e.kind)}</span>
              {canAct && isOpen && (
                <button className="link" title={`Remove ${e.name}`} onClick={() => void act(`/entities/${e.id}`, undefined, "DELETE")}>
                  <span aria-hidden="true">×</span>
                  <span className="visually-hidden">Remove {e.name}</span>
                </button>
              )}
            </span>
          ))}
        </p>
      </div>

      <h2 className="section-title">Regulatory reporting</h2>
      <div className="card">
        <p>
          {d.reportability === "undetermined" && "No decision recorded on whether this incident meets a reporting threshold."}
          {d.reportability === "reportable" && (
            <>
              <strong>Reportable.</strong> Decided {formatDateTime(d.reportability_decided_at)} by {d.reportability_decided_by}.
            </>
          )}
          {d.reportability === "not_reportable" && (
            <>
              <strong>Not reportable.</strong> Decided {formatDateTime(d.reportability_decided_at)} by {d.reportability_decided_by}.
            </>
          )}{" "}
          {d.reportability_note && <span className="muted">{d.reportability_note}</span>}{" "}
          {canAct && !closed && (
            <button className="button small" onClick={() => setOpen({ kind: "reportability" })}>
              {d.reportability === "undetermined" ? "Record decision" : "Change decision"}
            </button>
          )}
        </p>
        {d.deadlines.initial_due_at && (
          <Deadline label="Initial phase" due={d.deadlines.initial_due_at} sent={d.deadlines.initial_sent_at} now={now} basis="24 hours from the decision" />
        )}
        {d.deadlines.final_due_at && (
          <Deadline label="Final phase" due={d.deadlines.final_due_at} sent={d.deadlines.final_sent_at} now={now} basis="30 working days from resolution" />
        )}
        {canAct && (
          <p className="row-actions">
            {(Object.keys(phaseLabels) as NotificationPhase[]).map((phase) => (
              <button key={phase} className="button small" onClick={() => void draft(phase)}>
                Draft {phaseLabels[phase].toLowerCase()} notification
              </button>
            ))}
          </p>
        )}
        {d.notifications.length > 0 && (
          <table className="table">
            <thead>
              <tr>
                <th>Draft</th>
                <th>Prepared</th>
                <th>Sent</th>
                <th className="narrow" />
              </tr>
            </thead>
            <tbody>
              {d.notifications.map((n) => (
                <tr key={n.id}>
                  <td>
                    <button className="link" onClick={() => setShown(shown === n.id ? null : n.id)}>
                      {phaseLabels[n.phase]} phase
                    </button>
                  </td>
                  <td>
                    {formatDateTime(n.generated_at)} <span className="muted">by {n.generated_by}</span>
                  </td>
                  <td>
                    {n.sent_at ? (
                      <>
                        <span className="badge incident-closed">
                          <span aria-hidden="true">✓</span>Sent
                        </span>{" "}
                        {formatDateTime(n.sent_at)} to {n.sent_to} <span className="muted">by {n.sent_by}</span>
                      </>
                    ) : (
                      <span className="muted">Not sent</span>
                    )}
                  </td>
                  <td className="narrow">
                    {canAct && !n.sent_at && (
                      <button className="button small" onClick={() => setOpen({ kind: "sent", notification: n })}>
                        Record as sent
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {d.notifications
          .filter((n) => n.id === shown)
          .map((n) => (
            <DraftText key={n.id} notification={n} />
          ))}
        <p className="muted">
          Drafts set out the facts held here for a person to check and complete. Nothing is sent from this system. The new
          reporting rules (FCA PS26/2, PRA PS7/26) apply from 18 March 2027.
        </p>
        <ReportFormPanel incidentId={d.id} />
      </div>

      {(closed || d.status === "resolved") && (
        <>
          <h2 className="section-title">Review</h2>
          <div className="card">
            {closed ? (
              <>
                <p>
                  <span className="muted">Root cause:</span> {d.root_cause}
                </p>
                <p>
                  <span className="muted">Lessons learned:</span> {d.lessons}
                </p>
              </>
            ) : (
              <p className="muted">The review is open. Closing it records the root cause and the lessons learned.</p>
            )}
          </div>
        </>
      )}

      <div className="section-head">
        <h2 className="section-title">Remediation</h2>
        {canAct && (
          <button className="button small" onClick={() => setOpen({ kind: "remediate" })}>
            Plan remediation
          </button>
        )}
      </div>
      <div className="card">
        {actions.length === 0 ? <span className="muted">No actions raised against this incident.</span> : <ActionList actions={actions} />}
      </div>

      <h2 className="section-title">Timeline</h2>
      <div className="card">
        {canAct && !closed && (
          <form
            className="note-form"
            onSubmit={(e) => {
              e.preventDefault();
              if (!note.trim()) return;
              void act("/notes", { text: note }).then(() => setNote(""));
            }}
          >
            <input value={note} onChange={(e) => setNote(e.target.value)} placeholder="Add a note: an action taken or a decision made" aria-label="Note" maxLength={5000} />
            <button className="button" type="submit">
              Add note
            </button>
          </form>
        )}
        <ol className="timeline">
          {[...d.events].reverse().map((e) => (
            <li key={e.id}>
              <span className="muted nowrap">{formatDateTime(e.at)}</span>
              <span>{describeEvent(e.kind, e.detail)}</span>
              <span className="muted">{e.actor}</span>
            </li>
          ))}
        </ol>
      </div>

      {open?.kind === "impact" && (
        <ImpactDialog incident={d} clock={open.clock} level={open.level} onClose={() => setOpen(null)} onDone={incident.reload} />
      )}
      {open?.kind === "restore" && <RestoreDialog incident={d} clock={open.clock} onClose={() => setOpen(null)} onDone={incident.reload} />}
      {open?.kind === "service" && <ServiceDialog incident={d} onClose={() => setOpen(null)} onDone={incident.reload} />}
      {open?.kind === "entity" && <EntityDialog incident={d} onClose={() => setOpen(null)} onDone={incident.reload} />}
      {open?.kind === "edit" && <IncidentDialog incident={d} onClose={() => setOpen(null)} onDone={incident.reload} />}
      {open?.kind === "reportability" && <ReportabilityDialog incident={d} onClose={() => setOpen(null)} onDone={incident.reload} />}
      {open?.kind === "resolve" && (
        <TextDialog
          title="Resolve incident"
          submit="Resolve"
          intro="Disruption has ended. The tolerance position is kept as it stands. Every service must be restored first."
          when="Resolved at"
          onClose={() => setOpen(null)}
          onSubmit={async ({ at }) => {
            await request(session, `/v1/incidents/${d.id}/resolve`, { method: "POST", body: { at } });
            incident.reload();
          }}
        />
      )}
      {open?.kind === "reopen" && (
        <TextDialog
          title="Reopen incident"
          submit="Reopen"
          intro="Use this when disruption has returned. The stored tolerance position is discarded and worked out again."
          fields={[{ name: "note", label: "Why it is being reopened" }]}
          onClose={() => setOpen(null)}
          onSubmit={async ({ values }) => {
            await request(session, `/v1/incidents/${d.id}/reopen`, { method: "POST", body: values });
            incident.reload();
          }}
        />
      )}
      {open?.kind === "close" && (
        <TextDialog
          title="Close review"
          submit="Close review"
          intro="A closed incident cannot be changed. Both answers go into the self-assessment."
          fields={[
            { name: "root_cause", label: "Root cause" },
            { name: "lessons", label: "Lessons learned" },
          ]}
          onClose={() => setOpen(null)}
          onSubmit={async ({ values }) => {
            await request(session, `/v1/incidents/${d.id}/close`, { method: "POST", body: values });
            incident.reload();
          }}
        />
      )}
      {open?.kind === "sent" && (
        <TextDialog
          title={`Record the ${phaseLabels[open.notification.phase].toLowerCase()} notification as sent`}
          submit="Record as sent"
          intro="This records that the notification was submitted outside this system. It cannot be undone."
          fields={[{ name: "sent_to", label: "Sent to", single: true }]}
          when="Sent at"
          onClose={() => setOpen(null)}
          onSubmit={async ({ values, at }) => {
            await request(session, `/v1/incidents/${d.id}/notifications/${open.notification.id}/sent`, {
              method: "POST",
              body: { ...values, at },
            });
            incident.reload();
          }}
        />
      )}
      {open?.kind === "remediate" && (
        <PlanRemediationDialog
          subject={{ type: "incident", ref: d.id, title: d.title }}
          onClose={() => setOpen(null)}
          onDone={remediations.reload}
        />
      )}
    </>
  );
}

function ClockCard(props: { clock: Clock; at: string; now: number; canAct: boolean; isOpen: boolean; onOpen: (open: Open) => void }) {
  const { clock: c, canAct, isOpen } = props;
  // Between refreshes a running clock is advanced locally from the server's reading.
  const drift = c.ongoing && c.state !== "degraded" ? Math.max(0, (props.now - new Date(props.at).getTime()) / 1000) : 0;
  const elapsed = c.elapsed_seconds + drift;
  const tolerance = c.tolerance_seconds;
  const remaining = tolerance !== undefined ? tolerance - elapsed : undefined;
  let state = c.state;
  if (tolerance !== undefined && state !== "degraded") {
    state = remaining! < 0 ? "breached" : elapsed >= 0.75 * tolerance ? "approaching" : "within";
  }
  const timed = c.disrupted_since !== undefined;
  const used = tolerance ? Math.min(1, elapsed / tolerance) : 0;

  return (
    <article className={`card clock${c.confirmed ? "" : " predicted"}`}>
      <div className="finding-head">
        <StateBadge state={state} predicted={!c.confirmed} />
        <h2>
          <a href={`#/map/${c.service_id}`}>{c.service_name}</a>
        </h2>
        {c.confirmed && c.restored_at && <span className="muted">Restored {formatDateTime(c.restored_at)}</span>}
        <span className="spacer" />
        {canAct && isOpen && (
          <span className="row-actions">
            {(!c.confirmed || !timed || !c.ongoing) && (
              <button className="button small" onClick={() => props.onOpen({ kind: "impact", clock: c, level: "disrupted" })}>
                {c.confirmed ? "Disrupted" : "Confirm disrupted"}
              </button>
            )}
            {!c.confirmed && (
              <button className="button small" onClick={() => props.onOpen({ kind: "impact", clock: c, level: "degraded" })}>
                Confirm degraded
              </button>
            )}
            {c.confirmed && !c.restored_at && (
              <button className="button small" onClick={() => props.onOpen({ kind: "restore", clock: c })}>
                Restored
              </button>
            )}
          </span>
        )}
      </div>
      {timed ? (
        <>
          {tolerance !== undefined && (
            <div
              className={`meter meter-${state}`}
              role="meter"
              aria-label={`Share of the impact tolerance used by ${c.service_name}`}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={Math.round(used * 100)}
            >
              <span style={{ width: `${used * 100}%` }} />
            </div>
          )}
          <p className="clock-reading">
            <strong>{span(elapsed)}</strong> {c.confirmed ? "disrupted" : "since the incident started"}
            {tolerance !== undefined ? (
              <>
                {" "}
                of a tolerance of {formatDuration(tolerance)} ·{" "}
                {remaining! >= 0 ? (
                  <>
                    <strong>{span(remaining!)}</strong> left
                    {c.ongoing && c.breach_at && <> · breaches at {formatDateTime(c.breach_at)}</>}
                  </>
                ) : (
                  <>
                    <strong>over by {span(-remaining!)}</strong>
                    {c.breach_at && <> · breached at {formatDateTime(c.breach_at)}</>}
                  </>
                )}
              </>
            ) : (
              <> · no maximum tolerable duration is approved for this service</>
            )}
          </p>
        </>
      ) : (
        <p className="clock-reading">
          {c.confirmed
            ? "Confirmed as degraded. The service is still delivered, so the tolerance clock is not running."
            : "The map predicts this service is degraded, not stopped."}
        </p>
      )}
      {c.customer_segments.length > 0 && <p className="muted">Customers who use it: {c.customer_segments.join(", ")}</p>}
      {c.path.length > 1 && <div className="finding-path">{c.path.map((s) => s.name).join(" → ")}</div>}
    </article>
  );
}

function Deadline(props: { label: string; due: string; sent?: string; now: number; basis: string }) {
  const left = (new Date(props.due).getTime() - props.now) / 1000;
  return (
    <p>
      <span className="muted">{props.label} due</span> {formatDateTime(props.due)} <span className="muted">({props.basis})</span>{" "}
      {props.sent ? (
        <span className="badge incident-closed">
          <span aria-hidden="true">✓</span>Sent {formatDateTime(props.sent)}
        </span>
      ) : left >= 0 ? (
        <span className={`badge ${left < 6 * 3600 ? "clock-approaching" : ""}`}>
          <span aria-hidden="true">◔</span>
          {span(left)} left
        </span>
      ) : (
        <span className="badge clock-breached">
          <span aria-hidden="true">!</span>Overdue by {span(-left)}
        </span>
      )}
    </p>
  );
}

function DraftText(props: { notification: IncidentNotification }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="draft">
      <div className="scenario-view-head">
        <strong>{phaseLabels[props.notification.phase]} phase draft</strong>
        <span className="spacer" />
        <button
          className="button small"
          onClick={() => {
            void navigator.clipboard.writeText(props.notification.content).then(() => setCopied(true));
          }}
        >
          {copied ? "Copied" : "Copy text"}
        </button>
      </div>
      <pre>{props.notification.content}</pre>
    </div>
  );
}

function describeEvent(kind: string, detail: Record<string, unknown>): string {
  const text = (key: string) => (typeof detail[key] === "string" ? (detail[key] as string) : "");
  const when = (key: string) => (text(key) ? formatDateTime(text(key)) : "");
  const withNote = (s: string) => (text("note") ? `${s} ${text("note")}` : s);
  switch (kind) {
    case "opened": {
      const failing = Array.isArray(detail.failing) ? (detail.failing as string[]) : [];
      return `Incident opened${failing.length ? `. Failing: ${failing.join(", ")}` : ""}.`;
    }
    case "updated":
      return "Details changed.";
    case "entity_added":
      return `${text("name")} recorded as failing.`;
    case "entity_removed":
      return `${text("name")} no longer recorded as failing.`;
    case "service_disrupted":
      return withNote(`${text("service")} confirmed disrupted from ${when("from")}.`);
    case "service_degraded":
      return withNote(`${text("service")} confirmed degraded from ${when("from")}.`);
    case "service_restored":
      return withNote(`${text("service")} restored at ${when("at")}.`);
    case "note":
      return text("text");
    case "reportability_decided":
      return withNote(`Decided the incident is ${text("decision") === "reportable" ? "reportable" : "not reportable"}.`);
    case "resolved":
      return `Incident resolved at ${when("at")}.`;
    case "reopened":
      return withNote("Incident reopened.");
    case "closed":
      return "Review closed with root cause and lessons learned.";
    case "notification_drafted":
      return `${humanise(text("phase"))} notification drafted.`;
    case "notification_sent":
      return `${humanise(text("phase"))} notification recorded as sent to ${text("sent_to")}.`;
    default:
      if (kind.startsWith("source_")) {
        const unmatched = Array.isArray(detail.unmatched) ? ` Nothing in the map matches ${(detail.unmatched as string[]).join(", ")}.` : "";
        return `The incident tool reported: ${humanise(kind.slice(7)).toLowerCase()}.${unmatched}`;
      }
      return humanise(kind);
  }
}

function IncidentDialog(props: { incident: IncidentDetail | null; onClose: () => void; onDone: (id?: string) => void }) {
  const { session } = useApp();
  const { incident } = props;
  const [title, setTitle] = useState(incident?.title ?? "");
  const [description, setDescription] = useState(incident?.description ?? "");
  const [severity, setSeverity] = useState<string>(incident?.severity ?? "sev2");
  const [started, setStarted] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  return (
    <Dialog
      title={incident ? "Edit incident" : "Open incident"}
      submitLabel={incident ? "Save" : "Open incident"}
      onClose={props.onClose}
      onSubmit={async () => {
        const body = { title, description, severity, started_at: iso(started), entity_ids: incident ? undefined : selected };
        if (incident) {
          await request(session, `/v1/incidents/${incident.id}`, { method: "PATCH", body });
          props.onDone();
        } else {
          const made = await request<{ id: string }>(session, "/v1/incidents", { method: "POST", body });
          props.onDone(made.id);
        }
      }}
    >
      <Field label="Title">
        <input value={title} onChange={(e) => setTitle(e.target.value)} required maxLength={300} autoFocus />
      </Field>
      <Field label="What is happening">
        <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={3} />
      </Field>
      <Field label="Severity">
        <select value={severity} onChange={(e) => setSeverity(e.target.value)}>
          {Object.entries(severityLabels).map(([code, label]) => (
            <option key={code} value={code}>
              {label}
            </option>
          ))}
        </select>
      </Field>
      <Field
        label="Disruption started"
        hint={incident ? "Leave empty to keep the recorded time. Predicted clocks run from this time." : "Leave empty for now. Predicted clocks run from this time."}
      >
        <input type="datetime-local" value={started} onChange={(e) => setStarted(e.target.value)} />
      </Field>
      {!incident && <EntityPicker legend="What is failing" selected={selected} onChange={setSelected} />}
    </Dialog>
  );
}

function EntityPicker(props: { legend: string; selected: string[]; onChange: (ids: string[]) => void; exclude?: string[]; kind?: string }) {
  const { taxonomy } = useApp();
  const graph = useLoad<GraphResponse>("/v1/graph");
  const [search, setSearch] = useState("");
  const kindLabel = (code: string) => taxonomy.entity_kinds.find((k) => k.code === code)?.label ?? humanise(code);
  const entities = useMemo(
    () =>
      [...(graph.data?.entities ?? [])]
        .filter((e) => !props.exclude?.includes(e.id) && (!props.kind || e.kind === props.kind))
        .sort((a, b) => a.name.localeCompare(b.name)),
    [graph.data, props.exclude, props.kind],
  );
  const query = search.trim().toLowerCase();
  const matches = entities.filter((e) => !query || e.name.toLowerCase().includes(query) || kindLabel(e.kind).toLowerCase().includes(query));
  const toggle = (id: string) => props.onChange(props.selected.includes(id) ? props.selected.filter((x) => x !== id) : [...props.selected, id]);
  return (
    <fieldset className="choices picker">
      <legend>
        {props.legend} ({props.selected.length} chosen)
      </legend>
      <input type="search" value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Search the map by name or kind" aria-label="Search the map" />
      <LoadState loading={graph.loading && !graph.data} error={graph.error} />
      <div className="picker-list">
        {matches.map((e) => (
          <label key={e.id} className="check">
            <input type="checkbox" checked={props.selected.includes(e.id)} onChange={() => toggle(e.id)} />
            {e.name} <span className="muted">· {kindLabel(e.kind)}</span>
          </label>
        ))}
        {graph.data && matches.length === 0 && <p className="muted">Nothing in the map matches.</p>}
      </div>
    </fieldset>
  );
}

function EntityDialog(props: { incident: IncidentDetail; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [selected, setSelected] = useState<string[]>([]);
  const exclude = useMemo(() => props.incident.entities.map((e) => e.id), [props.incident.entities]);
  return (
    <Dialog
      title="Add what is failing"
      submitLabel="Add"
      onClose={props.onClose}
      onSubmit={async () => {
        if (selected.length === 0) throw new Error("Choose at least one.");
        try {
          for (const id of selected) {
            await request(session, `/v1/incidents/${props.incident.id}/entities`, { method: "POST", body: { entity_id: id } });
          }
        } finally {
          props.onDone();
        }
      }}
    >
      <EntityPicker legend="Failing" selected={selected} onChange={setSelected} exclude={exclude} />
    </Dialog>
  );
}

function ImpactDialog(props: { incident: IncidentDetail; clock: Clock; level: "disrupted" | "degraded"; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [at, setAt] = useState("");
  const [note, setNote] = useState("");
  const { clock, level } = props;
  return (
    <Dialog
      title={`Confirm ${clock.service_name} as ${level}`}
      submitLabel={`Confirm ${level}`}
      danger={level === "disrupted"}
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/incidents/${props.incident.id}/services/${clock.service_id}/impact`, {
          method: "POST",
          body: { level, at: iso(at), note },
        });
        props.onDone();
      }}
    >
      <p>
        {level === "disrupted"
          ? "The service is not being delivered. Its tolerance clock runs from the time given until it is restored."
          : "The service is impaired but still delivered. The tolerance clock does not run."}
      </p>
      <WhenField label={`${humanise(level)} from`} value={at} onChange={setAt} />
      <Field label="Note (optional)">
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} />
      </Field>
    </Dialog>
  );
}

function RestoreDialog(props: { incident: IncidentDetail; clock: Clock; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [at, setAt] = useState("");
  const [note, setNote] = useState("");
  return (
    <Dialog
      title={`${props.clock.service_name} restored`}
      submitLabel="Confirm restored"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/incidents/${props.incident.id}/services/${props.clock.service_id}/restore`, {
          method: "POST",
          body: { at: iso(at), note },
        });
        props.onDone();
      }}
    >
      <p>The service is being delivered normally again. Its tolerance clock stops at the time given.</p>
      <WhenField label="Restored at" value={at} onChange={setAt} />
      <Field label="Note (optional)">
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} />
      </Field>
    </Dialog>
  );
}

function ServiceDialog(props: { incident: IncidentDetail; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const services = useLoad<{ entities: GraphResponse["entities"] }>("/v1/entities?kind=business_service");
  const shownAlready = props.incident.position.clocks.map((c) => c.service_id);
  const options = (services.data?.entities ?? []).filter((s) => !shownAlready.includes(s.id)).sort((a, b) => a.name.localeCompare(b.name));
  const [service, setService] = useState("");
  const [level, setLevel] = useState<"disrupted" | "degraded">("disrupted");
  const [at, setAt] = useState("");
  return (
    <Dialog
      title="Add an impacted service"
      submitLabel="Confirm impact"
      onClose={props.onClose}
      onSubmit={async () => {
        if (!service) throw new Error("Choose a service.");
        await request(session, `/v1/incidents/${props.incident.id}/services/${service}/impact`, {
          method: "POST",
          body: { level, at: iso(at) },
        });
        props.onDone();
      }}
    >
      <p>For a service the map did not predict. If that happens the map is missing a dependency.</p>
      <LoadState loading={services.loading && !services.data} error={services.error} />
      <Field label="Business service">
        <select value={service} onChange={(e) => setService(e.target.value)} required>
          <option value="">Choose…</option>
          {options.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Impact">
        <select value={level} onChange={(e) => setLevel(e.target.value as "disrupted" | "degraded")}>
          <option value="disrupted">Disrupted: not being delivered</option>
          <option value="degraded">Degraded: impaired but delivered</option>
        </select>
      </Field>
      <WhenField label="From" value={at} onChange={setAt} />
    </Dialog>
  );
}

function ReportabilityDialog(props: { incident: IncidentDetail; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [decision, setDecision] = useState(props.incident.reportability === "not_reportable" ? "not_reportable" : "reportable");
  const [note, setNote] = useState("");
  return (
    <Dialog
      title="Regulatory reporting decision"
      submitLabel="Record decision"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/incidents/${props.incident.id}/reportability`, { method: "POST", body: { decision, note } });
        props.onDone();
      }}
    >
      <p>
        Record whether the firm believes the incident meets a regulatory reporting threshold. The initial phase of the report is
        due 24 hours after the first decision that it does.
      </p>
      <fieldset className="choices">
        <legend>Decision</legend>
        <label className="check">
          <input type="radio" name="decision" checked={decision === "reportable"} onChange={() => setDecision("reportable")} />
          Reportable
        </label>
        <label className="check">
          <input type="radio" name="decision" checked={decision === "not_reportable"} onChange={() => setDecision("not_reportable")} />
          Not reportable
        </label>
      </fieldset>
      <Field label="Reason">
        <textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} required />
      </Field>
    </Dialog>
  );
}

/** A dialog made of an explanation, required text fields and an optional time. */
function TextDialog(props: {
  title: string;
  submit: string;
  intro: string;
  fields?: { name: string; label: string; single?: boolean }[];
  when?: string;
  onClose: () => void;
  onSubmit: (input: { values: Record<string, string>; at?: string }) => Promise<void>;
}) {
  const [values, setValues] = useState<Record<string, string>>({});
  const [at, setAt] = useState("");
  const set = (name: string, value: string) => setValues((v) => ({ ...v, [name]: value }));
  return (
    <Dialog title={props.title} submitLabel={props.submit} onClose={props.onClose} onSubmit={() => props.onSubmit({ values, at: iso(at) })}>
      <p>{props.intro}</p>
      {(props.fields ?? []).map((f) => (
        <Field key={f.name} label={f.label}>
          {f.single ? (
            <input value={values[f.name] ?? ""} onChange={(e) => set(f.name, e.target.value)} required maxLength={500} />
          ) : (
            <textarea value={values[f.name] ?? ""} onChange={(e) => set(f.name, e.target.value)} rows={3} required />
          )}
        </Field>
      ))}
      {props.when && <WhenField label={props.when} value={at} onChange={setAt} />}
    </Dialog>
  );
}

/** A link in the header that shows when an incident is open. */
export function OpenIncidentsLink() {
  const { live } = useApp();
  const incidents = useLoad<{ incidents: Incident[] }>("/v1/incidents?status=open");
  const reload = incidents.reload;
  useEffect(() => {
    const timer = setInterval(reload, 60000);
    return () => clearInterval(timer);
  }, [reload]);
  const open = incidents.data?.incidents ?? [];
  if (!live || open.length === 0) return null;
  const rank: ClockState[] = ["breached", "approaching", "no_tolerance", "within", "degraded"];
  const worst = rank.find((s) => open.some((i) => i.position.worst === s || i.position.worst_predicted === s));
  return (
    <a className={`badge incident-alert ${worst ? `clock-${worst}` : ""}`} href={open.length === 1 ? `#/incidents/${open[0]!.id}` : "#/incidents"}>
      <span aria-hidden="true">●</span>
      {open.length === 1 ? "1 open incident" : `${open.length} open incidents`}
    </a>
  );
}
