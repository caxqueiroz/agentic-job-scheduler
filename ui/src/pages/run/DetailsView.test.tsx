import type { JsonObject } from "@bufbuild/protobuf";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { ApprovalStatus, TaskRunStatus, type TaskRun } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { approval, backend, renderApp, run, taskRun, usage, version, type Backend } from "../../test/backend";

const runID = "11111111-2222-3333-4444-555555555555";
const path = `/runs/${runID}?tab=details`;
const eventsPath = `/runs/${runID}?tab=events`;

// details waits for the run's pane and returns the open tab's panel, once
// the run has loaded (its h1 shows the state), so later queries never race
// the GetRun answer. The first wait covers the page's chunk and GetRun, which
// can pass the default 1 s while the whole suite runs, so it has longer.
async function details() {
  const pane = await screen.findByRole("region", { name: "Run details" }, { timeout: 5000 });
  await within(pane).findByText(/./, { selector: "h1 .badge" });
  return within(pane).findByRole("tabpanel");
}

describe("details view", () => {
  it("keeps the spaces and wraps long values in the IDs", async () => {
    const retryOf = "1a2b3c4d-2222-3333-4444-555555555555";
    renderApp(backend({ runs: [run({ retryOfRunId: retryOf, retryFromTaskId: "fetch" })] }), path);
    const panel = await details();
    const value = within(panel).getByText("Retry of", { selector: "dt" }).nextSibling as HTMLElement;
    expect(value.textContent).toBe("1a2b3c4d from task fetch");
    expect(value.style.overflowWrap || getComputedStyle(value).overflowWrap).toBe("anywhere");
    expect(getComputedStyle(value).display).toBe("block");
  });

  it("shows redacted inputs, the IDs and no cost", async () => {
    renderApp(backend(), path);
    const panel = await details();
    expect(within(panel).getByText(/"api_key": "••••"/)).toBeInTheDocument();
    expect(screen.queryByText(/should-not-show/)).not.toBeInTheDocument();
    expect(within(panel).getByText("Workflow", { selector: "dt" }).nextSibling).toHaveTextContent(`run-${runID}`);
    expect(within(panel).getByText("Total cost").nextSibling).toHaveTextContent("none recorded");
    expect(within(panel).getByText("No task recorded token use or cost.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
  });

  it("says when the run has no approvals or event waits", async () => {
    renderApp(backend(), eventsPath);
    const panel = await details();
    expect(within(panel).getByText("This run has no approvals or event waits.")).toBeInTheDocument();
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
    renderApp(b, path);
    const panel = await details();
    expect(await within(panel).findByText("$0.0675 (partial: some calls had no price)", { selector: "dd" })).toBeInTheDocument();
    expect(within(panel).getByText("Tokens", { selector: "dt" }).nextSibling).toHaveTextContent("1,200 in / 300 out");

    const costs = within(panel).getByRole("heading", { name: "Cost by task" }).parentElement!;
    const rows = within(costs).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("summarize");
    expect(rows[0]).toHaveTextContent("stub model-s");
    expect(rows[0]).toHaveTextContent("1,200 in / 300 out");
    expect(rows[0]).toHaveTextContent("$0.0675 (partial");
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
    renderApp(b, eventsPath);
    const group = await screen.findByRole("group", { name: "Approval review" });
    expect(within(group).getByText("Publish the digest?")).toBeInTheDocument();
    expect(within(group).getByText("waiting")).toBeInTheDocument();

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
    renderApp(b, eventsPath);
    const group = await screen.findByRole("group", { name: "Approval review" });
    await userEvent.click(within(group).getByRole("button", { name: "Reject" }));
    expect(b.reject).toHaveBeenCalledWith(runID, "review", "");
    expect(await within(group).findByText("rejected")).toBeInTheDocument();
  });

  it("hides Approve and Reject without the approve scope", async () => {
    const b = approvalBackend({ scopes: [Scope.READ, Scope.RUN] });
    renderApp(b, eventsPath);
    const group = await screen.findByRole("group", { name: "Approval review" });
    expect(within(group).getByText("Deciding needs a token with the approve scope.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
  });

  it("shows no buttons on a decided step", async () => {
    const decided = approval("review", { status: ApprovalStatus.TIMED_OUT });
    renderApp(approvalBackend({ scopes: [Scope.ADMIN], approvals: [decided] }), eventsPath);
    const group = await screen.findByRole("group", { name: "Approval review" });
    expect(within(group).getByText("timed out")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Approve|Reject/ })).not.toBeInTheDocument();
  });

  it("shows the error when a decision fails", async () => {
    const b = approvalBackend({ scopes: [Scope.APPROVE], decideError: "approval is not waiting" });
    renderApp(b, eventsPath);
    const group = await screen.findByRole("group", { name: "Approval review" });
    await userEvent.click(within(group).getByRole("button", { name: "Approve" }));
    expect(await within(group).findByRole("alert")).toHaveTextContent("approval is not waiting");
  });
});
