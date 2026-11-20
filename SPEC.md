# Agentic Job Scheduler: specification

A job scheduler for agentic AI work. You write a job in Python, as with
Airflow. It runs durably on Temporal: it retries, waits for hours or days,
and survives restarts. People follow it in a web UI that makes failures easy
to understand. AI agents use it through MCP: they find jobs, start runs, read
results, and explain why a run failed.

## Why

Airflow schedules data pipelines well, but agent work is different:
- steps call language models and tools, and fail in new ways (rate limits,
  bad tool output, refusals, timeouts);
- runs wait on people (an approval) or on events, sometimes for days;
- agents themselves need to start jobs and understand the results;
- cost (tokens, money) and quality matter per step, not only success.

The scheduler treats these as first-class, on an engine built for durable
execution.

## Goals (v1)

1. **Python job SDK.** Define a job as Python code: tasks, their
   dependencies, retries, timeouts, inputs and outputs, and a schedule.
   Familiar to Airflow users (`@job`, `@task`, `>>` for dependencies).
2. **Durable execution on Temporal.** Each run is a Temporal workflow that
   executes the job's task graph. Tasks run as activities on Python workers.
   Retries, timeouts, heartbeats, cancellation and resume come from Temporal.
3. **Agent-native tasks.** Built-in task kinds for LLM calls and tool use,
   with token and cost accounting, structured outputs, and human approval
   steps (a run waits for a signal).
4. **Triggers.** Cron schedules (Temporal Schedules), manual runs, API and
   webhook triggers, and runs started by agents over MCP.
5. **The UI.** Jobs list, the graph of a job, runs with a timeline of their
   tasks, logs and inputs/outputs per task, retries, and a failure view that
   says plainly what failed, where and why, with the evidence.
6. **MCP server.** Agents can list and describe jobs, start runs with
   inputs, read run status, outputs and logs, approve or reject waiting
   steps, cancel runs, and ask for a failure explanation.
7. **API.** A Go service with a Connect-RPC API, used by the UI, the CLI,
   the MCP server and the Python SDK.

## Non-goals (v1)

- Multi-region or multi-cluster operation.
- A visual job editor: jobs are code.
- Running non-Python tasks (Go tasks may come later).
- Replacing Temporal's own UI for low-level debugging; we link to it.

## Anti-goals

- A run that loses its state or silently re-executes a step with side
  effects. Every task is at-least-once with idempotency keys; this is
  explicit in the SDK.
- Secrets in logs, task inputs/outputs or the UI.
- A UI that shows a stack trace and nothing else on failure.

## Architecture

```
 Python job code ──(ajs deploy)──▶ API (Go, Connect-RPC) ──▶ Postgres (jobs, versions, runs index)
                                     │                         ▲
 UI (React) ─────────────────────────┤                         │
 MCP server (Go) ────────────────────┤                         │
                                     ▼                         │
                               Temporal ◀── Orchestrator worker (Go): RunJob workflow
                                     │           walks the task graph, starts activities
                                     ▼
                         Python task workers (temporalio SDK): run the task functions
```

- **Job definition.** The Python SDK turns a job module into a job spec
  (JSON): tasks, edges, per-task settings, schedule, input schema. `ajs
  deploy` uploads the spec and a code reference (a container image or a
  package version) to the API. Each upload is an immutable job version.
- **Orchestration in Go.** The `RunJob` workflow, in Go, reads the job
  version's spec and executes the graph: ready tasks start as activities
  on the job's Python task queue. It handles fan-out and fan-in, conditional
  edges, approval waits (signals), and run-level timeouts. The graph logic
  lives in one place and is tested deterministically (Temporal's test
  environment, replay tests).
- **Task execution in Python.** A Python worker process, built from the
  SDK, registers the job's task functions as activities. It reports
  heartbeats, streams logs, and records token use and cost for LLM tasks.
- **State.** Temporal holds execution state. Postgres holds jobs, versions,
  schedules, a searchable index of runs and tasks (status, timings, cost),
  log references, and approvals. The index is updated from workflow events
  by the orchestrator, never as the source of truth.
- **Logs.** Task logs are stored by run and task (Postgres for v1, behind an
  interface so object storage can replace it).
- **Failure explanation.** For a failed task: the error, the retry history,
  the last logs, inputs (redacted), and a classification (timeout, rate
  limit, tool error, model refusal, code exception). An optional LLM summary
  is behind a setting, off by default.
- **Auth.** API tokens per user or agent, with scopes (read, run, approve,
  admin). Namespaces separate teams; every query is scoped by namespace.
- **Observability.** OpenTelemetry traces across API, workflow and tasks;
  `slog` JSON logs; Prometheus metrics.

## Stack

- Go (latest stable), Connect-RPC, buf with local plugins only, Postgres
  with sqlc and goose, Temporal Go SDK, the official MCP Go SDK.
- Python 3.12+, the Temporal Python SDK, `uv` for packaging.
- UI: React, TypeScript, Vite, Connect-Web, a graph view (e.g. React Flow).
- Local development: docker compose with Temporal, Postgres, the API, the
  orchestrator, a Python worker and the UI.

## Order of work

1. Repository skeleton: Go module layout, buf, sqlc, goose, compose with
   Temporal and Postgres, CI (lint, tests), `make` targets.
2. Job spec format and the Python SDK's definition layer (`@job`, `@task`,
   dependencies, settings) producing the spec, with tests.
3. API: jobs, versions, deploy; runs (start, list, get, cancel); Postgres
   schema; auth tokens and namespaces.
4. Orchestrator: the `RunJob` workflow over the spec, with retries,
   timeouts, fan-out/in, cancellation; replay tests.
5. Python task worker: runs task functions as activities, heartbeats, logs,
   results; end-to-end test with the orchestrator.
6. Schedules and triggers: cron via Temporal Schedules, webhook trigger.
7. Agent task kinds: LLM call, tool call, approval wait; token and cost
   accounting.
8. UI: jobs, job graph, runs, run timeline, task detail with logs, failure
   view.
9. MCP server: the tools listed in goal 6, scoped by token.
10. Failure explanation and its classification.
11. CLI (`ajs`): deploy, run, status, logs.
12. End-to-end example jobs and docs.

## Status (v1)

Every goal is built. The end-to-end suite (`make e2e-jobs`, run in CI)
deploys the [example jobs](examples/README.md) and runs each one through
the API, the CLI and MCP on the local stack, with the stub provider.

| Goal | Status | Where |
|------|--------|-------|
| 1. Python job SDK | Built | `sdk/python`, [docs/writing-jobs.md](docs/writing-jobs.md) |
| 2. Durable execution on Temporal | Built: retries, timeouts, heartbeats, cancellation, fan-out/in, conditions, retry from a task; replay tests | `internal/orchestrator`, [docs/orchestrator.md](docs/orchestrator.md) |
| 3. Agent-native tasks | Built: `llm` (structured outputs, exact token and cost accounting), `tool` (HTTP and MCP tools, classified errors), `approval` | `sdk/python/src/ajs`, `examples/research.py`, `examples/flaky.py`, `examples/approval_pipeline.py` |
| 4. Triggers | Built: cron schedules, manual, API, webhook and agent (MCP) runs | `internal/schedules`, [docs/api.md](docs/api.md#schedules), `examples/scheduled.py` |
| 5. The UI | Built: jobs, job graph, runs, run timeline, task logs and inputs/outputs, retries, failure view | `ui/` |
| 6. MCP server | Built: every tool listed in the goal, scoped by token | `internal/mcpserver`, [docs/mcp.md](docs/mcp.md) |
| 7. API | Built: Connect-RPC, used by the UI, the CLI, the MCP server and the SDK | `internal/api`, [docs/api.md](docs/api.md) |

What's left:

- Retry from a task is in the API (`RunService.RetryRun`) and the UI only:
  there is no `ajs retry` command and no MCP tool for it.
- The webhook trigger is tested in the API's tests but not in the
  end-to-end suite.
- Observability: OpenTelemetry traces cover the API's RPCs only, not yet
  the orchestrator's workflows or the Python tasks, and only the API
  exports Prometheus metrics.
- The end-to-end suite waits for a real scheduled run of `digest` (cron
  every minute), which adds up to two and a half minutes to CI.

## Rules

- Small PRs, each with tests; CI must be green.
- Nothing is sent to outside services by default. LLM providers are
  configured per deployment and are off in tests (a stub provider).
- Synthetic data only in tests and examples.
