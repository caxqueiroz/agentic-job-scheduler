# Single sign-on (Google OIDC) and OpenFGA permissions: design

Status: approved, hardened with security review. Date: 2026-12-05.

## Intent

People currently sign in to the web UI by pasting a long-lived `ajs_...` API
token into `sessionStorage`. That works for local development and automation,
but for a team it has three problems:

1. **Identity.** People share or mint ad-hoc tokens rather than signing in
   with their corporate Google Workspace account. Approvals, audit logs and
   session revocation cannot be tied cleanly to a human user.
2. **Lifecycle.** Offboarding a person in Google Workspace or changing their
   team role does not update what they can do in the scheduler without manual
   token rotation.
3. **Authorization.** Scopes live on individual tokens. There is no central
   permission graph for roles, teams/groups, multi-namespace access, or
   future per-job permissions.

This design adds **OIDC single sign-on** (Google as the first IdP, behind a
provider interface so Okta, Entra ID, GitHub or generic OIDC can follow) and
moves human authorization to **OpenFGA**. API tokens (`ajs_...`) remain
unchanged for the CLI, MCP server, Python workers and automation.

## Goals

1. **Google Workspace OIDC sign-in.** Users sign in from the web UI via
   standard OIDC Authorization Code + PKCE (`S256`) + `nonce`. The browser
   holds only an `HttpOnly` session cookie; client secrets and OIDC tokens
   never reach browser JavaScript.
2. **Allowed-domain default `viewer` access.** Deployments configure allowed
   Google Workspace hosted domains (e.g. `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS`).
   On a user's **first** verified sign-in from an allowed domain, the API
   grants them `viewer` on the configured default namespace in OpenFGA (and
   `admin` if their email is in the bootstrap admin list).
3. **OpenFGA as the permission source of truth.** Every SSO-authenticated RPC
   is authorized by OpenFGA `Check` against `fga/model.fga`. No membership or
   role table is stored in Postgres.
4. **Multi-namespace & Admin access management.** Users with `can_read` on
   multiple namespaces can switch their active namespace in the UI. Namespace
   admins can view, grant and revoke OpenFGA roles from an **Admin → Access**
   tab and the `ajs` CLI.
5. **Backward compatibility.** Existing API tokens (`ajs_...`), the CLI, MCP
   server, Python worker, webhook ingest, and existing e2e flows keep working
   unchanged. When SSO/OpenFGA are not configured, the stack behaves as it
   does today.
6. **Zero external calls in tests.** Every Go test, UI test and Compose e2e
   run uses synthetic domains (`example.test`), a local fake OIDC IdP and a
   local OpenFGA container.

## Non-goals (v1)

- Per-job authorization enforcement in handlers. (`job` is included in
  `fga/model.fga` so it can be added without a breaking model migration, but
  v1 enforces permissions at the `namespace` level.)
- Migrating `api_tokens` (`ajs_...`) authorization into OpenFGA.
- Browser-based CLI login (`ajs login --sso` via loopback PKCE or device flow)
  — planned as a clean follow-up once browser SSO lands.
- Syncing Google Workspace Directory groups automatically (Google Admin SDK).
  Groups exist in `fga/model.fga` for manual or future directory sync.
- SAML 2.0 or LDAP.
- Configuring OIDC client secrets through the Admin UI (v1 configures IdPs via
  environment variables).

## Anti-goals

- Storing OIDC ID/access tokens, client secrets, or raw session tokens in
  `localStorage`, `sessionStorage`, URLs or logs.
- Logging user email addresses or other PII in `slog`, traces or metrics
  (`AGENTS.md`). Log `user_id` and `session_id` only.
- Hardcoding real company domains or real emails anywhere in source code,
  tests, fixtures, compose defaults or examples (`AGENTS.md`).
- Trusting Google's `hd` query parameter or matching email suffixes without
  verifying `email_verified == true` and the signed ID token's `hd` claim.
- Re-granting `viewer` on every login (which would silently undo an admin's
  revocation in OpenFGA).
- Failing open when OpenFGA is unreachable or misconfigured.

## Approaches considered

1. **OIDC Backend-for-Frontend (BFF) with `HttpOnly` cookie sessions (chosen)**
   versus **browser-side OIDC with JWTs in `sessionStorage` (rejected)**.
   `ui/nginx.conf` and `ui/vite.config.ts` already proxy `/ajs.v1.` to `cmd/api`
   on the same origin. Proxying `/auth/` keeps the client secret on the server,
   avoids CORS, protects session credentials from XSS, and allows immediate
   server-side revocation in Postgres.
2. **OpenFGA for human permissions (chosen)** versus **Postgres
   `namespace_memberships` table (rejected)**. OpenFGA gives an explicit,
   testable ReBAC model (`fga/model.fga`), built-in role hierarchy and group
   inheritance, `ListObjects` for namespace discovery, and a clean path to
   per-job permissions later without duplicating authorization logic in SQL.
3. **Keep `api_tokens` on Postgres scopes (chosen)** versus **check tokens
   in OpenFGA too (rejected for v1)**. Worker activities (`AppendTaskLogs`,
   `GetTaskQueue`) and automated scripts run at high frequency and already
   enforce namespace-pinned scopes in Postgres with a single indexed query.
   Keeping tokens on Postgres avoids adding FGA latency to log shipping and
   preserves full backward compatibility.
4. **First-login JIT `viewer` tuple in OpenFGA (chosen)** versus **granting
   on every login (rejected)** or **wildcard `user:*` (rejected)**. Writing
   `(user:<id>, viewer, namespace:<default>)` only when creating a new `users`
   row ensures that if an admin revokes or changes a user's role in OpenFGA,
   the next sign-in respects that decision. It also makes every user visible
   in `Admin → Access`.

---

## Architecture & Request Flows

```
Browser (UI)
  │  same origin (http://localhost:3000 or https://ajs.example.com)
  ▼
nginx (ui/nginx.conf) / Vite dev proxy (ui/vite.config.ts)
  ├── /auth/*    ──▶ cmd/api (HTTP OIDC & session handlers)
  ├── /ajs.v1.*  ──▶ cmd/api (Connect-RPC services + auth.Interceptor)
  └── /*         ──▶ static SPA
                       │
                       ├──▶ Google OIDC (discovery, /token, JWKS)
                       ├──▶ Postgres (users, user_identities, user_sessions, api_tokens)
                       └──▶ OpenFGA (Check, BatchCheck, ListObjects, Write)
```

### Login flow

1. UI loads `GET /auth/providers` → `{ "providers": [{"id": "google", "name": "Google"}], "token_login": true }`.
2. User clicks **Sign in with Google** → full-page navigation to
   `GET /auth/login/google?next=/runs` (`next` must be a relative path
   starting with `/` and not `//`).
3. `cmd/api` generates cryptographically random `state`, `nonce`, and PKCE
   `code_verifier`, seals `{provider, state, nonce, code_verifier, next, exp}`
   with `secretbox.Box` (`AJS_SECRET_KEY`, distinct AAD `"ajs.oidc.state.v1"`),
   stores it in an `HttpOnly; SameSite=Lax; Path=/` cookie (`__Host-ajs_oidc_state`
   when `AJS_UI_URL` is `https://`, otherwise `ajs_oidc_state`, 5-minute TTL),
   and redirects `302` to Google's authorization endpoint with
   `scope=openid email profile`, `code_challenge_method=S256`, `nonce`, and
   `hd=<domain>` (when exactly one allowed domain is configured). All `/auth/*`
   responses include `Cache-Control: no-store` and `Referrer-Policy: no-referrer`.
4. Google redirects back to `GET /auth/callback/google?code=...&state=...`.
5. `cmd/api`:
   - Reads and immediately clears the state cookie; verifies `state`
     (constant-time) and expiry.
   - Exchanges `code` + `code_verifier` at Google's token endpoint.
   - Verifies the ID token signature against Google's JWKS (pinned to
     `RS256`/`ES256`, never `none`/HMAC), `iss`, `aud`, `exp`, `iat`, `nonce`,
     and `email_verified == true`.
   - Enforces `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS`: the ID token's `hd` claim
     must be non-empty and match an entry in the configured allowlist
     (case-insensitive). If not, redirects to `/?auth_error=domain_not_allowed`
     (never exposing internal details).
   - Upserts `users` + `user_identities(provider="google", subject=sub)` in a
     single Postgres transaction. Never auto-links a different `(provider, sub)`
     by email alone (fails closed on email collision for admin resolution).
   - Rejects if `users.disabled_at IS NOT NULL`.
   - **If `users.provisioned_at IS NULL`** (first sign-in, retrying safely if a
     previous FGA write failed transiently):
     - Ensures `AJS_SSO_DEFAULT_NAMESPACE` exists (or looks it up) and writes
       `(user:<user_id>, viewer, namespace:<default_ns_id>)` to OpenFGA.
     - If normalized `email` is in `AJS_SSO_ADMIN_EMAILS`, also writes
       `(user:<user_id>, admin, namespace:<default_ns_id>)` to OpenFGA.
     - Marks `users.provisioned_at = now()` so subsequent sign-ins never
       re-grant roles revoked by an admin.
   - Resolves the session's initial `namespace_id`:
     - Calls OpenFGA `ListObjects(user:<user_id>, can_read, namespace)`.
     - Picks `default_ns_id` if present in the result, otherwise the first
       namespace sorted by name, or `NULL` if the user currently has access
       to zero namespaces.
   - Revokes any pre-existing session cookie on the incoming request (prevents
     session fixation), creates a fresh `user_sessions` row (storing
     `SHA-256(secret)`, `expires_at` = now + `AJS_SESSION_TTL`, default 8h;
     absolute max age `AJS_SESSION_MAX_AGE`, default 24h).
   - Sets the session cookie (`__Host-ajs_session` when `AJS_UI_URL` starts
     with `https://`, otherwise `ajs_session`; `HttpOnly`, `SameSite=Lax`,
     `Path=/`, `Secure` strictly from `AJS_UI_URL`), and redirects `303` to
     the validated `next` path (default `/`).

### Connect-RPC request flow

1. `auth.Interceptor` inspects the request headers:
   - **Bearer header present (`Authorization: Bearer ...`)**: authenticates
     via `TokenStore` exactly as today (`Principal{Kind: KindToken, ...}`).
     Checks `p.Has(requiredScope)` against the token's Postgres scopes.
   - **No Bearer header, session cookie present**:
     - Enforces CSRF defense: requires HTTP `POST` (rejecting GET RPCs) and
       the `Connect-Protocol-Version` header (sent automatically by
       Connect-Web on every RPC) or `X-AJS-CSRF: 1`, so cross-site HTML forms
       or top-level navigations cannot invoke RPCs even on `SameSite=Lax`.
     - Looks up `SHA-256(cookie)` in `SessionStore` (`user_sessions` joined
       with `users` and `namespaces`), rejecting expired, revoked, or disabled
       users with `CodeUnauthenticated`.
     - For procedures marked `auth.AuthOnly` (specifically `AuthService/WhoAmI`
       and `AuthService/SwitchNamespace`), skips the namespace OpenFGA check
       so a user with 0 namespaces can still see their status or switch.
     - For all other procedures: requires `p.NamespaceID != uuid.Nil` and calls
       `Authorizer.Check(ctx, {Subject: "user:"+p.UserID, Relation: "can_"+scope, Object: "namespace:"+p.NamespaceID})`.
     - If OpenFGA returns `false` → `CodePermissionDenied`.
     - If OpenFGA returns an error → logs error (no PII), returns
       `CodeUnavailable` (fail closed).
   - **Neither present**: `CodeUnauthenticated`.

### Logout flow

- `POST /auth/logout` (requires `X-AJS-CSRF: 1` header; works whether or not
  the session is already expired): revokes the `user_sessions` row in Postgres
  and sends `Set-Cookie: ajs_session=; Max-Age=0; HttpOnly; SameSite=Lax; Path=/`.

---

## OpenFGA Design

### 1. Authorization model (`fga/model.fga`)

```fga
model
  schema 1.1

type user

type group
  relations
    define member: [user, group#member]

type namespace
  relations
    define admin: [user, group#member]
    define approver: [user, group#member]
    define runner: [user, group#member]
    define viewer: [user, group#member]

    define can_admin: admin
    define can_approve: approver or admin
    define can_run: runner or admin
    define can_read: viewer or runner or approver or admin

type job
  relations
    define namespace: [namespace]
    define admin: [user, group#member] or admin from namespace
    define approver: [user, group#member] or approver from namespace
    define runner: [user, group#member] or runner from namespace
    define viewer: [user, group#member] or viewer from namespace

    define can_admin: admin
    define can_approve: approver or admin
    define can_run: runner or admin
    define can_read: viewer or runner or approver or admin
```

Mapping from `auth.Scope` to OpenFGA relation on `namespace:<uuid>`:

| `auth.Scope` (`internal/api/scopes.go`) | OpenFGA relation | Granted by roles |
|---|---|---|
| `read` | `can_read` | `viewer`, `runner`, `approver`, `admin` |
| `run` | `can_run` | `runner`, `admin` |
| `approve` | `can_approve` | `approver`, `admin` |
| `admin` | `can_admin` | `admin` |

### 2. Model tests (`fga/model.fga.yaml`)

Commit an OpenFGA test manifest testing:
- Direct roles on `namespace` (`viewer`, `runner`, `approver`, `admin`) and
  their exact `can_*` implications (e.g., `runner` has `can_read` and
  `can_run`, not `can_approve` or `can_admin`).
- Group membership and nested groups (`group:eng#member` → `namespace`).
- Cross-namespace isolation (`admin` on `namespace:a` has zero permissions on
  `namespace:b`).
- Job inheritance (`viewer` on `namespace:a` implies `can_read` on `job:x`
  whose `namespace` is `namespace:a`).

### 3. Store & model lifecycle (`fga/embed.go`, `internal/fga`)

- Embed `fga/model.json` (compiled from `fga/model.fga` or parsed via
  `github.com/openfga/language/pkg/go/transformer`) so the binary carries its
  own authorization model, mirroring `sql/embed.go`.
- On startup (when `AJS_FGA_URL` is set):
  - If `AJS_FGA_STORE_ID` is set, verify the store exists; if unset and
    `AJS_FGA_AUTO_SYNC=true` (local dev / compose), find-or-create store named
    `AJS_FGA_STORE_NAME` (default `ajs`).
  - If `AJS_FGA_MODEL_ID` is set, pin it on all FGA calls. Otherwise (when
    `AJS_FGA_AUTO_SYNC=true`), compare the latest model in the store with the
    embedded model and write a new model version only if it differs, then pin
    that model ID.
  - Also expose `ajs fga sync` in `cmd/ajs` for production CD pipelines (analogous
    to `make migrate-up`).
- **Consistency**: pass `HIGHER_CONSISTENCY` on `Check`/`BatchCheck`/`ListObjects`
  calls (OpenFGA on Postgres reads directly from the DB so role grants/revokes
  in `Admin → Access` take effect immediately with no stale reads).
- **Observability & health**:
  - OpenTelemetry spans (`fga.check`, `fga.batch_check`, `fga.list_objects`,
    `fga.write`) and Prometheus histogram/counter (`ajs_fga_requests_total`,
    `ajs_fga_request_duration_seconds`).
  - Surface OpenFGA status on `InsightsService/GetSystemHealth` (shown on
    `Admin → About`) when OpenFGA is enabled.

---

## Postgres Schema (`sql/migrations/00110_sso_users_sessions.sql`)

```sql
-- +goose Up
CREATE TABLE users (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    email          text        NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    display_name   text        NOT NULL CHECK (length(display_name) BETWEEN 1 AND 200),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    provisioned_at timestamptz,
    disabled_at    timestamptz
);

-- Normalized lowercase email for admin lookup / bootstrap matching.
CREATE UNIQUE INDEX users_email_lower_idx ON users (lower(email));

-- External OIDC identities linked to a user. Keyed on (provider, sub), never email.
CREATE TABLE user_identities (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider   text        NOT NULL CHECK (provider ~ '^[a-z0-9][a-z0-9-]{0,31}$'),
    subject    text        NOT NULL CHECK (length(subject) BETWEEN 1 AND 255),
    email      text        NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, subject)
);

CREATE INDEX user_identities_user_idx ON user_identities (user_id);

-- Browser sessions backed by HttpOnly cookies. Only the SHA-256 hash is stored.
CREATE TABLE user_sessions (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    namespace_id uuid        REFERENCES namespaces (id) ON DELETE SET NULL,
    session_hash bytea       NOT NULL UNIQUE CHECK (length(session_hash) = 32),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz
);

CREATE INDEX user_sessions_user_idx ON user_sessions (user_id) WHERE revoked_at IS NULL;
CREATE INDEX user_sessions_expires_idx ON user_sessions (expires_at) WHERE revoked_at IS NULL;

-- Track human approvers and event senders alongside API tokens.
ALTER TABLE approvals
    ADD COLUMN decided_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;

ALTER TABLE job_events
    ADD COLUMN sent_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE job_events DROP COLUMN sent_by_user_id;
ALTER TABLE approvals DROP COLUMN decided_by_user_id;
DROP TABLE user_sessions;
DROP TABLE user_identities;
DROP TABLE users;
```

Notes:
- No `namespace_memberships` table: OpenFGA is the sole store of roles and
  permissions.
- Add `sql/queries/users.sql` and `sql/queries/sessions.sql` for `sqlc`. Keep
  existing namespace scoping rules on every job/run/schedule/token query.
- Session cleanup: a small periodic sweep (or piggybacked on an existing
  background goroutine) deletes expired/revoked `user_sessions` older than 30
  days.

---

## Go Backend Changes

### 1. `internal/auth`

- **`principal.go`**:
  ```go
  type PrincipalKind string

  const (
      KindToken   PrincipalKind = "token"
      KindSession PrincipalKind = "session"
  )

  type Principal struct {
      Kind          PrincipalKind
      TokenID       uuid.UUID // set when Kind == KindToken
      TokenName     string    // set when Kind == KindToken
      UserID        uuid.UUID // set when Kind == KindSession
      SessionID     uuid.UUID // set when Kind == KindSession
      DisplayName   string    // set when Kind == KindSession
      NamespaceID   uuid.UUID // may be uuid.Nil on AuthOnly procedures
      NamespaceName string
      Scopes        []Scope   // populated for tokens; empty for sessions (FGA checks live)
  }

  func (p Principal) ActorName() string // TokenName or DisplayName
  ```
- **`authorizer.go`**: narrow `Authorizer` interface (no `any` in params):
  ```go
  type CheckRequest struct {
      Subject  string
      Relation string
      Object   string
  }

  type Tuple struct {
      User     string
      Relation string
      Object   string
  }

  type Authorizer interface {
      Check(ctx context.Context, req CheckRequest) (bool, error)
      BatchCheck(ctx context.Context, reqs []CheckRequest) ([]bool, error)
      ListObjects(ctx context.Context, subject, relation, objectType string) ([]string, error)
      ReadTuples(ctx context.Context, object string) ([]Tuple, error)
      WriteTuples(ctx context.Context, writes, deletes []Tuple) error
  }
  ```
- **`session.go`**: `SessionStore` interface (`LookupSession`, `TouchSession`)
  and `NewSessionToken()` / `HashSession()` (32 random bytes, `ajs_sess_`
  prefix, SHA-256).
- **`interceptor.go`**:
  - Supports both `Authorization: Bearer ...` and `Cookie: ajs_session=...`.
  - Adds `AuthOnly` marker in `Scopes` table (`internal/api/scopes.go`) for
    `AuthService/WhoAmI` and `AuthService/SwitchNamespace`.
  - For `KindSession` on non-`AuthOnly` RPCs, requires `Authorizer != nil` and
    `p.NamespaceID != uuid.Nil`, then calls `Authorizer.Check(...)`.
  - Requires `Connect-Protocol-Version` header on cookie-authenticated RPCs.

### 2. `internal/sso`

- Generic OIDC `Provider` registry (`map[string]*OIDCProvider`):
  - `google` constructor sets default issuer `https://accounts.google.com`
    (overridable via `AJS_OIDC_GOOGLE_ISSUER_URL` for local fake-OIDC testing),
    scopes `openid email profile`, `hd` authorization param hint, and strict
    ID-token `hd` claim enforcement against `AllowedDomains`.
- Sealed state cookie helper reusing `secretbox.Box` (AAD = `"ajs.oidc.state.v1"`).
- `HTTPHandler` implementing:
  - `GET /auth/providers`
  - `GET /auth/login/{provider}`
  - `GET /auth/callback/{provider}`
  - `POST /auth/logout`

### 3. Existing Codebase Touchpoints

- **[internal/api/approvals.go](file:///Users/cq/Dev/agentic-job-scheduler/internal/api/approvals.go#L56-L68)**:
  Remove the unconditional `s.q.GetToken(ctx, ... p.TokenID)` call. Use
  `p.ActorName()` for `DecidedBy.Name`; populate `DecidedBy.TokenID` only when
  `p.Kind == auth.KindToken`, and `DecidedBy.UserID` when
  `p.Kind == auth.KindSession` (updating `internal/runs/approval.go` and
  `internal/orchestrator/approval.go` — note: add a workflow replay test per
  `AGENTS.md` if the signal struct changes, though adding an optional JSON
  field to `runs.Decider` is replay-safe!).
- **[internal/api/events.go](file:///Users/cq/Dev/agentic-job-scheduler/internal/api/events.go#L42)**:
  Pass `tokenID` pointer only for `KindToken` and `userID` pointer for
  `KindSession`.
- **[internal/api/tokens.go](file:///Users/cq/Dev/agentic-job-scheduler/internal/api/tokens.go)**:
  Log `actor_id` / `actor_kind` (`token` vs `user`) instead of `p.TokenID` when
  an SSO admin creates or revokes an API token.
- **[internal/telemetry/logging.go](file:///Users/cq/Dev/agentic-job-scheduler/internal/telemetry/logging.go#L43-L47)**:
  Emit `token_id` for `KindToken`, or `user_id` + `session_id` for
  `KindSession`. Never log `email` or `display_name`.

### 4. Protobuf API Changes (`proto/ajs/v1/`)

Run `make generate && make generate-ui` after editing:

- **`proto/ajs/v1/auth.proto`**:
  - Extend `WhoAmIResponse`:
    - `AuthMethod auth_method` (`AUTH_METHOD_TOKEN`, `AUTH_METHOD_SSO`)
    - `string user_id`
    - `string display_name`
    - `repeated string available_namespaces` (sorted namespace names the user
      has `can_read` on via OpenFGA `ListObjects`; for tokens, `[namespace]`)
  - Add `rpc SwitchNamespace(SwitchNamespaceRequest) returns (SwitchNamespaceResponse)`
    (AuthOnly; verifies OpenFGA `can_read` on target namespace and updates
    `user_sessions.namespace_id`).
- **`proto/ajs/v1/access.proto`** (new, all methods require `ScopeAdmin` /
  `can_admin` on active namespace):
  - `ListNamespaceAccess` — reads OpenFGA tuples on `namespace:<id>` and joins
    user metadata (`user_id`, `display_name`, `email` — masked or shown to
    admins only, never logged) and group IDs.
  - `ListKnownUsers` — autocomplete helper for admins picking a user to grant
    a role to (searches `users` by email/name prefix).
  - `GrantNamespaceRole(user_id | group_id, role)` — writes OpenFGA tuple
    (`viewer` | `runner` | `approver` | `admin`).
  - `RevokeNamespaceRole(user_id | group_id, role)` — deletes OpenFGA tuple
    (guards against revoking the caller's own last `admin` tuple).

---

## Configuration & Local Stack

### Environment variables (`internal/api/setup.go`)

| Variable | Required for SSO | Default | Purpose |
|---|---|---|---|
| `AJS_FGA_URL` | Yes | *(off)* | OpenFGA HTTP API URL (e.g. `http://openfga:8080`) |
| `AJS_FGA_API_TOKEN` | No | *(empty)* | Preshared bearer token for OpenFGA (production) |
| `AJS_FGA_STORE_ID` | Prod | *(auto if sync)* | OpenFGA store ID |
| `AJS_FGA_MODEL_ID` | Prod | *(auto if sync)* | Pinned OpenFGA authorization model ID |
| `AJS_FGA_AUTO_SYNC` | Local | `false` | Create store & sync `fga/model.fga` at startup |
| `AJS_SECRET_KEY` | Yes | *(none)* | Existing 32-byte base64 key; also seals OIDC state cookie |
| `AJS_UI_URL` | Yes | *(none)* | External UI origin for OIDC `redirect_uri` (`<UI_URL>/auth/callback/google`) & cookie `Secure` flag |
| `AJS_OIDC_GOOGLE_CLIENT_ID` | Yes | *(off)* | Google OAuth 2.0 client ID |
| `AJS_OIDC_GOOGLE_CLIENT_SECRET` | Yes | *(off)* | Google OAuth 2.0 client secret |
| `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS` | Yes | *(none)* | Comma-separated Google Workspace `hd` allowlist (e.g. `dylan.capital` in prod, `example.test` in tests) |
| `AJS_OIDC_GOOGLE_ISSUER_URL` | No | `https://accounts.google.com` | Override for local `fake-oidc` testing only |
| `AJS_SSO_DEFAULT_NAMESPACE` | No | `default` | Namespace where first-time allowed-domain users get `viewer` |
| `AJS_SSO_ADMIN_EMAILS` | No | *(empty)* | Comma-separated bootstrap admin emails granted `admin` on first sign-in |
| `AJS_SESSION_TTL` | No | `8h` | Session idle expiry |
| `AJS_SESSION_MAX_AGE` | No | `24h` | Absolute session lifetime |
| `AJS_TOKEN_LOGIN_ENABLED` | No | `true` | Whether the UI shows the API token sign-in form alongside SSO |

Startup validation (`ConfigFromEnv()`): fail fast if Google OIDC is partially
configured (e.g. client ID without client secret, missing `AJS_SECRET_KEY`,
missing `AJS_UI_URL`, missing `AJS_FGA_URL`, or empty
`AJS_OIDC_GOOGLE_ALLOWED_DOMAINS`).

### Docker Compose (`deploy/compose.yaml` & `deploy/compose.test.yaml`)

- Add `openfga` (`openfga/openfga`, pinned tag) to `deploy/compose.yaml` with
  `--datastore-engine=memory` in `compose.test.yaml` and Postgres datastore
  (dedicated `openfga` database created by a small init script) in
  `compose.yaml`.
- Add `fake-oidc` (`deploy/fake_oidc.py`, mirroring `deploy/fake_slack.py`)
  to `compose.yaml` / `compose.test.yaml`, issuing signed RS256 ID tokens for
  synthetic users (`alice@example.test` with `hd: "example.test"`,
  `bob@outsider.test`, etc.).

---

## UI & Proxy Changes

1. **Reverse proxy**:
   - [ui/nginx.conf](file:///Users/cq/Dev/agentic-job-scheduler/ui/nginx.conf):
     add `location /auth/ { proxy_pass http://api:8080; ... }` forwarding
     `Host` and `X-Forwarded-Proto`.
   - [ui/vite.config.ts](file:///Users/cq/Dev/agentic-job-scheduler/ui/vite.config.ts):
     proxy `"/auth/"` to `api` alongside `"/ajs.v1."`.
2. **Session bootstrap ([ui/src/session.tsx](file:///Users/cq/Dev/agentic-job-scheduler/ui/src/session.tsx), [ui/src/useSession.ts](file:///Users/cq/Dev/agentic-job-scheduler/ui/src/useSession.ts))**:
   - Always probe `clients.auth.whoAmI({})` on initial mount (even when
     `tokenStore.get() === null`) so an existing `HttpOnly` cookie session
     restores automatically.
   - Extend `Session` with `authMethod`, `userId`, `displayName`,
     `availableNamespaces`, and `switchNamespace(ns: string)`.
   - On `signOut()`, if `authMethod === "sso"`, `POST /auth/logout` with
     `X-AJS-CSRF: 1` before clearing state and React Query cache.
3. **Sign-in screen ([ui/src/App.tsx](file:///Users/cq/Dev/agentic-job-scheduler/ui/src/App.tsx))**:
   - Fetch `GET /auth/providers`.
   - When Google is enabled, render a primary **Sign in with Google** button
     linking to `/auth/login/google` (preserving current path in `?next=`) and
     show friendly error messages for `?auth_error=domain_not_allowed` /
     `auth_failed` / `account_disabled`.
   - Keep the API token input below a divider when `token_login` is true.
   - If signed in via SSO with `session.namespace === ""` (0 OpenFGA
     namespaces), show a dedicated **"No namespace access"** screen with a
     Sign out button instead of rendering empty pages.
4. **Navigation & User menu ([ui/src/shell/UserMenu.tsx](file:///Users/cq/Dev/agentic-job-scheduler/ui/src/shell/UserMenu.tsx), [ui/src/shell/Sidebar.tsx](file:///Users/cq/Dev/agentic-job-scheduler/ui/src/shell/Sidebar.tsx))**:
   - Show the user's `displayName` ("Signed in with Google") for SSO sessions
     instead of "Token", and render a **Namespace switcher** in `UserMenu`
     whenever `availableNamespaces.length > 1`.
   - Update non-admin copy in `Sidebar.tsx` and `AdminPage.tsx` from
     `"Needs an admin token"` to `"Needs admin access"` (updating the
     corresponding unit/e2e assertions).
5. **Admin → Access tab ([ui/src/pages/admin/AdminPage.tsx](file:///Users/cq/Dev/agentic-job-scheduler/ui/src/pages/admin/AdminPage.tsx))**:
   - Add an **Access** tab (`/admin/access`, hidden or showing a notice when
     OpenFGA is not configured).
   - Lists namespace members/groups and their OpenFGA roles (`Viewer`,
     `Runner`, `Approver`, `Admin`), with **Grant role** and **Revoke**
     actions backed by `AccessService`.

---

## Security & Verification Checklist

- [ ] PKCE (`S256`), random `state` (constant-time compare), and `nonce`
      verified on every callback; state cookie (5-minute TTL) cleared
      immediately after use.
- [ ] `next` redirect parameter restricted to relative paths (`strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//")`).
- [ ] Google ID token checks: cryptographic signature via JWKS (RS256/ES256
      only), `iss`, `aud`, `exp`, `nonce`, `email_verified == true`, and `hd`
      in `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS`.
- [ ] Cookie flags: `__Host-` prefix on HTTPS (`AJS_UI_URL` starts with
      `https://`), `HttpOnly`, `SameSite=Lax`, `Path=/`, `Secure` strictly
      from `AJS_UI_URL` (never trusting raw `X-Forwarded-Proto`); revoke any
      existing session cookie on callback to prevent session fixation.
- [ ] Cookie-authenticated Connect RPCs require `POST` +
      `Connect-Protocol-Version` header; `POST /auth/logout` requires
      `X-AJS-CSRF: 1`.
- [ ] `/auth/*` responses carry `Cache-Control: no-store` and
      `Referrer-Policy: no-referrer`; `ui/nginx.conf` sets `X-Frame-Options: DENY`,
      `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and
      `Content-Security-Policy`.
- [ ] OpenFGA errors fail closed (`CodeUnavailable`), never fail open; API
      logs a startup warning if `AJS_FGA_URL` is non-loopback without
      `AJS_FGA_API_TOKEN`.
- [ ] `provisioned_at` ensures first-login OpenFGA tuple writes retry cleanly
      on transient failure without ever re-granting revoked roles.
- [ ] Zero PII (email, display name) or secrets (client secret, ID token,
      session cookie) in `slog`, OTel attributes, or error responses.
- [ ] `make vuln` (`govulncheck`, `npm audit`, `pip-audit`) passes (zero new
      third-party Go dependencies required: stdlib HTTP + crypto for OpenFGA
      and OIDC JWKS verification).

---

## PR-by-PR Implementation Plan

Each PR is small, self-contained, and keeps `make test`, `make test-ui`,
`make lint`, `make check-generated`, `make vuln`, and CI green.

### PR 1 — OpenFGA foundation (`fga/`, `internal/fga`, `internal/testfga`, compose)
- **Files**:
  - `fga/model.fga`, `fga/model.fga.yaml`, `fga/embed.go`
  - `internal/auth/authorizer.go` (narrow `Authorizer` interface + `CheckRequest`, `Tuple`)
  - `internal/fga/` (`client.go`, `sync.go`, `metrics.go`, `client_test.go`)
  - `internal/testfga/testfga.go` (Docker `openfga/openfga` on `127.0.0.1::8080` with memory store)
  - `deploy/compose.yaml`, `deploy/compose.test.yaml` (add `openfga` service)
  - `cmd/ajs/` (`ajs fga sync` command)
- **Verification**: table-driven model tests + `go test -race ./internal/fga/...`
  against `testfga`; `make smoke` passes with `openfga` healthy.

### PR 2 — Users, sessions & dual auth (`sql/`, `internal/auth`, `internal/api`)
- **Files**:
  - `sql/migrations/00110_sso_users_sessions.sql`
  - `sql/queries/users.sql`, `sql/queries/sessions.sql`, updated `approvals.sql` / `events.sql`
  - `proto/ajs/v1/auth.proto` (extended `WhoAmIResponse` + `SwitchNamespace`)
  - `internal/auth/` (`principal.go`, `session.go`, `interceptor.go`, `auth_test.go`)
  - `internal/api/` (`whoami.go`, `approvals.go`, `events.go`, `tokens.go`, `scopes.go`, `api.go`, `health.go`)
  - `internal/runs/approval.go`, `internal/orchestrator/approval.go` (+ replay test)
  - `internal/telemetry/logging.go`
- **Verification**: `make generate && make check-generated`, table-driven Go
  tests covering cookie auth, CSRF check, OpenFGA allow/deny/unavailable,
  `WhoAmI` with 0/1/N namespaces, `SwitchNamespace`, SSO user approving a run
  and sending an event, and orchestrator replay tests.

### PR 3 — Google OIDC & `/auth/*` HTTP handlers (`internal/sso`, `internal/api`)
- **Files**:
  - `internal/sso/` (`oidc.go`, `google.go`, `state.go`, `handlers.go`, `provisioning.go`, `sso_test.go`)
  - `internal/api/setup.go` (new env vars + strict validation + wiring into `api.Register`)
  - `docs/deploying.md` (Google Cloud OAuth client setup, redirect URI, OpenFGA & env var reference)
- **Verification**: `httptest` fake OIDC server tests covering:
  - Happy path for allowed domain (`example.test`) → user created + `viewer` tuple written in OpenFGA + session cookie set.
  - Bootstrap admin email → `admin` tuple written on first sign-in.
  - Subsequent sign-in after admin revokes `viewer` → `viewer` is **not** re-granted.
  - Disallowed `hd` / missing `hd` (consumer Gmail) / `email_verified=false` / bad `state` / bad `nonce` / bad PKCE / disabled user / open-redirect `next` → all rejected.
  - `POST /auth/logout` revokes session and invalidates subsequent RPCs.

### PR 4 — Web UI, proxy & full-stack e2e (`ui/`, `deploy/fake_oidc.py`)
- **Files**:
  - `ui/nginx.conf`, `ui/vite.config.ts` (proxy `/auth/`)
  - `ui/src/session.tsx`, `ui/src/useSession.ts`, `ui/src/App.tsx`, `ui/src/shell/UserMenu.tsx`, `ui/src/shell/Sidebar.tsx`
  - `deploy/fake_oidc.py`, `deploy/compose.yaml`, `deploy/compose.test.yaml`, `deploy/smoke.sh`
  - `ui/e2e/flow.spec.ts` (Playwright SSO login → viewer read-only checks → namespace switch → logout)
- **Verification**: `make generate-ui`, `make test-ui`, `make lint`, `make e2e`,
  `make e2e-jobs`.

### PR 5 — Admin Access tab & CLI access commands (`proto/ajs/v1/access.proto`, `ui/`, `cmd/ajs`)
- **Files**:
  - `proto/ajs/v1/access.proto` + `internal/api/access.go` + tests
  - `internal/cli/access.go` (`ajs access list|grant|revoke`) + tests
  - `ui/src/pages/admin/AccessTab.tsx` + `AdminPage.tsx` + Vitest & Playwright tests
  - `docs/api.md`, `docs/cli.md`
- **Verification**: admin grants `approver` to a `viewer` user → user can
  immediately approve a waiting run; admin revokes role → next call returns
  `PermissionDenied`; self-lockout guard prevents revoking the last `admin`.
