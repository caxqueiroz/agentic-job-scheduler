# UI

The web UI to follow jobs and runs: React, TypeScript, Vite, Connect-Web
clients generated from `proto/ajs/v1`, and React Flow for job graphs.

## Pages

| Path | What it shows |
|------|---------------|
| `/jobs` | Jobs with search by name, latest version, last run status and schedule |
| `/jobs/:name` | A job's versions, the graph of the selected version (`?version=N`), recent runs |
| `/runs` | Runs with their trigger, filtered by job, status, trigger and creation time; the filters live in the URL |
| `/runs/:id` | A run's status, trigger, total cost and tokens, approval steps (Approve/Reject), its graph with each task's status, a Gantt timeline of attempts, cost by task, inputs (secrets redacted) and Cancel |
| `/runs/:id/tasks/:taskId` | A task's attempts with their cost, last error, timings, its approval step, inputs and outputs (secrets redacted) and logs |

Run and task pages refresh every 2 seconds until the run finishes; run lists
refresh every 5 seconds. Task logs follow new lines on the same interval and
read once more when the run finishes. Polling pauses while the tab is hidden.

A task's inputs are not stored by the API: the page works them out from the
job spec the way the orchestrator does (run inputs, literals, upstream
outputs, the fan-out item). An upstream fan-out's outputs are shown only once
it has finished. Costs are summed over every attempt, failed ones included,
and marked partial when a call had no configured price.

## Sign-in

Paste an API token with scope `read` (see the root README for minting one).
The UI calls `AuthService.WhoAmI` and shows the token's namespace in the
header. The token is kept in `sessionStorage`, so it is gone when the tab
closes; it is never logged. Cancel appears only for tokens with scope `run`
(or `admin`), Approve and Reject only for tokens with scope `approve` (or
`admin`). A rejected token sends you back to sign-in.

The browser calls the API on the UI's own origin: nginx (`nginx.conf`) and
the Vite dev server forward `/ajs.v1.*` to the API.

## Develop

```bash
npm ci
npm run dev        # http://127.0.0.1:5173, API at AJS_API_URL (default http://127.0.0.1:8080)
npm run generate   # TypeScript from protos: buf with the local protoc-gen-es (or make generate-ui)
npm run lint
npm test           # Vitest component tests (jsdom, in-memory Connect backend)
npm run build
```

Generated code is in `src/gen`; do not edit it. CI checks it is up to date
with `make check-generated-ui`.

## Playwright flow

Two flows run against the compose stack on Docker-assigned ports, on a
laptop and a phone viewport. The first deploys a synthetic job and starts a
run over the API, signs in, opens the job's graph and the run, and cancels
the run. The second starts a run that waits on an approval task, stores log
lines for it over the API as a worker would (the e2e namespace has no Python
worker), checks that a line added while the task page is open appears, and
approves the step from the UI.

```bash
npm run e2e:install   # once: Playwright's pinned Chromium
make -C .. e2e        # start the stack, run the flow, stop the stack
```
