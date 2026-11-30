import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { RunStatus, TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { backend, renderPage, run, specJSON, t0, taskRun, version } from "../../test/backend";
import { GraphTab } from "./GraphTab";

function show(b: ReturnType<typeof backend>, search = "") {
  return renderPage(
    b,
    <Routes>
      <Route path="/jobs/:name/graph" element={<GraphTab />} />
      <Route path="/runs/:id/tasks/:task" element={<p>task page</p>} />
    </Routes>,
    `/jobs/digest/graph${search}`,
  );
}

const newest = run({
  id: "aaaaaaaa-0000-0000-0000-000000000001",
  status: RunStatus.FAILED,
  createdAt: timestampFromMs(t0 + 60_000),
  finishedAt: timestampFromMs(t0 + 90_000),
});
const older = run({
  id: "bbbbbbbb-0000-0000-0000-000000000002",
  status: RunStatus.SUCCEEDED,
  finishedAt: timestampFromMs(t0 + 30_000),
});

describe("GraphTab", () => {
  it("lists the last 25 runs, defaults to the newest, and colours a failed task", async () => {
    const b = backend({
      runs: [newest, older],
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
        taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 9, "boom"),
      ],
    });
    show(b);
    const select = await screen.findByLabelText("Run");
    await waitFor(() => expect(select).toHaveValue(newest.id));
    expect(b.listRuns.mock.calls[0][0]).toMatchObject({
      jobName: "digest",
      pageSize: 25,
    });
    expect(within(select).getAllByRole("option")).toHaveLength(2);
    expect(within(select).getAllByRole("option")[0]).toHaveTextContent(/^aaaaaaaa · failed · /);
    const list = await screen.findByRole("list", { name: "Tasks" });
    await waitFor(() => expect(within(list).getByText("failed")).toHaveClass("badge"));
    expect(within(list).getByText("succeeded")).toHaveClass("badge");
    expect(b.getRun).toHaveBeenLastCalledWith(newest.id);
  });

  it("rolls attempts up to the latest and fan-out instances to their base task", async () => {
    const b = backend({
      runs: [newest],
      taskRuns: [
        taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5),
        taskRun("fetch", 2, TaskRunStatus.SUCCEEDED, 6, 9),
        taskRun("summarize[0]", 1, TaskRunStatus.SUCCEEDED, 5, 9),
        taskRun("summarize[1]", 1, TaskRunStatus.FAILED, 5, 9),
      ],
    });
    show(b);
    const list = await screen.findByRole("list", { name: "Tasks" });
    await waitFor(() => expect(within(list).getAllByText(/^(succeeded|failed)$/)).toHaveLength(2));
    const items = within(list).getAllByRole("listitem");
    expect(items.find((i) => i.textContent?.startsWith("fetch"))).toHaveTextContent("succeeded");
    expect(items.find((i) => i.textContent?.startsWith("summarize"))).toHaveTextContent("failed");
  });

  it("opens the task of the picked run when its node is clicked", async () => {
    show(backend({ runs: [newest, older] }));
    await waitFor(() => expect(screen.getByLabelText("Run")).toHaveValue(newest.id));
    const node = await screen.findByText("fetch", { selector: "p" });
    fireEvent.click(node);
    expect(await screen.findByText("task page")).toBeInTheDocument();
  });

  it("selects the run named in ?run=", async () => {
    const b = backend({ runs: [newest, older] });
    show(b, `?run=${older.id}`);
    const select = await screen.findByLabelText("Run");
    await waitFor(() => expect(select).toHaveValue(older.id));
    await waitFor(() => expect(b.getRun).toHaveBeenCalledWith(older.id));
    expect(b.getRun).not.toHaveBeenCalledWith(newest.id);
  });

  it("shows the plain graph when the job has no runs", async () => {
    const b = backend({ runs: [] });
    show(b);
    const list = await screen.findByRole("list", { name: "Tasks" });
    expect(list.querySelectorAll(".badge")).toHaveLength(0);
    expect(screen.getByText("No runs yet.")).toBeInTheDocument();
    expect(b.getRun).not.toHaveBeenCalled();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("draws the version a run used, not the selected one, and says so", async () => {
    const v1 = { ...specJSON, tasks: [{ id: "legacy", kind: "TASK_KIND_PYTHON", function: "digest:legacy" }], edges: [] };
    const b = backend({
      versions: [version("digest", 2), version("digest", 1, v1)],
      runs: [run({ id: newest.id, jobVersion: 1, status: RunStatus.FAILED })],
      taskRuns: [taskRun("legacy", 1, TaskRunStatus.FAILED, 0, 5, "boom")],
    });
    show(b);
    const list = await screen.findByRole("list", { name: "Tasks" });
    await waitFor(() => expect(within(list).getByText("failed")).toHaveClass("badge"));
    expect(within(list).getByText("legacy")).toBeInTheDocument();
    expect(within(list).queryByText("summarize")).not.toBeInTheDocument();
    expect(screen.getByText("Version 1 \u2014 the version this run used")).toBeInTheDocument();
  });

  it("shows an error, not Loading forever, when the version cannot be read", async () => {
    const b = backend({ versions: [], runs: [] });
    show(b);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(screen.queryByText("Loading")).not.toBeInTheDocument();
  });

  it("says the graph is unavailable when the spec cannot be read", async () => {
    const b = backend({
      versions: [version("digest", 2, { tasks: "not a list" })],
    });
    show(b);
    expect(
      await screen.findByText("The graph is unavailable: this version's spec could not be read."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Tasks" })).not.toBeInTheDocument();
  });
});
