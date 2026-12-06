import { useEffect, useMemo, useRef, useState } from "react";
import { Background, BackgroundVariant, Controls, MiniMap, ReactFlow, type Edge, type Node, type ReactFlowInstance } from "@xyflow/react";
import { useApp, useLoad } from "../api";
import { AttestationBadge, LevelIcon, LoadState } from "../components";
import { formatDate, formatDuration, humanise } from "../format";
import { usePosture } from "../posture";
import type { AnalysisResponse, Entity, Level, MapNode, MapResponse, RegistryEntry, Relationship } from "../types";
import { AttestDialog } from "./AttestDialog";
import {
  connected,
  dataAssets,
  edgeTypes,
  layout,
  NODE_HEIGHT,
  NODE_WIDTH,
  nodeTypes,
  PILLARS,
  PillarIcon,
  pillarLabel,
  toneOf,
  type DataAsset,
  type EdgeData,
  type Laid,
  type NodeData,
  type View,
  type Weakness,
} from "./mapParts";

// The map opens no smaller than this, so node text is readable; pan to see the rest.
const MIN_OPENING_ZOOM = 0.85;

/**
 * Keeps the focus, every entity with a finding against it, and the entities
 * on the shortest path between the two, so each weak point stays connected.
 */
function weakPointsOnly(nodes: MapNode[], relationships: Relationship[], weaknesses: Map<string, Weakness>) {
  const focus = nodes.find((n) => n.role === "focus");
  if (!focus) return { nodes, relationships };
  const keep = new Set([focus.entity.id]);
  for (const step of [(r: Relationship) => [r.source_id, r.target_id] as const, (r: Relationship) => [r.target_id, r.source_id] as const]) {
    const next = new Map<string, string[]>();
    for (const r of relationships) {
      const [from, to] = step(r);
      next.set(from, [...(next.get(from) ?? []), to]);
    }
    const parent = new Map<string, string>();
    const queue = [focus.entity.id];
    for (let i = 0; i < queue.length; i++) {
      for (const to of next.get(queue[i]!) ?? []) {
        if (to === focus.entity.id || parent.has(to)) continue;
        parent.set(to, queue[i]!);
        queue.push(to);
      }
    }
    for (const id of parent.keys()) {
      if (!weaknesses.has(id)) continue;
      for (let at: string | undefined = id; at && !keep.has(at); at = parent.get(at)) keep.add(at);
    }
  }
  return {
    nodes: nodes.filter((n) => keep.has(n.entity.id)),
    relationships: relationships.filter((r) => keep.has(r.source_id) && keep.has(r.target_id)),
  };
}

export function ServiceMap(props: { entityId?: string; embedded?: boolean }) {
  const { taxonomy } = useApp();
  const entities = useLoad<{ entities: Entity[] }>(props.embedded ? null : "/v1/entities");
  const registry = useLoad<{ services: RegistryEntry[] }>(props.entityId ? null : "/v1/registry");
  const map = useLoad<MapResponse>(props.entityId ? `/v1/entities/${props.entityId}/map` : null);
  const analysis = useLoad<AnalysisResponse>("/v1/analysis");
  const [weakOnly, setWeakOnly] = useState(false);
  const canvas = useRef<HTMLDivElement>(null);

  // A map too large to fit at a readable size opens on its focus instead of
  // on the middle of the layout, which may be empty space.
  const openOnFocus = (instance: ReactFlowInstance<Node<NodeData>, Edge<EdgeData>>) => {
    void instance.fitView({ minZoom: MIN_OPENING_ZOOM }).then(() => settle(instance));
  };
  const settle = (instance: ReactFlowInstance<Node<NodeData>, Edge<EdgeData>>) => {
    const zoom = instance.getZoom();
    const focus = instance.getNodes().find((n) => n.data.role === "focus");
    const box = canvas.current?.getBoundingClientRect();
    if (zoom > MIN_OPENING_ZOOM + 0.001 || !box) return;
    if (!focus) {
      // Nothing to centre on: start at the left edge, where the flows begin.
      const nodes = instance.getNodes();
      if (nodes.length === 0) return;
      const left = Math.min(...nodes.map((n) => n.position.x));
      const top = Math.min(...nodes.map((n) => n.position.y));
      const bottom = Math.max(...nodes.map((n) => n.position.y)) + NODE_HEIGHT;
      void instance.setViewport({ x: 32 - left * zoom, y: box.height / 2 - ((top + bottom) / 2) * zoom, zoom });
      return;
    }
    void instance.setViewport({
      x: box.width / 2 - (focus.position.x + NODE_WIDTH / 2) * zoom,
      y: box.height / 4 - (focus.position.y + NODE_HEIGHT / 2) * zoom,
      zoom,
    });
  };
  const [view, setView] = useState<View>("dependencies");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [flow, setFlow] = useState<Laid | null>(null);
  const [hoverId, setHoverId] = useState<string | null>(null);
  const posture = usePosture();
  const assetEntities = useLoad<{ entities: Entity[] }>("/v1/entities?kind=data_asset");
  const [attesting, setAttesting] = useState<Entity | null>(null);

  // With no entity chosen, open the first important business service.
  useEffect(() => {
    const services = registry.data?.services;
    if (props.entityId || !services?.length) return;
    const first = services.find((s) => s.designation) ?? services[0]!;
    location.replace(`#/map/${first.service_id}`);
  }, [props.entityId, registry.data]);

  const kindLabels = useMemo(() => new Map(taxonomy.entity_kinds.map((k) => [k.code, k.label])), [taxonomy]);
  const typeLabels = useMemo(() => new Map(taxonomy.relationship_types.map((t) => [t.code, t.label])), [taxonomy]);

  const weaknesses = useMemo(() => {
    const rank: Record<string, number> = { critical: 0, warning: 1 };
    const found = new Map<string, Weakness>();
    for (const f of analysis.data?.findings ?? []) {
      if (!f.entity_id) continue;
      const level: Level = f.severity === "critical" || f.severity === "high" ? "critical" : "warning";
      const known = found.get(f.entity_id);
      if (!known) found.set(f.entity_id, { level, notes: [f.title] });
      else found.set(f.entity_id, { level: rank[level]! < rank[known.level]! ? level : known.level, notes: [...known.notes, f.title] });
    }
    return found;
  }, [analysis.data]);

  const shown = useMemo(() => {
    if (!map.data) return null;
    if (view === "dependencies") {
      const all = { nodes: map.data.nodes, relationships: map.data.relationships.filter((r) => r.propagates_failure) };
      return weakOnly ? weakPointsOnly(all.nodes, all.relationships, weaknesses) : all;
    }
    const relationships = map.data.relationships.filter((r) => r.type === "flows_to");
    const touched = new Set(relationships.flatMap((r) => [r.source_id, r.target_id]));
    return { nodes: map.data.nodes.filter((n) => touched.has(n.entity.id)), relationships };
  }, [map.data, view, weakOnly, weaknesses]);

  const failing = useMemo(() => {
    const ids = new Set<string>();
    for (const s of posture.data?.services ?? []) for (const stage of s.chain) for (const item of stage.items) if (item.failing) ids.add(item.id);
    return ids;
  }, [posture.data]);

  const assets = useMemo<DataAsset[]>(() => {
    const classifications = new Map<string, string>();
    for (const e of assetEntities.data?.entities ?? []) {
      if (typeof e.attributes.classification === "string") classifications.set(e.name, e.attributes.classification);
    }
    return dataAssets(view === "flows" ? (shown?.relationships ?? []) : [], classifications);
  }, [assetEntities.data, shown, view]);

  useEffect(() => {
    setFlow(null);
    if (!shown) return;
    let cancelled = false;
    void layout({ nodes: shown.nodes, relationships: shown.relationships, view, kindLabels, weaknesses, failing, assets }).then(
      (result) => !cancelled && setFlow(result),
    );
    return () => {
      cancelled = true;
    };
  }, [shown, view, kindLabels, weaknesses, failing, assets]);

  // Pointing at or selecting an entity lights everything connected to it and dims the rest.
  const activeId = hoverId ?? selectedId;
  const display = useMemo(() => {
    if (!flow || !shown) return null;
    if (!activeId || !shown.nodes.some((n) => n.entity.id === activeId)) return flow;
    const lit = connected(activeId, shown.relationships);
    return {
      nodes: flow.nodes.map((n) => ({ ...n, className: lit.nodes.has(n.id) ? "lit" : "dim" })),
      edges: flow.edges.map((e) => {
        const emphasis = lit.edges.has(e.id) ? ("lit" as const) : ("dim" as const);
        return { ...e, className: `${e.className} ${emphasis}`, zIndex: emphasis === "lit" ? 1 : 0, data: { ...e.data!, emphasis } };
      }),
    };
  }, [flow, shown, activeId]);

  useEffect(() => setSelectedId(null), [props.entityId, view]);

  const grouped = useMemo(() => {
    const groups = new Map<string, Entity[]>();
    for (const e of entities.data?.entities ?? []) {
      const label = kindLabels.get(e.kind) ?? humanise(e.kind);
      groups.set(label, [...(groups.get(label) ?? []), e]);
    }
    return [...groups.entries()];
  }, [entities.data, kindLabels]);

  const selected = map.data?.nodes.find((n) => n.entity.id === selectedId) ?? null;
  const pillarsShown = PILLARS.filter((p) => shown?.nodes.some((n) => n.entity.pillar === p));
  const names = new Map((map.data?.nodes ?? []).map((n) => [n.entity.id, n.entity.name]));

  return (
    <>
      <div className={props.embedded ? "map-head" : "page-head map-head"}>
        {!props.embedded && <h1>Service map</h1>}
        <div className="toolbar">
          {!props.embedded && (
            <label className="inline">
              <span>Focus</span>
              <select value={props.entityId ?? ""} onChange={(e) => (location.hash = `#/map/${e.target.value}`)}>
                {!props.entityId && <option value="">Choose…</option>}
                {grouped.map(([label, items]) => (
                  <optgroup key={label} label={label}>
                    {items.map((e) => (
                      <option key={e.id} value={e.id}>
                        {e.name}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </select>
            </label>
          )}
          {view === "dependencies" && (
            <label className="check">
              <input type="checkbox" checked={weakOnly} onChange={(e) => setWeakOnly(e.target.checked)} />
              Only weak points
            </label>
          )}
          <div className="segmented" role="group" aria-label="View">
            <button aria-pressed={view === "dependencies"} onClick={() => setView("dependencies")}>
              Dependencies
            </button>
            <button aria-pressed={view === "flows"} onClick={() => setView("flows")}>
              Data flows
            </button>
          </div>
        </div>
      </div>

      <LoadState loading={(map.loading && !map.data) || (!props.entityId && registry.loading)} error={map.error ?? registry.error ?? entities.error} />

      {shown && (
        <div className="map-layout">
          <div className="map-canvas card" ref={canvas}>
            {shown.nodes.length === 0 ? (
              <p className="muted map-empty">
                {view === "flows" ? "No data flows are recorded between the entities on this map." : "Nothing to show."}
              </p>
            ) : (
              display && (
                <ReactFlow
                  key={`${props.entityId}:${view}:${weakOnly}`}
                  nodes={display.nodes}
                  edges={display.edges}
                  nodeTypes={nodeTypes}
                  edgeTypes={edgeTypes}
                  onNodeMouseEnter={(_, node) => setHoverId(node.id)}
                  onNodeMouseLeave={() => setHoverId(null)}
                  onInit={openOnFocus}
                  minZoom={0.15}
                  nodesConnectable={false}
                  nodesDraggable={false}
                  onNodeClick={(_, node) => setSelectedId(node.id)}
                  onPaneClick={() => setSelectedId(null)}
                  proOptions={{ hideAttribution: true }}
                >
                  <Background variant={BackgroundVariant.Dots} gap={22} size={1.5} />
                  <Controls showInteractive={false} />
                  <MiniMap
                    pannable
                    zoomable
                    ariaLabel="Overview of the whole map"
                    nodeBorderRadius={6}
                    style={{ width: 150, height: 104 }}
                    nodeClassName={(n: Node<NodeData>) =>
                      `tone-${PILLARS.indexOf(n.data.entity.pillar) + 1}${n.data.failing || n.data.weakness?.level === "critical" ? " critical" : ""}`
                    }
                  />
                </ReactFlow>
              )
            )}
            <Legend pillars={pillarsShown} view={view} assets={assets} />
          </div>

          <aside className="map-side card" aria-label="Details">
            {selected ? (
              <Details
                node={selected}
                kindLabel={kindLabels.get(selected.entity.kind) ?? humanise(selected.entity.kind)}
                relationships={map.data!.relationships}
                names={names}
                typeLabels={typeLabels}
                weakness={weaknesses.get(selected.entity.id)}
                onAttest={() => setAttesting(selected.entity)}
              />
            ) : (
              <>
                <h2>How to read this map</h2>
                {view === "dependencies" ? (
                  <p>
                    An arrow points from something to what it relies on. Entities above the highlighted focus rely on it. Entities below
                    are what it relies on.
                  </p>
                ) : (
                  <p>
                    An arrow shows data moving from one place to another. Its label and colour say which data. A padlock marks restricted
                    data.
                  </p>
                )}
                <p className="muted">Point at an entity to light up everything connected to it. Select it for its details.</p>
                <p className="muted">
                  {shown.nodes.length} entities, {shown.relationships.length} relationships shown.
                </p>
              </>
            )}
          </aside>
        </div>
      )}

      {attesting && (
        <AttestDialog
          items={[{ type: "entity", version_id: attesting.version_id }]}
          summary={`“${attesting.name}”`}
          onClose={() => setAttesting(null)}
          onDone={map.reload}
        />
      )}
    </>
  );
}

function Legend(props: { pillars: string[]; view: View; assets: DataAsset[] }) {
  return (
    <div className="legend">
      {props.pillars.map((p) => (
        <span key={p} className="legend-item">
          <span className="legend-icon" style={{ ["--tone" as string]: toneOf(p) }}>
            <PillarIcon pillar={p} />
          </span>
          {pillarLabel[p]}
        </span>
      ))}
      {props.view === "dependencies" ? (
        <>
          <span className="legend-item">
            <svg width="28" height="8" aria-hidden="true">
              <line x1="0" y1="4" x2="28" y2="4" className="legend-line critical" />
            </svg>
            Critical dependency
          </span>
          <span className="legend-item">
            <svg width="28" height="8" aria-hidden="true">
              <line x1="0" y1="4" x2="28" y2="4" className="legend-line" />
            </svg>
            Hard dependency
          </span>
          <span className="legend-item">
            <svg width="28" height="8" aria-hidden="true">
              <line x1="0" y1="4" x2="28" y2="4" className="legend-line soft" />
            </svg>
            Soft dependency
          </span>
        </>
      ) : (
        props.assets.map((a) => (
          <span key={a.name} className="legend-item">
            <svg width="28" height="8" aria-hidden="true" style={a.tone ? { ["--tone" as string]: `var(--series-${a.tone})` } : undefined}>
              <line x1="0" y1="4" x2="28" y2="4" className="legend-line flow" />
            </svg>
            {a.name}
            {a.classification ? ` (${a.classification})` : ""}
          </span>
        ))
      )}
      <span className="legend-item">
        <LevelIcon level="critical" /> Critical weakness
      </span>
      <span className="legend-item">
        <LevelIcon level="warning" /> Weakness
      </span>
      <span className="legend-item">
        <AttestationBadge status="current" compact /> Attested
      </span>
      <span className="legend-item">
        <AttestationBadge status="expired" compact /> Attestation expired
      </span>
    </div>
  );
}

function Details(props: {
  node: MapNode;
  kindLabel: string;
  relationships: Relationship[];
  names: Map<string, string>;
  typeLabels: Map<string, string>;
  weakness?: Weakness;
  onAttest: () => void;
}) {
  const { live, can } = useApp();
  const { entity, role, depth, hard_path } = props.node;
  const reliesOn = props.relationships.filter((r) => r.source_id === entity.id && r.propagates_failure);
  const reliedOnBy = props.relationships.filter((r) => r.target_id === entity.id && r.propagates_failure);
  const attributes = Object.entries(entity.attributes);

  return (
    <>
      <h2>{entity.name}</h2>
      <p className="muted">{props.kindLabel}</p>
      {entity.description && <p>{entity.description}</p>}
      {props.weakness && (
        <ul className={`row-list weakness level-bg-${props.weakness.level}`}>
          {props.weakness.notes.map((note) => (
            <li key={note}>
              <LevelIcon level={props.weakness!.level} />
              <span>{note}</span>
            </li>
          ))}
        </ul>
      )}

      {role !== "focus" && (
        <p>
          {role === "upstream" ? "Relies on the focus" : "The focus relies on this"}, {depth} {depth === 1 ? "step" : "steps"} away
          {hard_path ? ", through hard dependencies only." : ", with a soft dependency on every path."}
        </p>
      )}

      <dl className="facts">
        <dt>Attestation</dt>
        <dd>
          <AttestationBadge status={entity.attestation.status} />
          {entity.attestation.attested_by && (
            <span className="muted">
              {" "}
              by {entity.attestation.attested_by}, until {formatDate(entity.attestation.expires_at)}
            </span>
          )}
        </dd>
        <dt>Source</dt>
        <dd>{humanise(entity.source)}</dd>
        {attributes.map(([key, value]) => (
          <div key={key} className="fact-row">
            <dt>{humanise(key)}</dt>
            <dd>{String(value)}</dd>
          </div>
        ))}
      </dl>

      <div className="side-actions">
        {role !== "focus" && (
          <a className="button small" href={`#/map/${entity.id}`}>
            Focus map here
          </a>
        )}
        {live && can("editor") && entity.attestation.status !== "current" && (
          <button className="button small primary" onClick={props.onAttest}>
            Attest
          </button>
        )}
      </div>

      <RelationshipList title="Relies on" items={reliesOn} other={(r) => r.target_id} {...props} />
      <RelationshipList title="Relied on by" items={reliedOnBy} other={(r) => r.source_id} {...props} />
    </>
  );
}

function RelationshipList(props: {
  title: string;
  items: Relationship[];
  other: (r: Relationship) => string;
  names: Map<string, string>;
  typeLabels: Map<string, string>;
}) {
  if (props.items.length === 0) return null;
  return (
    <>
      <h3>{props.title}</h3>
      <ul className="relationship-list">
        {props.items.map((r) => (
          <li key={r.id}>
            <a href={`#/map/${props.other(r)}`}>{props.names.get(props.other(r)) ?? "Unknown"}</a>
            <span className="muted">
              {" "}
              {(props.typeLabels.get(r.type) ?? humanise(r.type)).toLowerCase()}, {r.dependency_mode}, {r.criticality}
              {r.substitutability !== "none" &&
                `, ${r.substitutability} substitute${r.failover_seconds !== undefined ? ` in ${formatDuration(r.failover_seconds)}` : ""}`}
            </span>
          </li>
        ))}
      </ul>
    </>
  );
}
