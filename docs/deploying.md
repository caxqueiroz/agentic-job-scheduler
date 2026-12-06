# Deploying

What a deployment runs, what each part needs, and the order to bring it up.
`deploy/compose.yaml` is a working single-machine example of all of it;
this page is for running the same parts elsewhere (a VM, Kubernetes).

v1 runs in one region and one cluster. Multi-region and multi-cluster
operation are out of scope (see [SPEC.md](../SPEC.md)).

## The parts

| Part | Image | Needs | Port |
|------|-------|-------|------|
| Postgres 17 | `postgres:17` | storage | 5432 |
| Temporal | your Temporal cluster or Temporal Cloud | its own persistence | 7233 |
| API | `deploy/go.Dockerfile`, `BIN=api` | Postgres, Temporal | `PORT` (8080), `METRICS_PORT` (9090) |
| Orchestrator | `deploy/go.Dockerfile`, `BIN=orchestrator` | Postgres, Temporal | `PORT` (8081, `/healthz`), `METRICS_PORT` (9091) |
| MCP server | `deploy/go.Dockerfile`, `BIN=mcp` | the API | `PORT` (8082, `/mcp`, `/healthz`) |
| Python task workers | your image: the SDK plus your job code | Temporal, the API, a token with scope `run` | none |
| Explainer (optional) | the SDK image, `python -m ajs.explainer` | Temporal | none |
| UI | `ui/Dockerfile` (nginx) | the API at `http://api:8080` (`ui/nginx.conf`) | 80 |

Build the Go images from the repository root:

```bash
docker build -f deploy/go.Dockerfile --build-arg BIN=api -t ajs-api .
docker build -f deploy/go.Dockerfile --build-arg BIN=orchestrator -t ajs-orchestrator .
docker build -f deploy/go.Dockerfile --build-arg BIN=mcp -t ajs-mcp .
docker build -f deploy/go.Dockerfile --build-arg BIN=ajs -t ajs-cli .
```

They are static binaries on distroless, running as a non-root user.

## Configuration

Every service logs JSON with `slog` (`LOG_LEVEL`) and exports OpenTelemetry
traces when `OTEL_EXPORTER_OTLP_ENDPOINT` is set. Keep `DATABASE_URL` and
tokens in your secret store; nothing in this repository holds real ones.

**API** ([api.md](api.md#configuration)): `DATABASE_URL` (required),
`TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE`, `TEMPORAL_TASK_QUEUE` (default
`ajs-orchestrator`, must match the orchestrator), `PORT`, `METRICS_PORT`,
`AJS_RECONCILE_INTERVAL`, `AJS_FAILURE_CLASSIFIER_INTERVAL` (default `30s`),
`AJS_EXPLAIN_LLM_SUMMARY` (default `false`),
and for [Slack alerts](#slack-alerts) `AJS_SECRET_KEY` and `AJS_UI_URL`.

**Orchestrator** ([orchestrator.md](orchestrator.md#configuration)):
`DATABASE_URL`, `TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE`,
`TEMPORAL_TASK_QUEUE`, `AJS_RUN_TIMEOUT`, `AJS_TASK_START_TO_CLOSE`, `PORT`,
`METRICS_PORT` (9091).

**MCP server** ([mcp.md](mcp.md)): `AJS_API_URL`, `AJS_MCP_TRANSPORT`
(`http`, the default, or `stdio`), `PORT`. Over HTTP every client sends its
own token; give each agent a token with only the scopes it needs.

**Python workers** ([sdk/python/README.md](../sdk/python/README.md#running-tasks)):

| Variable | Meaning |
|----------|---------|
| `AJS_API_URL`, `AJS_API_TOKEN` | The API, and a token with scope `run` in the namespace whose jobs the worker serves. It asks the API for each job's task queue and stores task logs |
| `TEMPORAL_ADDRESS`, `TEMPORAL_NAMESPACE` | The Temporal frontend |
| `AJS_LLM_PROVIDER` | `stub` (default), `anthropic` or `openai`. With a real provider, also `AJS_LLM_API_KEY_ENV` (the *name* of the variable holding the key) and, for `openai`, `AJS_LLM_BASE_URL` |
| `AJS_LLM_PRICES_FILE` | Prices per model; without one, costs are marked incomplete |
| `AJS_TOOLS_FILE` | The HTTP and MCP tools that `tool` tasks may call; header values come from environment variables named in it |
| `AJS_MAX_CONCURRENT_TASKS`, `AJS_MAX_OUTPUT_BYTES`, `AJS_LOG_FLUSH_TIMEOUT` | Limits |
| `AJS_METRICS_PORT` | Temporal's worker metrics at `/metrics` (compose: 9092) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Export traces; install the SDK with the `otel` extra |

Language model providers and tools are configured per deployment and are
off by default: the stub provider never leaves the process. Turning one on
sends prompts to that provider.

## A worker image for your jobs

Package the SDK with your job modules, as `deploy/python-worker.Dockerfile`
does for the examples:

```dockerfile
FROM python:3.12-slim
WORKDIR /app
COPY sdk/python/ ./sdk/
RUN pip install --no-cache-dir './sdk[otel]' && useradd --create-home --uid 10001 worker
COPY my_jobs ./my_jobs
USER worker
ENTRYPOINT ["ajs"]
CMD ["worker", "my_jobs.daily", "my_jobs.weekly"]
```

Deploy each job with the image as its code reference, so each version
records the code it was deployed with:

```bash
AJS_TOKEN=ajs_... ajs deploy my_jobs.daily --code-ref registry.example/my-jobs:1.4.0
```

The code reference is metadata: it records which code a version was
deployed with, but it does not route tasks. A job's task queue depends only
on its namespace and name (`ajs.<namespace id>.<job>`), and workers do no
version routing, so every worker serving a job runs tasks of every version
of that job, whichever image it runs.

Run as many worker replicas as you need: they poll the same task queues and
share the work. A task runs at least once, so make side effects idempotent
(see [writing-jobs.md](writing-jobs.md#retries-timeouts-and-idempotency)).

Rolling out new code:

- **Compatible changes** (the new code can run tasks of the old versions,
  and the old code can run those of the new version: same task functions,
  same arguments and outputs): deploy the new version, then replace the
  workers one by one. Old and new workers may run side by side.
- **Incompatible changes** (a task renamed or removed, new or changed
  arguments or outputs): drain, then replace. Stop starting runs of the job
  (pause its schedule with `ScheduleService/PauseSchedule`, hold manual and
  agent starts), wait until its runs have finished (`ajs runs --job NAME
  --status running,pending,cancelling`), stop every old worker, start the
  new workers, deploy the new version, then resume. Never run old and new
  workers of the job together: either could pick up the other's tasks.
- Alternatively, give the new code a new job name, so it gets its own task
  queue, and retire the old job once its runs are done.

When a release adds a migration, upgrade in the order given under
[Slack alerts](#rollout-order).

## Slack alerts

A namespace can send run late, run failed and calendar coverage alerts to a
Slack incoming webhook (`ajs notifications`, see [cli.md](cli.md#slack-alerts)).
The webhook URL is stored encrypted, so the API needs a key:

| Variable | Meaning |
|----------|---------|
| `AJS_SECRET_KEY` | Base64 of exactly 32 bytes. Make one with `openssl rand -base64 32`. Without it alerts are off: the API starts, logs `slack alerts off`, sends nothing, and setting or testing a webhook answers `failed_precondition`. Every API replica needs the same key |
| `AJS_UI_URL` | The UI's base URL, for the link to the run in each alert (`AJS_UI_URL/runs/<id>`). Unset, alerts have no link |
| `AJS_SLACK_URL_OVERRIDE` | Local stacks only: post alerts to this URL instead of the stored webhook, so tests never reach Slack |

Keep the key in your secret store. The webhook URL can't be recovered from
the database without it: if the key is lost or changed, the stored webhooks
can't be opened and each namespace has to set its webhook again
(`ajs notifications slack set`).

### Rollout order

Do it in this order, one step at a time:

1. Apply migration 00090. Either run `make migrate-up` from the new
   release's checkout (`DATABASE_URL` set), or start a single API of the
   new release with `AJS_MIGRATE=up`. Only the new API embeds 00090, so
   the second way already starts one new API; that is safe, because the new
   API works with the old orchestrators. Upgrade nothing else until it has
   started.
2. Upgrade the orchestrators.
3. Upgrade the rest of the API replicas (with `AJS_SECRET_KEY` and
   `AJS_UI_URL`).

Never run a new orchestrator on a database without 00090. Its statements
that end a run (succeeded, failed or cancelled) and that mark a run late
write to the new tables, so on the old schema every one of them fails. The
run ends in Temporal, but the index never records it: the run stays `running` in the UI, `ListRuns` and MCP for good, and its end metrics
(`ajs_runs_finished`, `ajs_run_duration`, and `ajs_runs_late` for a late
flag) are never counted. Nothing repairs these runs later.

To roll back, go in the reverse order: roll back the orchestrators first,
then the API (the new API reads the new tables, and with `AJS_MIGRATE=up`
applies 00090 again when it starts), and only then roll back migration
00090 (`make migrate-down` from the new release's checkout). Rolling 00090
back under new orchestrators leaves runs stuck as `running` in the same
way.

An orchestrator without late runs also fails a job with `late_after` at
load (`load run: decode job spec: unknown field`), so deploy such a job only
after step 2.

### Alerts in operation

The API sends the alerts, from a queue in Postgres; several replicas share
it. A failed post is retried with a growing delay and given up 24 hours
after the alert was queued. The counter `ajs_notifications_total` on the
API's `/metrics` has labels `event` and `outcome` (`sent`, `retry`,
`failed`, `dropped`); `ajs notifications test` counts as event `test`. Alert
text has the job name, run ID and the event in words, never inputs, outputs,
logs or errors, and the webhook URL is never logged.

## Bring it up

1. **Database.** Apply the migrations with goose
   (`DATABASE_URL=... make migrate-up`), or start the API once with
   `AJS_MIGRATE=up`, which applies the embedded migrations at start. Do it
   from one place, before the other services start.
2. **Temporal.** The orchestrator and the API use the Temporal namespace in
   `TEMPORAL_NAMESPACE` (default `default`); create it first.
3. **API, orchestrator, MCP server, UI.** Start them; check `/healthz`.
4. **Tokens.** Mint the first admin token of each namespace straight into
   Postgres, then mint the others through the API:

   ```bash
   ajs token create --bootstrap --database-url "$DATABASE_URL" \
     --namespace team-a --name team-a-admin --scopes admin
   AJS_TOKEN=ajs_... ajs token create --api https://ajs.example --name workers --scopes run
   AJS_TOKEN=ajs_... ajs token create --api https://ajs.example --name agent --scopes read,run
   ```

   Namespaces separate teams: every call works only on its token's
   namespace. Scopes are `read`, `run`, `approve` and `admin`
   ([api.md](api.md#authentication-and-scopes)).
5. **Workers.** Start them with the `run` token of their namespace.
6. **Jobs.** `ajs deploy` each job (scope `admin`).

## Operating it

- **Metrics:** Prometheus `/metrics` on the API (`METRICS_PORT`, 9090: RPCs)
  and the orchestrator (`METRICS_PORT`, 9091: runs, task attempts, tokens,
  cost and Temporal's worker metrics;
  [orchestrator.md](orchestrator.md#metrics)).
- **Traces:** with `OTEL_EXPORTER_OTLP_ENDPOINT` set on the API and the
  orchestrator, and on the Python workers (with the `otel` extra), each run
  is one trace from the RPC through its workflow to each task's own work
  ([orchestrator.md](orchestrator.md#observability)).
- **Temporal UI:** for low-level debugging of a run's workflow
  (`run-<run id>`).
- **Failures:** the UI's failure view, `ajs explain`, or the MCP tool
  `explain_failure`. Language model summaries of failures are off unless
  `AJS_EXPLAIN_LLM_SUMMARY=true` and the explainer runs.
- **Schedules:** pause one with `ScheduleService/PauseSchedule` (scope
  `run`); it stays paused across deploys.

### Component heartbeats

The run reconciler, the schedule reconciler and the Slack sender each record
their last good pass in the `component_heartbeats` table (one row per
component and replica; it is system data, with no namespace). Home's health
tiles show the newest pass across replicas: amber when it is older than 3
loop intervals and red when it is older than 10. A replica that dies leaves
its rows behind; rows older than 1 day are pruned. A component with no row
yet shows as unknown ("no pass yet"), and the Slack sender shows as off when
`AJS_SECRET_KEY` is not set.

## Single sign-on (Google OIDC) and OpenFGA

Browser users can sign in with Google Workspace while permissions are evaluated
live against OpenFGA (`fga/model.fga`). API tokens (`ajs_...`) stay unchanged
for the CLI, MCP server, Python workers and automation. For a complete
step-by-step operations guide in Brazilian Portuguese, see
[docs/google-workspace-sso-setup.pt-BR.md](google-workspace-sso-setup.pt-BR.md).

### 1. OpenFGA

Run OpenFGA on a private network with a dedicated Postgres database and
preshared token authentication (`--authn-method=preshared`):

```bash
openfga migrate --datastore-engine postgres --datastore-uri "$OPENFGA_DATABASE_URL"
openfga run --datastore-engine postgres --datastore-uri "$OPENFGA_DATABASE_URL" \
  --authn-method preshared --authn-preshared-keys "$AJS_FGA_API_TOKEN"
```

Sync the embedded authorization model once per release (prints `store_id` and
`model_id` to pin in production):

```bash
AJS_FGA_URL=http://openfga:8080 AJS_FGA_API_TOKEN=... ajs fga sync
```

### 2. Google Cloud OAuth 2.0 client

Create an **Internal** (Google Workspace) Web Application OAuth client in
Google Cloud Console with:

- **Authorized redirect URI:** `https://<your-ui-host>/auth/callback/google`
- **Scopes:** `openid`, `email`, `profile`

### 3. API environment variables

| Variable | Required | Default | Meaning |
|----------|----------|---------|---------|
| `AJS_FGA_URL` | Yes | *(off)* | Internal OpenFGA HTTP API URL |
| `AJS_FGA_API_TOKEN` | Prod | *(empty)* | Bearer token for OpenFGA preshared auth |
| `AJS_FGA_STORE_ID` | Prod | *(auto if sync)* | OpenFGA store ID |
| `AJS_FGA_MODEL_ID` | Prod | *(auto if sync)* | Pinned OpenFGA authorization model ID |
| `AJS_FGA_AUTO_SYNC` | Local | `false` | Create store and sync `fga/model.json` at startup |
| `AJS_SECRET_KEY` | Yes | *(none)* | Base64 of 32 bytes; seals the OIDC state cookie (and Slack webhooks) |
| `AJS_UI_URL` | Yes | *(none)* | External UI origin (`https://...` enables `Secure` + `__Host-` cookies) |
| `AJS_OIDC_GOOGLE_CLIENT_ID` | Yes | *(off)* | Google OAuth client ID |
| `AJS_OIDC_GOOGLE_CLIENT_SECRET` | Yes | *(off)* | Google OAuth client secret |
| `AJS_OIDC_GOOGLE_ALLOWED_DOMAINS` | Yes | *(none)* | Comma-separated Google Workspace `hd` allowlist (e.g. `example.test`) |
| `AJS_SSO_DEFAULT_NAMESPACE` | No | `default` | Namespace where first-time allowed-domain users get `viewer` |
| `AJS_SSO_ADMIN_EMAILS` | No | *(empty)* | Bootstrap admin emails granted `admin` on first sign-in (remove after bootstrap) |
| `AJS_SESSION_TTL` | No | `8h` | Browser session idle lifetime |
| `AJS_SESSION_MAX_AGE` | No | `24h` | Browser session absolute maximum lifetime |
| `AJS_TOKEN_LOGIN_ENABLED` | No | `true` | Show the API token sign-in form alongside SSO in the UI |

On a user's first verified sign-in from an allowed Google Workspace domain, the
API writes `(user:<id>, viewer, namespace:<default>)` in OpenFGA and sets
`users.provisioned_at`. Subsequent sign-ins never re-grant roles revoked by an
admin. Manage roles from **Admin → Access** in the UI or `ajs access`.
