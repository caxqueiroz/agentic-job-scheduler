import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { formatCost, formatDuration, formatTokens, lateBy, lateText, pusdToUsd, sumUsage } from "./format";
import { TaskKind } from "./gen/ajs/v1/jobspec_pb";
import { RunStatus, TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { redact, redacted } from "./redact";
import { graphOf, layout, parseSpec, scheduleOf } from "./spec";
import {
  aggregateStatus,
  baseTaskId,
  completionOf,
  instanceIndex,
  latestAttempts,
  retryPending,
  summarizeTasks,
  summaryLabel,
  type Completion,
  type RetryRule,
  type TaskSummary,
} from "./status";
import { run, specJSON, t0, taskRun, usage } from "./test/backend";
import { timeline } from "./timeline";

describe("parseSpec and graphOf", () => {
  it("reads tasks, edges and schedule from the API's spec format", () => {
    const spec = parseSpec(specJSON);
    expect(spec).not.toBeNull();
    const g = graphOf(spec!);
    expect(g.tasks.map((t) => [t.id, t.kind])).toEqual([
      ["fetch", TaskKind.PYTHON],
      ["publish", TaskKind.TOOL],
      ["summarize", TaskKind.LLM],
    ]);
    expect(g.edges).toEqual([
      { from: "fetch", to: "summarize", conditional: false },
      { from: "summarize", to: "publish", conditional: false },
    ]);
    expect(scheduleOf(spec)).toBe("0 6 * * * (UTC)");
  });

  it.each([
    [
      "first business day",
      { timezone: "America/Sao_Paulo", calendar: "br", businessDay: { n: 1, at: "10:00" } },
      "1st business day of the month at 10:00, America/Sao_Paulo, calendar br",
    ],
    ["last business day", { calendar: "br", businessDay: { n: -1, at: "18:00" } }, "last business day of the month at 18:00, UTC, calendar br"],
    ["2nd to last", { timezone: "UTC", calendar: "br", businessDay: { n: -2, at: "18:00" } }, "2nd to last business day of the month at 18:00, UTC, calendar br"],
    ["22nd", { timezone: "UTC", calendar: "br", businessDay: { n: 22, at: "09:30" } }, "22nd business day of the month at 09:30, UTC, calendar br"],
    ["cron on business days", { cron: "0 5 * * *", timezone: "America/Sao_Paulo", calendar: "br" }, "0 5 * * * on business days, America/Sao_Paulo, calendar br"],
    ["plain cron", { cron: "0 5 * * *", timezone: "UTC" }, "0 5 * * * (UTC)"],
  ])("describes a %s schedule", (_name, schedule, want) => {
    expect(scheduleOf(parseSpec({ tasks: [{ id: "a" }], schedule }))).toBe(want);
  });

  it.each([
    ["missing spec", undefined],
    ["wrong types", { tasks: "not a list" }],
    ["wrong nested types", { tasks: [{ id: 7 }] }],
  ])("returns null for %s", (_name, spec) => {
    expect(parseSpec(spec as never)).toBeNull();
  });

  it("shows a task kind from a newer spec format as unspecified", () => {
    const spec = parseSpec({ tasks: [{ id: "a", kind: "TASK_KIND_FROM_THE_FUTURE" }] });
    expect(spec?.tasks[0].kind).toBe(TaskKind.UNSPECIFIED);
  });

  it("ignores unknown fields and accepts proto field names", () => {
    const spec = parseSpec({ tasks: [{ id: "a" }], input_schema: { type: "object" }, extra: 1 });
    expect(spec?.tasks.map((t) => t.id)).toEqual(["a"]);
    expect(scheduleOf(spec)).toBeNull();
  });

  it("marks conditional edges and fan-out tasks and drops bad edges", () => {
    const g = graphOf(
      parseSpec({
        tasks: [{ id: "a" }, { id: "b", fanOut: { itemInput: "x" } }],
        edges: [
          { from: "a", to: "b", condition: { output: "ok", op: "CONDITION_OP_IS_TRUE" } },
          { from: "a", to: "b" },
          { from: "a", to: "ghost" },
        ],
      })!,
    );
    expect(g.tasks[1].fanOut).toBe(true);
    expect(g.edges).toEqual([{ from: "a", to: "b", conditional: true }]);
  });
});

describe("layout", () => {
  it("puts each task one layer after its deepest dependency", () => {
    const g = graphOf(
      parseSpec({
        tasks: [{ id: "a" }, { id: "b" }, { id: "c" }, { id: "d" }],
        edges: [
          { from: "a", to: "b" },
          { from: "a", to: "c" },
          { from: "b", to: "d" },
          { from: "c", to: "d" },
          { from: "a", to: "d" },
        ],
      })!,
    );
    const pos = layout(g, 100, 10);
    expect(pos.get("a")).toEqual({ x: 0, y: 0 });
    expect(pos.get("b")).toEqual({ x: 100, y: 0 });
    expect(pos.get("c")).toEqual({ x: 100, y: 10 });
    expect(pos.get("d")).toEqual({ x: 200, y: 0 });
  });

  it("places tasks on a cycle in a final layer instead of looping", () => {
    const g = graphOf(
      parseSpec({
        tasks: [{ id: "a" }, { id: "b" }, { id: "c" }],
        edges: [
          { from: "b", to: "c" },
          { from: "c", to: "b" },
        ],
      })!,
    );
    const pos = layout(g, 100, 10);
    expect(pos.get("a")?.x).toBe(0);
    expect(pos.get("b")?.x).toBe(100);
    expect(pos.get("c")?.x).toBe(100);
  });
});

describe("timeline", () => {
  it("lays out one bar per started attempt, open attempts run to now", () => {
    const runs = [
      taskRun("summarize", 1, TaskRunStatus.RUNNING, 50),
      taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 25),
      taskRun("fetch", 2, TaskRunStatus.SUCCEEDED, 25, 50),
    ];
    const tl = timeline(runs, t0 + 100_000)!;
    expect(tl.endMs - tl.startMs).toBe(100_000);
    expect(tl.bars.map((b) => [b.taskId, b.attempt, b.left, b.width, b.open])).toEqual([
      ["fetch", 1, 0, 25, false],
      ["fetch", 2, 25, 25, false],
      ["summarize", 1, 50, 50, true],
    ]);
  });

  it("returns null when nothing has started and keeps tiny bars visible", () => {
    expect(timeline([], t0)).toBeNull();
    const tl = timeline([taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, 1000), taskRun("b", 1, TaskRunStatus.SUCCEEDED, 1000, 1000)], t0)!;
    const b = tl.bars[1];
    expect(b.width).toBeGreaterThan(0);
    expect(b.left + b.width).toBeLessThanOrEqual(100);
  });
});

describe("latestAttempts", () => {
  it("keeps the highest attempt per task", () => {
    const m = latestAttempts([
      taskRun("a", 2, TaskRunStatus.SUCCEEDED, 1, 2),
      taskRun("a", 1, TaskRunStatus.FAILED, 0, 1),
      taskRun("b", 1, TaskRunStatus.RUNNING, 2),
    ]);
    expect(m.get("a")?.attempt).toBe(2);
    expect(m.get("b")?.status).toBe(TaskRunStatus.RUNNING);
  });
});

describe("fan-out rows", () => {
  it.each([
    ["fetch", "fetch", null],
    ["summarize[0]", "summarize", 0],
    ["summarize[12]", "summarize", 12],
    ["odd[x]", "odd[x]", null],
  ])("%s belongs to %s", (row, base, index) => {
    expect(baseTaskId(row)).toBe(base);
    expect(instanceIndex(row)).toBe(index);
  });

  it.each([
    ["no instances", [], null],
    ["all succeeded", [TaskRunStatus.SUCCEEDED, TaskRunStatus.SUCCEEDED], TaskRunStatus.SUCCEEDED],
    ["one still running", [TaskRunStatus.FAILED, TaskRunStatus.RUNNING], TaskRunStatus.RUNNING],
    ["one pending", [TaskRunStatus.SUCCEEDED, TaskRunStatus.PENDING], TaskRunStatus.PENDING],
    ["a failure", [TaskRunStatus.SUCCEEDED, TaskRunStatus.FAILED], TaskRunStatus.FAILED],
    ["a cancellation", [TaskRunStatus.SUCCEEDED, TaskRunStatus.CANCELLED], TaskRunStatus.CANCELLED],
    ["succeeded and skipped", [TaskRunStatus.SUCCEEDED, TaskRunStatus.SKIPPED], TaskRunStatus.SUCCEEDED],
    ["all skipped", [TaskRunStatus.SKIPPED], TaskRunStatus.SKIPPED],
  ])("aggregates %s", (_name, statuses, want) => {
    expect(aggregateStatus(statuses)).toBe(want);
  });

  it("summarizes the latest attempt of each row, keeping the task's own row apart", () => {
    const s = summarizeTasks([
      taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, 1),
      taskRun("b[0]", 1, TaskRunStatus.FAILED, 0, 1),
      taskRun("b[0]", 2, TaskRunStatus.SUCCEEDED, 1, 2),
      taskRun("b[1]", 1, TaskRunStatus.RUNNING, 1),
    ]);
    expect(s.get("a")).toEqual({ task: TaskRunStatus.SUCCEEDED, instances: [] });
    expect(s.get("b")).toEqual({ instances: [TaskRunStatus.SUCCEEDED, TaskRunStatus.RUNNING] });
    expect(summaryLabel(s.get("a"), false)).toEqual(["succeeded", "ok"]);
    expect(summaryLabel(undefined, false)).toEqual(["not started", "neutral"]);
  });
});

describe("fan-out completion", () => {
  const none = { runFinished: false, runSucceeded: false, downstreamStarted: false, upstreamFailed: false, upstreamCancelled: false };
  const one = (...instances: TaskRunStatus[]): TaskSummary => ({ instances });

  it.each<[string, TaskSummary | undefined, Completion, string]>([
    // max_parallel: between batches only some instances are recorded.
    ["first batch done, run still going", one(TaskRunStatus.SUCCEEDED), none, "running (1 done so far)"],
    ["an instance failed, more may follow", one(TaskRunStatus.FAILED), none, "failing (1 done so far)"],
    ["one running", one(TaskRunStatus.SUCCEEDED, TaskRunStatus.RUNNING), none, "running (1 done so far)"],
    ["a successor started", one(TaskRunStatus.SUCCEEDED), { ...none, downstreamStarted: true }, "succeeded (1/1)"],
    ["the run finished", one(TaskRunStatus.SUCCEEDED, TaskRunStatus.FAILED), { ...none, runFinished: true }, "failed (2/2)"],
    // Empty fan-outs record no rows at all.
    ["empty, run still going", undefined, none, "not started"],
    ["empty, run failed (maybe never reached)", undefined, { ...none, runFinished: true }, "did not run"],
    ["empty, run succeeded", undefined, { ...none, runFinished: true, runSucceeded: true }, "succeeded (no items)"],
    ["empty, successor started", undefined, { ...none, downstreamStarted: true }, "succeeded (no items)"],
    // A row under the task's own id is task-level evidence.
    ["the whole task was skipped", { task: TaskRunStatus.SKIPPED, instances: [] }, none, "skipped"],
  ])("%s", (_name, s, c, want) => {
    expect(summaryLabel(s, true, c)[0]).toBe(want);
  });

  it("takes only a started, not skipped, successor as evidence", () => {
    const edges = [
      { from: "fan", to: "next" },
      { from: "other", to: "next" },
    ];
    const skipped = new Map<string, TaskSummary>([["next", { task: TaskRunStatus.SKIPPED, instances: [] }]]);
    expect(completionOf("fan", edges, skipped, RunStatus.RUNNING).downstreamStarted).toBe(false);
    const started = new Map<string, TaskSummary>([["next", { task: TaskRunStatus.RUNNING, instances: [] }]]);
    expect(completionOf("fan", edges, started, RunStatus.RUNNING).downstreamStarted).toBe(true);
    expect(completionOf("other", [], started, RunStatus.SUCCEEDED)).toEqual({
      runFinished: true,
      runSucceeded: true,
      downstreamStarted: false,
      upstreamFailed: false,
      upstreamCancelled: false,
    });
  });
});

describe("redact", () => {
  it.each([
    ["flat secret keys", { api_key: "x", password: "y", topic: "z" }, { api_key: redacted, password: redacted, topic: "z" }],
    ["nested and in lists", { auth: [{ accessToken: "t" }], n: 1 }, { auth: [{ accessToken: redacted }], n: 1 }],
    ["case-insensitive", { Authorization: "Bearer x", ClientSecret: "s" }, { Authorization: redacted, ClientSecret: redacted }],
    ["scalars unchanged", "plain", "plain"],
  ])("%s", (_name, input, want) => {
    expect(redact(input)).toEqual(want);
  });
});

describe("formatDuration", () => {
  it.each([
    [850, "850ms"],
    [12_300, "12.3s"],
    [245_000, "4m 05s"],
    [7_380_000, "2h 03m"],
    [-1, "—"],
  ])("%d ms is %s", (ms, want) => {
    expect(formatDuration(ms)).toBe(want);
  });
});

describe("redact on task inputs", () => {
  it("hides secret keys of an attempt's inputs, at any depth, and keeps the rest", () => {
    const inputs = { topic: "weather", api_key: "synthetic-key", options: { session_token: "t", limit: 3 } };
    expect(redact(inputs)).toEqual({ topic: "weather", api_key: redacted, options: { session_token: redacted, limit: 3 } });
  });
});

describe("cost formatting", () => {
  it("renders pico-USD exactly", () => {
    expect(pusdToUsd(67_500_000_000n)).toBe("0.0675");
    expect(pusdToUsd(2_000_000_000_000n)).toBe("2");
    expect(pusdToUsd(1n)).toBe("0.000000000001");
  });

  it("sums attempts and notes a partial cost", () => {
    const total = sumUsage([usage(1000, 200, "0.05"), undefined, usage(200, 100, "0.0175", false)]);
    expect(formatCost(total)).toBe("$0.0675 (partial: some calls had no price)");
    expect(formatTokens(total)).toBe("1,200 in / 300 out");
    expect(formatCost(sumUsage([undefined]))).toBeNull();
    expect(formatCost(usage(10, 5, "0.001"))).toBe("$0.001");
  });
});

describe("lateBy", () => {
  const min = 60_000;
  it.each([
    [30_000, "less than a minute"],
    [-5_000, "less than a minute"],
    [min, "1 min"],
    [40 * min + 59_000, "40 min"],
    [120 * min, "2 h"],
    [125 * min, "2 h 5 min"],
    [27 * 60 * min, "1 d 3 h"],
    [48 * 60 * min, "2 d"],
  ])("%d ms is %s", (ms, want) => {
    expect(lateBy(ms)).toBe(want);
  });
});

describe("lateText", () => {
  const min = 60_000;
  const due = t0;
  it("is null for a run that was never late", () => {
    expect(lateText(run(), due + 99 * min)).toBeNull();
  });
  it("counts from the due time to now while the run goes on", () => {
    expect(lateText(run({ lateAt: timestampFromMs(due) }), due + 40 * min)).toBe("late by 40 min");
  });
  it("counts to the finish time once the run has finished", () => {
    const r = run({ lateAt: timestampFromMs(due), finishedAt: timestampFromMs(due + 5 * min) });
    expect(lateText(r, due + 900 * min)).toBe("late by 5 min");
  });
});

describe("tasks that never ran and retries", () => {
  const T = TaskRunStatus;
  const edges = [
    { from: "a", to: "b" },
    { from: "b", to: "c" },
  ];
  const stateIn = (taskRuns: ReturnType<typeof taskRun>[], status: RunStatus, id: string, rules = new Map<string, RetryRule>()) => {
    const pending = (tr: ReturnType<typeof taskRun>) => retryPending(tr, rules.get(tr.taskId.replace(/\[\d+\]$/, "")), status);
    const summaries = summarizeTasks(taskRuns, pending);
    return summaryLabel(summaries.get(id), false, completionOf(id, edges, summaries, status))[0];
  };

  it("says upstream failed for a task downstream of a failed one on a failed run", () => {
    const runs = [taskRun("a", 1, T.FAILED, 0, 1, "boom")];
    expect(stateIn(runs, RunStatus.FAILED, "b")).toBe("upstream failed");
    // Upstream failure carries down the graph.
    expect(stateIn(runs, RunStatus.FAILED, "c")).toBe("upstream failed");
  });

  it("says upstream failed for a skipped task (no attempt started) below a failed one", () => {
    const runs = [taskRun("a", 1, T.FAILED, 0, 1, "boom"), { ...taskRun("b", 1, T.SKIPPED, 1), startedAt: undefined }];
    expect(stateIn(runs, RunStatus.FAILED, "b")).toBe("upstream failed");
    expect(stateIn(runs, RunStatus.FAILED, "c")).toBe("upstream failed");
  });

  it("counts a fan-out with a failed instance as a failed upstream", () => {
    const runs = [taskRun("a[0]", 1, T.SUCCEEDED, 0, 1), taskRun("a[1]", 1, T.FAILED, 0, 1, "boom")];
    expect(stateIn(runs, RunStatus.FAILED, "b")).toBe("upstream failed");
  });

  it("says did not run for a task that never ran on a cancelled run", () => {
    const runs = [taskRun("a", 1, T.CANCELLED, 0, 1)];
    expect(stateIn(runs, RunStatus.CANCELLED, "b")).toBe("did not run");
  });

  it("says did not run for skip rows the shutdown wrote below a cancelled task", () => {
    const skip = (id: string) => ({ ...taskRun(id, 1, T.SKIPPED, 1), startedAt: undefined });
    const runs = [taskRun("a", 1, T.CANCELLED, 0, 1), skip("b"), skip("c")];
    expect(stateIn(runs, RunStatus.CANCELLED, "b")).toBe("did not run");
    // Through tasks that never started, too.
    expect(stateIn(runs, RunStatus.CANCELLED, "c")).toBe("did not run");
    // A fan-out with a cancelled instance counts as cancelled.
    expect(stateIn([taskRun("a[0]", 1, T.SUCCEEDED, 0, 1), taskRun("a[1]", 1, T.CANCELLED, 0, 1), skip("b")], RunStatus.CANCELLED, "b")).toBe("did not run");
  });

  it("keeps skipped for a skip below a task that succeeded (a false condition)", () => {
    const skip = (id: string) => ({ ...taskRun(id, 1, T.SKIPPED, 1), startedAt: undefined });
    const runs = [taskRun("a", 1, T.SUCCEEDED, 0, 1), skip("b"), skip("c")];
    expect(stateIn(runs, RunStatus.SUCCEEDED, "b")).toBe("skipped");
    expect(stateIn(runs, RunStatus.SUCCEEDED, "c")).toBe("skipped");
  });

  it("keeps not started while the run goes on", () => {
    expect(stateIn([taskRun("a", 1, T.RUNNING, 0)], RunStatus.RUNNING, "b")).toBe("not started");
  });

  it("says retrying while a failed attempt has attempts left on a running run", () => {
    const rules = new Map<string, RetryRule>([["a", { maxAttempts: 3, nonRetryable: [] }]]);
    const runs = [taskRun("a", 1, T.FAILED, 0, 1, "boom")];
    expect(stateIn(runs, RunStatus.RUNNING, "a", rules)).toBe("retrying");
    // Once the run has failed, the attempt's failure is the task's.
    expect(stateIn(runs, RunStatus.FAILED, "a", rules)).toBe("failed");
  });

  it("says running, not failing, for a fan-out whose failed instance will retry", () => {
    const rules = new Map<string, RetryRule>([["a", { maxAttempts: 0, nonRetryable: [] }]]);
    const runs = [taskRun("a[0]", 1, T.SUCCEEDED, 0, 1), taskRun("a[1]", 1, T.FAILED, 0, 1, "boom")];
    const pending = (tr: ReturnType<typeof taskRun>) => retryPending(tr, rules.get("a"), RunStatus.RUNNING);
    const summaries = summarizeTasks(runs, pending);
    expect(summaryLabel(summaries.get("a"), true, completionOf("a", edges, summaries, RunStatus.RUNNING))[0]).toBe("running (1 done so far)");
  });

  it.each<[string, RetryRule | undefined, Partial<{ attempt: number; errorType: string }>, RunStatus, boolean]>([
    ["attempts left", { maxAttempts: 3, nonRetryable: [] }, {}, RunStatus.RUNNING, true],
    ["unlimited attempts", { maxAttempts: 0, nonRetryable: [] }, { attempt: 9 }, RunStatus.RUNNING, true],
    ["out of attempts", { maxAttempts: 3, nonRetryable: [] }, { attempt: 3 }, RunStatus.RUNNING, false],
    ["a non-retryable error type", { maxAttempts: 3, nonRetryable: ["ValueError"] }, { errorType: "ValueError" }, RunStatus.RUNNING, false],
    ["an error the orchestrator never retries", { maxAttempts: 3, nonRetryable: [] }, { errorType: "InputBindingError" }, RunStatus.RUNNING, false],
    ["a run being cancelled", { maxAttempts: 3, nonRetryable: [] }, {}, RunStatus.CANCELLING, false],
    ["a finished run", { maxAttempts: 3, nonRetryable: [] }, {}, RunStatus.FAILED, false],
    ["an unknown policy", undefined, {}, RunStatus.RUNNING, false],
  ])("retryPending with %s", (_name, rule, over, status, want) => {
    const tr = { ...taskRun("a", over.attempt ?? 1, T.FAILED, 0, 1, "boom"), errorType: over.errorType ?? "" };
    expect(retryPending(tr, rule, status)).toBe(want);
  });

  it("reads each task's retry rule from the spec, as the orchestrator does", () => {
    const spec = parseSpec({
      tasks: [
        { id: "a", kind: "TASK_KIND_PYTHON", retry: { maximumAttempts: 4, nonRetryableErrors: ["ValueError"] } },
        { id: "b", kind: "TASK_KIND_PYTHON" },
        { id: "c", kind: "TASK_KIND_PYTHON", retry: { maximumAttempts: 4 }, idempotency: { mode: "IDEMPOTENCY_MODE_NOT_IDEMPOTENT" } },
        { id: "d", kind: "TASK_KIND_APPROVAL" },
      ],
    });
    const rules = Object.fromEntries(graphOf(spec!).tasks.map((t) => [t.id, t.retry]));
    expect(rules).toEqual({
      a: { maxAttempts: 4, nonRetryable: ["ValueError"] },
      b: { maxAttempts: 0, nonRetryable: [] },
      c: { maxAttempts: 1, nonRetryable: [] },
      d: { maxAttempts: 1, nonRetryable: [] },
    });
  });
});
