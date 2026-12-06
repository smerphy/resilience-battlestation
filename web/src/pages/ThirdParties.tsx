import { Fragment, useState, type ReactNode } from "react";
import { at, download, request, useApp, useLoad } from "../api";
import { Dialog, Field, LevelIcon, LoadState } from "../components";
import { formatDate, humanise } from "../format";
import type {
  Arrangement,
  ArrangementDetail,
  ExportCheck,
  FirmProfile,
  Outcome,
  ProviderRow,
  RegisterGap,
  Severity,
  ThirdParties as Register,
  ThirdPartyReference,
} from "../types";

const severityText: Record<Severity, { icon: string; label: string }> = {
  critical: { icon: "!", label: "Critical" },
  high: { icon: "▲", label: "High" },
  medium: { icon: "◆", label: "Medium" },
  low: { icon: "○", label: "Low" },
};

/** Severity is always an icon and a label, never colour alone. */
function SeverityBadge(props: { severity: Severity }) {
  const { icon, label } = severityText[props.severity];
  return (
    <span className={`badge severity-${props.severity}`}>
      <span aria-hidden="true">{icon}</span>
      {label}
    </span>
  );
}

const blank: ArrangementDetail = {
  title: "",
  description: "",
  arrangement_type: "standalone",
  overarching_reference: "",
  outsourcing: false,
  intragroup: false,
  ict_service: false,
  ict_service_type: "",
  material: false,
  materiality_rationale: "",
  last_assessed: "",
  start_date: "",
  end_date: "",
  next_review: "",
  notice_days_firm: null,
  notice_days_provider: null,
  governing_law_country: "GB",
  service_countries: ["GB"],
  stores_data: false,
  data_countries: [],
  data_sensitivity: "not_assessed",
  reliance: "not_assessed",
  substitutability: "not_assessed",
  substitutability_note: "",
  alternative_providers: "not_assessed",
  alternative_provider_names: "",
  reintegration: "not_assessed",
  discontinuation_impact: "not_assessed",
  exit_plan: "none",
  exit_plan_tested_on: "",
  last_audit: "",
  annual_cost: null,
  currency: "GBP",
  owner: "",
  status: "active",
  termination_reason: "",
  service_type: "",
  cloud_deployment: "non_cloud",
  service_start_date: "",
  materiality_reasons: [],
  function_category: "",
  core_to_service: false,
  risk_assessment_date: "",
  risk_assessment_outcome: "not_done",
  risk_assessment_note: "",
  audit_outcome: "not_done",
  financial_dd_date: "",
  financial_dd_outcome: "not_done",
  cyber_dd_date: "",
  cyber_dd_outcome: "not_done",
  compliant: false,
  compliance_note: "",
  smf_signed_off: false,
  governance_committee: "",
  governance_approved: "",
};

const exitPlanText: Record<ArrangementDetail["exit_plan"], string> = { none: "No exit plan", documented: "Exit plan documented", tested: "Exit plan tested" };

function Select<T extends string>(props: { value: T; options: readonly T[]; labels?: Partial<Record<T, string>>; onChange: (v: T) => void }) {
  return (
    <select value={props.value} onChange={(e) => props.onChange(e.target.value as T)}>
      {props.options.map((o) => (
        <option key={o} value={o}>
          {props.labels?.[o] ?? (o === "" ? "Not set" : humanise(o))}
        </option>
      ))}
    </select>
  );
}

function Check(props: { label: string; checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <label className="check">
      <input type="checkbox" checked={props.checked} onChange={(e) => props.onChange(e.target.checked)} />
      {props.label}
    </label>
  );
}

/** Countries are entered as two-letter codes separated by commas. */
function CountryCodes(props: { value: string[]; onChange: (v: string[]) => void; required?: boolean }) {
  const [text, setText] = useState(props.value.join(", "));
  return (
    <input
      value={text}
      required={props.required}
      placeholder="GB, IE"
      pattern="\s*[A-Za-z]{2}(\s*,\s*[A-Za-z]{2})*\s*"
      onChange={(e) => {
        setText(e.target.value);
        props.onChange(
          e.target.value
            .split(",")
            .map((c) => c.trim().toUpperCase())
            .filter(Boolean),
        );
      }}
    />
  );
}

function Assessment(props: {
  label: string;
  date: string;
  outcome: Outcome;
  onChange: (date: string, outcome: Outcome) => void;
}) {
  return (
    <div className="form-row">
      <Field label={`${props.label}: date`}>
        <input
          type="date"
          value={props.date}
          onChange={(e) => props.onChange(e.target.value, e.target.value ? (props.outcome === "not_done" ? "ongoing" : props.outcome) : "not_done")}
        />
      </Field>
      <Field label="Outcome">
        <Select
          value={props.outcome}
          options={props.date ? (["satisfactory", "non_satisfactory", "ongoing"] as const) : (["not_done"] as const)}
          labels={{ non_satisfactory: "Not satisfactory" }}
          onChange={(v) => props.onChange(props.date, v)}
        />
      </Field>
    </div>
  );
}

function ArrangementDialog(props: {
  provider: ProviderRow;
  arrangement: Arrangement | null;
  reference: ThirdPartyReference;
  onClose: () => void;
  onDone: () => void;
}) {
  const { session } = useApp();
  const existing = props.arrangement;
  const [reference, setReference] = useState(existing?.reference ?? "");
  const [d, setD] = useState<ArrangementDetail>(existing ? { ...existing } : blank);
  const set = <K extends keyof ArrangementDetail>(key: K, value: ArrangementDetail[K]) => setD((prev) => ({ ...prev, [key]: value }));
  const number = (raw: string) => (raw === "" ? null : Number(raw));
  const toggleReason = (reason: string, on: boolean) =>
    set("materiality_reasons", on ? [...d.materiality_reasons, reason] : d.materiality_reasons.filter((r) => r !== reason));

  return (
    <Dialog
      wide
      title={existing ? `Arrangement ${existing.reference}` : `New arrangement with ${props.provider.name}`}
      submitLabel={existing ? "Save" : "Add to the register"}
      onClose={props.onClose}
      onSubmit={async () => {
        if (existing) {
          await request(session, `/v1/arrangements/${existing.id}`, { method: "PUT", body: d });
        } else {
          await request(session, "/v1/arrangements", { method: "POST", body: { ...d, reference, provider_entity_id: props.provider.id } });
        }
        props.onDone();
      }}
    >
      <fieldset className="form-section">
        <legend>The contract</legend>
        <div className="form-row">
          <Field label="Reference" hint="The firm's own contract reference. It cannot be changed later.">
            <input value={reference} onChange={(e) => setReference(e.target.value)} required disabled={!!existing} maxLength={64} autoFocus={!existing} />
          </Field>
          <Field label="Owner" hint="The person or role accountable for the arrangement.">
            <input value={d.owner} onChange={(e) => set("owner", e.target.value)} required maxLength={200} />
          </Field>
        </div>
        <Field label="What is provided">
          <input value={d.title} onChange={(e) => set("title", e.target.value)} required maxLength={300} />
        </Field>
        <Field label="Description (optional)">
          <textarea value={d.description} onChange={(e) => set("description", e.target.value)} rows={2} />
        </Field>
        <div className="form-row">
          <Field label="Contract start">
            <input type="date" value={d.start_date} onChange={(e) => set("start_date", e.target.value)} required />
          </Field>
          <Field label="Service start (optional)">
            <input type="date" value={d.service_start_date} onChange={(e) => set("service_start_date", e.target.value)} />
          </Field>
          <Field label="End or renewal" hint="Leave empty if it runs until notice.">
            <input type="date" value={d.end_date} onChange={(e) => set("end_date", e.target.value)} />
          </Field>
          <Field label="Next review">
            <input type="date" value={d.next_review} onChange={(e) => set("next_review", e.target.value)} />
          </Field>
        </div>
        <div className="form-row">
          <Field label="Notice the firm must give (days)">
            <input type="number" min={0} value={d.notice_days_firm ?? ""} onChange={(e) => set("notice_days_firm", number(e.target.value))} />
          </Field>
          <Field label="Notice the provider must give (days)">
            <input type="number" min={0} value={d.notice_days_provider ?? ""} onChange={(e) => set("notice_days_provider", number(e.target.value))} />
          </Field>
          <Field label="Annual cost">
            <input type="number" min={0} step="any" value={d.annual_cost ?? ""} onChange={(e) => set("annual_cost", number(e.target.value))} />
          </Field>
          <Field label="Currency">
            <input value={d.currency} onChange={(e) => set("currency", e.target.value.toUpperCase())} pattern="[A-Za-z]{3}" maxLength={3} required />
          </Field>
        </div>
        <div className="form-row">
          <Field label="Kind of contract">
            <Select value={d.arrangement_type} options={["standalone", "overarching", "subsequent"] as const} onChange={(v) => set("arrangement_type", v)} />
          </Field>
          {d.arrangement_type === "subsequent" && (
            <Field label="Overarching contract reference">
              <input value={d.overarching_reference} onChange={(e) => set("overarching_reference", e.target.value)} required />
            </Field>
          )}
          <Field label="Governing law" hint="Two-letter country code.">
            <input
              value={d.governing_law_country}
              onChange={(e) => set("governing_law_country", e.target.value.toUpperCase())}
              pattern="[A-Za-z]{2}"
              maxLength={2}
              list="country-codes"
            />
          </Field>
        </div>
        <div className="checks">
          <Check label="Outsourcing" checked={d.outsourcing} onChange={(v) => set("outsourcing", v)} />
          <Check label="Provider is in the firm's group" checked={d.intragroup} onChange={(v) => set("intragroup", v)} />
        </div>
      </fieldset>

      <fieldset className="form-section">
        <legend>The service</legend>
        <div className="form-row">
          <Field label="Type of service" hint="From the UK register's list.">
            <Select value={d.service_type} options={["", ...props.reference.service_types]} onChange={(v) => set("service_type", v)} />
          </Field>
          <Field label="Function it supports" hint="From the UK register's list.">
            <Select value={d.function_category} options={["", ...props.reference.function_categories]} onChange={(v) => set("function_category", v)} />
          </Field>
          <Field label="Cloud deployment">
            <Select value={d.cloud_deployment} options={["non_cloud", "public", "private", "hybrid"] as const} labels={{ non_cloud: "Not cloud" }} onChange={(v) => set("cloud_deployment", v)} />
          </Field>
        </div>
        <div className="checks">
          <Check label="An ICT service" checked={d.ict_service} onChange={(v) => set("ict_service", v)} />
          <Check label="Supports a core element of the services that rely on it" checked={d.core_to_service} onChange={(v) => set("core_to_service", v)} />
          <Check label="The provider stores the firm's data" checked={d.stores_data} onChange={(v) => set("stores_data", v)} />
        </div>
        <div className="form-row">
          {d.ict_service && (
            <Field label="Type of ICT service" hint="From the DORA register's list.">
              <select value={d.ict_service_type} onChange={(e) => set("ict_service_type", e.target.value)} required>
                <option value="">Choose…</option>
                {props.reference.ict_service_types.map((t) => (
                  <option key={t.code} value={t.code}>
                    {t.code} {t.label}
                  </option>
                ))}
              </select>
            </Field>
          )}
          <Field label="Countries the service is delivered from" hint="Two-letter codes, separated by commas.">
            <CountryCodes value={d.service_countries} onChange={(v) => set("service_countries", v)} />
          </Field>
          {d.stores_data && (
            <>
              <Field label="Countries where the data is held">
                <CountryCodes value={d.data_countries} onChange={(v) => set("data_countries", v)} />
              </Field>
              <Field label="Sensitivity of the data">
                <Select value={d.data_sensitivity} options={["not_assessed", "low", "medium", "high"] as const} onChange={(v) => set("data_sensitivity", v)} />
              </Field>
            </>
          )}
        </div>
      </fieldset>

      <fieldset className="form-section">
        <legend>Materiality</legend>
        <div className="checks">
          <Check label="The firm judges this arrangement material" checked={d.material} onChange={(v) => set("material", v)} />
        </div>
        {d.material && (
          <>
            <Field label="Why it is material">
              <textarea value={d.materiality_rationale} onChange={(e) => set("materiality_rationale", e.target.value)} rows={2} required />
            </Field>
            <div className="field">
              <span className="field-label">Reasons, from the UK register's list</span>
              <div className="checks column">
                {props.reference.materiality_reasons.map((reason) => (
                  <Check key={reason} label={reason} checked={d.materiality_reasons.includes(reason)} onChange={(v) => toggleReason(reason, v)} />
                ))}
              </div>
            </div>
          </>
        )}
        <div className="form-row">
          <Field label="Materiality last assessed">
            <input type="date" value={d.last_assessed} onChange={(e) => set("last_assessed", e.target.value)} />
          </Field>
          <Field label="Reliance on the service">
            <Select value={d.reliance} options={["not_assessed", "not_significant", "low", "material", "full"] as const} onChange={(v) => set("reliance", v)} />
          </Field>
        </div>
      </fieldset>

      <fieldset className="form-section">
        <legend>Leaving the provider</legend>
        <div className="form-row">
          <Field label="Substitutability">
            <Select
              value={d.substitutability}
              options={["not_assessed", "easy", "medium", "highly_complex", "not_substitutable"] as const}
              labels={{ easy: "Easily substitutable", medium: "Medium complexity" }}
              onChange={(v) => set("substitutability", v)}
            />
          </Field>
          <Field label="Alternative providers identified">
            <Select value={d.alternative_providers} options={["not_assessed", "yes", "no"] as const} onChange={(v) => set("alternative_providers", v)} />
          </Field>
          <Field label="Bringing it back in house">
            <Select value={d.reintegration} options={["not_assessed", "easy", "difficult", "highly_complex", "impossible"] as const} onChange={(v) => set("reintegration", v)} />
          </Field>
          <Field label="Impact of discontinuing">
            <Select value={d.discontinuation_impact} options={["not_assessed", "low", "medium", "high"] as const} onChange={(v) => set("discontinuation_impact", v)} />
          </Field>
        </div>
        <div className="form-row">
          <Field label="Exit plan">
            <Select value={d.exit_plan} options={["none", "documented", "tested"] as const} labels={exitPlanText} onChange={(v) => set("exit_plan", v)} />
          </Field>
          {d.exit_plan === "tested" && (
            <Field label="Exit plan tested on">
              <input type="date" value={d.exit_plan_tested_on} onChange={(e) => set("exit_plan_tested_on", e.target.value)} />
            </Field>
          )}
          {d.alternative_providers === "yes" && (
            <Field label="Alternatives">
              <input value={d.alternative_provider_names} onChange={(e) => set("alternative_provider_names", e.target.value)} />
            </Field>
          )}
        </div>
        <Field label="Notes on substitutability (optional)">
          <textarea value={d.substitutability_note} onChange={(e) => set("substitutability_note", e.target.value)} rows={2} />
        </Field>
      </fieldset>

      <fieldset className="form-section">
        <legend>Assurance and governance</legend>
        <Assessment
          label="Risk assessment"
          date={d.risk_assessment_date}
          outcome={d.risk_assessment_outcome}
          onChange={(date, outcome) => setD((p) => ({ ...p, risk_assessment_date: date, risk_assessment_outcome: outcome }))}
        />
        <Assessment label="Audit" date={d.last_audit} outcome={d.audit_outcome} onChange={(date, outcome) => setD((p) => ({ ...p, last_audit: date, audit_outcome: outcome }))} />
        <Assessment
          label="Financial due diligence"
          date={d.financial_dd_date}
          outcome={d.financial_dd_outcome}
          onChange={(date, outcome) => setD((p) => ({ ...p, financial_dd_date: date, financial_dd_outcome: outcome }))}
        />
        <Assessment
          label="Cyber due diligence"
          date={d.cyber_dd_date}
          outcome={d.cyber_dd_outcome}
          onChange={(date, outcome) => setD((p) => ({ ...p, cyber_dd_date: date, cyber_dd_outcome: outcome }))}
        />
        <Field label="Risk assessment commentary (optional)">
          <textarea value={d.risk_assessment_note} onChange={(e) => set("risk_assessment_note", e.target.value)} rows={2} />
        </Field>
        <div className="checks">
          <Check label="Meets the rules that apply to it" checked={d.compliant} onChange={(v) => set("compliant", v)} />
          <Check label="Signed off by a senior manager" checked={d.smf_signed_off} onChange={(v) => set("smf_signed_off", v)} />
        </div>
        <Field label={d.compliant ? "How assurance is obtained" : "The gaps, and when and how they will be resolved"}>
          <textarea value={d.compliance_note} onChange={(e) => set("compliance_note", e.target.value)} rows={2} />
        </Field>
        <div className="form-row">
          {!d.smf_signed_off && (
            <Field label="Committee that reviewed it">
              <input value={d.governance_committee} onChange={(e) => set("governance_committee", e.target.value)} />
            </Field>
          )}
          <Field label="Date of governance approval">
            <input type="date" value={d.governance_approved} onChange={(e) => set("governance_approved", e.target.value)} />
          </Field>
        </div>
      </fieldset>

      {existing && (
        <fieldset className="form-section">
          <legend>Status</legend>
          <div className="form-row">
            <Field label="Status">
              <Select value={d.status} options={["active", "terminated"] as const} onChange={(v) => set("status", v)} />
            </Field>
            {d.status === "terminated" && (
              <Field label="Why it was terminated">
                <input value={d.termination_reason} onChange={(e) => set("termination_reason", e.target.value)} required />
              </Field>
            )}
          </div>
        </fieldset>
      )}
      <datalist id="country-codes">
        {props.reference.countries.map((c) => (
          <option key={c.code} value={c.code}>
            {c.name}
          </option>
        ))}
      </datalist>
    </Dialog>
  );
}

function FirmDialog(props: { firm: FirmProfile; reference: ThirdPartyReference; onClose: () => void; onDone: () => void }) {
  const { session } = useApp();
  const [f, setF] = useState<FirmProfile>(props.firm);
  const set = <K extends keyof FirmProfile>(key: K, value: FirmProfile[K]) => setF((prev) => ({ ...prev, [key]: value }));
  return (
    <Dialog
      title="The firm, as it appears in returns"
      submitLabel="Save"
      onClose={props.onClose}
      onSubmit={async () => {
        await request(session, "/v1/firm-profile", { method: "PUT", body: f });
        props.onDone();
      }}
    >
      <Field label="Legal name">
        <input value={f.legal_name} onChange={(e) => set("legal_name", e.target.value)} required />
      </Field>
      <div className="form-row">
        <Field label="Firm Reference Number">
          <input value={f.frn} onChange={(e) => set("frn", e.target.value)} pattern="[0-9]{6,7}" />
        </Field>
        <Field label="Group holding company FRN">
          <input value={f.group_frn} onChange={(e) => set("group_frn", e.target.value)} pattern="[0-9]{6,7}" />
        </Field>
      </div>
      <Field label="Legal Entity Identifier">
        <input value={f.lei} onChange={(e) => set("lei", e.target.value.toUpperCase())} maxLength={20} />
      </Field>
      <div className="form-row">
        <Field label="Country">
          <input value={f.country} onChange={(e) => set("country", e.target.value.toUpperCase())} pattern="[A-Za-z]{2}" maxLength={2} />
        </Field>
        <Field label="Reporting currency">
          <input value={f.reporting_currency} onChange={(e) => set("reporting_currency", e.target.value.toUpperCase())} pattern="[A-Za-z]{3}" maxLength={3} />
        </Field>
      </div>
      <Field label="Type of entity" hint="From the DORA register's list.">
        <select value={f.entity_type} onChange={(e) => set("entity_type", e.target.value)}>
          <option value="">Not set</option>
          {!props.reference.financial_entity_types.some((t) => t.label === f.entity_type) && f.entity_type && <option value={f.entity_type}>{f.entity_type}</option>}
          {props.reference.financial_entity_types.map((t) => (
            <option key={t.code} value={t.label}>
              {t.label}
            </option>
          ))}
        </select>
      </Field>
      <Field label="Competent authority">
        <input value={f.competent_authority} onChange={(e) => set("competent_authority", e.target.value)} />
      </Field>
      <Field label="Total assets (optional)">
        <input type="number" min={0} step="any" value={f.total_assets ?? ""} onChange={(e) => set("total_assets", e.target.value === "" ? null : Number(e.target.value))} />
      </Field>
    </Dialog>
  );
}

function names(items: { name: string }[], limit = 4): string {
  const shown = items.slice(0, limit).map((i) => i.name);
  return items.length > limit ? `${shown.join(", ")} and ${items.length - limit} more` : shown.join(", ");
}

function ProviderDetail(props: { provider: ProviderRow; canEdit: boolean; onEdit: (a: Arrangement | null) => void }) {
  const p = props.provider;
  const facts: [string, ReactNode][] = [
    ["Supplies", p.supplies.length > 0 ? names(p.supplies) : p.direct ? "" : "Nothing in the firm's own estate: reached through another provider."],
    [
      "Important business services",
      p.services.length > 0
        ? p.services.map((s, i) => (
            <Fragment key={s.id}>
              {i > 0 && ", "}
              <a href={`#/service/${s.id}`}>{s.name}</a>
              {!s.hard_path && <span className="muted"> (has an alternative)</span>}
            </Fragment>
          ))
        : "None rely on it.",
    ],
    ["Its own suppliers", p.subcontractors.length > 0 ? p.subcontractors.map((s) => `${s.name} (rank ${s.rank}, through ${s.via})`).join("; ") : "None mapped."],
    ["Used by other providers", p.used_by.length > 0 ? names(p.used_by) : ""],
    ["Identity", [p.lei && `LEI ${p.lei}`, p.country, p.parent && `parent ${p.parent}`].filter(Boolean).join(" · ") || "No LEI or country recorded."],
  ];
  return (
    <div className="provider-detail">
      <dl className="facts">
        {facts
          .filter(([, value]) => value !== "")
          .map(([label, value]) => (
            <Fragment key={label}>
              <dt>{label}</dt>
              <dd>{value}</dd>
            </Fragment>
          ))}
      </dl>
      {p.gaps.length > 0 && (
        <ul className="gap-list">
          {p.gaps.map((g) => (
            <li key={g.id}>
              <SeverityBadge severity={g.severity} /> <strong>{g.title}.</strong> {g.detail}
            </li>
          ))}
        </ul>
      )}
      {p.arrangements.length > 0 && (
        <table className="table">
          <thead>
            <tr>
              <th>Arrangement</th>
              <th>Term</th>
              <th>Assessment</th>
              <th>Owner</th>
              <th className="narrow" />
            </tr>
          </thead>
          <tbody>
            {p.arrangements.map((a) => (
              <tr key={a.id}>
                <td>
                  <strong>{a.reference}</strong> {a.title}
                  <div className="muted">
                    {[a.material ? "Material" : "Not material", a.outsourcing ? "outsourcing" : "not outsourcing", a.ict_service && `ICT ${a.ict_service_type}`, a.status === "terminated" && "terminated"]
                      .filter(Boolean)
                      .join(" · ")}
                  </div>
                </td>
                <td className="nowrap">
                  {formatDate(a.start_date)} to {a.end_date ? formatDate(a.end_date) : "notice"}
                  {a.next_review && <div className="muted">Review {formatDate(a.next_review)}</div>}
                </td>
                <td>
                  {a.substitutability === "not_assessed" ? "Substitutability not assessed" : humanise(a.substitutability)}
                  <div className="muted">{exitPlanText[a.exit_plan]}</div>
                </td>
                <td>{a.owner}</td>
                <td className="narrow">
                  {props.canEdit && (
                    <button className="button small" onClick={() => props.onEdit(a)}>
                      Edit
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {props.canEdit && (
        <p className="row-actions">
          <button className="button small" onClick={() => props.onEdit(null)}>
            Add an arrangement
          </button>
        </p>
      )}
    </div>
  );
}

interface Return {
  key: "uk" | "dora";
  title: string;
  about: string;
  path: string;
  file: "csv" | "zip";
}

const returns: Return[] = [
  {
    key: "uk",
    title: "UK register of material third-party arrangements",
    about: "One row per material arrangement, and one for each mapped provider behind it, laid out as the template published with PRA PS7/26 and FCA PS26/2. Paste the rows into the template's data sheet.",
    path: "/v1/third-parties/uk-register",
    file: "csv",
  },
  {
    key: "dora",
    title: "DORA register of information",
    about: "The firm's ICT arrangements as the EBA's plain-csv reporting package: fifteen templates with the data point model's column and value codes.",
    path: "/v1/third-parties/dora-register",
    file: "zip",
  },
];

function ReturnCard(props: { item: Return }) {
  const { session, validAt } = useApp();
  const { item } = props;
  const [check, setCheck] = useState<ExportCheck | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const run = async (work: () => Promise<void>) => {
    setBusy(true);
    setError(null);
    try {
      await work();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const size = check ? (check.rows ? `${check.rows.length} rows` : `${check.tables?.find((t) => t.code === "B_02.01")?.rows.length ?? 0} contracts`) : "";
  return (
    <div className="card return-card">
      <h3>{item.title}</h3>
      <p className="muted">{item.about}</p>
      <p className="row-actions">
        <button className="button small" disabled={busy} onClick={() => void run(async () => setCheck(await request<ExportCheck>(session, at(`${item.path}?format=json`, validAt), { method: "POST" })))}>
          Check what is missing
        </button>
        <button className="button small primary" disabled={busy} onClick={() => void run(() => download(session, at(`${item.path}?format=${item.file}`, validAt)))}>
          Download {item.file === "csv" ? "CSV" : "package"}
        </button>
      </p>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {check && (
        <div role="status">
          <p>
            <strong>{size}.</strong>{" "}
            {check.issues.length === 0 ? "Nothing is left to complete." : `${check.issues.length} ${check.issues.length === 1 ? "item" : "items"} to complete or check before it is submitted.`}
            {check.blocking && <strong> Some would make the package fail validation.</strong>}
          </p>
          {check.issues.length > 0 && (
            <div className="issue-list">
              <table className="table">
                <thead>
                  <tr>
                    <th>Arrangement</th>
                    <th>Field</th>
                    <th>What is needed</th>
                  </tr>
                </thead>
                <tbody>
                  {check.issues.map((issue, i) => (
                    <tr key={i}>
                      <td className="nowrap">{issue.row || "Whole return"}</td>
                      <td className="nowrap">{issue.field}</td>
                      <td>{issue.message}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

type Show = "attention" | "all";

export function ThirdParties() {
  const { live, can } = useApp();
  const register = useLoad<Register>("/v1/third-parties");
  const reference = useLoad<ThirdPartyReference>("/v1/third-parties/reference");
  const firm = useLoad<FirmProfile>("/v1/firm-profile");
  const [show, setShow] = useState<Show>("all");
  const [open, setOpen] = useState<string | null>(null);
  const [editing, setEditing] = useState<{ provider: ProviderRow; arrangement: Arrangement | null } | null>(null);
  const [editingFirm, setEditingFirm] = useState(false);
  const canEdit = live && can("editor");

  const data = register.data;
  const providers = (data?.providers ?? []).filter((p) => show === "all" || p.gaps.length > 0);
  const urgent = (data?.gaps ?? []).filter((g: RegisterGap) => g.severity === "critical" || g.severity === "high");
  const s = data?.summary;
  const tiles = s
    ? [
        { label: s.fourth_parties > 0 ? `Providers, and ${s.fourth_parties} behind them` : "Providers", value: s.providers },
        { label: `Active arrangements, ${s.material} material`, value: s.active_arrangements },
        { label: `of ${s.services_total} important services rely on a third party`, value: s.services_exposed },
        { label: "Designated critical third parties", value: s.designated_ctps },
        { label: "Critical or high gaps", value: s.critical + s.high },
      ]
    : [];

  return (
    <>
      <div className="page-head">
        <h1>Third parties</h1>
        <p className="muted">
          The register of arrangements with providers, read against the map: what relies on each provider, who they rely on in turn, and what
          the register is missing.
        </p>
      </div>
      {!live && <p className="card">The map is shown as it was at the viewed time. Arrangements are shown as they stand now.</p>}
      <LoadState loading={(register.loading && !data) || reference.loading} error={register.error ?? reference.error ?? firm.error} />
      {data && s && (
        <>
          <div className="tiles">
            {tiles.map((t) => (
              <div className="tile" key={t.label}>
                <span className="tile-value">{t.value}</span>
                <span className="tile-label">{t.label}</span>
              </div>
            ))}
          </div>

          {urgent.length > 0 && (
            <>
              <h2 className="section-title">Needs attention</h2>
              <div className="card">
                <ul className="gap-list">
                  {urgent.map((g) => (
                    <li key={g.id}>
                      <SeverityBadge severity={g.severity} />{" "}
                      <button className="link" onClick={() => setOpen(g.provider_id)}>
                        {g.provider_name}
                      </button>
                      : <strong>{g.title}.</strong> {g.detail}
                    </li>
                  ))}
                </ul>
              </div>
            </>
          )}

          {data.ctp_exposure.length > 0 && (
            <>
              <h2 className="section-title">Critical third parties</h2>
              <div className="card">
                {data.ctp_exposure.map((c) => (
                  <p key={c.provider_id}>
                    <strong>{c.provider_name}</strong> is recorded as designated by HM Treasury.{" "}
                    {c.services.length === 0
                      ? "No important business service relies on it."
                      : `${c.services.length} of ${s.services_total} important business services rely on it (${Math.round(c.share * 100)}%): ${names(c.services)}.`}{" "}
                    {c.through.length > 0 && `${names(c.through)} ${c.through.length === 1 ? "relies" : "rely"} on it too, so their failure and its failure are not independent.`}
                  </p>
                ))}
                <p className="muted">
                  Designation puts duties on the provider, not on the firm: the firm stays responsible for the risk. The flag is the firm's own
                  record, set on the provider in the map.
                </p>
              </div>
            </>
          )}

          <div className="toolbar">
            <h2 className="section-title">Providers</h2>
            <span className="spacer" />
            <div className="segmented" role="group" aria-label="Show">
              {(["all", "attention"] as Show[]).map((v) => (
                <button key={v} aria-pressed={show === v} onClick={() => setShow(v)}>
                  {v === "all" ? "All" : "With gaps"}
                </button>
              ))}
            </div>
          </div>
          {providers.length === 0 ? (
            <p className="card">{data.providers.length === 0 ? "The map holds no third parties at this time." : "No provider has a gap."}</p>
          ) : (
            <div className="card table-card">
              <table className="table">
                <thead>
                  <tr>
                    <th>Provider</th>
                    <th>Important services</th>
                    <th>Arrangements</th>
                    <th>Register</th>
                  </tr>
                </thead>
                <tbody>
                  {providers.map((p) => {
                    const active = p.arrangements.filter((a) => a.status === "active");
                    const expanded = open === p.id;
                    return (
                      <Fragment key={p.id}>
                        <tr>
                          <td>
                            <button className="link provider-name" aria-expanded={expanded} onClick={() => setOpen(expanded ? null : p.id)}>
                              <span aria-hidden="true">{expanded ? "▾" : "▸"}</span> {p.name}
                            </button>{" "}
                            {p.designated_ctp && <span className="badge">Critical third party</span>} {!p.direct && <span className="badge">Fourth party</span>}
                            <div className="muted">{p.service}</div>
                          </td>
                          <td>{p.services.length > 0 ? names(p.services, 2) : <span className="muted">None</span>}</td>
                          <td>
                            {active.length > 0 ? active.map((a) => a.reference).join(", ") : <span className="muted">None on the register</span>}
                            {active.some((a) => a.material) && <div className="muted">Material</div>}
                          </td>
                          <td>
                            <span className="signal">
                              <LevelIcon level={p.level} />
                              <span>{p.gaps.length === 0 ? "Complete" : `${p.gaps.length} ${p.gaps.length === 1 ? "gap" : "gaps"}`}</span>
                            </span>
                          </td>
                        </tr>
                        {expanded && (
                          <tr className="detail-row">
                            <td colSpan={4}>
                              <ProviderDetail provider={p} canEdit={canEdit && !!reference.data} onEdit={(arrangement) => setEditing({ provider: p, arrangement })} />
                            </td>
                          </tr>
                        )}
                      </Fragment>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {data.countries.length > 0 && (
            <>
              <h2 className="section-title">Where services and data sit</h2>
              <div className="card table-card">
                <table className="table">
                  <thead>
                    <tr>
                      <th>Country</th>
                      <th>Arrangements delivered from it</th>
                      <th>Holding data in it</th>
                      <th>Governed by its law</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.countries.map((c) => (
                      <tr key={c.country}>
                        <td>{(reference.data?.countries.find((x) => x.code === c.country)?.name ?? c.country).replace(/ \(the\)$/, "")}</td>
                        <td>{c.service}</td>
                        <td>{c.data}</td>
                        <td>{c.governing_law}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}

          <h2 className="section-title">Regulatory returns</h2>
          {firm.data && (
            <div className="card">
              <p>
                <strong>{firm.data.legal_name}</strong>{" "}
                <span className="muted">
                  {[firm.data.frn ? `FRN ${firm.data.frn}` : "no FRN", firm.data.lei ? `LEI ${firm.data.lei}` : "no LEI", firm.data.entity_type, firm.data.competent_authority]
                    .filter(Boolean)
                    .join(" · ")}
                </span>{" "}
                {canEdit && reference.data && (
                  <button className="button small" onClick={() => setEditingFirm(true)}>
                    Edit
                  </button>
                )}
              </p>
            </div>
          )}
          <div className="return-cards">
            {returns.map((item) => (
              <ReturnCard key={item.key} item={item} />
            ))}
          </div>
          <p className="muted">
            Every export is recorded in the audit log. Nothing is sent from this system: a person checks the file and submits it through the
            regulator's own channel. The UK register applies from 18 March 2027.
          </p>
        </>
      )}
      {editing && reference.data && (
        <ArrangementDialog
          provider={editing.provider}
          arrangement={editing.arrangement}
          reference={reference.data}
          onClose={() => setEditing(null)}
          onDone={register.reload}
        />
      )}
      {editingFirm && firm.data && reference.data && <FirmDialog firm={firm.data} reference={reference.data} onClose={() => setEditingFirm(false)} onDone={firm.reload} />}
    </>
  );
}
