import { useEffect, useMemo, useRef, useState } from "react";
import { useApp, useLoad } from "./api";
import { humanise } from "./format";
import { usePosture } from "./posture";
import type { Entity } from "./types";

export interface Destination {
  label: string;
  hint: string;
  href: string;
}

const MAX_RESULTS = 12;

/** Search across pages, services and everything on the map, from the keyboard. */
export function Palette(props: { pages: Destination[]; onClose: () => void }) {
  const { taxonomy } = useApp();
  const posture = usePosture();
  const entities = useLoad<{ entities: Entity[] }>("/v1/entities");
  const ref = useRef<HTMLDialogElement>(null);
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);

  useEffect(() => {
    ref.current?.showModal();
  }, []);

  const all = useMemo<Destination[]>(() => {
    const kindLabels = new Map(taxonomy.entity_kinds.map((k) => [k.code, k.label]));
    const services = posture.data?.services ?? [];
    const important = new Set(services.map((s) => s.registry.service_id));
    return [
      ...services.map((s) => ({ label: s.registry.service_name, hint: "Important business service", href: `#/service/${s.registry.service_id}` })),
      ...props.pages,
      ...(entities.data?.entities ?? [])
        .filter((e) => !important.has(e.id))
        .map((e) => ({ label: e.name, hint: kindLabels.get(e.kind) ?? humanise(e.kind), href: `#/map/${e.id}` })),
    ];
  }, [taxonomy, posture.data, entities.data, props.pages]);

  const results = useMemo(() => {
    const terms = query.toLowerCase().split(/\s+/).filter(Boolean);
    const matches = all.filter((d) => {
      const text = `${d.label} ${d.hint}`.toLowerCase();
      return terms.every((t) => text.includes(t));
    });
    // Names that start with the query come before names that only contain it.
    const q = query.trim().toLowerCase();
    if (q) matches.sort((a, b) => Number(b.label.toLowerCase().startsWith(q)) - Number(a.label.toLowerCase().startsWith(q)));
    return matches.slice(0, MAX_RESULTS);
  }, [all, query]);

  useEffect(() => setActive(0), [query]);

  const go = (d: Destination | undefined) => {
    if (!d) return;
    location.hash = d.href;
    props.onClose();
  };

  return (
    <dialog ref={ref} className="dialog palette" onClose={props.onClose} aria-label="Jump to">
      <input
        type="text"
        role="combobox"
        aria-expanded="true"
        aria-controls="palette-results"
        aria-activedescendant={results[active] ? `palette-option-${active}` : undefined}
        aria-label="Jump to a page, service, system or supplier"
        placeholder="Jump to a page, service, system or supplier"
        value={query}
        autoFocus
        onChange={(e) => setQuery(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") {
            e.preventDefault();
            setActive((i) => Math.min(results.length - 1, i + 1));
          } else if (e.key === "ArrowUp") {
            e.preventDefault();
            setActive((i) => Math.max(0, i - 1));
          } else if (e.key === "Enter") {
            e.preventDefault();
            go(results[active]);
          }
        }}
      />
      <ul id="palette-results" role="listbox" aria-label="Results">
        {results.map((d, i) => (
          <li
            key={d.href}
            id={`palette-option-${i}`}
            role="option"
            aria-selected={i === active}
            onMouseEnter={() => setActive(i)}
            onClick={() => go(d)}
          >
            <span>{d.label}</span>
            <span className="muted">{d.hint}</span>
          </li>
        ))}
        {results.length === 0 && <li className="muted palette-empty">{entities.loading ? "Loading…" : "Nothing matches."}</li>}
      </ul>
    </dialog>
  );
}
