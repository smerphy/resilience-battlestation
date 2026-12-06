import { useEffect, useMemo, useState } from "react";
import { AppCtx, request, useApp, type AppContext } from "./api";
import { startSession, type Session, type SessionResult } from "./auth";
import { formatDateTime } from "./format";
import { Attestations } from "./pages/Attestations";
import { Discovery } from "./pages/Discovery";
import { Findings } from "./pages/Findings";
import { Incidents, OpenIncidentsLink } from "./pages/Incidents";
import { Palette, type Destination } from "./Palette";
import { PostureProvider, usePosture } from "./posture";
import { PosturePage } from "./pages/Posture";
import { ServiceWorkspace } from "./pages/ServiceWorkspace";
import { LevelIcon } from "./components";
import { Registry } from "./pages/Registry";
import { Remediation } from "./pages/Remediation";
import { ThirdParties } from "./pages/ThirdParties";
import { Scenarios } from "./pages/Scenarios";
import { ServiceMap } from "./pages/ServiceMap";
import type { Me, Taxonomy } from "./types";

type Route = { page: "posture" } | { page: "service"; serviceId: string } | { page: "registry" } | { page: "map"; entityId?: string } | { page: "attestations" } | { page: "findings" } | { page: "discovery" }
  | { page: "scenarios" }
  | { page: "remediation" }
  | { page: "third-parties" }
  | { page: "incidents"; incidentId?: string };

function parseRoute(hash: string): Route {
  const [, page, arg] = hash.replace(/^#/, "").split("/");
  if (page === "service" && arg) return { page: "service", serviceId: arg };
  if (page === "registry") return { page: "registry" };
  if (page === "map") return { page: "map", entityId: arg || undefined };
  if (page === "attestations") return { page: "attestations" };
  if (page === "findings") return { page: "findings" };
  if (page === "discovery") return { page: "discovery" };
  if (page === "scenarios") return { page: "scenarios" };
  if (page === "remediation") return { page: "remediation" };
  if (page === "third-parties") return { page: "third-parties" };
  if (page === "incidents") return { page: "incidents", incidentId: arg || undefined };
  return { page: "posture" };
}

function useRoute(): Route {
  const [route, setRoute] = useState(() => parseRoute(location.hash));
  useEffect(() => {
    const onChange = () => setRoute(parseRoute(location.hash));
    addEventListener("hashchange", onChange);
    return () => removeEventListener("hashchange", onChange);
  }, []);
  return route;
}

export function App() {
  const [result, setResult] = useState<SessionResult | null>(null);
  useEffect(() => {
    startSession().then(setResult);
  }, []);

  if (!result || result.kind === "redirecting") return <Splash>Signing in…</Splash>;
  if (result.kind === "error") return <Splash error>{result.message}</Splash>;
  if (result.kind === "need-dev-token") return <DevTokenPrompt submit={result.submit} />;
  return <Shell session={result.session} />;
}

function Splash(props: { error?: boolean; children: string }) {
  return (
    <main className="splash">
      <h1>Resilience Battlestation</h1>
      <p className={props.error ? "error" : "muted"} role={props.error ? "alert" : undefined}>
        {props.children}
      </p>
    </main>
  );
}

function DevTokenPrompt(props: { submit: (token: string) => void }) {
  const [token, setToken] = useState("");
  return (
    <main className="splash">
      <h1>Resilience Battlestation</h1>
      <form
        className="card token-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (token.trim()) props.submit(token);
        }}
      >
        <p>This server uses development sign-in. Enter a development token.</p>
        <input
          type="password"
          value={token}
          onChange={(e) => setToken(e.target.value)}
          aria-label="Development token"
          autoFocus
        />
        <button className="button primary" type="submit">
          Sign in
        </button>
      </form>
    </main>
  );
}

function Shell(props: { session: Session }) {
  const { session } = props;
  const route = useRoute();
  const [me, setMe] = useState<Me | null>(null);
  const [taxonomy, setTaxonomy] = useState<Taxonomy | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [validAt, setValidAt] = useState<string | null>(null);

  useEffect(() => {
    request<Me>(session, "/v1/me")
      .then((who) => {
        setMe(who);
        if (who.roles.length > 0) return request<Taxonomy>(session, "/v1/taxonomy").then(setTaxonomy);
      })
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)));
  }, [session]);

  const ctx = useMemo<AppContext | null>(() => {
    if (!me || !taxonomy) return null;
    return {
      session,
      me,
      taxonomy,
      validAt,
      live: validAt === null,
      can: (role) => (role === "viewer" ? me.roles.length > 0 : me.roles.includes(role)),
    };
  }, [session, me, taxonomy, validAt]);

  if (error) return <Splash error>{error}</Splash>;
  if (me && me.roles.length === 0) {
    return <Splash error>{`${me.name} is signed in but has no role in this application. Ask an administrator for access.`}</Splash>;
  }
  if (!ctx) return <Splash>Loading…</Splash>;

  return (
    <AppCtx.Provider value={ctx}>
      <PostureProvider>
        <Frame route={route} validAt={validAt} setValidAt={setValidAt} />
      </PostureProvider>
    </AppCtx.Provider>
  );
}

const sections: { label: string; links: (Destination & { page: Route["page"] })[] }[] = [
  {
    label: "Across services",
    links: [
      { page: "map", label: "Service map", hint: "Page", href: "#/map" },
      { page: "findings", label: "Vulnerabilities", hint: "Page", href: "#/findings" },
      { page: "scenarios", label: "Scenario testing", hint: "Page", href: "#/scenarios" },
      { page: "remediation", label: "Remediation", hint: "Page", href: "#/remediation" },
      { page: "incidents", label: "Incidents", hint: "Page", href: "#/incidents" },
      { page: "third-parties", label: "Third parties", hint: "Page", href: "#/third-parties" },
    ],
  },
  {
    label: "Records",
    links: [
      { page: "registry", label: "Designations and tolerances", hint: "Page", href: "#/registry" },
      { page: "attestations", label: "Attestations", hint: "Page", href: "#/attestations" },
      { page: "discovery", label: "Discovery", hint: "Page", href: "#/discovery" },
    ],
  },
];
const posturePage: Destination = { label: "Resilience posture", hint: "Page", href: "#/posture" };
const allPages: Destination[] = [posturePage, ...sections.flatMap((s) => s.links)];
const isMac = /Mac|iPhone|iPad/.test(navigator.platform);

function Frame(props: { route: Route; validAt: string | null; setValidAt: (iso: string | null) => void }) {
  const { route, validAt } = props;
  const { session, me } = useApp();
  const posture = usePosture();
  const [palette, setPalette] = useState(false);
  // On a narrow screen the navigation is folded away until asked for.
  const [menuOpen, setMenuOpen] = useState(false);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPalette(true);
      }
    };
    addEventListener("keydown", onKey);
    return () => removeEventListener("keydown", onKey);
  }, []);

  // Other pages change what the board shows (an incident opened, an action
  // raised), so it is read again on every navigation.
  const reloadPosture = posture.reload;
  const routeKey = `${route.page}/${"serviceId" in route ? route.serviceId : ""}`;
  useEffect(() => reloadPosture(), [reloadPosture, routeKey]);
  const fullRoute = `${routeKey}/${"entityId" in route ? route.entityId : ""}/${"incidentId" in route ? route.incidentId : ""}`;
  useEffect(() => setMenuOpen(false), [fullRoute]);

  const current = (on: boolean) => (on ? "page" : undefined);
  const services = posture.data?.services ?? [];

  return (
    <div className="shell">
      <nav className="sidebar" aria-label="Main">
        <div className="sidebar-head">
          <a className="brand" href="#/posture">
            Resilience Battlestation
          </a>
          <button className="button small menu-toggle" aria-expanded={menuOpen} aria-controls="nav-body" onClick={() => setMenuOpen((o) => !o)}>
            Menu
          </button>
        </div>
        <div id="nav-body" className={`nav-body${menuOpen ? " open" : ""}`}>
        <button className="jump" onClick={() => setPalette(true)}>
          <span>Jump to…</span>
          <kbd>{isMac ? "⌘K" : "Ctrl K"}</kbd>
        </button>
        <a className="nav-link" href="#/posture" aria-current={current(route.page === "posture")}>
          Resilience posture
        </a>
        <div className="nav-group">
          <h2>Important business services</h2>
          {services.map((s) => (
            <a
              key={s.registry.service_id}
              className="nav-link nav-service"
              href={`#/service/${s.registry.service_id}`}
              aria-current={current(route.page === "service" && route.serviceId === s.registry.service_id)}
            >
              <LevelIcon level={s.overall} />
              <span>{s.registry.service_name}</span>
            </a>
          ))}
          {posture.data && services.length === 0 && <p className="muted nav-empty">None approved yet.</p>}
        </div>
        {sections.map((section) => (
          <div className="nav-group" key={section.label}>
            <h2>{section.label}</h2>
            {section.links.map((link) => (
              <a key={link.page} className="nav-link" href={link.href} aria-current={current(route.page === link.page)}>
                {link.label}
              </a>
            ))}
          </div>
        ))}
        </div>
      </nav>
      <div className="shell-main">
        <header className="topbar">
          <OpenIncidentsLink />
          <span className="spacer" />
          <TimeControl validAt={validAt} onChange={props.setValidAt} />
          <span className="who" title={`Roles: ${me.roles.join(", ")}`}>
            {me.name}
          </span>
          <button className="button small" onClick={() => void session.signOut()}>
            Sign out
          </button>
        </header>
        {validAt && (
          <div className="banner" role="status">
            Viewing the position at {formatDateTime(validAt)}. Changes are disabled.{" "}
            <button className="link" onClick={() => props.setValidAt(null)}>
              Return to now
            </button>
          </div>
        )}
        <main className="page">
          {route.page === "posture" && <PosturePage />}
          {route.page === "service" && <ServiceWorkspace serviceId={route.serviceId} />}
          {route.page === "registry" && <Registry />}
          {route.page === "map" && <ServiceMap entityId={route.entityId} />}
          {route.page === "attestations" && <Attestations />}
          {route.page === "findings" && <Findings />}
          {route.page === "discovery" && <Discovery />}
          {route.page === "scenarios" && <Scenarios />}
          {route.page === "remediation" && <Remediation />}
          {route.page === "third-parties" && <ThirdParties />}
          {route.page === "incidents" && <Incidents incidentId={route.incidentId} />}
        </main>
      </div>
      {palette && <Palette pages={allPages} onClose={() => setPalette(false)} />}
    </div>
  );
}

function TimeControl(props: { validAt: string | null; onChange: (iso: string | null) => void }) {
  // datetime-local works in local time without a zone suffix.
  const local = props.validAt ? toLocalInput(new Date(props.validAt)) : "";
  return (
    <label className="time-control">
      <span>View as at</span>
      <input
        type="datetime-local"
        value={local}
        max={toLocalInput(new Date())}
        onChange={(e) => props.onChange(e.target.value ? new Date(e.target.value).toISOString() : null)}
      />
    </label>
  );
}

function toLocalInput(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}
