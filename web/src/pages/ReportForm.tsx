import { useState } from "react";
import { download, request, useApp } from "../api";
import { humanise } from "../format";
import type { NotificationPhase, ReportForm, ReportFormField } from "../types";

const phases: NotificationPhase[] = ["initial", "intermediate", "final"];

const stateText: Record<ReportFormField["state"], { icon: string; label: string }> = {
  filled: { icon: "✓", label: "From the record" },
  suggested: { icon: "◔", label: "Suggested: confirm" },
  to_complete: { icon: "○", label: "To complete" },
  not_applicable: { icon: "–", label: "Not asked" },
};

/** The regulators' report form, completed as far as the incident record allows. */
export function ReportFormPanel(props: { incidentId: string }) {
  const { session } = useApp();
  const [form, setForm] = useState<ReportForm | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [onlyOpen, setOnlyOpen] = useState(false);
  const path = (phase: NotificationPhase, format: string) => `/v1/incidents/${props.incidentId}/report-form?phase=${phase}&format=${format}`;
  const load = async (phase: NotificationPhase) => {
    setError(null);
    try {
      setForm(await request<ReportForm>(session, path(phase, "json"), { method: "POST" }));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };
  const fields = (form?.fields ?? []).filter((f) => !onlyOpen || (f.state === "to_complete" && f.requirement === "required") || f.state === "suggested");

  return (
    <div className="report-form">
      <h3>Report form</h3>
      <p className="muted">
        The 43 fields of the regulators' operational incident report, filled from this record where it holds the answer. What each phase
        requires follows the published reporting fields document.
      </p>
      <p className="row-actions">
        {phases.map((phase) => (
          <button key={phase} className="button small" aria-pressed={form?.phase === phase} onClick={() => void load(phase)}>
            {humanise(phase)} phase
          </button>
        ))}
      </p>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {form && (
        <>
          <div className="toolbar">
            <span role="status">
              <strong>{form.outstanding}</strong> required {form.outstanding === 1 ? "field" : "fields"} still to complete for the {form.phase} phase.
            </span>
            <span className="spacer" />
            <label className="check">
              <input type="checkbox" checked={onlyOpen} onChange={(e) => setOnlyOpen(e.target.checked)} />
              Only what needs a person
            </label>
            <button className="button small" onClick={() => void download(session, path(form.phase, "csv")).catch((e) => setError(String(e)))}>
              Download CSV
            </button>
          </div>
          <table className="table report-form-table">
            <thead>
              <tr>
                <th className="narrow">No.</th>
                <th>Field</th>
                <th>This phase</th>
                <th>Value</th>
                <th>State</th>
              </tr>
            </thead>
            <tbody>
              {fields.map((f) => (
                <tr key={f.number} className={f.state === "not_applicable" ? "not-asked" : undefined}>
                  <td className="narrow">{f.number}</td>
                  <td>
                    {f.name}
                    <div className="muted">{f.section}</div>
                  </td>
                  <td className="nowrap">{humanise(f.requirement)}</td>
                  <td>
                    {f.value && <div className="form-value">{f.value}</div>}
                    {f.note && <div className="muted">{f.note}</div>}
                  </td>
                  <td className="nowrap">
                    <span className={`badge form-${f.state}`}>
                      <span aria-hidden="true">{stateText[f.state].icon}</span>
                      {stateText[f.state].label}
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </div>
  );
}
