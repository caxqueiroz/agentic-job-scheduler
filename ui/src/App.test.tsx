import type { JsonObject } from "@bufbuild/protobuf";
import { act, screen, waitFor, within } from "@testing-library/react";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ApprovalStatus, LogLevel, RunStatus, RunTrigger, TaskRunStatus, type TaskRun } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import {
  approval,
  backend,
  job,
  logLine,
  t0,
  renderApp,
  run,
  taskRun,
  usage,
  validToken,
  version,
  type Backend,
} from "./test/backend";
import { accent } from "./test/style";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const runID = "11111111-2222-3333-4444-555555555555";

describe("sign-in", () => {
  it("rejects a bad token and signs in with a good one, showing the namespace", async () => {
    const b = backend({ namespace: "team-blue" });
    renderApp(b, "/jobs", false);
    const user = userEvent.setup();

    await user.type(await screen.findByLabelText("API token"), "ajs_wrong");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Sign-in failed: unknown token");
    expect(sessionStorage.getItem("ajs.token")).toBeNull();

    await user.clear(screen.getByLabelText("API token"));
    await user.type(screen.getByLabelText("API token"), validToken);
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByText("team-blue")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "Jobs" })).toBeInTheDocument();
    expect(b.authHeaders).toContain(`Bearer ${validToken}`);
  });

  it("goes back to sign-in when the stored token is rejected", async () => {
    sessionStorage.setItem("ajs.token", "ajs_revoked");
    renderApp(backend(), "/jobs", false);
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });

  it("signs out", async () => {
    renderApp(backend(), "/jobs");
    await userEvent.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });
});

describe("sign-out", () => {
  it("does not show a held answer for one namespace to the next one signed in", async () => {
    let release = () => {};
    const held = new Promise<void>((r) => (release = r));
    let calls = 0;
    const b = backend({
      namespace: "alpha",
      jobs: [job("digest")],
      runs: [run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED })],
      holdListRuns: () => (calls++ === 0 ? held : undefined),
    });
    renderApp(b, "/jobs");
    const user = userEvent.setup();
    expect(await screen.findByText("alpha")).toBeInTheDocument();
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledTimes(1));

    await user.click(screen.getByRole("button", { name: "Sign out" }));
    await user.type(await screen.findByLabelText("API token"), validToken);
    b.namespace = "beta";
    b.runs = [run({ id: "bbbbbbbb-0000-0000-0000-000000000002", status: RunStatus.SUCCEEDED })];
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByText("beta")).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "digest" })).toBeInTheDocument();

    act(() => release());
    expect(await screen.findByText("succeeded")).toBeInTheDocument();
    expect(screen.queryByText("failed")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "aaaaaaaa" })).not.toBeInTheDocument();
  });
});

describe("jobs page", () => {
  it("lists jobs with last run status and schedule, and searches by name", async () => {
    const b = backend({
      jobs: [job("digest"), job("cleanup", 1)],
      versions: [version("digest", 2), version("cleanup", 1, { tasks: [{ id: "sweep" }] })],
      runs: [run({ status: RunStatus.FAILED })],
    });
    renderApp(b, "/jobs");

    const digest = (await screen.findByRole("link", { name: "digest" })).closest("tr")!;
    expect(await within(digest).findByText("failed")).toBeInTheDocument();
    expect(within(digest).getByText("0 6 * * * (UTC)")).toBeInTheDocument();
    const cleanup = screen.getByRole("link", { name: "cleanup" }).closest("tr")!;
    expect(await within(cleanup).findByText("never run")).toBeInTheDocument();
    expect(within(cleanup).getByText("manual")).toBeInTheDocument();

    await userEvent.type(screen.getByLabelText("Search"), "clean");
    expect(screen.queryByRole("link", { name: "digest" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "cleanup" })).toBeInTheDocument();
  });
});

describe("job page", () => {
  it("shows versions, the graph's tasks and recent runs", async () => {
    renderApp(backend(), "/jobs/digest");
    expect(await screen.findByRole("heading", { name: "digest" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "v1" })).toBeInTheDocument();
    const tasks = await screen.findByRole("list", { name: "Tasks" });
    expect(within(tasks).getByText("summarize")).toBeInTheDocument();
    expect(within(tasks).getByText(/llm, after fetch/)).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "11111111" })).toHaveAttribute("href", `/runs/${runID}`);
  });

  it("styles the other versions as links and the selected one as the current version", async () => {
    renderApp(backend(), "/jobs/digest");
    const other = await screen.findByRole("button", { name: "v1" });
    const selected = screen.getByRole("button", { name: "v2" });
    await waitFor(() => expect(selected).toHaveAttribute("aria-current", "true"));
    expect(getComputedStyle(other).color).toBe(accent());
    expect(getComputedStyle(other).textDecorationLine).toBe("underline");
    expect(getComputedStyle(selected).color).not.toBe(accent());
    expect(getComputedStyle(selected).fontWeight).toBe("700");
  });

  it("says when a version's spec cannot be read", async () => {
    renderApp(backend({ versions: [version("digest", 2, { tasks: "broken" })] }), "/jobs/digest");
    expect(await screen.findByText(/graph is unavailable/)).toBeInTheDocument();
  });
});

describe("runs page", () => {
  it("filters by job and status and keeps the filters in the URL", async () => {
    const b = backend({
      runs: [
        run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED }),
        run({ id: "bbbbbbbb-0000-0000-0000-000000000002", status: RunStatus.SUCCEEDED }),
      ],
    });
    renderApp(b, "/runs?job=digest");
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "digest", statuses: [] }));

    await userEvent.click(screen.getByRole("checkbox", { name: "failed" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() =>
      expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "digest", statuses: [RunStatus.FAILED] })),
    );
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();
  });

  // Two runs: aaaaaaaa failed, bbbbbbbb succeeded.
  const twoRuns = () => [
    run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED }),
    run({ id: "bbbbbbbb-0000-0000-0000-000000000002", status: RunStatus.SUCCEEDED }),
  ];

  it("shows the filtered runs when a filter is applied while the unfiltered list is loading", async () => {
    let release = () => {};
    const unfiltered = new Promise<void>((r) => (release = r));
    const b = backend({ runs: twoRuns(), holdListRuns: (req) => (req.statuses.length === 0 ? unfiltered : undefined) });
    renderApp(b, "/runs");
    await screen.findByRole("button", { name: "Apply" });
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledTimes(1));

    await userEvent.click(screen.getByRole("checkbox", { name: "failed" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    act(() => release());
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: [RunStatus.FAILED] }));
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();
  });

  it("shows Loading, not the old filter's runs, while the filtered list loads", async () => {
    let release = () => {};
    const filtered = new Promise<void>((r) => (release = r));
    const b = backend({ runs: twoRuns(), holdListRuns: (req) => (req.statuses.length > 0 ? filtered : undefined) });
    renderApp(b, "/runs");
    expect(await screen.findByRole("link", { name: "bbbbbbbb" })).toBeInTheDocument();

    await userEvent.click(screen.getByRole("checkbox", { name: "failed" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ statuses: [RunStatus.FAILED] })));
    expect(screen.getByRole("status")).toHaveTextContent("Loading…");
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();

    act(() => release());
    expect(await screen.findByRole("link", { name: "aaaaaaaa" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "bbbbbbbb" })).not.toBeInTheDocument();
  });

  it("shows each run's trigger and filters by it, keeping the filter in the URL", async () => {
    const b = backend({
      runs: [
        run({ id: "aaaaaaaa-0000-0000-0000-000000000001", trigger: RunTrigger.SCHEDULE }),
        run({ id: "bbbbbbbb-0000-0000-0000-000000000002", trigger: RunTrigger.AGENT }),
      ],
    });
    renderApp(b, "/runs");
    const scheduled = (await screen.findByRole("link", { name: "aaaaaaaa" })).closest("tr")!;
    expect(within(scheduled).getByText("schedule")).toBeInTheDocument();
    expect(within(screen.getByRole("link", { name: "bbbbbbbb" }).closest("tr")!).getByText("agent")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("checkbox", { name: "agent" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ triggers: [RunTrigger.AGENT] })));
    await waitFor(() => expect(screen.queryByRole("link", { name: "aaaaaaaa" })).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "bbbbbbbb" })).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "agent" })).toBeChecked();
  });

  it("reads the trigger filter from the URL", async () => {
    const b = backend();
    renderApp(b, "/runs?trigger=webhook&trigger=bogus");
    await screen.findByText("No runs.");
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ triggers: [RunTrigger.WEBHOOK] }));
    expect(screen.getByRole("checkbox", { name: "webhook" })).toBeChecked();
  });

  it("shows late by on a late run and nothing on an on-time run", async () => {
    vi.spyOn(Date, "now").mockReturnValue(t0 + 40 * 60_000);
    const b = backend({
      runs: [
        run({ id: "aaaaaaaa-0000-0000-0000-000000000001", lateAt: timestampFromMs(t0) }),
        run({ id: "bbbbbbbb-0000-0000-0000-000000000002" }),
      ],
    });
    renderApp(b, "/runs");
    const late = (await screen.findByRole("link", { name: "aaaaaaaa" })).closest("tr")!;
    expect(within(late).getByText("late by 40 min")).toBeInTheDocument();
    expect(screen.getAllByText(/late by/)).toHaveLength(1);
  });

  it("filters on late runs, keeping late=1 in the URL", async () => {
    const b = backend();
    renderApp(b, "/runs");
    await screen.findByRole("link", { name: "11111111" });
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ late: false }));
    await userEvent.click(screen.getByRole("checkbox", { name: "Late only" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ late: true })));
    expect(screen.getByRole("checkbox", { name: "Late only" })).toBeChecked();
  });

  it("reads late=1 from the URL", async () => {
    const b = backend();
    renderApp(b, "/runs?late=1");
    await screen.findByRole("link", { name: "11111111" });
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ late: true }));
    expect(screen.getByRole("checkbox", { name: "Late only" })).toBeChecked();
  });

  it("sends the time filters as timestamps", async () => {
    const b = backend();
    renderApp(b, "/runs?after=2026-01-02T08:00");
    await screen.findByRole("link", { name: "11111111" });
    const req = b.listRuns.mock.lastCall![0];
    expect(req.createdAfter).toBeDefined();
    expect(req.createdBefore).toBeUndefined();
  });
});

describe("run page", () => {
  it("keeps the spaces and wraps long values in the summary facts", async () => {
    const retryOf = "1a2b3c4d-2222-3333-4444-555555555555";
    renderApp(backend({ runs: [run({ retryOfRunId: retryOf, retryFromTaskId: "fetch" })] }), `/runs/${runID}`);
    const value = (await screen.findByText("Retry of", { selector: "dt" })).nextSibling as HTMLElement;
    expect(value.textContent).toBe("1a2b3c4d from task fetch");
    expect(value.style.overflowWrap || getComputedStyle(value).overflowWrap).toBe("anywhere");
    expect(getComputedStyle(value).display).toBe("block");
  });

  it("shows task statuses, the timeline, redacted inputs, the trigger and no cost", async () => {
    renderApp(backend(), `/runs/${runID}`);
    expect(await screen.findByText("running", { selector: "h1 .badge" })).toBeInTheDocument();

    const tasks = await screen.findByRole("list", { name: "Tasks" });
    expect(within(tasks).getByRole("link", { name: "fetch" }).closest("li")).toHaveTextContent("succeeded");
    expect(within(tasks).getByRole("link", { name: "summarize" }).closest("li")).toHaveTextContent("running");
    expect(within(tasks).getByRole("link", { name: "publish" }).closest("li")).toHaveTextContent("not started");

    const gantt = screen.getByRole("table", { name: "Timeline of attempts" });
    expect(within(gantt).getByLabelText(/^fetch attempt 1: failed/)).toBeInTheDocument();
    expect(within(gantt).getByLabelText(/^fetch attempt 2: succeeded/)).toBeInTheDocument();
    expect(within(gantt).getByLabelText(/^summarize attempt 1: running/)).toBeInTheDocument();

    expect(screen.getByText(/"api_key": "••••"/)).toBeInTheDocument();
    expect(screen.queryByText(/should-not-show/)).not.toBeInTheDocument();
    expect(screen.getByText("Trigger").nextSibling).toHaveTextContent("manual");
    expect(screen.getByText("Total cost").nextSibling).toHaveTextContent("none recorded");
    expect(screen.getByText("No task recorded token use or cost.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Approvals" })).not.toBeInTheDocument();
  });

  it("shows the late badge in the header", async () => {
    vi.spyOn(Date, "now").mockReturnValue(t0 + 125 * 60_000);
    renderApp(backend({ runs: [run({ lateAt: timestampFromMs(t0) })] }), `/runs/${runID}`);
    expect(await screen.findByText("late by 2 h 5 min")).toBeInTheDocument();
  });

  it("cancels a running run after confirmation", async () => {
    const b = backend();
    vi.spyOn(window, "confirm").mockReturnValue(true);
    renderApp(b, `/runs/${runID}`);
    await userEvent.click(await screen.findByRole("button", { name: "Cancel run" }));
    await waitFor(() => expect(b.cancelRun).toHaveBeenCalledWith(runID));
    expect(await screen.findByText("cancelling", { selector: "h1 .badge" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Cancel run" })).not.toBeInTheDocument();
  });

  it("does not cancel when the confirmation is declined", async () => {
    const b = backend();
    vi.spyOn(window, "confirm").mockReturnValue(false);
    renderApp(b, `/runs/${runID}`);
    await userEvent.click(await screen.findByRole("button", { name: "Cancel run" }));
    expect(b.cancelRun).not.toHaveBeenCalled();
  });

  it.each([
    ["a read-only token", [Scope.READ], RunStatus.RUNNING],
    ["a finished run", [Scope.ADMIN], RunStatus.SUCCEEDED],
  ])("hides Cancel for %s", async (_name, scopes, status) => {
    renderApp(backend({ scopes, runs: [run({ status })] }), `/runs/${runID}`);
    await screen.findByRole("list", { name: "Tasks" });
    expect(screen.queryByRole("button", { name: "Cancel run" })).not.toBeInTheDocument();
  });

  it("polls while the run is in progress and stops when it finishes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend();
    renderApp(b, `/runs/${runID}`);
    await screen.findByText("running", { selector: "h1 .badge" });
    const first = b.getRun.mock.calls.length;

    await act(() => vi.advanceTimersByTimeAsync(2100));
    await waitFor(() => expect(b.getRun.mock.calls.length).toBeGreaterThan(first));

    b.runs[0].status = RunStatus.SUCCEEDED;
    await act(() => vi.advanceTimersByTimeAsync(2100));
    expect(await screen.findByText("succeeded", { selector: "h1 .badge" })).toBeInTheDocument();
    const settled = b.getRun.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(b.getRun.mock.calls.length).toBe(settled);
  });
});

describe("task page", () => {
  it("shows attempts, the last error, timings, and empty inputs, outputs and logs", async () => {
    const b = backend({
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "ConnectionError: upstream timed out"),
        taskRun("fetch", 2, TaskRunStatus.FAILED, 10, 20, "ConnectionError: still down"),
      ],
    });
    renderApp(b, `/runs/${runID}/tasks/fetch`);
    expect(await screen.findByRole("heading", { name: /Task fetch failed/ })).toBeInTheDocument();
    expect(await screen.findByText("digest:fetch")).toBeInTheDocument();
    expect(screen.getByText("Max attempts").nextSibling).toHaveTextContent("3");
    expect(screen.getByText("ConnectionError: still down", { selector: "pre" })).toBeInTheDocument();
    const rows = screen.getAllByRole("row").filter((r) => within(r).queryByText(/^#\d$/));
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("5.0s")).toBeInTheDocument();
    const section = (title: string) => screen.getByRole("heading", { name: title }).parentElement!;
    expect(within(section("Inputs")).getByRole("group", { name: "Attempt #2" })).toHaveTextContent("No inputs recorded.");
    expect(section("Outputs")).toHaveTextContent("No attempt has succeeded yet.");
    expect(await within(section("Logs")).findByText("No log lines yet.")).toBeInTheDocument();
    expect(screen.getByText("Cost", { selector: "dt" }).nextSibling).toHaveTextContent("none recorded");
  });

  it("says when a task has not started", async () => {
    renderApp(backend(), `/runs/${runID}/tasks/publish`);
    expect(await screen.findByText("This task has not started.")).toBeInTheDocument();
  });
});

// A job whose summarize task fans out over the fetched items.
// summarize fans out over the fetched items, two at a time; publish follows it.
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

describe("fan-out tasks", () => {
  it("does not claim a total while instances are still being dispatched", async () => {
    // max_parallel: the first item finished, the next batch is not recorded yet.
    renderApp(
      fanOutBackend({
        taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9)],
      }),
      `/runs/${runID}`,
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
      `/runs/${runID}`,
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
      `/runs/${runID}`,
    );
    await waitFor(async () => expect(await taskLine("summarize")).toHaveTextContent(want));
  });

  it("says an empty fan-out ran no attempts on its task page", async () => {
    renderApp(
      fanOutBackend({ runs: [run({ status: RunStatus.SUCCEEDED })], taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5)] }),
      `/runs/${runID}/tasks/summarize`,
    );
    expect(await screen.findByText("This fan-out had no items, so no attempts ran.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /Task summarize succeeded \(no items\)/ })).toBeInTheDocument();
  });

  it("rolls instance attempts up to the spec task on the run page", async () => {
    renderApp(fanOutBackend(), `/runs/${runID}`);
    const tasks = await screen.findByRole("list", { name: "Tasks" });
    await waitFor(() =>
      expect(within(tasks).getByRole("link", { name: "summarize" }).closest("li")).toHaveTextContent("running (1 done so far)"),
    );
    expect(within(tasks).getByRole("link", { name: "fetch" }).closest("li")).toHaveTextContent("succeeded");

    const gantt = screen.getByRole("table", { name: "Timeline of attempts" });
    const links = within(gantt).getAllByRole("link", { name: "summarize[1]" });
    expect(links[0]).toHaveAttribute("href", `/runs/${runID}/tasks/${encodeURIComponent("summarize[1]")}`);
  });

  it("shows every instance on the task page with the spec task's settings", async () => {
    renderApp(fanOutBackend(), `/runs/${runID}/tasks/summarize`);
    expect(await screen.findByRole("heading", { name: /Task summarize running \(1 done so far\)/ })).toBeInTheDocument();
    expect(await screen.findByText("digest:summarize")).toBeInTheDocument();
    expect(screen.getByText("Instances").nextSibling).toHaveTextContent("2 so far (total not known yet)");
    expect(screen.getByText("Finished", { selector: "dt" }).nextSibling).toHaveTextContent("—");
    const rows = screen.getAllByRole("row").filter((r) => within(r).queryByText(/^#\d$/));
    expect(rows).toHaveLength(3);
    expect(screen.getByRole("columnheader", { name: "Instance" })).toBeInTheDocument();
  });

  it("shows one instance when opened from the timeline", async () => {
    renderApp(fanOutBackend(), `/runs/${runID}/tasks/${encodeURIComponent("summarize[1]")}`);
    expect(await screen.findByRole("heading", { name: /Task summarize\[1\] running/ })).toBeInTheDocument();
    expect(await screen.findByText("digest:summarize")).toBeInTheDocument();
    const rows = screen.getAllByRole("row").filter((r) => within(r).queryByText(/^#\d$/));
    expect(rows).toHaveLength(2);
    expect(screen.getByText("RateLimitError: slow down", { selector: "td" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "All instances" })).toHaveAttribute("href", `/runs/${runID}/tasks/summarize`);
  });
});

describe("job versions", () => {
  it("pages through more versions than fit on one page", async () => {
    const versions = Array.from({ length: 60 }, (_, i) => version("digest", 60 - i));
    renderApp(backend({ jobs: [job("digest", 60)], versions }), "/jobs/digest");
    expect(await screen.findByRole("button", { name: "v60" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "v11" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "v10" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Older versions" }));
    await userEvent.click(await screen.findByRole("button", { name: "v1" }));
    expect(await screen.findByRole("heading", { name: "Version 1" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "v1" })).toHaveAttribute("aria-current", "true");
    expect(screen.queryByRole("button", { name: "Older versions" })).not.toBeInTheDocument();
  });
});

function withUsage(tr: TaskRun, u: ReturnType<typeof usage>, model = "", provider = ""): TaskRun {
  return Object.assign(tr, { usage: u, model, provider });
}

describe("cost", () => {
  it("shows the run total, partial costs and the cost of each task", async () => {
    const b = backend({
      usage: usage(1200, 300, "0.0675", false),
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
        withUsage(taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 6), usage(200, 0, "0.0175", false), "model-s", "stub"),
        withUsage(taskRun("summarize", 2, TaskRunStatus.SUCCEEDED, 7, 9), usage(1000, 300, "0.05"), "model-s", "stub"),
      ],
    });
    renderApp(b, `/runs/${runID}`);
    expect(await screen.findByText("$0.0675 (partial: some calls had no price)", { selector: "dd" })).toBeInTheDocument();
    expect(screen.getByText("Tokens", { selector: "dt" }).nextSibling).toHaveTextContent("1,200 in / 300 out");

    const costs = screen.getByRole("heading", { name: "Cost by task" }).parentElement!;
    const rows = within(costs).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("summarize");
    expect(rows[0]).toHaveTextContent("stub model-s");
    expect(rows[0]).toHaveTextContent("1,200 in / 300 out");
    expect(rows[0]).toHaveTextContent("$0.0675 (partial");
  });

  it("shows the cost of each attempt and the task total on the task page", async () => {
    const b = backend({
      taskRuns: [
        withUsage(taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 6), usage(10, 0, "0.001"), "model-s", "stub"),
        withUsage(taskRun("summarize", 2, TaskRunStatus.SUCCEEDED, 7, 9), usage(20, 5, "0.002"), "model-s", "stub"),
      ],
    });
    renderApp(b, `/runs/${runID}/tasks/summarize`);
    expect(await screen.findByText("Cost", { selector: "dt" })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("Cost", { selector: "dt" }).nextSibling).toHaveTextContent("$0.003"));
    expect(screen.getByText("Tokens").nextSibling).toHaveTextContent("30 in / 5 out");
    expect(screen.getByText("Model").nextSibling).toHaveTextContent("stub model-s");
    const rows = screen.getAllByRole("row").filter((r) => within(r).queryByText(/^#\d$/));
    expect(within(rows[0]).getByText("$0.001")).toBeInTheDocument();
    expect(within(rows[1]).getByText("$0.002")).toBeInTheDocument();
  });
});

// review waits for a decision before publish runs.
const approvalSpec: JsonObject = {
  tasks: [
    { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" },
    { id: "review", kind: "TASK_KIND_APPROVAL", config: { message: "Publish the digest?" } },
    { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
  ],
  edges: [
    { from: "fetch", to: "review" },
    { from: "review", to: "publish" },
  ],
};

function approvalBackend(over: Partial<Backend> = {}) {
  return backend({
    versions: [version("digest", 2, approvalSpec)],
    taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("review", 1, TaskRunStatus.WAITING, 5)],
    approvals: [approval("review")],
    ...over,
  });
}

describe("approvals", () => {
  it.each([
    ["an approve token", [Scope.READ, Scope.APPROVE]],
    ["an admin token", [Scope.ADMIN]],
  ])("approves a waiting step with %s, then shows the outcome from GetRun", async (_name, scopes) => {
    const b = approvalBackend({ scopes });
    renderApp(b, `/runs/${runID}`);
    const group = await screen.findByRole("group", { name: "Approval review" });
    expect(within(group).getByText("Publish the digest?")).toBeInTheDocument();
    expect(within(group).getByText("waiting")).toBeInTheDocument();
    expect(screen.getByText("Approvals", { selector: "dt" }).nextSibling).toHaveTextContent("1 waiting");

    await userEvent.type(within(group).getByLabelText("Comment"), "looks good");
    const before = b.getRun.mock.calls.length;
    await userEvent.click(within(group).getByRole("button", { name: "Approve" }));
    expect(b.approve).toHaveBeenCalledWith(runID, "review", "looks good");
    await waitFor(() => expect(b.getRun.mock.calls.length).toBeGreaterThan(before));
    expect(await within(group).findByText("approved")).toBeInTheDocument();
    expect(within(group).getByText("Decided by").nextSibling).toHaveTextContent("ui-token");
    expect(within(group).getByText("Comment", { selector: "dt" }).nextSibling).toHaveTextContent("looks good");
    expect(within(group).queryByRole("button", { name: "Approve" })).not.toBeInTheDocument();
  });

  it("rejects a waiting step", async () => {
    const b = approvalBackend({ scopes: [Scope.APPROVE] });
    renderApp(b, `/runs/${runID}`);
    const group = await screen.findByRole("group", { name: "Approval review" });
    await userEvent.click(within(group).getByRole("button", { name: "Reject" }));
    expect(b.reject).toHaveBeenCalledWith(runID, "review", "");
    expect(await within(group).findByText("rejected")).toBeInTheDocument();
  });

  it("hides Approve and Reject without the approve scope", async () => {
    const b = approvalBackend({ scopes: [Scope.READ, Scope.RUN] });
    renderApp(b, `/runs/${runID}`);
    const group = await screen.findByRole("group", { name: "Approval review" });
    expect(within(group).getByText("Deciding needs a token with the approve scope.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
  });

  it("shows no buttons on a decided step", async () => {
    const decided = approval("review", { status: ApprovalStatus.TIMED_OUT });
    renderApp(approvalBackend({ scopes: [Scope.ADMIN], approvals: [decided] }), `/runs/${runID}`);
    const group = await screen.findByRole("group", { name: "Approval review" });
    expect(within(group).getByText("timed out")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
  });

  it("shows the error when a decision fails", async () => {
    const b = approvalBackend({ scopes: [Scope.APPROVE], decideError: "approval is not waiting" });
    renderApp(b, `/runs/${runID}`);
    const group = await screen.findByRole("group", { name: "Approval review" });
    await userEvent.click(within(group).getByRole("button", { name: "Approve" }));
    expect(await within(group).findByRole("alert")).toHaveTextContent("approval is not waiting");
  });

  it("offers the decision on the approval task's page", async () => {
    const b = approvalBackend({ scopes: [Scope.APPROVE] });
    renderApp(b, `/runs/${runID}/tasks/review`);
    expect(await screen.findByRole("heading", { name: /Task review waiting for approval/ })).toBeInTheDocument();
    const group = await screen.findByRole("group", { name: "Approval review" });
    await userEvent.click(within(group).getByRole("button", { name: "Approve" }));
    expect(b.approve).toHaveBeenCalledWith(runID, "review", "");
    expect(await within(group).findByText("approved")).toBeInTheDocument();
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

  it("shows each attempt's stored inputs and the succeeded attempt's outputs, redacted", async () => {
    renderApp(backend({ versions: [version("digest", 2, ioSpec)], taskRuns: ioRuns() }), `/runs/${runID}/tasks/fetch`);
    const inputs = (await screen.findByRole("heading", { name: "Inputs" })).parentElement!;
    // The section renders before GetRun answers: wait for the attempt.
    const first = await within(inputs).findByRole("group", { name: "Attempt #1" });
    expect(first).toHaveTextContent(`"topic": "weather"`);
    expect(first).toHaveTextContent(`"api_key": "••••"`);
    expect(within(inputs).getByRole("group", { name: "Attempt #2" })).toHaveTextContent(`"attempt_note": "retry"`);

    const outputs = screen.getByRole("heading", { name: "Outputs" }).parentElement!;
    expect(within(outputs).queryByRole("group", { name: "Attempt #1" })).not.toBeInTheDocument();
    const out = within(outputs).getByRole("group", { name: "Attempt #2" });
    expect(out).toHaveTextContent(`"session_token": "••••"`);
    expect(out).toHaveTextContent(`"d1"`);
    expect(screen.queryByText(/should-not-show/)).not.toBeInTheDocument();
  });

  it("shows one fan-out instance's inputs", async () => {
    renderApp(
      backend({ versions: [version("digest", 2, ioSpec)], taskRuns: ioRuns() }),
      `/runs/${runID}/tasks/${encodeURIComponent("summarize[1]")}`,
    );
    const inputs = (await screen.findByRole("heading", { name: "Inputs" })).parentElement!;
    expect(await within(inputs).findByRole("group", { name: "summarize[1] #1" })).toHaveTextContent(`"doc": "d1"`);
    expect(within(inputs).queryByRole("group", { name: "summarize[0] #1" })).not.toBeInTheDocument();
    const outputs = screen.getByRole("heading", { name: "Outputs" }).parentElement!;
    expect(outputs).toHaveTextContent("No attempt has succeeded yet.");
  });

  it("shows every instance's inputs on the whole fan-out", async () => {
    renderApp(backend({ versions: [version("digest", 2, ioSpec)], taskRuns: ioRuns() }), `/runs/${runID}/tasks/summarize`);
    const inputs = (await screen.findByRole("heading", { name: "Inputs" })).parentElement!;
    expect(await within(inputs).findByRole("group", { name: "summarize[0] #1" })).toHaveTextContent(`"doc": "d0"`);
    expect(within(inputs).getByRole("group", { name: "summarize[1] #1" })).toHaveTextContent(`"doc": "d1"`);
    const outputs = screen.getByRole("heading", { name: "Outputs" }).parentElement!;
    expect(within(outputs).getByRole("group", { name: "summarize[0] #1" })).toHaveTextContent(`"summary": "s0"`);
  });

  it("says when an attempt recorded no inputs", async () => {
    renderApp(backend({ taskRuns: [taskRun("fetch", 1, TaskRunStatus.RUNNING, 0)] }), `/runs/${runID}/tasks/fetch`);
    const inputs = (await screen.findByRole("heading", { name: "Inputs" })).parentElement!;
    expect(await within(inputs).findByRole("group", { name: "Attempt #1" })).toHaveTextContent("No inputs recorded.");
  });
});

describe("task logs", () => {
  const lines = (row: string, attempt: number, from: number, to: number) =>
    Array.from({ length: to - from }, (_, i) => logLine(row, attempt, from + i, `${row} #${attempt} line ${from + i}`));

  it("reads every page, then follows lines added after the last page without duplicates", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend({ logPageSize: 2, logs: lines("summarize", 1, 0, 5) });
    renderApp(b, `/runs/${runID}/tasks/summarize`);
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
    expect(within(one).getByText("warn")).toBeInTheDocument();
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
    renderApp(b, `/runs/${runID}/tasks/fetch`);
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
    renderApp(b, `/runs/${runID}/tasks/summarize`);
    await screen.findByText("summarize #1 line 0");

    b.runs[0].status = RunStatus.SUCCEEDED;
    b.logs.push(...lines("summarize", 1, 1, 2));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    await act(() => vi.advanceTimersByTimeAsync(2100));
    expect(await screen.findByText("summarize #1 line 1")).toBeInTheDocument();
    const settled = b.listTaskLogs.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(b.listTaskLogs.mock.calls.length).toBe(settled);
  });

  it("starts over when the attempt filter changes", async () => {
    const b = backend({
      taskRuns: [taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom"), taskRun("fetch", 2, TaskRunStatus.RUNNING, 6)],
      logs: [...lines("fetch", 1, 0, 2), ...lines("fetch", 2, 0, 1)],
    });
    renderApp(b, `/runs/${runID}/tasks/fetch`);
    const log = await screen.findByRole("log", { name: "Task logs" });
    await waitFor(() => expect(within(log).getAllByText(/^fetch #\d line/)).toHaveLength(3));

    await userEvent.selectOptions(screen.getByLabelText("Attempt"), "2");
    await waitFor(() => expect(within(screen.getByRole("log")).getAllByText(/^fetch #\d line/)).toHaveLength(1));
    expect(screen.getByText("fetch #2 line 0")).toBeInTheDocument();
    expect(b.listTaskLogs).toHaveBeenLastCalledWith(expect.objectContaining({ attempt: 2 }));
  });

  it("reads only one instance's lines on its page", async () => {
    const b = backend({
      versions: [version("digest", 2, fanOutSpec)],
      taskRuns: [taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9), taskRun("summarize[1]", 1, TaskRunStatus.RUNNING, 5)],
      logs: [...lines("summarize[0]", 1, 0, 1), ...lines("summarize[1]", 1, 0, 2)],
    });
    renderApp(b, `/runs/${runID}/tasks/${encodeURIComponent("summarize[1]")}`);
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
    renderApp(b, `/runs/${runID}/tasks/summarize`);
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

describe("session expiry", () => {
  it("unauthenticatedSignsOut: a revoked token mid-session returns to sign-in", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    renderApp(backend(), `/runs/${runID}`);
    await screen.findByRole("heading", { level: 1 });
    // The token is revoked; the next poll fails with unauthenticated.
    sessionStorage.setItem("ajs.token", "ajs_revoked");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });
});

describe("shell pages", () => {
  it("lists Home, Jobs, Runs, Schedules and Calendars in the sidebar, in that order", async () => {
    renderApp(backend(), "/jobs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getAllByRole("link").map((a) => a.textContent)).toEqual(["Home", "Jobs", "Runs", "Schedules", "Calendars"]);
  });

  it("shows Home at / instead of redirecting to the jobs", async () => {
    renderApp(backend(), "/");
    expect(await screen.findByRole("heading", { name: "Home" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Jobs" })).not.toBeInTheDocument();
    const nav = screen.getByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Home" })).toHaveAttribute("aria-current", "page");
  });

  it("marks Home current only on exactly /", async () => {
    renderApp(backend(), "/jobs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getByRole("link", { name: "Home" })).not.toHaveAttribute("aria-current");
  });

  it("shows the Schedules page at /schedules", async () => {
    renderApp(backend(), "/schedules");
    expect(await screen.findByRole("heading", { name: "Schedules" })).toBeInTheDocument();
  });

  it("shows the token name and scopes in the header", async () => {
    renderApp(backend({ tokenName: "ci-reader", scopes: [Scope.READ, Scope.RUN] }), "/jobs");
    expect(await screen.findByText("ci-reader")).toBeInTheDocument();
    const header = screen.getByRole("banner");
    expect(within(header).getByText("read")).toBeInTheDocument();
    expect(within(header).getByText("run")).toBeInTheDocument();
  });

  it("offers Home and Schedules in the command palette", async () => {
    renderApp(backend(), "/jobs");
    await userEvent.click(await screen.findByRole("button", { name: /^Search/ }));
    expect(await screen.findByRole("option", { name: "Home" })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "Schedules" })).toBeInTheDocument();
  });
});
