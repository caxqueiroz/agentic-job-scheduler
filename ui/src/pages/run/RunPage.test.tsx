import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RunStatus, RunTrigger, TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { approval, backend, eventWait, failedRunBackend, renderApp, run, t0, taskRun } from "../../test/backend";
import { rgb, rootToken } from "../../test/style";
import { pollRun, runRefreshMs } from "./useRun";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const runID = "11111111-2222-3333-4444-555555555555";
const base = `/runs/${runID}`;
// vitest runs in America/Sao_Paulo, so t0 (09:00 UTC) is 06:00 local.
const startText = "2026-01-02 06:00:00";

const paneNav = () => screen.findByRole("group", { name: "Left pane view" });
const runPane = () => screen.findByRole("region", { name: "Run details" });

describe("run page layout", () => {
  it("shows the two panes as landmarks, at /runs/:id with no redirect", async () => {
    renderApp(backend(), base);
    expect(await screen.findByRole("region", { name: "Run tasks" })).toBeInTheDocument();
    const right = await runPane();
    expect(await within(right).findByRole("heading", { level: 1, name: new RegExp(startText) })).toBeInTheDocument();
    expect(within(right).getByText("running", { selector: "h1 .badge" })).toBeInTheDocument();
  });

  it("shows the graph by default and switches panes through ?pane, keeping other parameters", async () => {
    renderApp(backend(), `${base}?x=1`);
    const nav = await paneNav();
    const link = (name: string) => within(nav).getByRole("link", { name });
    expect(link("Graph")).toHaveAttribute("aria-current", "page");
    expect(link("Grid")).toHaveAttribute("href", `${base}?x=1&pane=grid`);
    expect(await screen.findByRole("list", { name: "Tasks" })).toBeInTheDocument();

    await userEvent.click(link("Grid"));
    expect(await screen.findByRole("table", { name: "Task grid" })).toBeInTheDocument();
    expect(link("Grid")).toHaveAttribute("aria-current", "page");
    await userEvent.click(link("Gantt"));
    expect(await screen.findByRole("table", { name: "Timeline of attempts" })).toBeInTheDocument();
    await userEvent.click(link("Graph"));
    expect(await screen.findByRole("list", { name: "Tasks" })).toBeInTheDocument();
    expect(link("Grid")).toHaveAttribute("href", `${base}?x=1&pane=grid`);
  });

  it("shows each task's status in the graph's list", async () => {
    renderApp(backend(), base);
    const tasks = await screen.findByRole("list", { name: "Tasks" });
    const line = (name: string) => within(tasks).getByRole("link", { name }).closest("li");
    await waitFor(() => expect(line("fetch")).toHaveTextContent("succeeded"));
    expect(line("summarize")).toHaveTextContent("running");
    expect(line("publish")).toHaveTextContent("not started");
    expect(within(tasks).getByRole("link", { name: "fetch" })).toHaveAttribute("href", `${base}/tasks/fetch`);
  });

  it("opens the task when a graph node is clicked, keeping the pane", async () => {
    const { container } = renderApp(backend(), `${base}?pane=graph`);
    await screen.findByRole("list", { name: "Tasks" });
    const node = await waitFor(() => {
      const n = container.querySelector<HTMLElement>('.react-flow__node[data-id="fetch"]');
      expect(n).not.toBeNull();
      return n!;
    });
    fireEvent.click(node);
    const pane = await screen.findByRole("region", { name: "Task details" });
    expect(await within(pane).findByRole("heading", { level: 1, name: /^fetch/ })).toBeInTheDocument();
    expect(within(pane).getByRole("link", { name: "Close task" })).toHaveAttribute("href", `${base}?pane=graph`);
  });

  it("lists the tasks in the grid with attempt squares that open the attempt", async () => {
    renderApp(backend(), `${base}?pane=grid`);
    const grid = await screen.findByRole("table", { name: "Task grid" });
    const rows = await waitFor(() => {
      const r = within(grid).getAllByRole("row").slice(1);
      expect(r).toHaveLength(3);
      return r;
    });
    // DAG order: fetch, summarize, publish.
    expect(rows.map((r) => within(r).getAllByRole("link")[0].textContent)).toEqual(["fetch", "summarize", "publish"]);
    expect(within(rows[0]).getByRole("link", { name: "fetch attempt 1: failed" })).toHaveAttribute(
      "href",
      `${base}/tasks/fetch?pane=grid&attempt=1`,
    );
    expect(within(rows[0]).getByText("succeeded", { selector: ".badge" })).toBeInTheDocument();
    expect(within(rows[2]).getByText("not started", { selector: ".badge" })).toBeInTheDocument();
  });

  it("draws every attempt and the retry wait in the Gantt, with bars that open the attempt", async () => {
    renderApp(backend(), `${base}?pane=gantt`);
    const gantt = await screen.findByRole("table", { name: "Timeline of attempts" });
    expect(within(gantt).getByLabelText(/^fetch attempt 1: failed/)).toBeInTheDocument();
    expect(within(gantt).getByLabelText(/^fetch attempt 2: succeeded/)).toBeInTheDocument();
    expect(within(gantt).getByLabelText(/^summarize attempt 1: running/)).toBeInTheDocument();
    expect(within(gantt).getByLabelText("waiting to retry · 5.0s")).toBeInTheDocument();
    expect(within(gantt).getByLabelText("Now")).toBeInTheDocument();
    expect(within(gantt).getByLabelText(/^fetch attempt 2: succeeded/).closest("a")).toHaveAttribute(
      "href",
      `${base}/tasks/fetch?pane=gantt&attempt=2`,
    );
  });

  it("shows no now line once the run has finished", async () => {
    renderApp(backend({ runs: [run({ status: RunStatus.SUCCEEDED, finishedAt: timestampFromMs(t0 + 30_000) })] }), `${base}?pane=gantt`);
    const gantt = await screen.findByRole("table", { name: "Timeline of attempts" });
    expect(within(gantt).queryByLabelText("Now")).not.toBeInTheDocument();
  });

  it("marks the open task's row in the grid as selected", async () => {
    renderApp(backend(), `${base}/tasks/summarize?pane=grid`);
    const grid = await screen.findByRole("table", { name: "Task grid" });
    const rows = await waitFor(() => {
      const r = within(grid).getAllByRole("row").slice(1);
      expect(r).toHaveLength(3);
      return r;
    });
    expect(rows.map((r) => [within(r).getAllByRole("link")[0].textContent, r.getAttribute("aria-selected")])).toEqual([
      ["fetch", "false"],
      ["summarize", "true"],
      ["publish", "false"],
    ]);
  });

  it("titles a grid square with the app's date and time stamp", async () => {
    renderApp(backend(), `${base}?pane=grid`);
    const grid = await screen.findByRole("table", { name: "Task grid" });
    const square = await within(grid).findByRole("link", { name: "fetch attempt 1: failed" });
    expect(square).toHaveAttribute("title", "fetch attempt 1: failed · 2026-01-02 06:00:00");
  });

  it("keeps ?pane on the Run crumb of a task page", async () => {
    renderApp(backend(), `${base}/tasks/fetch?pane=grid`);
    const crumbs = await screen.findByRole("navigation", { name: "breadcrumb" });
    expect(await within(crumbs).findByRole("link", { name: startText })).toHaveAttribute("href", `${base}?pane=grid`);
  });

  it("keeps ?pane on the task links of approvals and event waits", async () => {
    const b = backend({ approvals: [approval("summarize")], eventWaits: [eventWait("publish")], scopes: [Scope.APPROVE] });
    renderApp(b, `${base}?pane=grid&tab=events`);
    const pane = await runPane();
    const approvals = await within(pane).findByRole("group", { name: "Approval summarize" });
    expect(within(approvals).getByRole("link", { name: "summarize" })).toHaveAttribute("href", `${base}/tasks/summarize?pane=grid`);
    const waits = within(pane).getByRole("group", { name: "Event publish" });
    expect(within(waits).getByRole("link", { name: "publish" })).toHaveAttribute("href", `${base}/tasks/publish?pane=grid`);
  });

  it("writes approval times as the app's stamps, UTC on hover", async () => {
    const b = backend({ approvals: [approval("summarize", { expiresAt: timestampFromMs(t0 + 3_600_000) })] });
    renderApp(b, `${base}?tab=events`);
    const group = await within(await runPane()).findByRole("group", { name: "Approval summarize" });
    expect(within(group).getByText("2026-01-02 06:00:30")).toHaveAttribute("title", "2026-01-02 09:00 UTC");
    expect(within(group).getByText("2026-01-02 07:00:00")).toBeInTheDocument();
  });

  it("keeps ?pane on the task links of the failure card", async () => {
    renderApp(failedRunBackend(), `${base}?pane=grid`);
    const card = await screen.findByRole("heading", { name: /Why it failed/ });
    const pane = await runPane();
    expect(card).toBeInTheDocument();
    const failed = within(pane).getByText("Failed task:").parentElement!;
    expect(within(failed).getByRole("link", { name: "summarize" })).toHaveAttribute("href", `${base}/tasks/summarize?pane=grid`);
    expect(within(failed).getByRole("link", { name: "Logs" })).toHaveAttribute("href", `${base}/tasks/summarize?pane=grid#logs`);
    const path = within(pane).getByText("Path:").parentElement!;
    expect(within(path).getByRole("link", { name: "fetch" })).toHaveAttribute("href", `${base}/tasks/fetch?pane=grid`);
  });

  it("shows the crumbs: the job, then the run's local start time", async () => {
    renderApp(backend(), base);
    const crumbs = await screen.findByRole("navigation", { name: "breadcrumb" });
    expect(await within(crumbs).findByRole("link", { name: "digest" })).toHaveAttribute("href", "/jobs/digest");
    expect(within(crumbs).getByText("Job")).toBeInTheDocument();
    expect(within(crumbs).getByText("Run")).toBeInTheDocument();
    expect(within(crumbs).getByRole("link", { name: startText })).toHaveAttribute("href", base);
    expect(within(crumbs).queryByText("Task")).not.toBeInTheDocument();
  });

  it("adds the task crumb when a task is open", async () => {
    renderApp(backend(), `${base}/tasks/fetch`);
    const crumbs = await screen.findByRole("navigation", { name: "breadcrumb" });
    expect(await within(crumbs).findByText("Task")).toBeInTheDocument();
    expect(within(crumbs).getByText("fetch")).toBeInTheDocument();
  });

  it.each([`${base}/nope`, `${base}/nope/deeper`, "/nowhere"])("titles page not found at %s", async (path) => {
    renderApp(backend(), path);
    expect(await screen.findByRole("heading", { level: 1, name: "Page not found." })).toBeInTheDocument();
  });
});

describe("old links", () => {
  it.each(["grid", "graph", "gantt"])("opens /runs/:id/%s with that left pane", async (view) => {
    renderApp(backend(), `${base}/${view}?x=1`);
    const nav = await paneNav();
    const current = within(nav).getAllByRole("link").filter((l) => l.getAttribute("aria-current") === "page");
    expect(current.map((l) => l.textContent?.toLowerCase())).toEqual([view]);
    expect(within(nav).getByRole("link", { name: "Graph" }).getAttribute("href")).toContain("x=1");
  });

  it("opens /runs/:id/details on the Details tab", async () => {
    renderApp(backend(), `${base}/details`);
    expect(await screen.findByRole("tab", { name: "Details", selected: true })).toBeInTheDocument();
  });

  it("opens /runs/:id/tasks/:task as the task view, keeping other parameters", async () => {
    renderApp(backend(), `${base}/tasks/fetch?x=1&pane=gantt`);
    const pane = await screen.findByRole("region", { name: "Task details" });
    expect(await within(pane).findByRole("heading", { level: 1, name: /^fetch/ })).toBeInTheDocument();
    expect(within(pane).getByRole("link", { name: "Close task" })).toHaveAttribute("href", `${base}?x=1&pane=gantt`);
    expect(await screen.findByRole("table", { name: "Timeline of attempts" })).toBeInTheDocument();
  });

  it("turns the earlier ?task and &attempt into the task route, keeping the rest", async () => {
    renderApp(backend(), `${base}/grid?task=fetch&attempt=2&x=1`);
    const pane = await screen.findByRole("region", { name: "Task details" });
    expect(await within(pane).findByRole("heading", { level: 1, name: /^fetch/ })).toBeInTheDocument();
    const nav = await paneNav();
    expect(within(nav).getByRole("link", { name: "Grid" })).toHaveAttribute("aria-current", "page");
    expect(within(pane).getByRole("link", { name: "Close task" }).getAttribute("href")).toBe(`${base}?pane=grid&x=1`);
  });
});

describe("one request per refresh", () => {
  it("reads the run once when the page opens on a task", async () => {
    const b = backend();
    renderApp(b, `${base}/tasks/fetch`);
    const pane = await screen.findByRole("region", { name: "Task details" });
    await within(pane).findByRole("heading", { level: 1, name: /^fetch/ });
    await screen.findByRole("list", { name: "Tasks" });
    expect(b.getRun).toHaveBeenCalledTimes(1);
  });

  it("does not read the run again when a task opens", async () => {
    // A finished run does not poll, so the count changes only if opening a
    // task reads the run (a running one polls every 5 s, a timing race).
    const b = backend({ runs: [run({ status: RunStatus.SUCCEEDED, finishedAt: timestampFromMs(t0 + 30_000) })] });
    renderApp(b, base);
    const tasks = await screen.findByRole("list", { name: "Tasks" });
    await within(await runPane()).findByRole("heading", { level: 1 });
    const before = b.getRun.mock.calls.length;
    await userEvent.click(within(tasks).getByRole("link", { name: "summarize" }));
    const pane = await screen.findByRole("region", { name: "Task details" });
    await within(pane).findByRole("heading", { level: 1, name: /^summarize/ });
    await userEvent.click(within(pane).getByRole("link", { name: "Close task" }));
    await runPane();
    expect(b.getRun.mock.calls.length).toBe(before);
  });
});

describe("run header", () => {
  it("shows the start time with UTC on hover, the state and the facts", async () => {
    renderApp(backend(), base);
    const pane = await runPane();
    const time = await within(pane).findByText(startText, { selector: "h1 time" });
    expect(time).toHaveAttribute("title", "2026-01-02 09:00 UTC");
    const fact = (name: string) => within(pane).getByText(name, { selector: "dt" }).nextSibling as HTMLElement;
    expect(fact("Trigger")).toHaveTextContent("manual");
    expect(fact("Started")).toHaveTextContent(startText);
    expect(fact("Finished")).toHaveTextContent("—");
    expect(within(fact("Version")).getByRole("link", { name: "v2" })).toHaveAttribute("href", "/jobs/digest?version=2");
    expect(within(pane).queryByText("Late by", { selector: "dt" })).not.toBeInTheDocument();
    expect(within(pane).queryByText("Retry of", { selector: "dt" })).not.toBeInTheDocument();
    expect(within(pane).getByText(/Live: refreshing every 5s/)).toBeInTheDocument();
  });

  it("shows Late by on a late run", async () => {
    vi.spyOn(Date, "now").mockReturnValue(t0 + 125 * 60_000);
    renderApp(backend({ runs: [run({ lateAt: timestampFromMs(t0) })] }), base);
    const pane = await runPane();
    expect((await within(pane).findByText("Late by", { selector: "dt" })).nextSibling).toHaveTextContent("2 h 5 min");
  });

  it("links to the run this one retries", async () => {
    const retryOf = "1a2b3c4d-2222-3333-4444-555555555555";
    renderApp(backend({ runs: [run({ retryOfRunId: retryOf, retryFromTaskId: "fetch" })] }), base);
    const pane = await runPane();
    const value = (await within(pane).findByText("Retry of", { selector: "dt" })).nextSibling as HTMLElement;
    expect(within(value).getByRole("link", { name: "1a2b3c4d" })).toHaveAttribute("href", `/runs/${retryOf}`);
    expect(value).toHaveTextContent("1a2b3c4d from fetch");
  });

  it("offers Cancel run on a running run, and no Retry run", async () => {
    renderApp(backend(), base);
    const pane = await runPane();
    expect(await within(pane).findByRole("button", { name: "Cancel run" })).toBeEnabled();
    expect(within(pane).queryByRole("button", { name: "Retry run" })).not.toBeInTheDocument();
  });

  it("offers neither on a succeeded run", async () => {
    renderApp(backend({ runs: [run({ status: RunStatus.SUCCEEDED })] }), base);
    const pane = await runPane();
    await within(pane).findByText("succeeded", { selector: "h1 .badge" });
    expect(within(pane).queryByRole("button", { name: /Cancel run|Retry run/ })).not.toBeInTheDocument();
  });

  it("cancels a running run after confirmation, then reloads", async () => {
    const b = backend();
    vi.spyOn(window, "confirm").mockReturnValue(true);
    renderApp(b, base);
    await userEvent.click(await within(await runPane()).findByRole("button", { name: "Cancel run" }));
    await waitFor(() => expect(b.cancelRun).toHaveBeenCalledWith(runID));
    expect(await screen.findByText("cancelling", { selector: "h1 .badge" })).toBeInTheDocument();
  });

  it("does not cancel when the confirmation is declined", async () => {
    const b = backend();
    vi.spyOn(window, "confirm").mockReturnValue(false);
    renderApp(b, base);
    await userEvent.click(await within(await runPane()).findByRole("button", { name: "Cancel run" }));
    expect(b.cancelRun).not.toHaveBeenCalled();
  });

  it("retries a failed run with a manual trigger and opens the new run", async () => {
    const b = failedRunBackend();
    renderApp(b, base);
    const pane = await runPane();
    expect(within(pane).queryByRole("button", { name: "Cancel run" })).not.toBeInTheDocument();
    await userEvent.click(await within(pane).findByRole("button", { name: "Retry run" }));
    await waitFor(() => expect(b.retryRun).toHaveBeenCalledTimes(1));
    expect(b.retryRun.mock.calls[0][0]).toMatchObject({ runId: runID, trigger: RunTrigger.MANUAL });
    const crumbs = screen.getByRole("navigation", { name: "breadcrumb" });
    await waitFor(() => expect(within(crumbs).getByRole("link", { name: startText })).toHaveAttribute("href", "/runs/99999999-2222-3333-4444-555555555555"));
  });

  it("leads a failed run with the Why it failed card and its Retry from buttons", async () => {
    renderApp(failedRunBackend(), base);
    const pane = await runPane();
    const card = await within(pane).findByRole("region", { name: "Failure explanation" });
    expect(within(card).getByRole("heading", { name: /Why it failed/ })).toBeInTheDocument();
    expect(await within(card).findByRole("button", { name: "Retry from summarize" })).toBeInTheDocument();
    expect(within(card).getAllByText("rate limit", { selector: ".badge" }).length).toBeGreaterThan(0);
    expect(screen.getAllByRole("button", { name: "Retry run" })).toHaveLength(1);
  });

  it.each([
    ["a running run", backend({ scopes: [Scope.READ] }), "Cancel run"],
    ["a failed run", failedRunBackend({ scopes: [Scope.READ] }), "Retry run"],
  ])("disables the action with its reason for a read-only token on %s", async (_name, b, name) => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    renderApp(b, base);
    const pane = await runPane();
    const button = await within(pane).findByRole("button", { name });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("title", "Needs a token with the run scope");
    expect(within(pane).getByText("Needs a token with the run scope")).toBeInTheDocument();
    await userEvent.click(button);
    expect(b.cancelRun).not.toHaveBeenCalled();
    expect(b.retryRun).not.toHaveBeenCalled();
  });
});

describe("run tabs", () => {
  it("lists the task runs, and a row click opens the task", async () => {
    renderApp(backend(), base);
    const pane = await runPane();
    expect(within(pane).getByRole("tab", { name: "Task runs", selected: true })).toBeInTheDocument();
    const table = await within(pane).findByRole("table", { name: "Task runs" });
    const rows = await waitFor(() => {
      const r = within(table).getAllByRole("row").slice(1);
      expect(r).toHaveLength(2);
      return r;
    });
    expect(rows[0]).toHaveTextContent("fetch");
    expect(within(rows[0]).getByText("succeeded", { selector: ".badge" })).toBeInTheDocument();
    expect(rows[0]).toHaveTextContent("2");
    expect(within(rows[1]).getByText("running", { selector: ".badge" })).toBeInTheDocument();
    await userEvent.click(within(rows[1]).getAllByRole("cell")[1]);
    const task = await screen.findByRole("region", { name: "Task details" });
    expect(await within(task).findByRole("heading", { level: 1, name: /^summarize/ })).toBeInTheDocument();
  });

  it("leaves a modified click on a row to the browser", async () => {
    renderApp(backend(), base);
    const pane = await runPane();
    const table = await within(pane).findByRole("table", { name: "Task runs" });
    const row = await waitFor(() => within(table).getAllByRole("row")[1]);
    fireEvent.click(within(row).getAllByRole("cell")[1], { ctrlKey: true });
    expect(screen.getByRole("region", { name: "Run details" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Task details" })).not.toBeInTheDocument();
  });

  it("shows approvals and event waits under Events", async () => {
    renderApp(backend({ approvals: [approval("summarize")], scopes: [Scope.APPROVE] }), base);
    const pane = await runPane();
    await userEvent.click(within(pane).getByRole("tab", { name: "Events" }));
    const group = await within(pane).findByRole("group", { name: "Approval summarize" });
    expect(within(group).getByRole("button", { name: "Approve" })).toBeInTheDocument();
  });

  it("shows inputs, cost and IDs under Details", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    renderApp(backend(), `${base}?tab=details`);
    const pane = await runPane();
    const panel = await within(pane).findByRole("tabpanel");
    expect(await within(panel).findByText(/"api_key": "••••"/)).toBeInTheDocument();
    expect(within(panel).getByText("Run ID", { selector: "dt" }).nextSibling).toHaveTextContent(runID);
    await userEvent.click(within(panel).getByRole("button", { name: "Copy run ID" }));
    expect(writeText).toHaveBeenCalledWith(runID);
    vi.unstubAllGlobals();
  });
});

describe("polling", () => {
  it("polls a running run every 5 s and a finished one never", () => {
    expect(runRefreshMs).toBe(5000);
    expect(pollRun(undefined)).toBe(5000);
    expect(pollRun({ run: run({ status: RunStatus.RUNNING }) } as never)).toBe(5000);
    expect(pollRun({ run: run({ status: RunStatus.PENDING }) } as never)).toBe(5000);
    for (const s of [RunStatus.SUCCEEDED, RunStatus.FAILED, RunStatus.CANCELLED]) {
      expect(pollRun({ run: run({ status: s }) } as never)).toBeNull();
    }
  });

  it("refreshes while the run is in progress and stops when it finishes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const b = backend();
    renderApp(b, base);
    await screen.findByText("running", { selector: "h1 .badge" });
    const first = b.getRun.mock.calls.length;

    await act(() => vi.advanceTimersByTimeAsync(5100));
    await waitFor(() => expect(b.getRun.mock.calls.length).toBeGreaterThan(first));

    b.runs[0].status = RunStatus.SUCCEEDED;
    await act(() => vi.advanceTimersByTimeAsync(5100));
    expect(await screen.findByText("succeeded", { selector: "h1 .badge" })).toBeInTheDocument();
    const settled = b.getRun.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(20_000));
    expect(b.getRun.mock.calls.length).toBe(settled);
  });
});

describe("task states that are not an attempt's own", () => {
  // Both read the page as it is now, so they go inside waitFor.
  const graphLine = (name: string) => within(screen.getByRole("list", { name: "Tasks" })).getByRole("link", { name }).closest("li");
  const gridBadge = (task: string) => {
    const row = within(screen.getByRole("table", { name: "Task grid" })).getByRole("link", { name: task }).closest("tr")!;
    return within(row).getAllByText(/./, { selector: ".badge" })[0];
  };
  const finished = timestampFromMs(t0 + 60_000);

  it("says upstream failed for the tasks below a failed task on a failed run", async () => {
    const b = backend({ runs: [run({ status: RunStatus.FAILED, finishedAt: finished })], taskRuns: [taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom")] });
    const view = renderApp(b, base);
    await waitFor(() => expect(graphLine("summarize")).toHaveTextContent("upstream failed"));
    expect(graphLine("publish")).toHaveTextContent("upstream failed");
    view.unmount();
    renderApp(b, `${base}?pane=grid`);
    await waitFor(() => expect(gridBadge("summarize")).toHaveTextContent("upstream failed"));
  });

  it("says did not run for a task that never ran on a cancelled run", async () => {
    const b = backend({
      runs: [run({ status: RunStatus.CANCELLED, finishedAt: finished })],
      taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("summarize", 1, TaskRunStatus.CANCELLED, 5, 6)],
    });
    renderApp(b, base);
    await waitFor(() => expect(graphLine("publish")).toHaveTextContent("did not run"));
  });

  it("says did not run for the skip row a cancelled run's shutdown wrote, in the graph and the task header", async () => {
    const skipped = { ...taskRun("publish", 1, TaskRunStatus.SKIPPED, 6), startedAt: undefined };
    const b = backend({
      runs: [run({ status: RunStatus.CANCELLED, finishedAt: finished })],
      taskRuns: [taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("summarize", 1, TaskRunStatus.CANCELLED, 5, 6), skipped],
    });
    const view = renderApp(b, base);
    await waitFor(() => expect(graphLine("publish")).toHaveTextContent("did not run"));
    view.unmount();
    renderApp(b, `${base}/tasks/publish`);
    const pane = await screen.findByRole("region", { name: "Task details" });
    await waitFor(() => expect(within(pane).getByText("did not run", { selector: "h1 .badge" })).toBeInTheDocument());
  });

  it("titles a task with no attempt on a finished run with its state", async () => {
    const b = backend({ runs: [run({ status: RunStatus.FAILED, finishedAt: finished })], taskRuns: [taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom")] });
    renderApp(b, `${base}/tasks/summarize`);
    const pane = await screen.findByRole("region", { name: "Task details" });
    await waitFor(() => expect(within(pane).getByText("upstream failed", { selector: "h1 .badge" })).toBeInTheDocument());
  });

  it("says retrying while a failed attempt waits for its retry, and keeps each attempt's own outcome", async () => {
    // fetch allows 3 attempts (specJSON); the run goes on.
    const b = backend({ taskRuns: [taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "boom")] });
    const view = renderApp(b, base);
    await waitFor(() => expect(graphLine("fetch")).toHaveTextContent("retrying"));
    const table = await within(await runPane()).findByRole("table", { name: "Task runs" });
    expect(within(table).getByText("retrying", { selector: ".badge" })).toBeInTheDocument();
    view.unmount();

    const grid = renderApp(b, `${base}?pane=grid`);
    await waitFor(() => expect(gridBadge("fetch")).toHaveTextContent("retrying"));
    expect(screen.getByRole("link", { name: "fetch attempt 1: failed" })).toBeInTheDocument();
    grid.unmount();

    const gantt = renderApp(b, `${base}?pane=gantt`);
    expect(within(await screen.findByRole("table", { name: "Timeline of attempts" })).getByLabelText(/^fetch attempt 1: failed/)).toBeInTheDocument();
    gantt.unmount();

    renderApp(b, `${base}/tasks/fetch`);
    const pane = await screen.findByRole("region", { name: "Task details" });
    await waitFor(() => expect(within(pane).getByText("retrying", { selector: "h1 .badge" })).toBeInTheDocument());
  });
});

describe("hand-rolled tables", () => {
  const headLikeDataTable = (h: HTMLElement) => {
    expect(getComputedStyle(h).fontSize).toBe("12px");
    expect(getComputedStyle(h).fontWeight).toBe("600");
    expect(getComputedStyle(h).backgroundColor).toBe(rgb(rootToken("--chakra-colors-bg-subtle")));
  };

  it("heads the Task runs table like DataTable and right-aligns Duration and Attempt", async () => {
    renderApp(backend(), base);
    const table = await within(await runPane()).findByRole("table", { name: "Task runs" });
    for (const name of ["Task ID", "Duration", "Attempt"]) headLikeDataTable(within(table).getByRole("columnheader", { name }));
    for (const name of ["Duration", "Attempt"]) {
      expect(getComputedStyle(within(table).getByRole("columnheader", { name })).textAlign).toBe("right");
    }
    const fetch = within(table).getByRole("link", { name: "fetch" }).closest("tr")!;
    const cells = within(fetch).getAllByRole("cell");
    expect(getComputedStyle(cells[4]).textAlign).toBe("right");
    expect(getComputedStyle(cells[5]).textAlign).toBe("right");
  });

  it("heads the run's task grid like DataTable", async () => {
    renderApp(backend(), `${base}?pane=grid`);
    const grid = await screen.findByRole("table", { name: "Task grid" });
    for (const name of ["Task", "State", "Attempts"]) headLikeDataTable(within(grid).getByRole("columnheader", { name }));
  });
});
