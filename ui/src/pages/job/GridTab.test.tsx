import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor } from "@testing-library/react";
import { Route, Routes, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { RunStatus, TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { backend, gridRow, renderPage, runBrief, t0, taskCell } from "../../test/backend";
import { GridTab } from "./GridTab";
import { gridPollMs } from "./gridPoll";

function Search() {
  return <p>search [{useLocation().search}]</p>;
}

function at(b: ReturnType<typeof backend>, path = "/jobs/digest/grid") {
  return renderPage(
    b,
    <Routes>
      <Route
        path="/jobs/:name/grid"
        element={
          <>
            <GridTab />
            <Search />
          </>
        }
      />
    </Routes>,
    path,
  );
}

const S = TaskRunStatus;

const data = {
  runs: [runBrief("run-1"), runBrief("run-2")],
  rows: [
    gridRow("fetch", [taskCell(S.SUCCEEDED), taskCell(S.SUCCEEDED, { attempts: 2 })]),
    gridRow("summarise", [taskCell(S.UNSPECIFIED), taskCell(S.FAILED, { attempts: 3, instances: 3 })]),
    gridRow("publish", [taskCell(S.SUCCEEDED), taskCell(S.UNSPECIFIED)]),
  ],
};

describe("GridTab", () => {
  it("lists tasks in the order of the response", async () => {
    at(backend({ taskGrid: data }));
    const rows = await screen.findAllByRole("rowheader");
    expect(rows.map((r) => r.textContent)).toEqual(["fetch", "summarise", "publish"]);
  });

  it("links each square to its task and each duration bar to its run", async () => {
    at(backend({ taskGrid: data }));
    const cell = await screen.findByRole("link", { name: /^fetch · succeeded · 2 attempts/ });
    expect(cell).toHaveAttribute("href", "/runs/run-2/tasks/fetch");
    expect(cell).toHaveAttribute("title", cell.getAttribute("aria-label"));
    const bars = screen.getAllByRole("link", { name: /^Run run-/ });
    expect(bars.map((h) => h.getAttribute("href"))).toEqual(["/runs/run-1", "/runs/run-2"]);
    expect(bars[0]).toHaveAccessibleName("Run run-1 · succeeded · 2026-01-02 06:00:00");
  });

  it("names a square's attempt times as the app's stamps", async () => {
    const cells = [taskCell(S.SUCCEEDED, { startedAt: timestampFromMs(t0), finishedAt: timestampFromMs(t0 + 5_000) })];
    at(backend({ taskGrid: { runs: [runBrief("run-1")], rows: [gridRow("fetch", cells)] } }));
    expect(await screen.findByRole("link", { name: "fetch · succeeded · 1 attempts · 2026-01-02 06:00:00 – 2026-01-02 06:00:05" })).toBeInTheDocument();
  });

  it("draws a 14 px state square per run with the state colour, and a bar per run", async () => {
    at(backend({ taskGrid: data }));
    const cell = await screen.findByRole("link", { name: /^summarise · failed/ });
    const square = cell.querySelector("[data-status]")!;
    expect(square).toHaveAttribute("data-status", "failed");
    expect(getComputedStyle(square).width).toBe("14px");
    expect(square.querySelector("svg")).not.toBeNull();
    const bar = screen.getByRole("link", { name: /^Run run-1/ }).querySelector("[data-status]")!;
    expect(getComputedStyle(bar).width).toBe("6px");
  });

  it("shows the duration axis", async () => {
    at(backend({ taskGrid: data }));
    await screen.findAllByRole("rowheader");
    // runBrief lasts 60 s: the axis reads 0s, 30s and 1m 00s.
    expect(screen.getByText("0s")).toBeInTheDocument();
    expect(screen.getByText("30s")).toBeInTheDocument();
    expect(screen.getByText("1m 00s")).toBeInTheDocument();
  });

  it.each([
    [400, ["400ms", "200ms", "0s"]],
    [3_000, ["3s", "1.5s", "0s"]],
  ])("writes a %d ms axis in ms or tenths of a second, never 0s at every tick", async (ms, ticks) => {
    const runs = [runBrief("run-1", { duration: durationFromMs(ms) }), runBrief("run-2", { duration: durationFromMs(ms / 2) })];
    at(backend({ taskGrid: { ...data, runs } }));
    await screen.findAllByRole("rowheader");
    for (const t of ticks) expect(screen.getByText(t)).toBeInTheDocument();
  });

  it("gives the axis a column of its own, apart from the names, with labels that do not overflow it", async () => {
    at(backend({ taskGrid: data }));
    const names = (await screen.findAllByRole("rowheader"))[0];
    const label = screen.getByText("30s");
    const cell = label.closest("th")!;
    expect(cell).not.toBe(names.closest("th"));
    expect(cell.previousElementSibling).toBe(names.closest("tr")!.parentElement!.previousElementSibling!.querySelector("th"));
    expect(getComputedStyle(label).right).not.toBe("");
    expect(getComputedStyle(cell).width).toBe("40px");
  });

  it("labels a failed fan-out cell with its status and instances", async () => {
    at(backend({ taskGrid: data }));
    const cell = await screen.findByRole("link", { name: /^summarise · failed/ });
    expect(cell.getAttribute("aria-label")).toContain("3 attempts");
    expect(cell.getAttribute("aria-label")).toContain("3 instances");
  });

  it("shows a task that did not run as an empty, unlinked square", async () => {
    at(backend({ taskGrid: data }));
    const cell = await screen.findByLabelText("summarise · did not run");
    expect(cell.closest("a")).toBeNull();
    expect(cell).not.toHaveAttribute("href");
  });

  it("truncates a long task name with an ellipsis and a title", async () => {
    const long = "extract_and_normalise_every_upstream_customer_record_before_load";
    at(backend({ taskGrid: { runs: [runBrief("run-1")], rows: [gridRow(long, [taskCell(S.SUCCEEDED)])] } }));
    const head = await screen.findByRole("rowheader");
    expect(head).toHaveAttribute("title", long);
    const style = getComputedStyle(head);
    expect(style.textOverflow).toBe("ellipsis");
    expect(style.overflow).toBe("hidden");
    expect(style.whiteSpace).toBe("nowrap");
  });

  it("requests 25 runs by default, and reads ?runs=", async () => {
    const b = backend({ taskGrid: data });
    at(b);
    await screen.findAllByRole("rowheader");
    expect(b.getTaskGrid.mock.calls[0][0]).toMatchObject({ jobName: "digest", runs: 25 });
    const b2 = backend({ taskGrid: data });
    at(b2, "/jobs/digest/grid?runs=100");
    await waitFor(() => expect(b2.getTaskGrid).toHaveBeenCalled());
    expect(b2.getTaskGrid.mock.calls[0][0]).toMatchObject({ runs: 100 });
  });

  it("falls back to 25 for a count the menu does not offer", async () => {
    const b = backend({ taskGrid: data });
    at(b, "/jobs/digest/grid?runs=7");
    await screen.findAllByRole("rowheader");
    expect(b.getTaskGrid.mock.calls[0][0]).toMatchObject({ runs: 25 });
  });

  it("shows the empty state", async () => {
    at(backend());
    expect(await screen.findByText("No runs yet.")).toBeInTheDocument();
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("keeps the task column sticky", async () => {
    at(backend({ taskGrid: data }));
    const head = (await screen.findAllByRole("rowheader"))[0];
    expect(getComputedStyle(head).position).toBe("sticky");
  });
});

describe("gridPollMs", () => {
  const grid = (...statuses: RunStatus[]) => ({
    runs: statuses.map((s, i) => runBrief(`r${i}`, { status: s })),
    rows: [],
  });
  it("polls every 5 s while a run is pending or running, else every 30 s", () => {
    expect(gridPollMs(grid(RunStatus.SUCCEEDED, RunStatus.RUNNING) as never)).toBe(5000);
    expect(gridPollMs(grid(RunStatus.PENDING) as never)).toBe(5000);
    expect(gridPollMs(grid(RunStatus.SUCCEEDED, RunStatus.FAILED) as never)).toBe(30_000);
    expect(gridPollMs(undefined)).toBe(30_000);
  });
});
