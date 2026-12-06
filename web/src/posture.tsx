import { createContext, useContext, useEffect, type ReactNode } from "react";
import { useApp, useLoad, type Loaded } from "./api";
import type { Posture } from "./types";

const PostureCtx = createContext<Loaded<Posture> | null>(null);

/** How often a live board is refreshed, so incident clocks stay close to true. */
const REFRESH_MS = 60_000;

/**
 * Loads the posture board once for the navigation and every page that reads
 * it. Pages that change what it shows call reload.
 */
export function PostureProvider(props: { children: ReactNode }) {
  const { live } = useApp();
  const posture = useLoad<Posture>("/v1/posture");
  const reload = posture.reload;
  useEffect(() => {
    if (!live) return;
    const timer = setInterval(reload, REFRESH_MS);
    return () => clearInterval(timer);
  }, [live, reload]);
  return <PostureCtx.Provider value={posture}>{props.children}</PostureCtx.Provider>;
}

export function usePosture(): Loaded<Posture> {
  const ctx = useContext(PostureCtx);
  if (!ctx) throw new Error("PostureCtx is not provided");
  return ctx;
}
