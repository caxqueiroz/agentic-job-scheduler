import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { FailureClass, LlmSummaryStatus, RunStatus, RunTrigger, TaskLogSchema } from "./gen/ajs/v1/run_pb";
import { Scope } from "./gen/ajs/v1/token_pb";
import { redactText } from "./redact";
import { approval, backend, eventWait, failedRunBackend, renderApp, run, taskRun } from "./test/backend";
import { unknownIcon } from "./test/icons";
import { TaskRunStatus } from "./gen/ajs/v1/run_pb";

afterEach(() => {
  vi.restoreAllMocks();
});

const runID = "11111111-2222-3333-4444-555555555555";

describe("failure view", () => {
  it("leads a failed run's page with the explanation, links and redacted evidence", async () => {
    const b = failedRunBackend();
    renderApp(b, `/runs/${runID}`);
    const view = await screen.findByRole("region", { name: "Failure explanation" });
    expect(await within(view).findByText(/classified as rate limit/)).toBeInTheDocument();
    const classBadges = within(view).getAllByText("rate limit", { selector: ".badge" });
    expect(classBadges.length).toBeGreaterThan(0);
    for (const badge of classBadges) {
      expect(badge.querySelector("svg")?.innerHTML).not.toBe(unknownIcon);
    }
    // It comes before the tabs.
    const tabs = screen.getByRole("tablist");
    expect(view.compareDocumentPosition(tabs) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Links to the failed task and its logs, and the path to it.
    const taskLinks = within(view).getAllByRole("link", { name: "summarize" });
    expect(taskLinks[0]).toHaveAttribute("href", `/runs/${runID}/tasks/summarize`);
    expect(within(view).getByRole("link", { name: "Logs" })).toHaveAttribute("href", `/runs/${runID}/tasks/summarize#logs`);
    expect(within(view).getByRole("link", { name: "fetch" })).toHaveAttribute("href", `/runs/${runID}/tasks/fetch`);

    expect(within(view).getByRole("list", { name: "Next steps" })).toHaveTextContent("rate limit window");
    const history = within(view).getByRole("table", { name: "Retry history" });
    expect(history.querySelectorAll("tbody tr")).toHaveLength(2);
    // Finish times read YYYY-MM-DD HH:mm:ss in local time, UTC on hover.
    for (const t of history.querySelectorAll("tbody time")) {
      expect(t.textContent).toMatch(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$/);
      expect(t).toHaveAttribute("title", expect.stringContaining("UTC"));
    }
    expect(history.querySelectorAll("tbody time").length).toBeGreaterThan(0);
    expect(within(view).getByLabelText("Last log lines")).toHaveTextContent("calling the provider");
    expect(view).not.toHaveTextContent("should-not-show");
    expect(view).toHaveTextContent('"api_key": "••••"');
    expect(within(view).queryByLabelText("Model summary")).not.toBeInTheDocument();
    expect(b.explainFailure).toHaveBeenCalledWith(expect.objectContaining({ runId: runID, includeLlmSummary: true }));
  });

  it("shows the model summary when the server made one", async () => {
    const b = failedRunBackend();
    b.explanation!.llmSummary = "The provider rate limited summarize.";
    b.explanation!.llmSummaryStatus = LlmSummaryStatus.OK;
    renderApp(b, `/runs/${runID}`);
    expect(await screen.findByLabelText("Model summary")).toHaveTextContent("The provider rate limited summarize.");
  });

  it("retries the whole run and opens the new run", async () => {
    const b = failedRunBackend();
    renderApp(b, `/runs/${runID}`);
    await userEvent.click(await screen.findByRole("button", { name: "Retry run" }));
    await waitFor(() =>
      expect(b.retryRun).toHaveBeenCalledWith(expect.objectContaining({ runId: runID, fromTaskId: "", trigger: RunTrigger.MANUAL })),
    );
    const note = (await screen.findByText("Retry of", { selector: "dt" })).nextSibling as HTMLElement;
    expect(within(note).getByRole("link", { name: runID.slice(0, 8) })).toHaveAttribute("href", `/runs/${runID}`);
    expect(note).not.toHaveTextContent("from");
  });

  it("retries from the failed task", async () => {
    const b = failedRunBackend();
    renderApp(b, `/runs/${runID}`);
    await userEvent.click(await screen.findByRole("button", { name: "Retry from summarize" }));
    await waitFor(() => expect(b.retryRun).toHaveBeenCalledWith(expect.objectContaining({ runId: runID, fromTaskId: "summarize" })));
    expect((await screen.findByText("Retry of", { selector: "dt" })).nextSibling).toHaveTextContent("from summarize");
  });

  it("shows why a retry was refused", async () => {
    const b = failedRunBackend({
      retryError: new ConnectError("the run's history is no longer available; use Retry run", Code.FailedPrecondition),
    });
    renderApp(b, `/runs/${runID}`);
    await userEvent.click(await screen.findByRole("button", { name: "Retry from summarize" }));
    expect(await screen.findByText(/history is no longer available/)).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Failure explanation" })).toBeInTheDocument();
  });

  it("hides the retry buttons without scope run", async () => {
    renderApp(failedRunBackend({ scopes: [Scope.READ] }), `/runs/${runID}`);
    await screen.findByText(/classified as rate limit/);
    expect(screen.queryByRole("button", { name: "Retry from summarize" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry run" })).toBeDisabled();
  });

  it("is not shown for a run that did not fail", async () => {
    const b = backend({ runs: [run({ status: RunStatus.SUCCEEDED })] });
    renderApp(b, `/runs/${runID}`);
    await screen.findByText("succeeded", { selector: "h1 .badge" });
    expect(screen.queryByRole("region", { name: "Failure explanation" })).not.toBeInTheDocument();
    expect(b.explainFailure).not.toHaveBeenCalled();
  });

  it("labels a waiting attempt with what it waits for", async () => {
    const b = failedRunBackend({ eventWaits: [eventWait("summarize")], approvals: [approval("fetch")] });
    b.explanation!.failedTask!.history = [
      taskRun("summarize", 1, TaskRunStatus.WAITING, 5),
      taskRun("fetch", 1, TaskRunStatus.WAITING, 5),
    ];
    renderApp(b, `/runs/${runID}`);
    const table = await screen.findByRole("table", { name: "Retry history" });
    expect(within(table).getByText("waiting for event", { selector: ".badge" })).toBeInTheDocument();
    expect(within(table).getByText("waiting for approval", { selector: ".badge" })).toBeInTheDocument();
  });

  it("names other failed tasks with their class", async () => {
    const b = failedRunBackend();
    b.explanation!.otherFailedTasks = [
      { ...b.explanation!.failedTask!, taskRowId: "publish", taskId: "publish", classification: FailureClass.TOOL_ERROR },
    ];
    renderApp(b, `/runs/${runID}`);
    expect(await screen.findByText(/Other failed tasks/)).toBeInTheDocument();
    expect(screen.getByText("(tool error)")).toBeInTheDocument();
  });
});

describe("task logs and reuse", () => {
  it("shows a task's stored log lines, redacted, under #logs", async () => {
    const b = failedRunBackend({
      logs: [
        create(TaskLogSchema, { taskId: "summarize", taskRowId: "summarize", attempt: 2, line: { seq: 0n, message: "token=should-not-show here" } }),
      ],
    });
    renderApp(b, `/runs/${runID}/tasks/summarize`);
    const logs = await screen.findByRole("log", { name: "Task logs" });
    expect(await within(logs).findByText("token=•••• here")).toBeInTheDocument();
    expect(logs).toHaveTextContent("summarize #2");
    expect(logs).not.toHaveTextContent("should-not-show");
    expect(logs.closest("section")).toHaveAttribute("id", "logs");
  });

  it("reads every page of log lines, through the last attempt", async () => {
    const lines = Array.from({ length: 1203 }, (_, i) =>
      create(TaskLogSchema, {
        taskId: "summarize",
        taskRowId: "summarize",
        attempt: i < 600 ? 1 : 2,
        line: { seq: BigInt(i), message: i === 1202 ? "final failure evidence" : `line ${i}` },
      }),
    );
    const b = failedRunBackend({ logs: lines });
    renderApp(b, `/runs/${runID}/tasks/summarize`);
    const logs = await screen.findByRole("log", { name: "Task logs" });
    expect(await within(logs).findByText("final failure evidence")).toBeInTheDocument();
    expect(within(logs).getAllByText(/^line \d+$/)).toHaveLength(1202);
    // 1203 lines at 500 per page: three pages, following the tokens.
    expect(b.listTaskLogs).toHaveBeenCalledTimes(3);
  });

  it("marks reused attempts", async () => {
    const reused = taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 0);
    reused.reusedFromRunId = "00000000-0000-4000-8000-0000000000aa";
    renderApp(backend({ taskRuns: [reused] }), `/runs/${runID}/tasks/fetch`);
    await userEvent.click(await screen.findByRole("tab", { name: "Attempts" }));
    const badge = await screen.findByText("reused");
    expect(badge.closest("a")).toHaveAttribute("href", "/runs/00000000-0000-4000-8000-0000000000aa");
    expect(badge.querySelector("svg")?.innerHTML).not.toBe(unknownIcon);
  });
});

describe("redactText", () => {
  it.each([
    ["Authorization: Bearer abcdefghijkl", "Authorization: ••••"],
    ["password=hunter2 host=db", "password=•••• host=db"],
    ["key ajs_abcdefgh12345678 used", "key •••• used"],
    ["plain text (HTTP 500)", "plain text (HTTP 500)"],
  ])("%s", (input, want) => {
    expect(redactText(input)).toBe(want);
  });
});
