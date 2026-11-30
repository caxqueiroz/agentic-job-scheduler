import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { RunStatus, TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { backend, gridRow, renderPage, runBrief, taskCell } from "../../test/backend";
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

  it("links each run header and cell to its page", async () => {
    at(backend({ taskGrid: data }));
    const cell = await screen.findByRole("link", { name: /^fetch · succeeded · 2 attempts/ });
    expect(cell).toHaveAttribute("href", "/runs/run-2/tasks/fetch");
    expect(cell).toHaveAttribute("title", cell.getAttribute("aria-label"));
    const headers = screen.getAllByRole("link", { name: /^Run run-/ });
    expect(headers.map((h) => h.getAttribute("href"))).toEqual(["/runs/run-1", "/runs/run-2"]);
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

  it("requests 25 runs, and 50 after choosing it", async () => {
    const b = backend({ taskGrid: data });
    at(b);
    await screen.findAllByRole("rowheader");
    expect(b.getTaskGrid.mock.calls[0][0]).toMatchObject({ jobName: "digest", runs: 25 });
    expect(screen.getByText("search []")).toBeInTheDocument();
    await userEvent.selectOptions(screen.getByLabelText("Runs shown"), "50");
    expect(await screen.findByText("search [?runs=50]")).toBeInTheDocument();
    await screen.findAllByRole("rowheader");
    expect(b.getTaskGrid.mock.calls.at(-1)?.[0]).toMatchObject({ runs: 50 });
  });

  it("reads ?runs=100", async () => {
    const b = backend({ taskGrid: data });
    at(b, "/jobs/digest/grid?runs=100");
    await screen.findAllByRole("rowheader");
    expect(b.getTaskGrid.mock.calls[0][0]).toMatchObject({ runs: 100 });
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
