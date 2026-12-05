import { useMemo, useState } from "react";
import { useApp, useLoad } from "../api";
import { AttestationBadge, LoadState } from "../components";
import { formatDate, humanise } from "../format";
import type { Attestation, GraphResponse } from "../types";
import { AttestDialog, type AttestItem } from "./AttestDialog";

const MAX_BATCH = 500;

interface Row extends AttestItem {
  key: string;
  label: string;
  category: string;
  attestation: Attestation;
}

export function Attestations() {
  const { live, can, taxonomy } = useApp();
  const graph = useLoad<GraphResponse>("/v1/graph");
  const [onlyAttention, setOnlyAttention] = useState(true);
  const [category, setCategory] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [attesting, setAttesting] = useState(false);

  const rows = useMemo<Row[]>(() => {
    if (!graph.data) return [];
    const names = new Map(graph.data.entities.map((e) => [e.id, e.name]));
    const kindLabel = new Map(taxonomy.entity_kinds.map((k) => [k.code, k.label]));
    const typeLabel = new Map(taxonomy.relationship_types.map((t) => [t.code, t.label]));
    return [
      ...graph.data.entities.map<Row>((e) => ({
        key: `e:${e.version_id}`,
        type: "entity",
        version_id: e.version_id,
        label: e.name,
        category: kindLabel.get(e.kind) ?? humanise(e.kind),
        attestation: e.attestation,
      })),
      ...graph.data.relationships.map<Row>((r) => ({
        key: `r:${r.version_id}`,
        type: "relationship",
        version_id: r.version_id,
        label: `${names.get(r.source_id) ?? "?"} → ${names.get(r.target_id) ?? "?"}`,
        category: `Relationship: ${(typeLabel.get(r.type) ?? humanise(r.type)).toLowerCase()}`,
        attestation: r.attestation,
      })),
    ];
  }, [graph.data, taxonomy]);

  const categories = useMemo(() => [...new Set(rows.map((r) => r.category))].sort(), [rows]);
  const visible = rows.filter(
    (r) => (!onlyAttention || r.attestation.status !== "current") && (!category || r.category === category),
  );
  const chosen = visible.filter((r) => selected.has(r.key));
  const allVisibleSelected = visible.length > 0 && chosen.length === visible.length;
  const counts = { current: 0, expired: 0, unattested: 0 };
  for (const r of rows) counts[r.attestation.status]++;
  const canAttest = live && can("editor");

  const toggle = (key: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });

  return (
    <>
      <div className="page-head">
        <h1>Attestations</h1>
        <p className="muted">
          Each entity and relationship needs a named person to confirm it is accurate. A change creates a new version, which needs
          confirming again.
        </p>
      </div>
      <LoadState loading={graph.loading && !graph.data} error={graph.error} />
      {graph.data && (
        <>
          <div className="tiles">
            <div className="tile">
              <span className="tile-value">{counts.current}</span>
              <span className="tile-label">Attested</span>
            </div>
            <div className="tile">
              <span className="tile-value">{counts.expired}</span>
              <span className="tile-label">Attestation expired</span>
            </div>
            <div className="tile">
              <span className="tile-value">{counts.unattested}</span>
              <span className="tile-label">Not attested</span>
            </div>
          </div>

          <div className="toolbar">
            <label className="check">
              <input type="checkbox" checked={onlyAttention} onChange={(e) => setOnlyAttention(e.target.checked)} />
              Only items needing attention
            </label>
            <label className="inline">
              <span>Type</span>
              <select value={category} onChange={(e) => setCategory(e.target.value)}>
                <option value="">All</option>
                {categories.map((c) => (
                  <option key={c}>{c}</option>
                ))}
              </select>
            </label>
            <span className="spacer" />
            {canAttest && (
              <button className="button primary" disabled={chosen.length === 0 || chosen.length > MAX_BATCH} onClick={() => setAttesting(true)}>
                Attest {chosen.length || ""} selected
              </button>
            )}
          </div>
          {chosen.length > MAX_BATCH && <p className="error">Select at most {MAX_BATCH} items at a time.</p>}

          {visible.length === 0 ? (
            <p className="muted">Nothing to show.</p>
          ) : (
            <table className="table card">
              <thead>
                <tr>
                  <th className="narrow">
                    {canAttest && (
                      <input
                        type="checkbox"
                        aria-label="Select all shown"
                        checked={allVisibleSelected}
                        onChange={() => setSelected(allVisibleSelected ? new Set() : new Set(visible.map((r) => r.key)))}
                      />
                    )}
                  </th>
                  <th>Item</th>
                  <th>Type</th>
                  <th>Status</th>
                  <th>Attested by</th>
                  <th>Expires</th>
                </tr>
              </thead>
              <tbody>
                {visible.map((r) => (
                  <tr key={r.key}>
                    <td className="narrow">
                      {canAttest && (
                        <input type="checkbox" aria-label={`Select ${r.label}`} checked={selected.has(r.key)} onChange={() => toggle(r.key)} />
                      )}
                    </td>
                    <td>{r.label}</td>
                    <td>{r.category}</td>
                    <td>
                      <AttestationBadge status={r.attestation.status} />
                    </td>
                    <td>{r.attestation.attested_by ?? ""}</td>
                    <td>{formatDate(r.attestation.expires_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}
      {attesting && (
        <AttestDialog
          items={chosen.map(({ type, version_id }) => ({ type, version_id }))}
          summary={chosen.length === 1 ? `“${chosen[0]!.label}”` : `each of the ${chosen.length} selected items`}
          onClose={() => setAttesting(false)}
          onDone={() => {
            setSelected(new Set());
            graph.reload();
          }}
        />
      )}
    </>
  );
}
