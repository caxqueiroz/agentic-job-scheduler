import { Code, ConnectError, createClient, type Client, type Interceptor, type Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";

import { AccessService } from "./gen/ajs/v1/access_pb";
import { AuthService } from "./gen/ajs/v1/auth_pb";
import { CalendarService } from "./gen/ajs/v1/calendar_pb";
import { InsightsService } from "./gen/ajs/v1/insights_pb";
import { JobService } from "./gen/ajs/v1/job_pb";
import { NotificationService } from "./gen/ajs/v1/notification_pb";
import { RunService } from "./gen/ajs/v1/run_pb";
import { ScheduleService } from "./gen/ajs/v1/schedule_pb";
import { Scope, TokenService } from "./gen/ajs/v1/token_pb";
import { WebhookService } from "./gen/ajs/v1/webhook_pb";
import { WorkerService } from "./gen/ajs/v1/worker_pb";

export type Clients = {
  access: Client<typeof AccessService>;
  auth: Client<typeof AuthService>;
  calendars: Client<typeof CalendarService>;
  insights: Client<typeof InsightsService>;
  jobs: Client<typeof JobService>;
  notifications: Client<typeof NotificationService>;
  runs: Client<typeof RunService>;
  schedules: Client<typeof ScheduleService>;
  tokens: Client<typeof TokenService>;
  webhooks: Client<typeof WebhookService>;
  workers: Client<typeof WorkerService>;
};

export function makeClients(transport: Transport): Clients {
  return {
    access: createClient(AccessService, transport),
    auth: createClient(AuthService, transport),
    calendars: createClient(CalendarService, transport),
    insights: createClient(InsightsService, transport),
    jobs: createClient(JobService, transport),
    notifications: createClient(NotificationService, transport),
    runs: createClient(RunService, transport),
    schedules: createClient(ScheduleService, transport),
    tokens: createClient(TokenService, transport),
    webhooks: createClient(WebhookService, transport),
    workers: createClient(WorkerService, transport),
  };
}

// bearer adds the token to every call (when present) and reports rejected
// credentials so the app can return to sign-in.
export function bearer(getToken: () => string | null, onUnauthenticated: () => void): Interceptor {
  return (next) => async (req) => {
    const token = getToken();
    if (token) {
      req.header.set("Authorization", `Bearer ${token}`);
    }
    try {
      return await next(req);
    } catch (err) {
      if (ConnectError.from(err).code === Code.Unauthenticated) {
        onUnauthenticated();
      }
      throw err;
    }
  };
}

// webTransport talks to the API on the UI's own origin: nginx (and the Vite
// dev server) proxy /ajs.v1.* to the API, so no CORS is needed and HttpOnly
// SSO cookies are sent automatically on same-origin calls.
export function webTransport(interceptor: Interceptor): Transport {
  return createConnectTransport({ baseUrl: window.location.origin, interceptors: [interceptor] });
}

export type AuthProviderInfo = {
  id: string;
  name: string;
};

export type AuthProviders = {
  providers: AuthProviderInfo[];
  tokenLogin: boolean;
};

// fetchAuthProviders queries GET /auth/providers for enabled SSO IdPs. When
// unreachable (e.g. unit tests without an HTTP server), falls back to token login.
export async function fetchAuthProviders(): Promise<AuthProviders> {
  try {
    const res = await fetch("/auth/providers", { credentials: "same-origin" });
    if (!res.ok) {
      return { providers: [], tokenLogin: true };
    }
    const data = (await res.json()) as { providers?: AuthProviderInfo[]; token_login?: boolean };
    return {
      providers: Array.isArray(data.providers) ? data.providers : [],
      tokenLogin: data.token_login ?? true,
    };
  } catch {
    return { providers: [], tokenLogin: true };
  }
}

// logoutSSO revokes the browser's HttpOnly SSO session cookie on the API.
export async function logoutSSO(): Promise<void> {
  try {
    await fetch("/auth/logout", {
      method: "POST",
      credentials: "same-origin",
      headers: { "X-AJS-CSRF": "1" },
    });
  } catch {
    // Best effort: local state is always cleared.
  }
}

// hasScope reports whether scopes grant want. Admin grants every scope.
export function hasScope(scopes: readonly Scope[], want: Scope): boolean {
  return scopes.includes(Scope.ADMIN) || scopes.includes(want);
}

// errorMessage turns any thrown value into a short message for the page.
export function errorMessage(err: unknown): string {
  return ConnectError.from(err).rawMessage;
}

const tokenKey = "ajs.token";

// The token lives in sessionStorage: it is gone when the tab closes and is
// never logged.
export const tokenStore = {
  get: (): string | null => sessionStorage.getItem(tokenKey),
  set: (token: string) => sessionStorage.setItem(tokenKey, token),
  clear: () => sessionStorage.removeItem(tokenKey),
};
