import { create, type JsonObject } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { EventWaits } from "./EventWaits";
import { formatTime } from "./format";
import { EventWaitStatus, TaskRunSchema, TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { approval, backend, eventWait, renderApp, t0, taskRun, version } from "./test/backend";
import { renderApp as renderUI } from "./test/render";

const runID = "11111111-2222-3333-4444-555555555555";

const eventSpec: JsonObject = {
  tasks: [
    { id: "review", kind: "TASK_KIND_APPROVAL", config: { message: "Publish?" } },
    { id: "close", kind: "TASK_KIND_EVENT", config: { name: "month_end_close", timeout: "10h" } },
  ],
  edges: [],
};

describe("EventWaits", () => {
  it("reads the waiting text exactly", () => {
    const w = eventWait("close");
    renderUI(<EventWaits waits={[w]} />);
    const group = screen.getByRole("group", { name: "Event close" });
    expect(within(group).getByText(`waiting for event month_end_close since ${formatTime(w.startedAt)}, times out at ${formatTime(w.deadline)}`)).toBeInTheDocument();
  });

  it.each([
    [EventWaitStatus.RECEIVED, (w: ReturnType<typeof eventWait>) => `received ${formatTime(w.receivedAt)}`],
    [EventWaitStatus.TIMED_OUT, (w: ReturnType<typeof eventWait>) => `not received; timed out ${formatTime(w.deadline)}`],
    [EventWaitStatus.CANCELLED, () => "cancelled"],
  ])("reads a settled wait (status %s)", (status, want) => {
    const w = eventWait("close", { status, receivedAt: timestampFromMs(t0 + 60_000), eventId: "evt-1" });
    renderUI(<EventWaits waits={[w]} />);
    expect(screen.getByText(want(w), { selector: "p" })).toBeInTheDocument();
    expect(screen.queryByText(/waiting for event/)).not.toBeInTheDocument();
  });

  it("renders nothing for no waits", () => {
    renderUI(<EventWaits waits={[]} />);
    expect(screen.queryByRole("group")).not.toBeInTheDocument();
  });
});

describe("event waits on the run page", () => {
  const waiting = () =>
    backend({
      versions: [version("digest", 2, eventSpec)],
      taskRuns: [taskRun("review", 1, TaskRunStatus.WAITING, 5), taskRun("close", 1, TaskRunStatus.WAITING, 6)],
      approvals: [],
      eventWaits: [eventWait("close")],
    });

  it("labels an approval task and an event task each by what it waits for", async () => {
    const b = waiting();
    b.approvals = [approval("review")];
    renderApp(b, `/runs/${runID}?tab=events`);
    expect(await screen.findByRole("group", { name: "Event close" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Approval review" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Events", selected: true })).toBeInTheDocument();
  });

  it("labels the graph tasks by what they wait for", async () => {
    const b = waiting();
    b.approvals = [approval("review")];
    renderApp(b, `/runs/${runID}/graph`);
    const graph = await screen.findAllByText("waiting for event");
    expect(graph.length).toBeGreaterThan(0);
    expect(screen.getAllByText("waiting for approval").length).toBeGreaterThan(0);
  });

  it("labels the task page of an event task", async () => {
    renderApp(waiting(), `/runs/${runID}/tasks/close`);
    expect(await screen.findByRole("heading", { level: 1, name: /^close.*waiting for event/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Send event" })).toBeInTheDocument();
  });

  it("keeps the body out of the Events section and shows it redacted in the outputs", async () => {
    const done = create(TaskRunSchema, {
      ...taskRun("close", 1, TaskRunStatus.SUCCEEDED, 6, 40),
      outputs: { event_id: "evt-1", body: { period: "2026-11", api_token: "s3cret-value", note: "visible-body-text" } },
    });
    const b = backend({
      versions: [version("digest", 2, eventSpec)],
      taskRuns: [done],
      eventWaits: [eventWait("close", { status: EventWaitStatus.RECEIVED, receivedAt: timestampFromMs(t0 + 40_000), eventId: "evt-1" })],
    });
    renderApp(b, `/runs/${runID}?tab=events`);
    const group = await screen.findByRole("group", { name: "Event close" });
    expect(within(group).queryByText(/visible-body-text|s3cret-value|2026-11/)).not.toBeInTheDocument();
    expect(within(group).getByText(/^received /)).toBeInTheDocument();

    renderApp(b, `/runs/${runID}/tasks/close`);
    await userEvent.click(await screen.findByRole("tab", { name: "Inputs and outputs" }));
    expect(await screen.findAllByText(/visible-body-text/)).not.toHaveLength(0);
    expect(screen.queryByText(/s3cret-value/)).not.toBeInTheDocument();
  });
});
