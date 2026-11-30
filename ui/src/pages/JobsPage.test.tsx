import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { App } from "../App";
import { JobSummarySchema, RunBriefSchema, type JobSummary } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { backend, transportFor, validToken, type Backend } from "../test/backend";
import { renderApp as renderWithProviders } from "../test/render";

const hour = 3_600_000;
const minute = 60_000;

function Probe() {
  const l = useLocation();
  return <output data-testid="url">{l.pathname + l.search}</output>;
}

function open(b: Backend, path = "/jobs") {
  sessionStorage.setItem("ajs.token", validToken);
  return renderWithProviders(
    <>
      <App makeTransport={transportFor(b)} />
      <Probe />
    </>,
    { initialEntries: [path] },
  );
}

const url = () => screen.getByTestId("url").textContent;

const runID = (n: number) => `aaaaaaaa-0000-0000-0000-00000000000${n}`;

function brief(id: string, status: RunStatus, seconds = 60) {
  return create(RunBriefSchema, {
    id,
    status,
    createdAt: timestampFromMs(Date.now() - hour),
    duration: { seconds: BigInt(seconds), nanos: 0 },
  });
}

function summary(name: string, over: Partial<Omit<JobSummary, "$typeName" | "$unknown">> = {}): JobSummary {
  return create(JobSummarySchema, { name, ...over });
}

function sched(over: { paused?: boolean; description?: string } = {}) {
  return create(JobScheduleSchema, {
    cron: "30 22 * * *",
    timezone: "America/Sao_Paulo",
    description: over.description ?? "Every day at 22:30",
    paused: over.paused ?? false,
  });
}

// threeJobs: nightly has runs, weekly a schedule, idle nothing.
function threeJobs(): JobSummary[] {
  return [
    summary("nightly", {
      schedule: sched(),
      nextRunAt: timestampFromMs(Date.now() + 3 * hour + 5 * minute),
      recentRuns: [brief(runID(1), RunStatus.SUCCEEDED), brief(runID(2), RunStatus.FAILED)],
      succeeded: 23,
      failed: 2,
      cancelled: 1,
    }),
    summary("weekly", { schedule: sched({ description: "Every Monday at 08:00" }), nextRunAt: timestampFromMs(Date.now() + 26 * hour) }),
    summary("idle"),
  ];
}

const row = (name: string) => screen.getByRole("link", { name }).closest("tr") as HTMLElement;

describe("JobsPage", () => {
  it("shows schedule in words, next run, latest status, bars and success rate", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    const n = row("nightly");
    expect(within(n).getByText("Every day at 22:30")).toBeInTheDocument();
    const next = within(n).getByText(/^in 3h/);
    expect(next.getAttribute("title")).toMatch(/UTC/);
    expect(next.getAttribute("title")).toContain("America/Sao_Paulo");
    expect(within(n).getByText("succeeded")).toBeInTheDocument();
    expect(within(n).getAllByRole("listitem")).toHaveLength(2);
    const rate = within(n).getByText("92% · 23 of 25");
    expect(rate.getAttribute("title")).toContain("1 cancelled");
    expect(within(row("weekly")).getByText("Every Monday at 08:00")).toBeInTheDocument();
    expect(within(row("nightly")).getByRole("link", { name: "nightly" })).toHaveAttribute("href", "/jobs/nightly");
  });

  it("job with no runs shows No runs yet and a dash for success", async () => {
    open(backend({ jobSummaries: [summary("idle")] }));
    await screen.findByRole("link", { name: "idle" });
    const r = row("idle");
    expect(within(r).getByText("No runs yet")).toBeInTheDocument();
    // Schedule, Next run, Latest, Success and Active all show a dash.
    expect(within(r).getAllByText("—")).toHaveLength(5);
  });

  it("shows a Paused badge for a paused schedule", async () => {
    open(backend({ jobSummaries: [summary("p", { schedule: sched({ paused: true }) })] }));
    const r = (await screen.findByRole("link", { name: "p" })).closest("tr") as HTMLElement;
    expect(within(r).getByText("Paused")).toBeInTheDocument();
  });

  it("typing a name filters through the URL", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ nameContains: "", pageSize: 500 }));
    await userEvent.type(screen.getByLabelText("Search"), "night");
    await waitFor(() => expect(url()).toBe("/jobs?q=night"));
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ nameContains: "night" })));
    await waitFor(() => expect(screen.queryByRole("link", { name: "weekly" })).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "nightly" })).toBeInTheDocument();
  });

  it("status and scheduled filters go to the request and the URL", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.selectOptions(screen.getByLabelText("Latest status"), "failed");
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ latestStatuses: [RunStatus.FAILED] })));
    await userEvent.click(screen.getByRole("checkbox", { name: "Scheduled only" }));
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ hasSchedule: true })));
    expect(url()).toBe("/jobs?status=failed&scheduled=1");
  });

  it("opening /jobs?status=failed&scheduled=1 restores the filters", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b, "/jobs?status=failed&scheduled=1");
    await waitFor(() =>
      expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ latestStatuses: [RunStatus.FAILED], hasSchedule: true })),
    );
    expect(screen.getByLabelText("Latest status")).toHaveValue("failed");
    expect(screen.getByRole("checkbox", { name: "Scheduled only" })).toBeChecked();
  });

  it("clicking a run bar opens the run", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.click(within(row("nightly")).getByRole("link", { name: /Succeeded/ }));
    await waitFor(() => expect(url()).toBe(`/runs/${runID(1)}`));
  });

  it("pause toggle calls PauseSchedule and reloads", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    const calls = b.listJobSummaries.mock.calls.length;
    const sw = within(row("nightly")).getByRole("checkbox", { name: "Active" });
    expect(sw).toBeChecked();
    await userEvent.click(sw);
    await waitFor(() => expect(b.pauseSchedule).toHaveBeenCalledWith("nightly", ""));
    await waitFor(() => expect(b.listJobSummaries.mock.calls.length).toBeGreaterThan(calls));
    await waitFor(() => expect(within(row("nightly")).getByRole("checkbox", { name: "Active" })).not.toBeChecked());
    expect(within(row("nightly")).getByText("Paused")).toBeInTheDocument();
  });

  it("resume calls ResumeSchedule", async () => {
    const b = backend({ jobSummaries: [summary("p", { schedule: sched({ paused: true }) })] });
    open(b);
    await screen.findByRole("link", { name: "p" });
    await userEvent.click(within(row("p")).getByRole("checkbox", { name: "Active" }));
    await waitFor(() => expect(b.resumeSchedule).toHaveBeenCalledWith("p"));
    await waitFor(() => expect(within(row("p")).getByRole("checkbox", { name: "Active" })).toBeChecked());
  });

  it("pause toggle is disabled without the run scope, and says why", async () => {
    open(backend({ jobSummaries: threeJobs(), scopes: [Scope.READ] }));
    await screen.findByRole("link", { name: "nightly" });
    const sw = within(row("nightly")).getByRole("checkbox", { name: "Active" });
    expect(sw).toBeDisabled();
    expect(screen.getAllByTitle("Needs a token with the run scope").length).toBeGreaterThan(0);
  });

  it("pause error shows inline", async () => {
    const b = backend({ jobSummaries: threeJobs(), scheduleError: new ConnectError("no permission", Code.PermissionDenied) });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.click(within(row("nightly")).getByRole("checkbox", { name: "Active" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't pause nightly: no permission");
  });

  it("sort by next run puts unscheduled jobs last", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    const order = () => screen.getAllByRole("row").slice(1).map((r) => within(r).getAllByRole("link")[0].textContent);
    expect(order()).toEqual(["idle", "nightly", "weekly"]);
    await userEvent.click(screen.getByRole("button", { name: /Next run/ }));
    expect(order()).toEqual(["nightly", "weekly", "idle"]);
    expect(url()).toBe("/jobs?sort=next");
    await userEvent.click(screen.getByRole("button", { name: /Next run/ }));
    expect(order()).toEqual(["weekly", "nightly", "idle"]);
    expect(url()).toBe("/jobs?sort=next&desc=1");
  });

  it("Load more follows the next page token", async () => {
    const b = backend({ jobSummaries: threeJobs(), summaryPageSize: 2 });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    expect(screen.queryByRole("link", { name: "idle" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByRole("link", { name: "idle" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "nightly" })).toBeInTheDocument();
    expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ pageToken: "2" }));
  });
});
