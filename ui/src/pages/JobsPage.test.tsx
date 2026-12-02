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

const card = (name: string) => screen.getByRole("link", { name }).closest("[data-job-card]") as HTMLElement;
const row = (name: string) => screen.getByRole("link", { name }).closest("tr") as HTMLElement;
const dateTime = /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/;
const names = () =>
  Array.from(document.querySelectorAll("[data-job-card]")).map((c) => c.getAttribute("data-job-card"));

describe("JobsPage cards", () => {
  it("shows the tab bar, search, count and the Airflow card columns", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    expect(screen.getByRole("tab", { name: "Jobs" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "Runs" })).toHaveAttribute("href", "/runs");
    expect(screen.getByPlaceholderText("Search jobs")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Advanced search/ })).toBeInTheDocument();
    expect(screen.getByText("3 jobs")).toBeInTheDocument();
    const n = card("nightly");
    expect(within(n).getByRole("link", { name: "nightly" })).toHaveAttribute("href", "/jobs/nightly");
    expect(within(n).getByText("Schedule")).toBeInTheDocument();
    expect(within(n).getByText("Latest run")).toBeInTheDocument();
    expect(within(n).getByText("Next run")).toBeInTheDocument();
    expect(within(n).getByText("Every day at 22:30")).toBeInTheDocument();
    const latest = within(n).getByRole("link", { name: dateTime });
    expect(latest).toHaveAttribute("href", `/runs/${runID(1)}`);
    expect(within(n).getByRole("img", { name: "succeeded" })).toBeInTheDocument();
    const next = within(n).getAllByText(dateTime).find((e) => e.tagName === "SPAN") as HTMLElement;
    expect(next.getAttribute("title")).toMatch(/UTC/);
    expect(next.getAttribute("title")).toContain("America/Sao_Paulo");
    expect(within(n).getAllByRole("listitem")).toHaveLength(2);
    expect(within(n).getByRole("button", { name: "Trigger nightly" })).toBeEnabled();
  });

  it("dates the latest run by its start, as the run page does, or its creation before it starts", async () => {
    const created = Date.UTC(2026, 11, 1, 12, 0, 0);
    const started = { ...brief(runID(1), RunStatus.SUCCEEDED), createdAt: timestampFromMs(created), startedAt: timestampFromMs(created + 90_000) };
    const queued = { ...brief(runID(2), RunStatus.PENDING), createdAt: timestampFromMs(created) };
    open(backend({ jobSummaries: [summary("a", { recentRuns: [started] }), summary("b", { recentRuns: [queued] })] }));
    await screen.findByRole("link", { name: "a" });
    // vitest runs in America/Sao_Paulo: 12:00 UTC is 09:00.
    expect(within(card("a")).getByRole("link", { name: "2026-12-01 09:01:30" })).toHaveAttribute("href", `/runs/${runID(1)}`);
    expect(within(card("b")).getByRole("link", { name: "2026-12-01 09:00:00" })).toHaveAttribute("href", `/runs/${runID(2)}`);
    // The run bars say the same.
    expect(within(card("a")).getByRole("link", { name: /^Succeeded · .* · 2026-12-01 09:01:30$/ })).toBeInTheDocument();
  });

  it("styles the job name with the shared link style: brand blue, no underline at rest", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    const link = await screen.findByRole("link", { name: "nightly" });
    expect(getComputedStyle(link).color).toBe("rgb(29, 78, 216)");
    expect(getComputedStyle(link).textDecorationLine).toBe("none");
  });

  it("a job with nothing shows dashes and No runs yet", async () => {
    open(backend({ jobSummaries: [summary("idle")] }));
    await screen.findByRole("link", { name: "idle" });
    const c = card("idle");
    expect(within(c).getByText("No runs yet")).toBeInTheDocument();
    expect(within(c).getAllByText("—")).toHaveLength(3);
    expect(within(c).queryByRole("checkbox")).not.toBeInTheDocument();
  });

  it("a long name truncates and carries a title", async () => {
    const long = "a".repeat(120);
    open(backend({ jobSummaries: [summary(long)] }));
    const link = await screen.findByRole("link", { name: long });
    expect(link).toHaveAttribute("title", long);
    expect(link).toHaveStyle({ textOverflow: "ellipsis" });
    expect(within(card(long)).getByRole("button", { name: `Trigger ${long}` })).toBeInTheDocument();
  });

  it("shows a Paused badge for a paused schedule", async () => {
    open(backend({ jobSummaries: [summary("p", { schedule: sched({ paused: true }) })] }));
    await screen.findByRole("link", { name: "p" });
    // The badge, and the switch, which words its state as the job page does.
    expect(within(card("p")).getAllByText("Paused")).toHaveLength(2);
    const sw = within(card("p")).getByRole("checkbox", { name: "Paused: p" });
    expect(sw).not.toBeChecked();
    expect(within(sw.closest("label")!).getByText("Paused")).toBeVisible();
  });

  it("clicking a run bar opens the run", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.click(within(card("nightly")).getByRole("link", { name: /^Succeeded · / }));
    await waitFor(() => expect(url()).toBe(`/runs/${runID(1)}`));
  });

  it("pause toggle calls PauseSchedule and reloads; resume calls ResumeSchedule", async () => {
    const b = backend({ jobSummaries: [threeJobs()[0], summary("p", { schedule: sched({ paused: true }) })] });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    const calls = b.listJobSummaries.mock.calls.length;
    const sw = within(card("nightly")).getByRole("checkbox", { name: "Active: nightly" });
    expect(sw).toBeChecked();
    await userEvent.click(sw);
    await waitFor(() => expect(b.pauseSchedule).toHaveBeenCalledWith("nightly", ""));
    await waitFor(() => expect(b.listJobSummaries.mock.calls.length).toBeGreaterThan(calls));
    await waitFor(() => expect(within(card("nightly")).getByRole("checkbox", { name: "Paused: nightly" })).not.toBeChecked());
    await userEvent.click(within(card("p")).getByRole("checkbox", { name: "Paused: p" }));
    await waitFor(() => expect(b.resumeSchedule).toHaveBeenCalledWith("p"));
  });

  it("pause toggle is disabled without the run scope, and says why", async () => {
    open(backend({ jobSummaries: threeJobs(), scopes: [Scope.READ] }));
    await screen.findByRole("link", { name: "nightly" });
    expect(within(card("nightly")).getByRole("checkbox", { name: "Active: nightly" })).toBeDisabled();
    expect(screen.getAllByTitle("Needs a token with the run scope").length).toBeGreaterThan(0);
  });

  it("pause error shows inline", async () => {
    const b = backend({ jobSummaries: threeJobs(), scheduleError: new ConnectError("no permission", Code.PermissionDenied) });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.click(within(card("nightly")).getByRole("checkbox", { name: "Active: nightly" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't pause nightly: no permission");
  });

  it("Advanced search opens the palette", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.click(screen.getByRole("button", { name: /Advanced search/ }));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("Load more follows the next page token", async () => {
    const b = backend({ jobSummaries: threeJobs(), summaryPageSize: 2 });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    expect(screen.queryByRole("link", { name: "idle" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByRole("link", { name: "idle" })).toBeInTheDocument();
    expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ pageToken: "2" }));
  });

  it("is not stuck loading after a Load more answer arrives for a filter left behind", async () => {
    const b = backend({ jobSummaries: threeJobs(), summaryPageSize: 2 });
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    b.holdListJobSummaries = (req) => (req.pageToken && req.latestStatuses.length === 0 ? gate : undefined);
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ pageToken: "2" })));
    // Leave for another filter while the page is on its way, let it land, come back.
    await userEvent.click(screen.getByRole("button", { name: "Failed" }));
    await waitFor(() => expect(url()).toBe("/jobs?status=failed"));
    release();
    await new Promise((r) => setTimeout(r, 50));
    await userEvent.click(screen.getByRole("button", { name: "All" }));
    expect(await screen.findByRole("button", { name: "Load more" })).toBeInTheDocument();
    expect(screen.queryByText("Loading more…")).not.toBeInTheDocument();
  });
});

describe("JobsPage filters, sort and view", () => {
  it("typing a name filters through the URL", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ nameContains: "", pageSize: 500 }));
    await userEvent.type(screen.getByLabelText("Search jobs"), "night");
    await waitFor(() => expect(url()).toBe("/jobs?q=night"));
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ nameContains: "night" })));
    await waitFor(() => expect(screen.queryByRole("link", { name: "weekly" })).not.toBeInTheDocument());
  });

  it("quick filters set the existing URL params and the request", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    expect(screen.getByRole("button", { name: "All" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "Failed" }));
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ latestStatuses: [RunStatus.FAILED] })));
    expect(url()).toBe("/jobs?status=failed");
    expect(screen.getByRole("button", { name: "Failed" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "Running" }));
    await waitFor(() => expect(url()).toBe("/jobs?status=running"));
    await userEvent.click(screen.getByRole("button", { name: "Succeeded" }));
    await waitFor(() => expect(url()).toBe("/jobs?status=succeeded"));
    await userEvent.click(screen.getByRole("button", { name: "Scheduled" }));
    await waitFor(() => expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ hasSchedule: true, latestStatuses: [] })));
    expect(url()).toBe("/jobs?scheduled=1");
    await userEvent.click(screen.getByRole("button", { name: "All" }));
    await waitFor(() => expect(url()).toBe("/jobs"));
  });

  it("Paused shows only jobs with a paused schedule", async () => {
    const jobs = [summary("a", { schedule: sched({ paused: true }) }), summary("b", { schedule: sched() }), summary("c")];
    open(backend({ jobSummaries: jobs }));
    await screen.findByRole("link", { name: "b" });
    await userEvent.click(screen.getByRole("button", { name: "Paused" }));
    await waitFor(() => expect(url()).toBe("/jobs?paused=1"));
    expect(screen.getByRole("link", { name: "a" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "b" })).not.toBeInTheDocument();
    expect(screen.getByText("1 job")).toBeInTheDocument();
  });

  it("Paused loads later pages by itself and finds a paused job on page 2", async () => {
    const jobs = [summary("a", { schedule: sched() }), summary("b", { schedule: sched() }), summary("c", { schedule: sched({ paused: true }) })];
    const b = backend({ jobSummaries: jobs, summaryPageSize: 2 });
    open(b);
    await screen.findByRole("link", { name: "a" });
    await userEvent.click(screen.getByRole("button", { name: "Paused" }));
    expect(await screen.findByRole("link", { name: "c" })).toBeInTheDocument();
    expect(screen.queryByText("No job matches.")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "a" })).not.toBeInTheDocument();
    expect(screen.getByText("1 job")).toBeInTheDocument();
  });

  it("Paused stops at the page cap with a message and no empty state", async () => {
    const jobs = Array.from({ length: 12 }, (_, i) => summary(`j${String(i).padStart(2, "0")}`, { schedule: sched() }));
    const b = backend({ jobSummaries: jobs, summaryPageSize: 1 });
    open(b, "/jobs?paused=1");
    expect(await screen.findByText(/Showing the first 0 paused jobs; refine the search\./)).toBeInTheDocument();
    expect(screen.queryByText("No job matches.")).not.toBeInTheDocument();
    expect(b.listJobSummaries).toHaveBeenCalledTimes(10);
  });

  it("Trigger on a card opens the dialog with the job name in its title", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b);
    await screen.findByRole("link", { name: "nightly" });
    await userEvent.click(within(card("nightly")).getByRole("button", { name: "Trigger nightly" }));
    expect(await screen.findByRole("dialog", { name: "Trigger job – nightly" })).toBeInTheDocument();
    expect(url()).toBe("/jobs");
    expect(b.startRun).not.toHaveBeenCalled();
  });

  it("Trigger in the table view opens the dialog too", async () => {
    open(backend({ jobSummaries: threeJobs() }), "/jobs?view=table");
    const row = (await screen.findByRole("link", { name: "nightly" })).closest("tr")!;
    expect(within(row).getByRole("checkbox", { name: "Active: nightly" })).toBeChecked();
    await userEvent.click(within(row).getByRole("button", { name: "Trigger nightly" }));
    expect(await screen.findByRole("dialog", { name: "Trigger job – nightly" })).toBeInTheDocument();
  });

  it("Trigger is disabled without the run scope, with the reason", async () => {
    open(backend({ jobSummaries: threeJobs(), scopes: [Scope.READ] }));
    await screen.findByRole("link", { name: "nightly" });
    const t = within(card("nightly")).getByRole("button", { name: "Trigger nightly" });
    expect(t).toBeDisabled();
    expect(t).toHaveAttribute("title", "Needs a token with the run scope");
  });

  it("opening /jobs?status=failed&scheduled=1 restores the filters", async () => {
    const b = backend({ jobSummaries: threeJobs() });
    open(b, "/jobs?status=failed&scheduled=1");
    await waitFor(() =>
      expect(b.listJobSummaries).toHaveBeenLastCalledWith(expect.objectContaining({ latestStatuses: [RunStatus.FAILED], hasSchedule: true })),
    );
    expect(screen.getByRole("button", { name: "Failed" })).toHaveAttribute("aria-pressed", "true");
  });

  it("the view toggle round-trips through ?view=", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Card view" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "Table view" }));
    expect(url()).toBe("/jobs?view=table");
    const n = row("nightly");
    expect(within(n).getByText("Every day at 22:30")).toBeInTheDocument();
    expect(within(n).getByText("92% · 23 of 25")).toBeInTheDocument();
    expect(within(n).getAllByRole("listitem")).toHaveLength(2);
    await userEvent.click(screen.getByRole("button", { name: "Card view" }));
    expect(url()).toBe("/jobs");
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
  });

  it("opens in table view from the URL, with the header sort", async () => {
    open(backend({ jobSummaries: threeJobs() }), "/jobs?view=table");
    await screen.findByRole("link", { name: "nightly" });
    const order = () =>
      screen
        .getAllByRole("row")
        .slice(1)
        .map((r) => within(r).getAllByRole("link")[0].textContent);
    expect(order()).toEqual(["idle", "nightly", "weekly"]);
    await userEvent.click(screen.getByRole("button", { name: /Next run/ }));
    expect(order()).toEqual(["nightly", "weekly", "idle"]);
    expect(url()).toBe("/jobs?view=table&sort=next");
  });

  it("the sort select orders cards, unscheduled last for next run", async () => {
    open(backend({ jobSummaries: threeJobs() }));
    await screen.findByRole("link", { name: "nightly" });
    expect(names()).toEqual(["idle", "nightly", "weekly"]);
    await userEvent.selectOptions(screen.getByLabelText("Sort by"), "next");
    await waitFor(() => expect(names()).toEqual(["nightly", "weekly", "idle"]));
    expect(url()).toBe("/jobs?sort=next");
    await userEvent.selectOptions(screen.getByLabelText("Sort by"), "latest");
    await waitFor(() => expect(names()[0]).toBe("nightly"));
    expect(url()).toBe("/jobs?sort=latest&desc=1");
  });
});
