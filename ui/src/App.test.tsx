import type { JsonObject } from "@bufbuild/protobuf";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RunStatus, TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import { backend, job, renderApp, run, taskRun, validToken, version, type Backend } from "./test/backend";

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
    expect(screen.getByRole("heading", { name: "Jobs" })).toBeInTheDocument();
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
    expect(screen.getByRole("combobox", { name: /Trigger/ })).toBeDisabled();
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
  it("shows task statuses, the timeline, redacted inputs and what is not reported yet", async () => {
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
    expect(screen.getByText("Total cost").nextSibling).toHaveTextContent("not reported yet");
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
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
  it("shows attempts, the last error, timings and placeholders", async () => {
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
    expect(await screen.findByText("No log lines were stored for this task.")).toBeInTheDocument();
    for (const title of ["Inputs", "Outputs"]) {
      expect(screen.getByRole("heading", { name: title }).parentElement).toHaveTextContent("not reported yet");
    }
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
