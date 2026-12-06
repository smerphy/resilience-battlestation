import { BaseEdge, EdgeLabelRenderer, Handle, Position, type Edge, type EdgeProps, type Node, type NodeProps } from "@xyflow/react";
import ELK, { type ElkExtendedEdge } from "elkjs/lib/elk.bundled.js";
import { AttestationBadge, LevelIcon } from "../components";
import { humanise } from "../format";
import type { Entity, Level, MapNode, Relationship } from "../types";

export type View = "dependencies" | "flows";

// Pillars take categorical colours in this fixed order, so a pillar keeps its
// colour whichever pillars a given map happens to contain.
export const PILLARS = ["customer", "business_service", "people", "processes", "technology", "facilities", "information", "third_party"];
export const pillarLabel: Record<string, string> = {
  customer: "Customers",
  business_service: "Business services",
  people: "People",
  processes: "Processes",
  technology: "Technology",
  facilities: "Facilities",
  information: "Information",
  third_party: "Third parties",
};

export const NODE_WIDTH = 252;
export const NODE_HEIGHT = 68;
const CHIP_HEIGHT = 26;
const CORNER = 10;
const ARROW_LENGTH = 9;
const ARROW_HALF_WIDTH = 5;
/** Categorical slots available for data assets; a ninth asset is drawn neutral. */
const TONES = 8;
const elk = new ELK();

/** The worst finding about an entity, with the titles of all of them. */
export interface Weakness {
  level: Level;
  notes: string[];
}

export type Emphasis = "lit" | "dim" | undefined;

export interface NodeData extends Record<string, unknown> {
  entity: Entity;
  role: MapNode["role"];
  kindLabel: string;
  horizontal: boolean;
  weakness?: Weakness;
  /** Named as failing by an open incident. */
  failing: boolean;
}

interface Point {
  x: number;
  y: number;
}

export interface EdgeData extends Record<string, unknown> {
  points: Point[];
  /** Slot of the data asset's colour, 1 to 8. Absent on dependency edges. */
  tone?: number;
  label?: { text: string; note?: string; restricted: boolean; at: Point; width: number };
  emphasis: Emphasis;
}

export function toneOf(pillar: string): string {
  return `var(--series-${PILLARS.indexOf(pillar) + 1})`;
}

/** One glyph per pillar, so a node's kind reads without relying on its colour. */
export function PillarIcon(props: { pillar: string }) {
  const paths: Record<string, string> = {
    customer: "M8 8a2.6 2.6 0 100-5.2A2.6 2.6 0 008 8zM3 13.5c.6-2.4 2.5-3.6 5-3.6s4.400 1.200 5 3.600",
    business_service: "M2.500 5.500h11v7.500h-11zM6 5.500V3.500h4v2M2.500 9h11",
    people: "M6 7.500a2.200 2.200 0 100-4.400 2.200 2.200 0 000 4.400zM1.800 13c.5-2 2-3.100 4.200-3.100s3.700 1.100 4.200 3.100M10.800 7.300a2 2 0 000-4M12 9.900c1.300.4 2.100 1.400 2.400 3.100",
    processes: "M2.500 4h6.500a2.500 2.500 0 010 5H7a2.500 2.500 0 000 5h6.500M11.500 12l2 2-2 2M4.500 2L2.500 4l2 2",
    technology: "M2.500 3h11v4h-11zM2.500 9h11v4h-11zM5 5h.1M5 11h.1",
    facilities: "M3 13.500v-10h6v10M9 7h4v6.500M1.500 13.500h13M5.200 6h1.600M5.200 8.500h1.600M5.200 11h1.600",
    information: "M3 4.200C3 3.100 5.200 2.300 8 2.300s5 .8 5 1.900v7.600c0 1.100-2.200 1.900-5 1.900s-5-.8-5-1.900zM3 4.200c0 1.100 2.200 1.900 5 1.900s5-.8 5-1.900M3 8c0 1.100 2.200 1.900 5 1.900s5-.8 5-1.900",
    third_party: "M9.500 2.500h4v4M13.500 2.500L8 8M6.500 3.500h-4v10h10v-4",
  };
  return (
    <svg width="18" height="18" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d={paths[props.pillar] ?? "M3 3h10v10H3z"} />
    </svg>
  );
}

function EntityNode({ data, selected }: NodeProps<Node<NodeData>>) {
  const { entity, role, kindLabel, horizontal, weakness, failing } = data;
  const classes = ["map-node"];
  if (role === "focus") classes.push("focus");
  if (selected) classes.push("selected");
  if (weakness) classes.push(`weak-${weakness.level}`);
  if (failing) classes.push("failing");
  const status = failing ? "Failing in an open incident" : weakness?.notes[0];
  return (
    <div
      className={classes.join(" ")}
      style={{ width: NODE_WIDTH, height: NODE_HEIGHT, ["--tone" as string]: toneOf(entity.pillar) }}
      title={[`${entity.name} (${kindLabel})`, ...(failing ? ["Failing in an open incident"] : []), ...(weakness?.notes ?? [])].join("\n")}
    >
      <Handle type="target" position={horizontal ? Position.Left : Position.Top} isConnectable={false} />
      <span className="map-node-icon">
        <PillarIcon pillar={entity.pillar} />
      </span>
      <span className="map-node-text">
        <span className="map-node-name">{entity.name}</span>
        <span className="map-node-kind">{status ?? kindLabel}</span>
      </span>
      {(failing || weakness) && (
        <LevelIcon level={failing ? "critical" : weakness!.level} label={failing ? "Failing" : weakness!.level === "critical" ? "Critical weakness" : "Weakness"} />
      )}
      {entity.attestation.status !== "unattested" && <AttestationBadge status={entity.attestation.status} compact />}
      <Handle type="source" position={horizontal ? Position.Right : Position.Bottom} isConnectable={false} />
    </div>
  );
}

/** A path through the points with rounded corners. */
function roundedPath(points: Point[]): string {
  const first = points[0]!;
  let d = `M ${first.x} ${first.y}`;
  for (let i = 1; i < points.length - 1; i++) {
    const prev = points[i - 1]!;
    const corner = points[i]!;
    const next = points[i + 1]!;
    const before = Math.hypot(corner.x - prev.x, corner.y - prev.y);
    const after = Math.hypot(next.x - corner.x, next.y - corner.y);
    const r = Math.min(CORNER, before / 2, after / 2);
    if (r < 1) {
      d += ` L ${corner.x} ${corner.y}`;
      continue;
    }
    const enter = { x: corner.x + ((prev.x - corner.x) * r) / before, y: corner.y + ((prev.y - corner.y) * r) / before };
    const leave = { x: corner.x + ((next.x - corner.x) * r) / after, y: corner.y + ((next.y - corner.y) * r) / after };
    d += ` L ${enter.x} ${enter.y} Q ${corner.x} ${corner.y} ${leave.x} ${leave.y}`;
  }
  const last = points[points.length - 1]!;
  return `${d} L ${last.x} ${last.y}`;
}

/** A triangle at the last point, pointing along the last segment. */
function arrowHead(points: Point[]): string {
  const tip = points[points.length - 1]!;
  const from = points[points.length - 2] ?? tip;
  const length = Math.hypot(tip.x - from.x, tip.y - from.y) || 1;
  const ux = (tip.x - from.x) / length;
  const uy = (tip.y - from.y) / length;
  const base = { x: tip.x - ux * ARROW_LENGTH, y: tip.y - uy * ARROW_LENGTH };
  return `M ${tip.x} ${tip.y} L ${base.x - uy * ARROW_HALF_WIDTH} ${base.y + ux * ARROW_HALF_WIDTH} L ${base.x + uy * ARROW_HALF_WIDTH} ${base.y - ux * ARROW_HALF_WIDTH} Z`;
}

/** An edge drawn along the route the layout chose, so edges do not pile onto one line. */
function RoutedEdge({ id, data, sourceX, sourceY, targetX, targetY }: EdgeProps<Edge<EdgeData>>) {
  const points = data && data.points.length >= 2 ? data.points : [{ x: sourceX, y: sourceY }, { x: targetX, y: targetY }];
  const tone = data?.tone ? { ["--tone" as string]: `var(--series-${data.tone})` } : undefined;
  const label = data?.label;
  return (
    <g style={tone}>
      <BaseEdge id={id} path={roundedPath(points)} />
      <path className="map-edge-arrow" d={arrowHead(points)} />
      {label && (
        <EdgeLabelRenderer>
          <span
            className={`flow-chip nopan${data.emphasis ? ` ${data.emphasis}` : ""}`}
            style={{ ...tone, transform: `translate(${label.at.x}px, ${label.at.y}px)`, width: label.width, height: CHIP_HEIGHT }}
            title={label.restricted ? "Restricted data" : undefined}
          >
            {label.restricted && (
              <svg width="12" height="12" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" role="img" aria-label="Restricted data">
                <path d="M4 7.500h8v6H4zM5.500 7.500V5a2.500 2.500 0 015 0v2.500" />
              </svg>
            )}
            <span>{label.text}</span>
            {label.note && <span className="flow-chip-note">{label.note}</span>}
          </span>
        </EdgeLabelRenderer>
      )}
    </g>
  );
}

export const nodeTypes = { entity: EntityNode };
export const edgeTypes = { routed: RoutedEdge };

export interface DataAsset {
  name: string;
  classification?: string;
  tone?: number;
}

/** The data assets carried by the given flows, each with a fixed colour slot. */
export function dataAssets(relationships: Relationship[], classifications: Map<string, string>): DataAsset[] {
  const names = [...new Set(relationships.map((r) => r.attributes.data_asset).filter((a): a is string => typeof a === "string"))].sort();
  return names.map((name, i) => ({ name, classification: classifications.get(name), tone: i < TONES ? i + 1 : undefined }));
}

function chipWidth(text: string, note: string | undefined, restricted: boolean): number {
  return Math.round(22 + text.length * 6.6 + (note ? 10 + note.length * 6.2 : 0) + (restricted ? 16 : 0));
}

/**
 * Moves a label the layout placed beside its edge onto the edge: the nearest
 * horizontal run of the route that passes under the label. Returns the
 * label's top-left corner.
 */
function onRoute(points: Point[], placed: Point, width: number): Point {
  const centre = placed.x + width / 2;
  let best: number | undefined;
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1]!;
    const b = points[i]!;
    if (Math.abs(a.y - b.y) > 0.5 || centre < Math.min(a.x, b.x) || centre > Math.max(a.x, b.x)) continue;
    if (best === undefined || Math.abs(a.y - placed.y) < Math.abs(best - placed.y)) best = a.y;
  }
  return best === undefined ? placed : { x: placed.x, y: best - CHIP_HEIGHT / 2 };
}

export interface Laid {
  nodes: Node<NodeData>[];
  edges: Edge<EdgeData>[];
}

export async function layout(input: {
  nodes: MapNode[];
  relationships: Relationship[];
  view: View;
  kindLabels: Map<string, string>;
  weaknesses: Map<string, Weakness>;
  failing: Set<string>;
  assets: DataAsset[];
}): Promise<Laid> {
  const { nodes, relationships, view } = input;
  const horizontal = view === "flows";
  const assetByName = new Map(input.assets.map((a) => [a.name, a]));

  const labels = new Map<string, { text: string; note?: string; restricted: boolean; width: number }>();
  if (horizontal) {
    for (const r of relationships) {
      const text = typeof r.attributes.data_asset === "string" ? r.attributes.data_asset : undefined;
      if (!text) continue;
      const note = typeof r.attributes.jurisdiction === "string" ? r.attributes.jurisdiction : undefined;
      const restricted = assetByName.get(text)?.classification === "restricted";
      labels.set(r.id, { text, note, restricted, width: chipWidth(text, note, restricted) });
    }
  }

  const result = await elk.layout({
    id: "root",
    layoutOptions: {
      "elk.algorithm": "layered",
      "elk.direction": horizontal ? "RIGHT" : "DOWN",
      "elk.edgeRouting": "ORTHOGONAL",
      "elk.layered.spacing.nodeNodeBetweenLayers": horizontal ? "40" : "88",
      "elk.layered.spacing.edgeNodeBetweenLayers": "28",
      "elk.layered.spacing.edgeEdgeBetweenLayers": "14",
      "elk.spacing.nodeNode": "36",
      "elk.spacing.edgeNode": "24",
      "elk.spacing.edgeEdge": "14",
      "elk.spacing.edgeLabel": "6",
      "elk.edgeLabels.inline": "true",
      "elk.layered.nodePlacement.strategy": "NETWORK_SIMPLEX",
    },
    children: nodes.map((n) => ({ id: n.entity.id, width: NODE_WIDTH, height: NODE_HEIGHT })),
    edges: relationships.map((r) => {
      const label = labels.get(r.id);
      return {
        id: r.id,
        sources: [r.source_id],
        targets: [r.target_id],
        labels: label ? [{ id: `${r.id}:label`, text: label.text, width: label.width, height: CHIP_HEIGHT }] : undefined,
      };
    }),
  });

  const byId = new Map(nodes.map((n) => [n.entity.id, n]));
  const routed = new Map<string, ElkExtendedEdge>((result.edges ?? []).map((e) => [e.id, e]));

  const flowNodes: Node<NodeData>[] = (result.children ?? []).map((child) => {
    const node = byId.get(child.id)!;
    return {
      id: child.id,
      type: "entity",
      position: { x: child.x ?? 0, y: child.y ?? 0 },
      data: {
        entity: node.entity,
        role: node.role,
        kindLabel: input.kindLabels.get(node.entity.kind) ?? humanise(node.entity.kind),
        horizontal,
        weakness: input.weaknesses.get(node.entity.id),
        failing: input.failing.has(node.entity.id),
      },
      draggable: false,
      connectable: false,
    };
  });

  const flowEdges: Edge<EdgeData>[] = relationships.map((r) => {
    const route = routed.get(r.id);
    const section = route?.sections?.[0];
    const points = section ? [section.startPoint, ...(section.bendPoints ?? []), section.endPoint] : [];
    const label = labels.get(r.id);
    const placed = route?.labels?.[0];
    const classes = ["map-edge"];
    if (horizontal) classes.push("flow");
    else {
      if (r.dependency_mode === "soft") classes.push("soft");
      if (r.criticality === "critical") classes.push("critical");
    }
    return {
      id: r.id,
      source: r.source_id,
      target: r.target_id,
      type: "routed",
      className: classes.join(" "),
      data: {
        points,
        tone: label ? assetByName.get(label.text)?.tone : undefined,
        label: label && placed ? { ...label, at: onRoute(points, { x: placed.x ?? 0, y: placed.y ?? 0 }, label.width) } : undefined,
        emphasis: undefined,
      },
      focusable: false,
    };
  });
  return { nodes: flowNodes, edges: flowEdges };
}

/**
 * Everything connected to one entity through the relationships shown: what it
 * reaches, and what reaches it. Used to light its paths and dim the rest.
 */
export function connected(id: string, relationships: Relationship[]): { nodes: Set<string>; edges: Set<string> } {
  const nodes = new Set([id]);
  const edges = new Set<string>();
  for (const [from, to] of [
    [(r: Relationship) => r.source_id, (r: Relationship) => r.target_id],
    [(r: Relationship) => r.target_id, (r: Relationship) => r.source_id],
  ] as const) {
    const out = new Map<string, Relationship[]>();
    for (const r of relationships) out.set(from(r), [...(out.get(from(r)) ?? []), r]);
    const seen = new Set([id]);
    const queue = [id];
    for (let i = 0; i < queue.length; i++) {
      for (const r of out.get(queue[i]!) ?? []) {
        edges.add(r.id);
        if (seen.has(to(r))) continue;
        seen.add(to(r));
        nodes.add(to(r));
        queue.push(to(r));
      }
    }
  }
  return { nodes, edges };
}
