import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RunStatus, RunTrigger } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, failedRunBackend, renderApp, run, t0 } from "../../test/backend";
import { pollRun, runRefreshMs } from "./useRun";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const runID = "11111111-2222-3333-4444-555555555555";
const tabs = ["Grid", "Graph", "Gantt", "Details"];

describe("run page shell", () => {
  it("redirects /runs/:id to the grid tab, keeping the query", async () => {
    renderApp(backend(), `/runs/${runID}?x=1`);
    const nav = await screen.findByRole("navigation", { name: "Run pages" });
    const grid = within(nav).getByRole("link", { name: "Grid" });
    expect(grid).toHaveAttribute("aria-current", "page");
    expect(grid).toHaveAttribute("href", `/runs/${runID}/grid?x=1`);
  });

  it("lists the four tabs in order and marks the active one", async () => {
    renderApp(backend(), `/runs/${runID}/gantt`);
    const nav = await screen.findByRole("navigation", { name: "Run pages" });
    const links = within(nav).getAllByRole("link");
    expect(links.map((l) => l.textContent)).toEqual(tabs);
    expect(links.filter((l) => l.getAttribute("aria-current") === "page").map((l) => l.textContent)).toEqual(["Gantt"]);
  });

  it("redirects /runs/:id/tasks/:taskId to the grid with the task panel open", async () => {
    renderApp(backend(), `/runs/${runID}/tasks/fetch`);
    const panel = await screen.findByRole("dialog");
    expect(await within(panel).findByRole("heading", { name: /Task\s+fetch/ })).toBeInTheDocument();
  });

  it("keeps ?task and &attempt in the tab links and closes the panel with its button", async () => {
    renderApp(backend(), `/runs/${runID}/grid?task=fetch&attempt=2`);
    const panel = await screen.findByRole("dialog");
    const nav = screen.getByRole("navigation", { name: "Run pages", hidden: true });
    expect(within(nav).getByRole("link", { name: "Graph", hidden: true })).toHaveAttribute(
      "href",
      `/runs/${runID}/graph?task=fetch&attempt=2`,
    );
    await userEvent.click(within(panel).getByRole("button", { name: "Close task panel" }));
    // The URL no longer names a task (the drawer's exit animation does not finish in jsdom).
    await waitFor(() =>
      expect(within(nav).getByRole("link", { name: "Graph", hidden: true })).toHaveAttribute("href", `/runs/${runID}/graph`),
    );
  });

  it("opens no panel without ?task", async () => {
    renderApp(backend(), `/runs/${runID}/grid`);
    await screen.findByRole("navigation", { name: "Run pages" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("shows the crumbs with a link to the job", async () => {
    renderApp(backend(), `/runs/${runID}/grid`);
    expect(await screen.findByRole("link", { name: "digest" })).toHaveAttribute("href", "/jobs/digest");
    const crumbs = screen.getByRole("navigation", { name: "breadcrumb" });
    expect(within(crumbs).getByText("Job")).toBeInTheDocument();
    expect(within(crumbs).getByText("Run")).toBeInTheDocument();
    expect(within(crumbs).getByRole("link", { name: runID.slice(0, 8) })).toHaveAttribute("href", `/runs/${runID}`);
  });

  it("shows page not found for an unknown view", async () => {
    renderApp(backend(), `/runs/${runID}/nope`);
    expect(await screen.findByText("Page not found.")).toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Run pages" })).not.toBeInTheDocument();
  });

  it("opens a tab as its own page", async () => {
    renderApp(backend(), `/runs/${runID}/grid`);
    const nav = await screen.findByRole("navigation", { name: "Run pages" });
    await userEvent.click(within(nav).getByRole("link", { name: "Details" }));
    expect(await screen.findByRole("heading", { name: "Summary" })).toBeInTheDocument();
    expect(within(nav).getByRole("link", { name: "Details" })).toHaveAttribute("aria-current", "page");
  });
});

describe("run header", () => {
  it("shows the status, the job and version, the trigger and the times", async () => {
    renderApp(backend(), `/runs/${runID}/grid`);
    expect(await screen.findByText("running", { selector: "h1 .badge" })).toBeInTheDocument();
    const header = screen.getByRole("region", { name: "Run summary" });
    expect(within(header).getByRole("link", { name: "digest v2" })).toHaveAttribute("href", "/jobs/digest?version=2");
    expect(within(header).getByText("manual")).toBeInTheDocument();
    expect(within(header).getByText("11111111")).toBeInTheDocument();
    const created = within(header).getByText("Created").nextElementSibling as HTMLElement;
    expect(created.tagName).toBe("TIME");
    expect(created).toHaveAttribute("title", "2026-01-02 09:00 UTC");
    expect(within(header).getByText("Finished").parentElement).toHaveTextContent("Finished —");
  });

  it("copies the run ID", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    renderApp(backend(), `/runs/${runID}/grid`);
    await userEvent.click(await screen.findByRole("button", { name: "Copy run ID" }));
    expect(writeText).toHaveBeenCalledWith(runID);
    vi.unstubAllGlobals();
  });

  it("shows Late by on a late run and nothing on an on-time run", async () => {
    vi.spyOn(Date, "now").mockReturnValue(t0 + 125 * 60_000);
    renderApp(backend({ runs: [run({ lateAt: timestampFromMs(t0) })] }), `/runs/${runID}/grid`);
    expect(await screen.findByText("Late by 2 h 5 min")).toBeInTheDocument();
  });

  it("shows no late badge when the run is on time", async () => {
    renderApp(backend(), `/runs/${runID}/grid`);
    await screen.findByText("running", { selector: "h1 .badge" });
    expect(screen.queryByText(/Late by/)).not.toBeInTheDocument();
  });

  it("links to the run this one retries", async () => {
    const retryOf = "1a2b3c4d-2222-3333-4444-555555555555";
    renderApp(backend({ runs: [run({ retryOfRunId: retryOf })] }), `/runs/${runID}/grid`);
    const link = await screen.findByRole("link", { name: "1a2b3c4d" });
    expect(link).toHaveAttribute("href", `/runs/${retryOf}`);
    expect(link.parentElement).toHaveTextContent("Retry of 1a2b3c4d");
  });

  it("cancels a running run after confirmation, then reloads", async () => {
    const b = backend();
    vi.spyOn(window, "confirm").mockReturnValue(true);
    renderApp(b, `/runs/${runID}/grid`);
    expect(screen.queryByText(/Needs a token/)).not.toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(b.cancelRun).toHaveBeenCalledWith(runID));
    expect(await screen.findByText("cancelling", { selector: "h1 .badge" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
  });

  it("does not cancel when the confirmation is declined", async () => {
    const b = backend();
    vi.spyOn(window, "confirm").mockReturnValue(false);
    renderApp(b, `/runs/${runID}/grid`);
    await userEvent.click(await screen.findByRole("button", { name: "Cancel" }));
    expect(b.cancelRun).not.toHaveBeenCalled();
  });

  it("disables Retry run on a running run and Cancel on a finished one", async () => {
    renderApp(backend(), `/runs/${runID}/grid`);
    expect(await screen.findByRole("button", { name: "Retry run" })).toBeDisabled();
  });

  it("disables Cancel on a finished run", async () => {
    renderApp(backend({ runs: [run({ status: RunStatus.SUCCEEDED })] }), `/runs/${runID}/grid`);
    expect(await screen.findByRole("button", { name: "Cancel" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Retry run" })).toBeDisabled();
  });

  it("retries a failed run with a manual trigger and opens the new run", async () => {
    const b = failedRunBackend();
    renderApp(b, `/runs/${runID}/grid`);
    await userEvent.click(await screen.findByRole("button", { name: "Retry run" }));
    await waitFor(() => expect(b.retryRun).toHaveBeenCalledTimes(1));
    expect(b.retryRun.mock.calls[0][0]).toMatchObject({ runId: runID, trigger: RunTrigger.MANUAL });
    expect(await screen.findByText("99999999")).toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "11111111" })).toHaveAttribute("href", `/runs/${runID}`);
  });

  it("shows the failure explanation of a failed run with one Retry run button", async () => {
    renderApp(failedRunBackend(), `/runs/${runID}/grid`);
    const view = await screen.findByRole("region", { name: "Failure explanation" });
    expect(await within(view).findByRole("button", { name: "Retry from failed task" })).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Retry run" })).toHaveLength(1);
  });

  it.each([
    ["a running run", backend({ scopes: [Scope.READ] })],
    ["a failed run", failedRunBackend({ scopes: [Scope.READ] })],
  ])("disables Cancel and Retry run with a read-only token on %s", async (_name, b) => {
    renderApp(b, `/runs/${runID}/grid`);
    const cancel = await screen.findByRole("button", { name: "Cancel" });
    const retry = screen.getByRole("button", { name: "Retry run" });
    expect(cancel).toBeDisabled();
    expect(retry).toBeDisabled();
    expect(cancel).toHaveAttribute("title", "Needs a token with the run scope");
    expect(retry).toHaveAttribute("title", "Needs a token with the run scope");
    expect(screen.getByText("Needs a token with the run scope")).toBeInTheDocument();
    await userEvent.click(cancel);
    await userEvent.click(retry);
    expect(b.cancelRun).not.toHaveBeenCalled();
    expect(b.retryRun).not.toHaveBeenCalled();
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
    renderApp(b, `/runs/${runID}/grid`);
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
