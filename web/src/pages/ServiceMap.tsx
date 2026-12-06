import { useEffect, useMemo, useRef, useState } from "react";
import {
  Background,
  Controls,
  Handle,
  MarkerType,
  Position,
  ReactFlow,
  type Edge,
  type Node,
  type NodeProps,
  type ReactFlowInstance,
} from "@xyflow/react";
import ELK from "elkjs/lib/elk.bundled.js";
import { useApp, useLoad } from "../api";
import { AttestationBadge, LevelIcon, LoadState } from "../components";
import { formatDate, formatDuration, humanise } from "../format";
import type { AnalysisResponse, Entity, Level, MapNode, MapResponse, RegistryEntry, Relationship } from "../types";
import { AttestDialog } from "./AttestDialog";

type View = "dependencies" | "flows";

// Pillars take categorical colours in this fixed order, so a pillar keeps its
// colour whichever pillars a given map happens to contain.
const PILLARS = ["customer", "business_service", "people", "processes", "technology", "facilities", "information", "third_party"];
const pillarLabel: Record<string, string> = {
  customer: "Customers",
  business_service: "Business services",
  people: "People",
  processes: "Processes",
  technology: "Technology",
  facilities: "Facilities",
  information: "Information",
  third_party: "Third parties",
};

const NODE_WIDTH = 240;
const NODE_HEIGHT = 64;
// The map opens no smaller than this, so node text is readable; pan to see the rest.
const MIN_OPENING_ZOOM = 0.85;
const elk = new ELK();

interface NodeData extends Record<string, unknown> {
  entity: Entity;
  role: MapNode["role"];
  kindLabel: string;
  horizontal: boolean;
  weakness?: Weakness;
}

/** The worst finding about an entity, with the titles of all of them. */
interface Weakness {
  level: Level;
  notes: string[];
}

function EntityNode({ data, selected }: NodeProps<Node<NodeData>>) {
  const { entity, role, kindLabel, horizontal, weakness } = data;
  return (
    <div
      className={`map-node${role === "focus" ? " focus" : ""}${selected ? " selected" : ""}${weakness ? ` weak-${weakness.level}` : ""}`}
      style={{ width: NODE_WIDTH, height: NODE_HEIGHT }}
      title={[`${entity.name} (${kindLabel})`, ...(weakness?.notes ?? [])].join("\n")}
    >
      <Handle type="target" position={horizontal ? Position.Left : Position.Top} isConnectable={false} />
      <span className="map-node-swatch" style={{ background: `var(--series-${PILLARS.indexOf(entity.pillar) + 1})` }} />
      <span className="map-node-text">
        <span className="map-node-name">{entity.name}</span>
        <span className="map-node-kind">{weakness ? weakness.notes[0] : kindLabel}</span>
      </span>
      {weakness && <LevelIcon level={weakness.level} label={weakness.level === "critical" ? "Critical weakness" : "Weakness"} />}
      <AttestationBadge status={entity.attestation.status} compact />
      <Handle type="source" position={horizontal ? Position.Right : Position.Bottom} isConnectable={false} />
    </div>
  );
}

const nodeTypes = { entity: EntityNode };

async function layout(
  nodes: MapNode[],
  relationships: Relationship[],
  view: View,
  kindLabels: Map<string, string>,
  weaknesses: Map<string, Weakness>,
) {
  const horizontal = view === "flows";
  const result = await elk.layout({
    id: "root",
    layoutOptions: {
      "elk.algorithm": "layered",
      "elk.direction": horizontal ? "RIGHT" : "DOWN",
      "elk.layered.spacing.nodeNodeBetweenLayers": horizontal ? "260" : "70",
      "elk.layered.spacing.edgeNodeBetweenLayers": horizontal ? "40" : "20",
      "elk.spacing.nodeNode": "28",
      "elk.layered.nodePlacement.strategy": "NETWORK_SIMPLEX",
    },
    children: nodes.map((n) => ({ id: n.entity.id, width: NODE_WIDTH, height: NODE_HEIGHT })),
    edges: relationships.map((r) => ({ id: r.id, sources: [r.source_id], targets: [r.target_id] })),
  });
  const byId = new Map(nodes.map((n) => [n.entity.id, n]));

  const flowNodes: Node<NodeData>[] = (result.children ?? []).map((child) => {
    const node = byId.get(child.id)!;
    return {
      id: child.id,
      type: "entity",
      position: { x: child.x ?? 0, y: child.y ?? 0 },
      data: {
        entity: node.entity,
        role: node.role,
        kindLabel: kindLabels.get(node.entity.kind) ?? humanise(node.entity.kind),
        horizontal,
        weakness: weaknesses.get(node.entity.id),
      },
      draggable: false,
      connectable: false,
    };
  });

  const flowEdges: Edge[] = relationships.map((r) => {
    const soft = r.dependency_mode === "soft";
    const asset = typeof r.attributes.data_asset === "string" ? r.attributes.data_asset : undefined;
    return {
      id: r.id,
      source: r.source_id,
      target: r.target_id,
      type: "smoothstep",
      label: horizontal ? asset : undefined,
      className: `map-edge${soft && !horizontal ? " soft" : ""}${r.criticality === "critical" && !horizontal ? " critical" : ""}`,
      markerEnd: { type: MarkerType.ArrowClosed, width: 16, height: 16 },
      focusable: false,
    };
  });
  return { flowNodes, flowEdges };
}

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
  const openOnFocus = (instance: ReactFlowInstance<Node<NodeData>, Edge>) => {
    const zoom = instance.getZoom();
    const focus = instance.getNodes().find((n) => n.data.role === "focus");
    const box = canvas.current?.getBoundingClientRect();
    if (zoom > MIN_OPENING_ZOOM + 0.001 || !focus || !box) return;
    void instance.setViewport({
      x: box.width / 2 - (focus.position.x + NODE_WIDTH / 2) * zoom,
      y: box.height / 4 - (focus.position.y + NODE_HEIGHT / 2) * zoom,
      zoom,
    });
  };
  const [view, setView] = useState<View>("dependencies");
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [flow, setFlow] = useState<{ flowNodes: Node<NodeData>[]; flowEdges: Edge[] } | null>(null);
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

  useEffect(() => {
    setFlow(null);
    if (!shown) return;
    let cancelled = false;
    void layout(shown.nodes, shown.relationships, view, kindLabels, weaknesses).then((result) => !cancelled && setFlow(result));
    return () => {
      cancelled = true;
    };
  }, [shown, view, kindLabels, weaknesses]);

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
              flow && (
                <ReactFlow
                  key={`${props.entityId}:${view}:${weakOnly}`}
                  nodes={flow.flowNodes}
                  edges={flow.flowEdges}
                  nodeTypes={nodeTypes}
                  fitView
                  fitViewOptions={{ minZoom: MIN_OPENING_ZOOM }}
                  onInit={openOnFocus}
                  minZoom={0.15}
                  nodesConnectable={false}
                  nodesDraggable={false}
                  onNodeClick={(_, node) => setSelectedId(node.id)}
                  onPaneClick={() => setSelectedId(null)}
                  proOptions={{ hideAttribution: true }}
                >
                  <Background gap={24} />
                  <Controls showInteractive={false} />
                </ReactFlow>
              )
            )}
            <Legend pillars={pillarsShown} view={view} />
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
                  <p>An arrow shows data moving from one place to another, labelled with the data it carries.</p>
                )}
                <p className="muted">Select an entity for its details.</p>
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

function Legend(props: { pillars: string[]; view: View }) {
  return (
    <div className="legend">
      {props.pillars.map((p) => (
        <span key={p} className="legend-item">
          <span className="legend-swatch" style={{ background: `var(--series-${PILLARS.indexOf(p) + 1})` }} />
          {pillarLabel[p]}
        </span>
      ))}
      {props.view === "dependencies" && (
        <>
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
        <AttestationBadge status="expired" compact /> Expired
      </span>
      <span className="legend-item">
        <AttestationBadge status="unattested" compact /> Not attested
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
