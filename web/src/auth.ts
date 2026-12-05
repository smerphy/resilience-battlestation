import { UserManager, WebStorageStateStore } from "oidc-client-ts";
import type { UIConfig } from "./types";

// Session storage keeps the token out of other tabs and clears it when the
// tab closes.
const DEV_TOKEN_KEY = "battlestation.dev-token";

export interface Session {
  mode: UIConfig["auth_mode"];
  token: string;
  signOut: () => Promise<void>;
  /** Called when the API rejects the token. */
  expired: () => Promise<void>;
}

export type SessionResult =
  | { kind: "ready"; session: Session }
  | { kind: "need-dev-token"; submit: (token: string) => void }
  | { kind: "redirecting" }
  | { kind: "error"; message: string };

export async function startSession(): Promise<SessionResult> {
  let config: UIConfig;
  try {
    const response = await fetch("/config.json");
    if (!response.ok) throw new Error(`status ${response.status}`);
    config = (await response.json()) as UIConfig;
  } catch {
    return { kind: "error", message: "The server could not be reached." };
  }

  if (config.auth_mode === "dev-token") {
    const clear = async () => {
      sessionStorage.removeItem(DEV_TOKEN_KEY);
      location.reload();
    };
    const token = sessionStorage.getItem(DEV_TOKEN_KEY);
    if (!token) {
      return {
        kind: "need-dev-token",
        submit: (value) => {
          sessionStorage.setItem(DEV_TOKEN_KEY, value.trim());
          location.reload();
        },
      };
    }
    return { kind: "ready", session: { mode: config.auth_mode, token, signOut: clear, expired: clear } };
  }

  if (!config.oidc_issuer || !config.oidc_client_id) {
    return {
      kind: "error",
      message: "Sign-in is not configured. The server needs BATTLESTATION_OIDC_CLIENT_ID.",
    };
  }

  const manager = new UserManager({
    authority: config.oidc_issuer,
    client_id: config.oidc_client_id,
    redirect_uri: location.origin + "/",
    post_logout_redirect_uri: location.origin + "/",
    response_type: "code",
    scope: config.oidc_scopes ?? "openid profile email",
    userStore: new WebStorageStateStore({ store: sessionStorage }),
    automaticSilentRenew: false,
  });

  try {
    const params = new URLSearchParams(location.search);
    if (params.has("code") && params.has("state")) {
      await manager.signinRedirectCallback();
      history.replaceState(null, "", location.pathname + location.hash);
    }
    const user = await manager.getUser();
    if (!user || user.expired) {
      await manager.signinRedirect();
      return { kind: "redirecting" };
    }
    return {
      kind: "ready",
      session: {
        mode: config.auth_mode,
        token: user.access_token,
        signOut: async () => {
          await manager.removeUser();
          await manager.signoutRedirect().catch(() => location.reload());
        },
        expired: async () => {
          await manager.removeUser();
          await manager.signinRedirect();
        },
      },
    };
  } catch (error) {
    return { kind: "error", message: `Sign-in failed: ${error instanceof Error ? error.message : String(error)}` };
  }
}
