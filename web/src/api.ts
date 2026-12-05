import { createContext, useCallback, useContext, useEffect, useState } from "react";
import type { Session } from "./auth";
import type { Me, Taxonomy } from "./types";

export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

export interface AppContext {
  session: Session;
  me: Me;
  taxonomy: Taxonomy;
  /** ISO timestamp being viewed, or null for now. */
  validAt: string | null;
  can: (role: "viewer" | "editor" | "approver") => boolean;
  /** True when viewing the present, so changes are allowed. */
  live: boolean;
}

export const AppCtx = createContext<AppContext | null>(null);

export function useApp(): AppContext {
  const ctx = useContext(AppCtx);
  if (!ctx) throw new Error("AppCtx is not provided");
  return ctx;
}

export async function request<T>(session: Session, path: string, init?: { method?: string; body?: unknown }): Promise<T> {
  const response = await fetch(path, {
    method: init?.method ?? "GET",
    headers: {
      Authorization: `Bearer ${session.token}`,
      ...(init?.body !== undefined ? { "Content-Type": "application/json" } : {}),
    },
    body: init?.body !== undefined ? JSON.stringify(init.body) : undefined,
  });
  if (response.status === 401) {
    await session.expired();
    throw new ApiError("Your session has expired.", 401);
  }
  if (response.status === 204) return undefined as T;
  const payload = await response.json().catch(() => null);
  if (!response.ok) {
    throw new ApiError(payload?.error ?? `Request failed with status ${response.status}.`, response.status);
  }
  return payload as T;
}

/** Appends the viewed point in time to a read path. */
export function at(path: string, validAt: string | null): string {
  if (!validAt) return path;
  return `${path}${path.includes("?") ? "&" : "?"}valid_at=${encodeURIComponent(validAt)}`;
}

export interface Loaded<T> {
  data: T | null;
  error: string | null;
  loading: boolean;
  reload: () => void;
}

/** Loads a read path, again whenever it or the viewed time changes. */
export function useLoad<T>(path: string | null): Loaded<T> {
  const { session, validAt } = useApp();
  const [state, setState] = useState<{ data: T | null; error: string | null; loading: boolean }>({
    data: null,
    error: null,
    loading: path !== null,
  });
  const [version, setVersion] = useState(0);
  const reload = useCallback(() => setVersion((v) => v + 1), []);

  useEffect(() => {
    if (path === null) {
      setState({ data: null, error: null, loading: false });
      return;
    }
    let cancelled = false;
    setState((s) => ({ ...s, loading: true, error: null }));
    request<T>(session, at(path, validAt))
      .then((data) => !cancelled && setState({ data, error: null, loading: false }))
      .catch((e: unknown) => !cancelled && setState({ data: null, error: e instanceof Error ? e.message : String(e), loading: false }));
    return () => {
      cancelled = true;
    };
  }, [session, path, validAt, version]);

  return { ...state, reload };
}
