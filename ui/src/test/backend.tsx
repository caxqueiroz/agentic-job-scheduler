import { create, type JsonObject } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport, type Interceptor } from "@connectrpc/connect";
import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { vi } from "vitest";

import { App } from "../App";
import { AuthService, WhoAmIResponseSchema } from "../gen/ajs/v1/auth_pb";
import { JobSchema, JobService, JobVersionSchema, type Job, type JobVersion } from "../gen/ajs/v1/job_pb";
import {
  FailureClass,
  FailureExplanationSchema,
  LlmSummaryStatus,
  RunSchema,
  RunService,
  RunStatus,
  TaskRunSchema,
  TaskRunStatus,
  type ExplainFailureRequest,
  type FailureExplanation,
  type ListRunsRequest,
  type RetryRunRequest,
  type Run,
  type TaskLog,
  type TaskRun,
} from "../gen/ajs/v1/run_pb";
import { Scope } from "../gen/ajs/v1/token_pb";

// Synthetic data only.
export const validToken = "ajs_test-token";
export const t0 = Date.UTC(2026, 0, 2, 9, 0, 0);

// A three-task job in the API's spec format (proto3 JSON of ajs.v1.JobSpec).
export const specJSON: JsonObject = {
  specFormat: 1,
  name: "digest",
  description: "Fetch, summarise and publish a digest.",
  schedule: { cron: "0 6 * * *", timezone: "UTC" },
  tasks: [
    { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch", retry: { maximumAttempts: 3 } },
    { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
    { id: "summarize", kind: "TASK_KIND_LLM", function: "digest:summarize" },
  ],
  edges: [
    { from: "fetch", to: "summarize" },
    { from: "summarize", to: "publish" },
  ],
};

export function job(name: string, latest = 2): Job {
  return create(JobSchema, { name, latestVersion: latest, updatedAt: timestampFromMs(t0) });
}

export function version(jobName: string, v: number, spec: JsonObject = specJSON): JobVersion {
  return create(JobVersionSchema, {
    jobName,
    version: v,
    spec,
    codeRef: "registry.example/digest:1",
    specDigest: "ab".repeat(32),
    createdAt: timestampFromMs(t0),
  });
}

export function run(over: Partial<Omit<Run, "$typeName" | "$unknown">> = {}): Run {
  return create(RunSchema, {
    id: "11111111-2222-3333-4444-555555555555",
    jobName: "digest",
    jobVersion: 2,
    status: RunStatus.RUNNING,
    workflowId: "run-11111111-2222-3333-4444-555555555555",
    inputs: { topic: "weather", api_key: "should-not-show" },
    createdAt: timestampFromMs(t0),
    startedAt: timestampFromMs(t0),
    ...over,
  });
}

export function taskRun(taskId: string, attempt: number, status: TaskRunStatus, startS: number, endS?: number, error = ""): TaskRun {
  return create(TaskRunSchema, {
    taskId,
    attempt,
    status,
    startedAt: timestampFromMs(t0 + startS * 1000),
    finishedAt: endS === undefined ? undefined : timestampFromMs(t0 + endS * 1000),
    error,
  });
}

export type Backend = {
  namespace: string;
  scopes: Scope[];
  jobs: Job[];
  versions: JobVersion[];
  runs: Run[];
  taskRuns: TaskRun[];
  listRuns: ReturnType<typeof vi.fn<(req: ListRunsRequest) => void>>;
  getRun: ReturnType<typeof vi.fn<() => void>>;
  cancelRun: ReturnType<typeof vi.fn<(id: string) => void>>;
  // explanation answers ExplainFailure; explainError fails it.
  explanation?: FailureExplanation;
  explainFailure: ReturnType<typeof vi.fn<(req: ExplainFailureRequest) => void>>;
  // retryRun records RetryRun calls; retryError fails them.
  retryRun: ReturnType<typeof vi.fn<(req: RetryRunRequest) => void>>;
  retryError?: ConnectError;
  logs: TaskLog[];
  authHeaders: string[];
};

export function backend(over: Partial<Backend> = {}): Backend {
  return {
    namespace: "team-a",
    scopes: [Scope.READ, Scope.RUN],
    jobs: [job("digest")],
    versions: [version("digest", 2), version("digest", 1)],
    runs: [run()],
    taskRuns: [
      taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "ConnectionError: upstream timed out"),
      taskRun("fetch", 2, TaskRunStatus.SUCCEEDED, 10, 20),
      taskRun("summarize", 1, TaskRunStatus.RUNNING, 20),
    ],
    listRuns: vi.fn(),
    getRun: vi.fn(),
    cancelRun: vi.fn(),
    explainFailure: vi.fn(),
    retryRun: vi.fn(),
    logs: [],
    authHeaders: [],
    ...over,
  };
}

// failedRunBackend is a run whose summarize task failed twice with a rate
// limit after fetch succeeded, and its explanation.
export function failedRunBackend(over: Partial<Backend> = {}): Backend {
  const failedRun = run({ status: RunStatus.FAILED, error: "task summarize failed: quota (HTTP 429)", finishedAt: timestampFromMs(t0 + 60_000) });
  return backend({
    runs: [failedRun],
    taskRuns: [
      taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
      taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "quota (HTTP 429)"),
      taskRun("summarize", 2, TaskRunStatus.FAILED, 25, 40, "quota (HTTP 429)"),
      taskRun("publish", 1, TaskRunStatus.SKIPPED, 40, 40),
    ],
    explanation: create(FailureExplanationSchema, {
      runId: failedRun.id,
      jobName: "digest",
      jobVersion: 2,
      status: RunStatus.FAILED,
      summary: "Task summarize failed after 2 attempt(s), classified as rate limit: quota (HTTP 429).",
      classification: FailureClass.RATE_LIMIT,
      suggestedSteps: ["Wait for the provider's rate limit window to pass, then retry from the failed task."],
      runError: "task summarize failed: quota (HTTP 429)",
      path: ["fetch", "summarize"],
      failedTask: {
        taskRowId: "summarize",
        taskId: "summarize",
        attempts: 2,
        error: "quota (HTTP 429)",
        errorType: "RateLimited",
        classification: FailureClass.RATE_LIMIT,
        history: [
          taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "quota (HTTP 429)"),
          taskRun("summarize", 2, TaskRunStatus.FAILED, 25, 40, "quota (HTTP 429) token=should-not-show"),
        ],
        lastLogs: [
          { seq: 0n, message: "calling the provider" },
          { seq: 1n, message: "Authorization: Bearer should-not-show-either" },
        ],
        inputs: { text: "hello", api_key: "should-not-show" },
      },
      runInputs: { topic: "weather" },
      llmSummaryStatus: LlmSummaryStatus.DISABLED,
    }),
    ...over,
  });
}

function notFound(what: string): ConnectError {
  return new ConnectError(`${what} not found`, Code.NotFound);
}

// transportFor serves the API from b. Every call needs validToken.
export function transportFor(b: Backend) {
  return (interceptor: Interceptor) =>
    createRouterTransport(
      (router) => {
        const authed = (header: Headers) => {
          const h = header.get("Authorization") ?? "";
          b.authHeaders.push(h);
          if (h !== `Bearer ${validToken}`) {
            throw new ConnectError("unknown token", Code.Unauthenticated);
          }
        };
        router.service(AuthService, {
          whoAmI(_req, ctx) {
            authed(ctx.requestHeader);
            return create(WhoAmIResponseSchema, { namespace: b.namespace, scopes: b.scopes, tokenId: "tok-1" });
          },
        });
        router.service(JobService, {
          listJobs(_req, ctx) {
            authed(ctx.requestHeader);
            return { jobs: b.jobs };
          },
          getJob(req, ctx) {
            authed(ctx.requestHeader);
            const j = b.jobs.find((x) => x.name === req.name);
            if (!j) throw notFound("job");
            return { job: j };
          },
          listJobVersions(req, ctx) {
            authed(ctx.requestHeader);
            // Pages like the API: the token is the offset of the next page.
            const all = b.versions.filter((v) => v.jobName === req.jobName);
            const from = Number(req.pageToken || "0");
            const size = req.pageSize > 0 ? req.pageSize : 50;
            const next = from + size < all.length ? String(from + size) : "";
            return { versions: all.slice(from, from + size), nextPageToken: next };
          },
          getJobVersion(req, ctx) {
            authed(ctx.requestHeader);
            const vs = b.versions.filter((v) => v.jobName === req.jobName);
            const v = req.version === 0 ? vs[0] : vs.find((x) => x.version === req.version);
            if (!v) throw notFound("job version");
            return { version: v };
          },
          deployJobVersion() {
            throw new ConnectError("not in tests", Code.Unimplemented);
          },
        });
        router.service(RunService, {
          listRuns(req, ctx) {
            authed(ctx.requestHeader);
            b.listRuns(req);
            const runs = b.runs.filter(
              (r) => (!req.jobName || r.jobName === req.jobName) && (req.statuses.length === 0 || req.statuses.includes(r.status)),
            );
            return { runs: req.pageSize > 0 ? runs.slice(0, req.pageSize) : runs };
          },
          getRun(req, ctx) {
            authed(ctx.requestHeader);
            b.getRun();
            const r = b.runs.find((x) => x.id === req.runId);
            if (!r) throw notFound("run");
            return { run: r, taskRuns: b.taskRuns };
          },
          cancelRun(req, ctx) {
            authed(ctx.requestHeader);
            b.cancelRun(req.runId);
            const r = b.runs.find((x) => x.id === req.runId);
            if (!r) throw notFound("run");
            r.status = RunStatus.CANCELLING;
            return { run: r };
          },
          startRun() {
            throw new ConnectError("not in tests", Code.Unimplemented);
          },
          explainFailure(req, ctx) {
            authed(ctx.requestHeader);
            b.explainFailure(req);
            if (!b.explanation || b.explanation.runId !== req.runId) throw notFound("run");
            return { explanation: b.explanation };
          },
          retryRun(req, ctx) {
            authed(ctx.requestHeader);
            b.retryRun(req);
            if (b.retryError) throw b.retryError;
            const src = b.runs.find((x) => x.id === req.runId);
            if (!src) throw notFound("run");
            const next = run({
              id: "99999999-2222-3333-4444-555555555555",
              status: RunStatus.RUNNING,
              retryOfRunId: src.id,
              retryFromTaskId: req.fromTaskId,
            });
            b.runs.push(next);
            return { run: next };
          },
          listTaskLogs(req, ctx) {
            authed(ctx.requestHeader);
            // Pages like the API (at most 500 lines): the token is the offset.
            const all = b.logs.filter((l) => l.taskId === req.taskId);
            const from = Number(req.pageToken || "0");
            const size = Math.min(req.pageSize > 0 ? req.pageSize : 50, 500);
            const next = from + size < all.length ? String(from + size) : "";
            return { logs: all.slice(from, from + size), nextPageToken: next };
          },
        });
      },
      { transport: { interceptors: [interceptor] } },
    );
}

// renderApp renders the app at path, signed in unless signedIn is false.
export function renderApp(b: Backend, path: string, signedIn = true) {
  if (signedIn) {
    sessionStorage.setItem("ajs.token", validToken);
  }
  return render(
    <MemoryRouter initialEntries={[path]}>
      <App makeTransport={transportFor(b)} />
    </MemoryRouter>,
  );
}
