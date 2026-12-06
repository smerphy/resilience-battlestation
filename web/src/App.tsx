import { useEffect, useMemo, useState } from "react";
import { AppCtx, request, type AppContext } from "./api";
import { startSession, type Session, type SessionResult } from "./auth";
import { formatDateTime } from "./format";
import { Attestations } from "./pages/Attestations";
import { Discovery } from "./pages/Discovery";
import { Findings } from "./pages/Findings";
import { Incidents, OpenIncidentsLink } from "./pages/Incidents";
import { Registry } from "./pages/Registry";
import { Remediation } from "./pages/Remediation";
import { Scenarios } from "./pages/Scenarios";
import { ServiceMap } from "./pages/ServiceMap";
import type { Me, Taxonomy } from "./types";

type Route = { page: "registry" } | { page: "map"; entityId?: string } | { page: "attestations" } | { page: "findings" } | { page: "discovery" }
  | { page: "scenarios" }
  | { page: "remediation" }
  | { page: "incidents"; incidentId?: string };

function parseRoute(hash: string): Route {
  const [, page, arg] = hash.replace(/^#/, "").split("/");
  if (page === "map") return { page: "map", entityId: arg || undefined };
  if (page === "attestations") return { page: "attestations" };
  if (page === "findings") return { page: "findings" };
  if (page === "discovery") return { page: "discovery" };
  if (page === "scenarios") return { page: "scenarios" };
  if (page === "remediation") return { page: "remediation" };
  if (page === "incidents") return { page: "incidents", incidentId: arg || undefined };
  return { page: "registry" };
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

  const tabs: { page: Route["page"]; label: string; href: string }[] = [
    { page: "registry", label: "Service registry", href: "#/registry" },
    { page: "map", label: "Service map", href: "#/map" },
    { page: "attestations", label: "Attestations", href: "#/attestations" },
    { page: "findings", label: "Vulnerabilities", href: "#/findings" },
    { page: "scenarios", label: "Scenario testing", href: "#/scenarios" },
    { page: "remediation", label: "Remediation", href: "#/remediation" },
    { page: "incidents", label: "Incidents", href: "#/incidents" },
    { page: "discovery", label: "Discovery", href: "#/discovery" },
  ];

  return (
    <AppCtx.Provider value={ctx}>
      <header className="topbar">
        <span className="brand">Resilience Battlestation</span>
        <nav aria-label="Main">
          {tabs.map((tab) => (
            <a key={tab.page} href={tab.href} aria-current={route.page === tab.page ? "page" : undefined}>
              {tab.label}
            </a>
          ))}
        </nav>
        <div className="topbar-right">
          <OpenIncidentsLink />
          <TimeControl validAt={validAt} onChange={setValidAt} />
          <span className="who" title={`Roles: ${ctx.me.roles.join(", ")}`}>
            {ctx.me.name}
          </span>
          <button className="button small" onClick={() => void session.signOut()}>
            Sign out
          </button>
        </div>
      </header>
      {validAt && (
        <div className="banner" role="status">
          Viewing the position at {formatDateTime(validAt)}. Changes are disabled.{" "}
          <button className="link" onClick={() => setValidAt(null)}>
            Return to now
          </button>
        </div>
      )}
      <main className="page">
        {route.page === "registry" && <Registry />}
        {route.page === "map" && <ServiceMap entityId={route.entityId} />}
        {route.page === "attestations" && <Attestations />}
        {route.page === "findings" && <Findings />}
        {route.page === "discovery" && <Discovery />}
        {route.page === "scenarios" && <Scenarios />}
        {route.page === "remediation" && <Remediation />}
        {route.page === "incidents" && <Incidents incidentId={route.incidentId} />}
      </main>
    </AppCtx.Provider>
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
