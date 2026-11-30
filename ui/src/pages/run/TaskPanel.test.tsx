import type { JsonObject } from "@bufbuild/protobuf";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { LogLevel, RunStatus, RunTrigger, TaskRunStatus, type TaskRun } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import {
  approval,
  backend,
  eventWait,
  failedRunBackend,
  logLine,
  renderApp,
  run,
  taskRun,
  usage,
  version,
  type Backend,
} from "../../test/backend";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const runID = "11111111-2222-3333-4444-555555555555";
const base = `/runs/${runID}`;
const taskPath = (row: string, q = "") => `${base}/tasks/${encodeURIComponent(row)}${q}`;

const pane = () => screen.findByRole("region", { name: "Task details" });
async function heading(name: RegExp) {
  return within(await pane()).findByRole("heading", { level: 1, name });
}
async function openTab(name: string) {
  const p = await pane();
  await userEvent.click(within(p).getByRole("tab", { name }));
  return within(p).findByRole("tabpanel");
}
// The facts row of the task view.
function fact(p: HTMLElement, name: string) {
  return within(p).getByText(name, { selector: "dt" }).nextSibling as HTMLElement;
}
const attemptRows = (el: HTMLElement) => within(el).getAllByRole("row").filter((r) => within(r).queryByText(/^#\d$/));

describe("task view", () => {
  it("shows the task ID, the attempt's start and its state in the header, with the facts", async () => {
    const b = backend({
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "ConnectionError: upstream timed out"),
        taskRun("fetch", 2, TaskRunStatus.FAILED, 10, 20, "ConnectionError: still down"),
      ],
    });
    renderApp(b, taskPath("fetch"));
    // fetch allows 3 attempts and the run goes on, so a third will follow.
    const h = await heading(/^fetch 2026-01-02 06:00:10 retrying/);
    expect(within(h).getByText("retrying", { selector: ".badge" })).toBeInTheDocument();
    const p = await pane();
    await waitFor(() => expect(fact(p, "Kind")).toHaveTextContent("python"));
    expect(fact(p, "Start")).toHaveTextContent("2026-01-02 06:00:00");
    expect(fact(p, "End")).toHaveTextContent("2026-01-02 06:00:20");
    expect(fact(p, "Duration")).toHaveTextContent("20.0s");
    expect(fact(p, "Attempt")).toHaveTextContent("2");
    expect(fact(p, "Model")).toHaveTextContent("—");
    expect(within(p).getByRole("tab", { name: "Logs", selected: true })).toBeInTheDocument();
  });

  it("shows one attempt's start and state with ?attempt", async () => {
    renderApp(backend(), taskPath("fetch", "?attempt=1"));
    expect(await heading(/^fetch 2026-01-02 06:00:00 failed/)).toBeInTheDocument();
  });

  it("lists the attempts, the last error, timings, and empty inputs, outputs and logs", async () => {
    const b = backend({
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "ConnectionError: upstream timed out"),
        taskRun("fetch", 2, TaskRunStatus.FAILED, 10, 20, "ConnectionError: still down"),
      ],
    });
    renderApp(b, taskPath("fetch"));
    await heading(/^fetch/);
    expect(await within(await pane()).findByText("No log lines yet.")).toBeInTheDocument();

    const attempts = await openTab("Attempts");
    expect(await within(attempts).findByText("digest:fetch")).toBeInTheDocument();
    expect(within(attempts).getByText("Max attempts").nextSibling).toHaveTextContent("3");
    const rows = attemptRows(attempts);
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("5.0s")).toBeInTheDocument();

    const errors = await openTab("Error");
    expect(within(errors).getByText("ConnectionError: still down", { selector: "pre" })).toBeInTheDocument();

    const io = await openTab("Inputs and outputs");
    const section = (title: string) => within(io).getByRole("heading", { name: title }).parentElement!;
    expect(within(section("Inputs")).getByRole("group", { name: "Attempt #2" })).toHaveTextContent("No inputs recorded.");
    expect(section("Outputs")).toHaveTextContent("No attempt has succeeded yet.");

    const use = await openTab("Usage");
    expect(within(use).getByText("Cost", { selector: "dt" }).nextSibling).toHaveTextContent("none recorded");
  });

  it("says when a task has not started", async () => {
    renderApp(backend(), taskPath("publish"));
    await heading(/^publish/);
    const attempts = await openTab("Attempts");
    expect(await within(attempts).findByText("This task has not started.")).toBeInTheDocument();
  });

  it("returns to the run with ✕, keeping the other parameters", async () => {
    renderApp(backend(), taskPath("fetch", "?pane=grid&attempt=2"));
    const p = await pane();
    const close = within(p).getByRole("link", { name: "Close task" });
    expect(close).toHaveAttribute("href", `${base}?pane=grid`);
    await userEvent.click(close);
    expect(await screen.findByRole("region", { name: "Run details" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Task details" })).not.toBeInTheDocument();
  });

  it("shows the class badge and explanation of a failed task under Error", async () => {
    renderApp(failedRunBackend(), taskPath("summarize"));
    await heading(/^summarize/);
    const errors = await openTab("Error");
    expect(await within(errors).findByText("rate limit", { selector: ".badge" })).toBeInTheDocument();
    expect(within(errors).getByText(/classified as rate limit/)).toBeInTheDocument();
    expect(within(errors).getByText("quota (HTTP 429)", { selector: "pre" })).toBeInTheDocument();
  });

  it("shows the request error, not \"no error\", when the explanation fails and the task has no error text", async () => {
    // No explanation is served for this run, so ExplainFailure answers not found.
    const b = failedRunBackend({ explanation: undefined });
    renderApp(b, taskPath("publish"));
    await heading(/^publish/);
    const errors = await openTab("Error");
    expect(await within(errors).findByText(/run not found/)).toBeInTheDocument();
    expect(within(errors).queryByText("This task has no error.")).not.toBeInTheDocument();
  });

  it("does not ask why a task failed while the run has not failed", async () => {
    const b = backend();
    renderApp(b, taskPath("fetch"));
    await heading(/^fetch/);
    await openTab("Error");
    expect(b.explainFailure).not.toHaveBeenCalled();
  });
});

// A job whose summarize task fans out over the fetched items, two at a time;
// publish follows it.
const fanOutSpec: JsonObject = {
  tasks: [
    { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" },
    { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
    { id: "summarize", kind: "TASK_KIND_LLM", function: "digest:summarize", fanOut: { itemInput: "doc", maxParallel: 2 } },
  ],
  edges: [
    { from: "fetch", to: "summarize" },
    { from: "summarize", to: "publish" },
  ],
};

function fanOutBackend(over: Partial<Backend> = {}) {
  return backend({
    versions: [version("digest", 2, fanOutSpec)],
    taskRuns: [
      taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
      taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9),
      taskRun("summarize[1]", 1, TaskRunStatus.FAILED, 5, 7, "RateLimitError: slow down"),
      taskRun("summarize[1]", 2, TaskRunStatus.RUNNING, 8),
    ],
    ...over,
  });
}

async function taskLine(name: string) {
  const tasks = await screen.findByRole("list", { name: "Tasks" });
  return within(tasks).getByRole("link", { name }).closest("li")!;
}

describe("long names", () => {
  const long = "summarize_every_document_in_the_quarterly_archive_and_more";

  it("truncates a long task ID with a title, keeping the close button", async () => {
    renderApp(backend({ taskRuns: [taskRun(long, 1, TaskRunStatus.RUNNING, 0)] }), taskPath(long, "?pane=grid"));
    const h = await heading(new RegExp(`^${long}`));
    expect(within(h).getByText(long)).toHaveAttribute("title", long);
    expect(within(await pane()).getByRole("link", { name: "Close task" })).toBeInTheDocument();
    const grid = await screen.findByRole("table", { name: "Task grid" });
    expect(within(grid).getByRole("link", { name: long }).closest("td")).toHaveAttribute("title", long);
  });
});

describe("fan-out tasks", () => {
  it("does not claim a total while instances are still being dispatched", async () => {
    renderApp(
      fanOutBackend({
        taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9)],
      }),
      base,
    );
    await waitFor(async () => expect(await taskLine("summarize")).toHaveTextContent("running (1 done so far)"));
    expect(await taskLine("summarize")).not.toHaveTextContent("succeeded");
  });

  it("shows the total once a downstream task has started", async () => {
    renderApp(
      fanOutBackend({
        taskRuns: [
          taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
          taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9),
          taskRun("summarize[1]", 1, TaskRunStatus.SUCCEEDED, 9, 12),
          taskRun("publish", 1, TaskRunStatus.RUNNING, 12),
        ],
      }),
      base,
    );
    await waitFor(async () => expect(await taskLine("summarize")).toHaveTextContent("succeeded (2/2)"));
  });

  it.each([
    ["the run is still going", RunStatus.RUNNING, [], "not started"],
    ["a downstream task started", RunStatus.RUNNING, [taskRun("publish", 1, TaskRunStatus.RUNNING, 6)], "succeeded (no items)"],
    ["the run succeeded", RunStatus.SUCCEEDED, [taskRun("publish", 1, TaskRunStatus.SUCCEEDED, 6, 7)], "succeeded (no items)"],
  ])("shows an empty fan-out when %s", async (_name, status, more, want) => {
    renderApp(
      fanOutBackend({ runs: [run({ status })], taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), ...more] }),
      base,
    );
    await waitFor(async () => expect(await taskLine("summarize")).toHaveTextContent(want));
  });

  it("says an empty fan-out ran no attempts on its task view", async () => {
    renderApp(
      fanOutBackend({ runs: [run({ status: RunStatus.SUCCEEDED })], taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5)] }),
      taskPath("summarize"),
    );
    expect(await heading(/^summarize.*succeeded \(no items\)/)).toBeInTheDocument();
    const attempts = await openTab("Attempts");
    expect(within(attempts).getByText("This fan-out had no items, so no attempts ran.")).toBeInTheDocument();
  });

  it("rolls instance attempts up to the spec task on the run page", async () => {
    renderApp(fanOutBackend(), base);
    await waitFor(async () => expect(await taskLine("summarize")).toHaveTextContent("running (1 done so far)"));
    expect(await taskLine("fetch")).toHaveTextContent("succeeded");
  });

  it("links a fan-out instance in the timeline to its task", async () => {
    renderApp(fanOutBackend(), `${base}?pane=gantt`);
    const gantt = await screen.findByRole("table", { name: "Timeline of attempts" });
    const links = within(gantt).getAllByRole("link", { name: "summarize[1]" });
    expect(links[0]).toHaveAttribute("href", `${taskPath("summarize[1]")}?pane=gantt`);
  });

  it("lists every instance with its state, with the spec task's settings", async () => {
    renderApp(fanOutBackend(), taskPath("summarize"));
    expect(await heading(/^summarize.*running \(1 done so far\)/)).toBeInTheDocument();
    const p = await pane();
    await waitFor(() => expect(fact(p, "Instances")).toHaveTextContent("2 so far (total not known yet)"));
    expect(fact(p, "End")).toHaveTextContent("—");
    const attempts = await openTab("Attempts");
    expect(await within(attempts).findByText("digest:summarize")).toBeInTheDocument();
    const rows = attemptRows(attempts);
    expect(rows).toHaveLength(3);
    expect(within(attempts).getByRole("columnheader", { name: "Instance" })).toBeInTheDocument();
    expect(within(rows[0]).getByText("succeeded", { selector: ".badge" })).toBeInTheDocument();
    expect(within(rows[1]).getByText("failed", { selector: ".badge" })).toBeInTheDocument();
    expect(within(rows[2]).getByText("running", { selector: ".badge" })).toBeInTheDocument();
  });

  it("shows one instance when opened from the timeline", async () => {
    renderApp(fanOutBackend(), taskPath("summarize[1]"));
    expect(await heading(/^summarize\[1\].*running/)).toBeInTheDocument();
    const p = await pane();
    expect(within(p).getByRole("link", { name: "All instances" })).toHaveAttribute("href", taskPath("summarize"));
    const attempts = await openTab("Attempts");
    expect(await within(attempts).findByText("digest:summarize")).toBeInTheDocument();
    expect(attemptRows(attempts)).toHaveLength(2);
    expect(within(attempts).getByText("RateLimitError: slow down", { selector: "td" })).toBeInTheDocument();
  });
});

function withUsage(tr: TaskRun, u: ReturnType<typeof usage>, model = "", provider = ""): TaskRun {
  return Object.assign(tr, { usage: u, model, provider });
}

describe("usage", () => {
  it("shows the cost of each attempt and the task total", async () => {
    const b = backend({
      taskRuns: [
        withUsage(taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 6), usage(10, 0, "0.001"), "model-s", "stub"),
        withUsage(taskRun("summarize", 2, TaskRunStatus.SUCCEEDED, 7, 9), usage(20, 5, "0.002"), "model-s", "stub"),
      ],
    });
    renderApp(b, taskPath("summarize"));
    await heading(/^summarize/);
    expect(fact(await pane(), "Model")).toHaveTextContent("stub model-s");
    const use = await openTab("Usage");
    expect(within(use).getByText("Cost", { selector: "dt" }).nextSibling).toHaveTextContent("$0.003");
    expect(within(use).getByText("Tokens", { selector: "dt" }).nextSibling).toHaveTextContent("30 in / 5 out");
    const rows = attemptRows(use);
    expect(within(rows[0]).getByText("$0.001")).toBeInTheDocument();
    expect(within(rows[1]).getByText("$0.002")).toBeInTheDocument();
  });
});

// review waits for a decision; close waits for an event.
const actionSpec: JsonObject = {
  tasks: [
    { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" },
    { id: "review", kind: "TASK_KIND_APPROVAL", config: { message: "Publish the digest?" } },
    { id: "close", kind: "TASK_KIND_TOOL", function: "digest:close" },
  ],
  edges: [
    { from: "fetch", to: "review" },
    { from: "fetch", to: "close" },
  ],
};

function actionBackend(over: Partial<Backend> = {}) {
  return backend({
    versions: [version("digest", 2, actionSpec)],
    taskRuns: [
      taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
      taskRun("review", 1, TaskRunStatus.WAITING, 5),
      taskRun("close", 1, TaskRunStatus.WAITING, 5),
    ],
    approvals: [approval("review")],
    eventWaits: [eventWait("close")],
    ...over,
  });
}

describe("task actions", () => {
  it("approves with a comment", async () => {
    const b = actionBackend({ scopes: [Scope.APPROVE] });
    renderApp(b, taskPath("review"));
    expect(await heading(/^review.*waiting for approval/)).toBeInTheDocument();
    const p = await pane();
    await userEvent.type(within(p).getByLabelText("Comment"), "ok");
    await userEvent.click(within(p).getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(b.approve).toHaveBeenCalledWith(runID, "review", "ok"));
    expect(await heading(/^review.*waiting for approval/)).toBeInTheDocument();
    await waitFor(() => expect(within(p).queryByRole("button", { name: "Approve" })).not.toBeInTheDocument());
  });

  it("does not carry a typed comment over to another task", async () => {
    const b = actionBackend({ scopes: [Scope.APPROVE], approvals: [approval("review"), approval("close")] });
    renderApp(b, taskPath("review"));
    await heading(/^review/);
    await userEvent.type(within(await pane()).getByLabelText("Comment"), "draft");
    const tasks = await screen.findByRole("list", { name: "Tasks" });
    await userEvent.click(within(tasks).getByRole("link", { name: "close" }));
    await heading(/^close/);
    expect(within(await pane()).getByLabelText("Comment")).toHaveValue("");
  });

  it("rejects", async () => {
    const b = actionBackend({ scopes: [Scope.APPROVE] });
    renderApp(b, taskPath("review"));
    await heading(/^review/);
    await userEvent.click(within(await pane()).getByRole("button", { name: "Reject" }));
    await waitFor(() => expect(b.reject).toHaveBeenCalledWith(runID, "review", ""));
  });

  it("rejects with a comment", async () => {
    const b = actionBackend({ scopes: [Scope.APPROVE] });
    renderApp(b, taskPath("review"));
    await heading(/^review/);
    const p = await pane();
    await userEvent.type(within(p).getByLabelText("Comment"), "not this month");
    await userEvent.click(within(p).getByRole("button", { name: "Reject" }));
    await waitFor(() => expect(b.reject).toHaveBeenCalledWith(runID, "review", "not this month"));
  });

  it("offers Send event on a waiting event, with the event's name filled in", async () => {
    renderApp(actionBackend(), taskPath("close"));
    expect(await heading(/^close.*waiting for event/)).toBeInTheDocument();
    const send = within(await pane()).getByRole("button", { name: "Send event" });
    expect(send).toBeEnabled();
    expect(within(await pane()).queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
    await userEvent.click(send);
    const dialog = await screen.findByRole("dialog", { name: "Send event – digest" });
    expect(within(dialog).getByLabelText("Event name")).toHaveValue("month_end_close");
  });

  it("sends the event and reads the run again", async () => {
    const b = actionBackend();
    renderApp(b, taskPath("close"));
    await heading(/^close/);
    await userEvent.click(within(await pane()).getByRole("button", { name: "Send event" }));
    const dialog = await screen.findByRole("dialog", { name: "Send event – digest" });
    const before = b.getRun.mock.calls.length;
    await userEvent.click(within(dialog).getByRole("button", { name: "Send event" }));
    await waitFor(() => expect(b.sendEvent).toHaveBeenCalledOnce());
    expect(b.sendEvent.mock.calls[0][0]).toMatchObject({ jobName: "digest", name: "month_end_close" });
    await waitFor(() => expect(b.getRun.mock.calls.length).toBeGreaterThan(before));
    expect(await within(dialog).findByText("Event sent")).toBeInTheDocument();
  });

  it("offers no Retry from this task on a task that never started", async () => {
    const b = failedRunBackend({ taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "boom")] });
    renderApp(b, taskPath("publish"));
    await heading(/^publish/);
    expect(within(await pane()).queryByRole("button", { name: "Retry from this task" })).not.toBeInTheDocument();
  });

  it("offers Retry from this task on any task that ran, succeeded ones included", async () => {
    const b = failedRunBackend({
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
        taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "boom"),
        taskRun("publish", 1, TaskRunStatus.CANCELLED, 20, 21),
      ],
    });
    // The server reuses any task whose upstream tasks succeeded, so a
    // succeeded task can be run again with what follows.
    for (const task of ["publish", "fetch", "summarize"]) {
      const view = renderApp(b, taskPath(task));
      await heading(new RegExp(`^${task}`));
      expect(within(await pane()).getByRole("button", { name: "Retry from this task" })).toBeInTheDocument();
      view.unmount();
    }
  });

  it("offers no Retry from this task on a skipped task, which never started", async () => {
    const skipped = { ...taskRun("publish", 1, TaskRunStatus.SKIPPED, 20), startedAt: undefined };
    const b = failedRunBackend({ taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "boom"), skipped] });
    renderApp(b, taskPath("publish"));
    await heading(/^publish/);
    expect(within(await pane()).queryByRole("button", { name: "Retry from this task" })).not.toBeInTheDocument();
  });

  it("offers no action on a task with nothing to do", async () => {
    renderApp(backend(), taskPath("fetch"));
    await heading(/^fetch/);
    expect(within(await pane()).queryByRole("button", { name: /Retry from this task|Approve|Reject|Send event/ })).not.toBeInTheDocument();
  });

  it("retries from the base task of a fan-out instance", async () => {
    const b = fanOutBackend({ runs: [run({ status: RunStatus.FAILED })] });
    renderApp(b, taskPath("summarize[1]"));
    await heading(/^summarize\[1\]/);
    await userEvent.click(within(await pane()).getByRole("button", { name: "Retry from this task" }));
    await waitFor(() =>
      expect(b.retryRun).toHaveBeenCalledWith(
        expect.objectContaining({ runId: runID, fromTaskId: "summarize", trigger: RunTrigger.MANUAL }),
      ),
    );
    // The new run opens.
    const crumbs = screen.getByRole("navigation", { name: "breadcrumb" });
    await waitFor(() => expect(within(crumbs).queryByText("Task")).not.toBeInTheDocument());
    expect(await screen.findByRole("region", { name: "Run details" })).toBeInTheDocument();
  });

  it("does not offer a retry on a succeeded run", async () => {
    renderApp(backend({ runs: [run({ status: RunStatus.SUCCEEDED })] }), taskPath("fetch"));
    await heading(/^fetch/);
    expect(within(await pane()).queryByRole("button", { name: "Retry from this task" })).not.toBeInTheDocument();
  });

  it.each([
    ["review", "Approve", "Needs a token with the approve scope"],
    ["review", "Reject", "Needs a token with the approve scope"],
    ["close", "Send event", "Needs a token with the run scope"],
    ["fetch", "Retry from this task", "Needs a token with the run scope"],
  ])("disables %s's %s for a read-only token", async (task, name, reason) => {
    const b = actionBackend({ scopes: [Scope.READ], runs: [run({ status: task === "fetch" ? RunStatus.FAILED : RunStatus.RUNNING })] });
    // Retry shows on a task that ran and failed.
    if (task === "fetch") b.taskRuns[0] = taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom");
    renderApp(b, taskPath(task));
    await heading(new RegExp(`^${task}`));
    const button = within(await pane()).getByRole("button", { name });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("title", reason);
    await userEvent.click(button);
    expect(b.approve).not.toHaveBeenCalled();
    expect(b.reject).not.toHaveBeenCalled();
    expect(b.retryRun).not.toHaveBeenCalled();
  });
});

// fetch reads the run inputs; summarize fans out over fetch's docs.
const ioSpec: JsonObject = {
  tasks: [
    {
      id: "fetch",
      kind: "TASK_KIND_PYTHON",
      function: "digest:fetch",
      inputs: { topic: { jobInput: { field: "topic" } }, api_key: { jobInput: { field: "api_key" } } },
      outputs: [{ name: "docs" }, { name: "session_token" }],
    },
    {
      id: "summarize",
      kind: "TASK_KIND_LLM",
      function: "digest:summarize",
      inputs: { doc: { item: {} } },
      fanOut: { items: { taskOutput: { task: "fetch", output: "docs" } }, itemInput: "doc" },
      outputs: [{ name: "summary" }],
    },
  ],
  edges: [{ from: "fetch", to: "summarize" }],
};

describe("task inputs and outputs", () => {
  // Inputs as the API returns them: recorded per attempt. The API redacts
  // them already; the page redacts secret-looking keys again.
  const ioRuns = () => [
    Object.assign(taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 2, "boom"), {
      inputs: { topic: "weather", api_key: "should-not-show" },
    }),
    Object.assign(taskRun("fetch", 2, TaskRunStatus.SUCCEEDED, 3, 5), {
      inputs: { topic: "weather", attempt_note: "retry" },
      outputs: { docs: ["d0", "d1"], session_token: "should-not-show-either" },
    }),
    Object.assign(taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 7), { inputs: { doc: "d0" }, outputs: { summary: "s0" } }),
    Object.assign(taskRun("summarize[1]", 1, TaskRunStatus.RUNNING, 5), { inputs: { doc: "d1" } }),
  ];
  const ioBackend = () => backend({ versions: [version("digest", 2, ioSpec)], taskRuns: ioRuns() });

  async function io(path: string) {
    renderApp(ioBackend(), path);
    await heading(/./);
    const tab = await openTab("Inputs and outputs");
    const section = (title: string) => within(tab).getByRole("heading", { name: title }).parentElement!;
    return { inputs: section("Inputs"), outputs: section("Outputs") };
  }

  it("shows each attempt's stored inputs and the succeeded attempt's outputs, redacted", async () => {
    const { inputs, outputs } = await io(taskPath("fetch"));
    const first = within(inputs).getByRole("group", { name: "Attempt #1" });
    expect(first).toHaveTextContent(`"topic": "weather"`);
    expect(first).toHaveTextContent(`"api_key": "••••"`);
    expect(within(inputs).getByRole("group", { name: "Attempt #2" })).toHaveTextContent(`"attempt_note": "retry"`);
    expect(within(outputs).queryByRole("group", { name: "Attempt #1" })).not.toBeInTheDocument();
    const out = within(outputs).getByRole("group", { name: "Attempt #2" });
    expect(out).toHaveTextContent(`"session_token": "••••"`);
    expect(out).toHaveTextContent(`"d1"`);
    expect(screen.queryByText(/should-not-show/)).not.toBeInTheDocument();
  });

  it("shows only the chosen attempt's inputs with ?attempt", async () => {
    const { inputs } = await io(taskPath("fetch", "?attempt=1"));
    expect(within(inputs).getByRole("group", { name: "Attempt #1" })).toHaveTextContent(`"topic": "weather"`);
    expect(within(inputs).queryByRole("group", { name: "Attempt #2" })).not.toBeInTheDocument();
  });

  it("shows one fan-out instance's inputs", async () => {
    const { inputs, outputs } = await io(taskPath("summarize[1]"));
    expect(within(inputs).getByRole("group", { name: "summarize[1] #1" })).toHaveTextContent(`"doc": "d1"`);
    expect(within(inputs).queryByRole("group", { name: "summarize[0] #1" })).not.toBeInTheDocument();
    expect(outputs).toHaveTextContent("No attempt has succeeded yet.");
  });

  it("shows every instance's inputs on the whole fan-out", async () => {
    const { inputs, outputs } = await io(taskPath("summarize"));
    expect(within(inputs).getByRole("group", { name: "summarize[0] #1" })).toHaveTextContent(`"doc": "d0"`);
    expect(within(inputs).getByRole("group", { name: "summarize[1] #1" })).toHaveTextContent(`"doc": "d1"`);
    expect(within(outputs).getByRole("group", { name: "summarize[0] #1" })).toHaveTextContent(`"summary": "s0"`);
  });

  it("says when an attempt recorded no inputs", async () => {
    renderApp(backend({ taskRuns: [taskRun("fetch", 1, TaskRunStatus.RUNNING, 0)] }), taskPath("fetch"));
    await heading(/^fetch/);
    const tab = await openTab("Inputs and outputs");
    const inputs = within(tab).getByRole("heading", { name: "Inputs" }).parentElement!;
    expect(within(inputs).getByRole("group", { name: "Attempt #1" })).toHaveTextContent("No inputs recorded.");
  });
});

describe("task logs", () => {
  const lines = (row: string, attempt: number, from: number, to: number) =>
    Array.from({ length: to - from }, (_, i) => logLine(row, attempt, from + i, `${row} #${attempt} line ${from + i}`));

  it("numbers the lines and colours the level words", async () => {
    const b = backend({
      logs: [logLine("summarize", 1, 0, "calling the provider"), logLine("summarize", 1, 1, "quota exceeded", LogLevel.ERROR)],
    });
    renderApp(b, taskPath("summarize"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    expect(await within(log).findByText("quota exceeded")).toBeInTheDocument();
    const rows = within(log).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent(/^1\s*\[2026-01-02 06:00:\d\d\] INFO/);
    expect(within(rows[1]).getByText("ERROR")).toBeInTheDocument();
  });

  it("hides Info lines with the level filter", async () => {
    const b = backend({
      logs: [
        logLine("summarize", 1, 0, "calling the provider"),
        logLine("summarize", 1, 1, "slow answer", LogLevel.WARN),
        logLine("summarize", 1, 2, "quota exceeded", LogLevel.ERROR),
      ],
    });
    renderApp(b, taskPath("summarize"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await within(log).findByText("calling the provider");
    await userEvent.selectOptions(screen.getByLabelText("Level"), "warning");
    expect(within(log).queryByText("calling the provider")).not.toBeInTheDocument();
    expect(within(log).getByText("slow answer")).toBeInTheDocument();
    await userEvent.selectOptions(screen.getByLabelText("Level"), "error");
    expect(within(log).queryByText("slow answer")).not.toBeInTheDocument();
    expect(within(log).getByText("quota exceeded")).toBeInTheDocument();
  });

  it("toggles full screen", async () => {
    renderApp(backend({ logs: lines("summarize", 1, 0, 1) }), taskPath("summarize"));
    await screen.findByRole("log", { name: "Task logs" });
    const full = screen.getByRole("button", { name: "Full screen" });
    expect(full).toHaveAttribute("aria-pressed", "false");
    await userEvent.click(full);
    expect(screen.getByRole("button", { name: "Full screen" })).toHaveAttribute("aria-pressed", "true");
  });

  it("leaves full screen with Escape", async () => {
    renderApp(backend({ logs: lines("summarize", 1, 0, 1) }), taskPath("summarize"));
    await screen.findByRole("log", { name: "Task logs" });
    await userEvent.click(screen.getByRole("button", { name: "Full screen" }));
    expect(screen.getByRole("button", { name: "Full screen" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.keyboard("{Escape}");
    expect(screen.getByRole("button", { name: "Full screen" })).toHaveAttribute("aria-pressed", "false");
  });

  it("reads every page, then follows lines added after the last page without duplicates", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({ logPageSize: 2, logs: lines("summarize", 1, 0, 5) });
    renderApp(b, taskPath("summarize"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/^summarize #1 line/)).toHaveLength(5));
    const first = b.listTaskLogs.mock.calls[0][0];
    expect(first).toEqual(expect.objectContaining({ runId: runID, taskId: "summarize", attempt: 0, pageToken: "" }));
    expect(first.itemIndex).toBeUndefined();

    // One attempt of one row only grows at the end, so polls resume.
    await userEvent.selectOptions(screen.getByLabelText("Attempt"), "1");
    const one = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(one).getAllByText(/^summarize #1 line/)).toHaveLength(5));
    const initial = b.listTaskLogs.mock.calls.length;

    b.logs.push(...lines("summarize", 1, 5, 8));
    b.logs.push(logLine("summarize", 1, 8, "rate limited, retrying", LogLevel.WARN));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(within(one).getByText("rate limited, retrying")).toBeInTheDocument());
    expect(within(one).getAllByText(/^summarize #1 line/)).toHaveLength(8);
    expect(within(one).getByText("WARNING")).toBeInTheDocument();
    // The poll re-read from the last page, not from the start.
    expect(b.listTaskLogs.mock.calls[initial][0]).toEqual(expect.objectContaining({ attempt: 1 }));
    expect(b.listTaskLogs.mock.calls[initial][0].pageToken).not.toBe("");
  });

  it("finds an earlier attempt's late lines when showing every attempt", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({
      taskRuns: [taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom"), taskRun("fetch", 2, TaskRunStatus.RUNNING, 6)],
      logPageSize: 2,
      logs: [...lines("fetch", 1, 0, 2), ...lines("fetch", 2, 0, 3)],
    });
    renderApp(b, taskPath("fetch"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/^fetch #\d line/)).toHaveLength(5));

    // Attempt 1's last lines are shipped after attempt 2 has started; in
    // (attempt, seq) order they sort before every attempt-2 line.
    b.logs.splice(2, 0, ...lines("fetch", 1, 2, 4));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(within(log).getAllByText(/^fetch #\d line/)).toHaveLength(7));
    expect(within(log).getAllByText(/^fetch #\d line/).map((e) => e.textContent)).toEqual([
      "fetch #1 line 0",
      "fetch #1 line 1",
      "fetch #1 line 2",
      "fetch #1 line 3",
      "fetch #2 line 0",
      "fetch #2 line 1",
      "fetch #2 line 2",
    ]);
  });

  it("stops polling once the run has finished, after one last read", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({ logs: lines("summarize", 1, 0, 1) });
    renderApp(b, taskPath("summarize"));
    await screen.findByText("summarize #1 line 0");

    b.runs[0].status = RunStatus.SUCCEEDED;
    b.logs.push(...lines("summarize", 1, 1, 2));
    // The run refreshes every 5 s, the logs every 2 s.
    await act(() => vi.advanceTimersByTimeAsync(5100));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    expect(await screen.findByText("summarize #1 line 1")).toBeInTheDocument();
    const settled = b.listTaskLogs.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(b.listTaskLogs.mock.calls.length).toBe(settled);
  });

  it("does not poll a finished attempt while the run goes on", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({ logs: lines("fetch", 2, 0, 1) });
    renderApp(b, taskPath("fetch"));
    await screen.findByText("fetch #2 line 0");
    const settled = b.listTaskLogs.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(b.listTaskLogs.mock.calls.length).toBe(settled);
  });

  it("stops polling when you leave the task, and reads from the start when you come back", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({ logs: lines("summarize", 1, 0, 2) });
    renderApp(b, taskPath("summarize"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/^summarize #1 line/)).toHaveLength(2));
    await act(() => vi.advanceTimersByTimeAsync(2100));

    await userEvent.click(within(await pane()).getByRole("link", { name: "Close task" }));
    await screen.findByRole("region", { name: "Run details" });
    const left = b.listTaskLogs.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(b.listTaskLogs.mock.calls.length).toBe(left);

    const tasks = await screen.findByRole("list", { name: "Tasks" });
    await userEvent.click(within(tasks).getByRole("link", { name: "summarize" }));
    const again = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(again).getAllByText(/^summarize #1 line/)).toHaveLength(2));
    expect(b.listTaskLogs.mock.calls[left][0].pageToken).toBe("");
  });

  it("stops polling when you leave the Logs tab", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({ logs: lines("summarize", 1, 0, 1) });
    renderApp(b, taskPath("summarize"));
    await screen.findByText("summarize #1 line 0");
    await openTab("Attempts");
    const left = b.listTaskLogs.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(b.listTaskLogs.mock.calls.length).toBe(left);
  });

  it("starts over when the attempt filter changes", async () => {
    const b = backend({
      taskRuns: [taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom"), taskRun("fetch", 2, TaskRunStatus.RUNNING, 6)],
      logs: [...lines("fetch", 1, 0, 2), ...lines("fetch", 2, 0, 1)],
    });
    renderApp(b, taskPath("fetch"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/^fetch #\d line/)).toHaveLength(3));

    await userEvent.selectOptions(screen.getByLabelText("Attempt"), "2");
    await waitFor(() => expect(within(screen.getByRole("log")).getAllByText(/^fetch #\d line/)).toHaveLength(1));
    expect(screen.getByText("fetch #2 line 0")).toBeInTheDocument();
    expect(b.listTaskLogs).toHaveBeenLastCalledWith(expect.objectContaining({ attempt: 2 }));
    // The attempt is in the URL: the header follows it.
    expect(await heading(/^fetch 2026-01-02 06:00:06 running/)).toBeInTheDocument();
  });

  it("reads only one instance's lines on its view", async () => {
    const b = backend({
      versions: [version("digest", 2, fanOutSpec)],
      taskRuns: [taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9), taskRun("summarize[1]", 1, TaskRunStatus.RUNNING, 5)],
      logs: [...lines("summarize[0]", 1, 0, 1), ...lines("summarize[1]", 1, 0, 2)],
    });
    renderApp(b, taskPath("summarize[1]"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/^summarize\[1\] #1 line/)).toHaveLength(2));
    expect(within(log).queryByText(/^summarize\[0\] #1 line/)).not.toBeInTheDocument();
    expect(b.listTaskLogs).toHaveBeenLastCalledWith(expect.objectContaining({ taskId: "summarize", itemIndex: 1 }));
  });

  it("re-reads every line of a whole fan-out, where instances interleave", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({
      versions: [version("digest", 2, fanOutSpec)],
      taskRuns: [taskRun("summarize[0]", 1, TaskRunStatus.RUNNING, 5), taskRun("summarize[1]", 1, TaskRunStatus.RUNNING, 5)],
      logPageSize: 2,
      logs: [...lines("summarize[0]", 1, 0, 1), ...lines("summarize[1]", 1, 0, 2)],
    });
    renderApp(b, taskPath("summarize"));
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/ line \d$/)).toHaveLength(3));

    // A new line of instance 0 sorts before instance 1's lines.
    b.logs.splice(1, 0, logLine("summarize[0]", 1, 1, "summarize[0] #1 line 1"));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(within(log).getAllByText(/ line \d$/)).toHaveLength(4));
    expect(within(log).getAllByText(/ line \d$/).map((e) => e.textContent)).toEqual([
      "summarize[0] #1 line 0",
      "summarize[0] #1 line 1",
      "summarize[1] #1 line 0",
      "summarize[1] #1 line 1",
    ]);
  });
});
