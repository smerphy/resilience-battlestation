import { useMemo, useState } from "react";
import { at, request, useApp, useLoad } from "../api";
import { Dialog, Field, LoadState } from "../components";
import { formatDateTime, formatDuration, humanise } from "../format";
import type {
  GraphResponse,
  OutcomeStatus,
  Remediation,
  Scenario,
  ScenarioTest,
  ScenarioTestSummary,
  SimulationResponse,
  SimulationResult,
  TestType,
} from "../types";
import { ActionList, PlanRemediationDialog, type RemediationSubject } from "./Remediation";

const categories = [
  "technology_failure",
  "third_party_failure",
  "cyber_attack",
  "loss_of_premises",
  "loss_of_people",
  "data_corruption",
  "other",
];

const testTypes: Record<TestType, string> = {
  simulation: "Simulation",
  desktop_exercise: "Desktop exercise",
  live_test: "Live test",
};

const outcomeText: Record<OutcomeStatus, { icon: string; label: string }> = {
  breach: { icon: "✕", label: "Breaches tolerance" },
  undetermined: { icon: "?", label: "Cannot be determined" },
  within_tolerance: { icon: "✓", label: "Within tolerance" },
  degraded: { icon: "◆", label: "Degraded" },
  unaffected: { icon: "○", label: "Unaffected" },
};

/** Status is always an icon and a label, never colour alone. */
function OutcomeBadge(props: { status: OutcomeStatus }) {
  const { icon, label } = outcomeText[props.status];
  return (
    <span className={`badge outcome-${props.status}`}>
      <span aria-hidden="true">{icon}</span>
      {label}
    </span>
  );
}

type Open =
  | { kind: "edit"; scenario: Scenario | null }
  | { kind: "record"; scenario: Scenario }
  | { kind: "archive"; scenario: Scenario }
  | { kind: "remediate"; subject: RemediationSubject };

export function Scenarios() {
  const { live, can } = useApp();
  const [archived, setArchived] = useState(false);
  const scenarios = useLoad<{ scenarios: Scenario[] }>(`/v1/scenarios${archived ? "?include_archived=true" : ""}`);
  const remediations = useLoad<{ remediations: Remediation[] }>("/v1/remediations");
  const [open, setOpen] = useState<Open | null>(null);
  // Bumped after a test is recorded so the scenario's card shows it.
  const [recorded, setRecorded] = useState<{ scenarioId: string; testId: string } | null>(null);
  const canAct = live && can("editor");
  const list = scenarios.data?.scenarios ?? [];
  const untested = list.filter((s) => !s.archived_at && !s.last_test).length;

  return (
    <>
      <div className="page-head page-head-row">
        <div>
          <h1>Scenario testing</h1>
          <p className="muted">
            Severe but plausible scenarios, run against the map to see which important business services would stay within
            their impact tolerance.
          </p>
        </div>
        {canAct && (
          <button className="button primary" onClick={() => setOpen({ kind: "edit", scenario: null })}>
            New scenario
          </button>
        )}
      </div>
      <div className="toolbar">
        <label className="check">
          <input type="checkbox" checked={archived} onChange={(e) => setArchived(e.target.checked)} />
          Show archived
        </label>
        <span className="spacer" />
        {scenarios.data && (
          <span className="muted">
            {list.length} {list.length === 1 ? "scenario" : "scenarios"}
            {untested > 0 && `, ${untested} not yet tested`}
          </span>
        )}
      </div>
      <LoadState loading={scenarios.loading && !scenarios.data} error={scenarios.error} />
      {scenarios.data && list.length === 0 && (
        <p className="card">No scenarios yet. Add one here, or include a scenario library in an import.</p>
      )}
      {list.map((scenario) => (
        <ScenarioCard
          key={scenario.id}
          scenario={scenario}
          canAct={canAct}
          actions={remediations.data?.remediations ?? []}
          showTest={recorded?.scenarioId === scenario.id ? recorded.testId : null}
          onOpen={setOpen}
        />
      ))}

      {open?.kind === "edit" && (
        <ScenarioDialog scenario={open.scenario} onClose={() => setOpen(null)} onDone={scenarios.reload} />
      )}
      {open?.kind === "record" && (
        <RecordDialog
          scenario={open.scenario}
          onClose={() => setOpen(null)}
          onDone={(testId) => {
            setRecorded({ scenarioId: open.scenario.id, testId });
            scenarios.reload();
          }}
        />
      )}
      {open?.kind === "archive" && (
        <ArchiveDialog scenario={open.scenario} onClose={() => setOpen(null)} onDone={scenarios.reload} />
      )}
      {open?.kind === "remediate" && (
        <PlanRemediationDialog subject={open.subject} onClose={() => setOpen(null)} onDone={remediations.reload} />
      )}
    </>
  );
}

type View = { kind: "dry"; at: string; result: SimulationResult } | { kind: "test"; id: string } | { kind: "history" };

function ScenarioCard(props: {
  scenario: Scenario;
  canAct: boolean;
  actions: Remediation[];
  showTest: string | null;
  onOpen: (open: Open) => void;
}) {
  const { scenario, canAct } = props;
  const { session, validAt } = useApp();
  const [view, setView] = useState<View | null>(null);
  const [shownRecorded, setShownRecorded] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // A test recorded just now opens straight away.
  if (props.showTest && props.showTest !== shownRecorded) {
    setShownRecorded(props.showTest);
    setView({ kind: "test", id: props.showTest });
  }
  const last = scenario.last_test;
  const isArchived = Boolean(scenario.archived_at);

  const simulate = async () => {
    setBusy(true);
    setError(null);
    try {
      const sim = await request<SimulationResponse>(session, at(`/v1/scenarios/${scenario.id}/simulate`, validAt), {
        method: "POST",
      });
      setView({ kind: "dry", at: sim.valid_at, result: sim.result });
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <article className="card finding scenario">
      <div className="finding-head">
        <span className="badge">{humanise(scenario.category)}</span>
        <h2>{scenario.name}</h2>
        {isArchived && <span className="badge">Archived</span>}
        <span className="spacer" />
        <span className="row-actions">
          <button className="button small" onClick={() => void simulate()} disabled={busy}>
            {busy ? "Running…" : "Simulate"}
          </button>
          {canAct && !isArchived && (
            <>
              <button className="button small" onClick={() => props.onOpen({ kind: "record", scenario })}>
                Record test
              </button>
              <button className="button small" onClick={() => props.onOpen({ kind: "edit", scenario })}>
                Edit
              </button>
              <button className="button small" onClick={() => props.onOpen({ kind: "archive", scenario })}>
                Archive
              </button>
            </>
          )}
        </span>
      </div>
      {scenario.description && <p>{scenario.description}</p>}
      <p>
        <span className="muted">Fails together:</span>{" "}
        {scenario.entities.map((e, i) => (
          <span key={e.id}>
            {i > 0 && ", "}
            <a href={`#/map/${e.id}`}>{e.name}</a>
          </span>
        ))}
        {scenario.missing_entities > 0 && (
          <span className="error"> · {scenario.missing_entities} no longer in the map</span>
        )}
        <span className="muted">
          {" "}
          ·{" "}
          {scenario.assumed_outage_seconds !== undefined
            ? `assumed down for ${formatDuration(scenario.assumed_outage_seconds)}`
            : "down for each one's own recovery time"}
        </span>
      </p>
      <p>
        <span className="muted">Last test:</span>{" "}
        {last ? (
          <>
            <OutcomeBadge status={last.worst_status} />{" "}
            <button className="link" onClick={() => setView({ kind: "test", id: last.id })}>
              {testTypes[last.test_type]}, {formatDateTime(last.performed_at)}
            </button>{" "}
            <span className="muted">by {last.performed_by}</span>
            {last.scenario_revision !== scenario.revision && (
              <span className="muted"> · the scenario has changed since</span>
            )}{" "}
            ·{" "}
            <button className="link" onClick={() => setView({ kind: "history" })}>
              All tests
            </button>
          </>
        ) : (
          <span>Not tested</span>
        )}
      </p>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {view && (
        <div className="scenario-view">
          <div className="scenario-view-head">
            {view.kind === "dry" && (
              <strong>Simulation against the map at {formatDateTime(view.at)}. Not recorded.</strong>
            )}
            {view.kind === "history" && <strong>Test history</strong>}
            {view.kind === "test" && <strong>Recorded test</strong>}
            <span className="spacer" />
            <button className="link" onClick={() => setView(null)}>
              Close
            </button>
          </div>
          {view.kind === "dry" && <Outcomes result={view.result} />}
          {view.kind === "history" && <History scenarioId={scenario.id} onPick={(id) => setView({ kind: "test", id })} />}
          {view.kind === "test" && <TestRecord id={view.id} canAct={canAct} actions={props.actions} onOpen={props.onOpen} />}
        </div>
      )}
    </article>
  );
}

function Outcomes(props: {
  result: SimulationResult;
  /** Offered against services that breach, when the result is a recorded test. */
  remediate?: (serviceId: string, serviceName: string) => void;
}) {
  const { result } = props;
  if (result.failed.length === 0) return <p className="muted">None of the scenario's entities were in the map at this time.</p>;
  if (result.outcomes.length === 0) {
    return <p className="muted">No approved important business service depends on anything in this scenario.</p>;
  }
  return (
    <table className="table outcomes">
      <thead>
        <tr>
          <th>Important business service</th>
          <th>Outcome</th>
          <th>Disruption</th>
          <th>Tolerance</th>
          <th>How it is reached</th>
          {props.remediate && <th className="narrow" />}
        </tr>
      </thead>
      <tbody>
        {result.outcomes.map((o) => (
          <tr key={o.service_id}>
            <td>
              <a href={`#/map/${o.service_id}`}>{o.service_name}</a>
              {o.customer_segments.length > 0 && <div className="muted">{o.customer_segments.join(", ")}</div>}
            </td>
            <td className="nowrap">
              <OutcomeBadge status={o.status} />
            </td>
            <td className="nowrap">
              {o.disruption_seconds !== undefined ? formatDuration(o.disruption_seconds) : o.status === "undetermined" ? "Unknown" : "—"}
            </td>
            <td className="nowrap">{o.tolerance_seconds !== undefined ? formatDuration(o.tolerance_seconds) : "Not set"}</td>
            <td>
              {o.path.length > 1 && <div className="finding-path">{o.path.map((s) => s.name).join(" → ")}</div>}
              {o.notes.map((note) => (
                <div className="muted" key={note}>
                  {note}
                </div>
              ))}
            </td>
            {props.remediate && (
              <td className="narrow">
                {(o.status === "breach" || o.status === "undetermined") && (
                  <button className="button small" onClick={() => props.remediate!(o.service_id, o.service_name)}>
                    Plan remediation
                  </button>
                )}
              </td>
            )}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function History(props: { scenarioId: string; onPick: (id: string) => void }) {
  const tests = useLoad<{ tests: ScenarioTestSummary[] }>(`/v1/scenario-tests?scenario_id=${props.scenarioId}`);
  return (
    <>
      <LoadState loading={tests.loading && !tests.data} error={tests.error} />
      {tests.data && tests.data.tests.length === 0 && <p className="muted">No tests at this time.</p>}
      {tests.data && tests.data.tests.length > 0 && (
        <table className="table">
          <thead>
            <tr>
              <th>Performed</th>
              <th>Type</th>
              <th>By</th>
              <th>Worst outcome</th>
            </tr>
          </thead>
          <tbody>
            {tests.data.tests.map((t) => (
              <tr key={t.id}>
                <td>
                  <button className="link" onClick={() => props.onPick(t.id)}>
                    {formatDateTime(t.performed_at)}
                  </button>
                </td>
                <td>{testTypes[t.test_type]}</td>
                <td>{t.performed_by}</td>
                <td>
                  <OutcomeBadge status={t.worst_status} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </>
  );
}

function TestRecord(props: { id: string; canAct: boolean; actions: Remediation[]; onOpen: (open: Open) => void }) {
  const test = useLoad<ScenarioTest>(`/v1/scenario-tests/${props.id}`);
  const t = test.data;
  const actions = props.actions.filter((a) => a.subject_type === "scenario_test" && a.subject_ref === props.id);
  return (
    <>
      <LoadState loading={test.loading && !t} error={test.error} />
      {t && (
        <>
          <p className="muted">
            {testTypes[t.test_type]} by {t.performed_by}, {formatDateTime(t.performed_at)}, against the map at{" "}
            {formatDateTime(t.valid_at)} (scenario revision {t.scenario_revision}). This record cannot be changed.
          </p>
          {t.test_type !== "simulation" && (
            <p className="muted">
              The outcomes below are what the map predicted at the time. What the exercise found is in the notes.
            </p>
          )}
          <Outcomes
            result={t.result}
            remediate={
              props.canAct
                ? (serviceId, serviceName) =>
                    props.onOpen({
                      kind: "remediate",
                      subject: { type: "scenario_test", ref: t.id, title: t.scenario_name, serviceId, serviceName },
                    })
                : undefined
            }
          />
          {t.notes && (
            <p>
              <span className="muted">Notes:</span> {t.notes}
            </p>
          )}
          {t.evidence_uri && (
            <p>
              <span className="muted">Evidence:</span> {t.evidence_uri}
            </p>
          )}
          {actions.length > 0 && (
            <>
              <p className="muted">Remediation</p>
              <ActionList actions={actions} />
            </>
          )}
        </>
      )}
    </>
  );
}

function RecordDialog(props: { scenario: Scenario; onClose: () => void; onDone: (testId: string) => void }) {
  const { session } = useApp();
  const [type, setType] = useState<TestType>("simulation");
  const [notes, setNotes] = useState("");
  const [evidence, setEvidence] = useState("");
  const exercise = type !== "simulation";
  return (
    <Dialog
      title={`Record a test: ${props.scenario.name}`}
      submitLabel="Record test"
      onClose={props.onClose}
      onSubmit={async () => {
        const { id } = await request<{ id: string }>(session, `/v1/scenarios/${props.scenario.id}/tests`, {
          method: "POST",
          body: { test_type: type, notes, evidence_uri: evidence },
        });
        props.onDone(id);
      }}
    >
      <p>
        The scenario is run against the map as it is now and the result is kept as evidence. A recorded test cannot be changed
        or removed.
      </p>
      <Field label="Type of test">
        <select value={type} onChange={(e) => setType(e.target.value as TestType)}>
          {(Object.keys(testTypes) as TestType[]).map((t) => (
            <option key={t} value={t}>
              {testTypes[t]}
            </option>
          ))}
        </select>
      </Field>
      <Field
        label={exercise ? "What the exercise found" : "Notes (optional)"}
        hint={exercise ? "Who took part, what happened, and where it differed from what the map predicts." : undefined}
      >
        <textarea value={notes} onChange={(e) => setNotes(e.target.value)} rows={4} required={exercise} />
      </Field>
      <Field label="Evidence link (optional)">
        <input type="url" value={evidence} onChange={(e) => setEvidence(e.target.value)} placeholder="https://" />
      </Field>
    </Dialog>
  );
}

function ArchiveDialog(props: { scenario: Scenario; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  return (
    <Dialog
      title={`Archive: ${props.scenario.name}`}
      submitLabel="Archive"
      danger
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, `/v1/scenarios/${props.scenario.id}/archive`, { method: "POST" });
        props.onDone();
      }}
    >
      <p>The scenario leaves the library and can no longer be tested. Its recorded tests are kept.</p>
    </Dialog>
  );
}

function ScenarioDialog(props: { scenario: Scenario | null; onClose: () => void; onDone: () => void }) {
  const { session, taxonomy } = useApp();
  const { scenario } = props;
  const graph = useLoad<GraphResponse>("/v1/graph");
  const [name, setName] = useState(scenario?.name ?? "");
  const [category, setCategory] = useState(scenario?.category ?? categories[0]!);
  const [description, setDescription] = useState(scenario?.description ?? "");
  const [hours, setHours] = useState(
    scenario?.assumed_outage_seconds !== undefined ? String(scenario.assumed_outage_seconds / 3600) : "",
  );
  const [selected, setSelected] = useState<string[]>(scenario?.entity_ids ?? []);
  const [search, setSearch] = useState("");

  const kindLabel = (code: string) => taxonomy.entity_kinds.find((k) => k.code === code)?.label ?? humanise(code);
  const entities = useMemo(
    () => [...(graph.data?.entities ?? [])].sort((a, b) => a.name.localeCompare(b.name)),
    [graph.data],
  );
  const names = new Map(entities.map((e) => [e.id, e.name]));
  const query = search.trim().toLowerCase();
  const matches = entities.filter(
    (e) => !query || e.name.toLowerCase().includes(query) || kindLabel(e.kind).toLowerCase().includes(query),
  );
  const toggle = (id: string) => setSelected((ids) => (ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id]));

  return (
    <Dialog
      title={scenario ? `Edit scenario: ${scenario.name}` : "New scenario"}
      submitLabel={scenario ? "Save" : "Create scenario"}
      onClose={props.onClose}
      onSubmit={async () => {
        if (selected.length === 0) throw new Error("Choose at least one thing that fails.");
        const outage = hours.trim() === "" ? undefined : Number(hours) * 3600;
        if (outage !== undefined && !(outage > 0)) throw new Error("The assumed outage must be more than zero.");
        await request(session, scenario ? `/v1/scenarios/${scenario.id}` : "/v1/scenarios", {
          method: scenario ? "PUT" : "POST",
          body: { name, category, description, entity_ids: selected, assumed_outage_seconds: outage },
        });
        props.onDone();
      }}
    >
      <Field label="Name">
        <input value={name} onChange={(e) => setName(e.target.value)} required maxLength={200} autoFocus />
      </Field>
      <Field label="Category">
        <select value={category} onChange={(e) => setCategory(e.target.value)}>
          {categories.map((c) => (
            <option key={c} value={c}>
              {humanise(c)}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Description" hint="Why this is severe but plausible for the firm.">
        <textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={3} />
      </Field>
      <Field
        label="Assumed outage in hours (optional)"
        hint="How long everything in the scenario stays down. Leave empty to use each one's own recovery time."
      >
        <input type="number" min="0" step="any" value={hours} onChange={(e) => setHours(e.target.value)} />
      </Field>
      <fieldset className="choices picker">
        <legend>What fails together ({selected.length} chosen)</legend>
        {selected.length > 0 && (
          <p className="picked">
            {selected.map((id) => (
              <button type="button" key={id} className="chip" onClick={() => toggle(id)} title="Remove">
                {names.get(id) ?? "No longer in the map"} <span aria-hidden="true">×</span>
              </button>
            ))}
          </p>
        )}
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Search the map by name or kind"
          aria-label="Search the map"
        />
        <LoadState loading={graph.loading && !graph.data} error={graph.error} />
        <div className="picker-list">
          {matches.map((e) => (
            <label key={e.id} className="check">
              <input type="checkbox" checked={selected.includes(e.id)} onChange={() => toggle(e.id)} />
              {e.name} <span className="muted">· {kindLabel(e.kind)}</span>
            </label>
          ))}
          {graph.data && matches.length === 0 && <p className="muted">Nothing in the map matches.</p>}
        </div>
      </fieldset>
    </Dialog>
  );
}
