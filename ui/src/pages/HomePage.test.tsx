import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { HealthState, JobSummarySchema, RunBriefSchema, RunStatsSchema, ScheduledJobSchema, StatsBucket } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { backend, renderApp, run, type Backend } from "../test/backend";
import { localDayKey } from "../time";
import { splitPercent } from "./home/percent";

const component = (name: string, state: HealthState, detail = "") => ({ component: name, state, detail });

const allOk = [
  component("api", HealthState.OK),
  component("postgres", HealthState.OK),
  component("temporal", HealthState.OK),
  component("orchestrator", HealthState.OK),
  component("run_reconciler", HealthState.OK),
  component("schedule_reconciler", HealthState.OK),
  component("slack_sender", HealthState.OFF),
];

const hour = 3_600_000;
const day = 24 * hour;

function scheduled(job: string, times: number[], over: { paused?: boolean; warning?: string } = {}) {
  return create(ScheduledJobSchema, {
    schedule: create(JobScheduleSchema, {
      jobName: job,
      cron: "0 * * * *",
      timezone: "America/Sao_Paulo",
      paused: over.paused ?? false,
      description: `rule of ${job}`,
      coverageWarning: over.warning ?? "",
    }),
    runTimes: times.map(timestampFromMs),
  });
}

function open(b: Backend) {
  return renderApp(b, "/");
}

// card is the section a heading titles.
async function card(name: string) {
  return (await screen.findByRole("heading", { name })).closest("section") as HTMLElement;
}

const spanMs = (req: { from?: { seconds: bigint }; to?: { seconds: bigint } }) => (Number(req.to?.seconds) - Number(req.from?.seconds)) * 1000;

const failedJob = (name: string, runId: string, atMs: number) =>
  create(JobSummarySchema, {
    name,
    recentRuns: [create(RunBriefSchema, { id: runId, status: RunStatus.FAILED, createdAt: timestampFromMs(atMs), finishedAt: timestampFromMs(atMs) })],
  });

describe("HomePage", () => {
  it("KPI cards count jobs and link to filtered lists", async () => {
    const sched = (paused: boolean) => create(JobScheduleSchema, { jobName: "x", cron: "0 * * * *", paused });
    const latest = (status: RunStatus) => [create(RunBriefSchema, { id: "r", status })];
    open(
      backend({
        jobSummaries: [
          create(JobSummarySchema, { name: "a", schedule: sched(false), recentRuns: latest(RunStatus.FAILED) }),
          create(JobSummarySchema, { name: "b", schedule: sched(true), recentRuns: latest(RunStatus.RUNNING) }),
          create(JobSummarySchema, { name: "c", recentRuns: latest(RunStatus.RUNNING) }),
        ],
      }),
    );
    const failed = await screen.findByRole("link", { name: /Failed jobs/ });
    expect(failed).toHaveAttribute("href", "/jobs?status=failed");
    await waitFor(() => expect(failed).toHaveTextContent("1"));
    const running = screen.getByRole("link", { name: /Running now/ });
    expect(running).toHaveAttribute("href", "/jobs?status=running");
    expect(running).toHaveTextContent("2");
    // The number is what the link lists: every scheduled job, paused included.
    const scheduledJobs = screen.getByRole("link", { name: /Scheduled jobs/ });
    expect(scheduledJobs).toHaveAttribute("href", "/jobs?scheduled=1");
    await waitFor(() => expect(scheduledJobs).toHaveTextContent("2"));
    expect(scheduledJobs).toHaveTextContent("1 active · 1 paused");
  });

  it("one failing job listing breaks only its own card", async () => {
    const now = Date.now();
    const sched = create(JobScheduleSchema, { jobName: "x", cron: "0 * * * *" });
    const slow = run({ id: "aaaaaaaa-0000-0000-0000-000000000000", jobName: "slow", createdAt: timestampFromMs(now - hour), startedAt: timestampFromMs(now - hour) });
    const b = backend({
      runs: [slow],
      jobSummaries: [create(JobSummarySchema, { name: "r", schedule: sched, recentRuns: [create(RunBriefSchema, { id: "r1", status: RunStatus.RUNNING })] })],
    });
    b.listJobSummaries.mockImplementation((req) => {
      if (req.latestStatuses.includes(RunStatus.FAILED)) throw new ConnectError("failed listing broke", Code.Internal);
    });
    open(b);
    const kpis = await card("Stats");
    expect(await within(kpis).findAllByRole("alert")).toHaveLength(1);
    const running = within(kpis).getByRole("link", { name: /Running now/ });
    await waitFor(() => expect(running).toHaveTextContent("1"));
    expect(within(kpis).getByRole("link", { name: /Scheduled jobs/ })).toHaveTextContent("1");
    // Needs attention keeps the late run and says the failed-jobs part failed.
    const attention = await card("Needs attention");
    expect(await within(attention).findByText("slow")).toBeInTheDocument();
    expect(within(attention).getByRole("alert")).toHaveTextContent("failed listing broke");
  });

  it("KPI counts page through every job", async () => {
    const jobs = Array.from({ length: 5 }, (_, i) =>
      create(JobSummarySchema, { name: `j${i}`, recentRuns: [create(RunBriefSchema, { id: `r${i}`, status: RunStatus.RUNNING })] }),
    );
    open(backend({ jobSummaries: jobs, summaryPageSize: 2 }));
    const running = await screen.findByRole("link", { name: /Running now/ });
    await waitFor(() => expect(running).toHaveTextContent("5"));
  });

  it("success rate is a percentage of the last 24 hours with an hourly sparkline", async () => {
    const t = Date.now();
    const b = backend({
      runStats: {
        total: { succeeded: 3, failed: 1 },
        buckets: [create(RunStatsSchema, { start: timestampFromMs(t - hour), succeeded: 1, failed: 1 }), create(RunStatsSchema, { start: timestampFromMs(t), succeeded: 2 })],
      },
    });
    open(b);
    const rate = await screen.findByRole("link", { name: /Success rate \(24 h\)/ });
    await waitFor(() => expect(rate).toHaveTextContent("75%"));
    expect(rate.getAttribute("href")).toMatch(/^\/runs\?after=\d{4}-\d\d-\d\dT\d\d%3A\d\d$/);
    const spark = within(rate).getByRole("img", { name: "Hourly runs, succeeded and failed" });
    expect(spark.querySelectorAll("rect[data-bucket]")).toHaveLength(2);
    expect(spark.querySelector("rect[data-bucket] title")?.textContent).toMatch(/1 succeeded, 1 failed \(50%\)/);
    const req = b.getRunStats.mock.calls.find((c) => c[0].bucket === StatsBucket.HOUR && Math.abs(spanMs(c[0]) - day) < 5000);
    expect(req).toBeDefined();
  });

  it("success rate with no finished runs shows a dash", async () => {
    open(backend({ runStats: { total: { running: 2 }, buckets: [] } }));
    const rate = await screen.findByRole("link", { name: /Success rate/ });
    await waitFor(() => expect(rate).toHaveTextContent("—"));
    expect(rate).not.toHaveTextContent("NaN");
  });

  it("health lists each component with its state word and detail", async () => {
    const components = allOk.map((c) =>
      c.component === "temporal"
        ? component("temporal", HealthState.DOWN, "connection refused")
        : c.component === "orchestrator"
          ? component("orchestrator", HealthState.DEGRADED, "last pass 27 s ago")
          : c,
    );
    open(backend({ health: { apiVersion: "t", components, workers: { state: HealthState.OK, activeJobs: 4, activeJobsWithWorkers: 3 } } }));
    const section = await card("Health");
    const rows = await within(section).findAllByRole("listitem");
    const temporal = rows.find((r) => within(r).queryByText("Temporal")) as HTMLElement;
    expect(temporal).toHaveAttribute("data-state", "down");
    expect(within(temporal).getByText("connection refused")).toBeInTheDocument();
    expect(within(temporal).getByText("Down")).toBeInTheDocument();
    const degraded = section.querySelector('[data-state="degraded"]') as HTMLElement;
    expect(within(degraded).getByText("Orchestrator")).toBeInTheDocument();
    expect(within(degraded).getByText("last pass 27 s ago")).toBeInTheDocument();
    expect(within(section).getAllByText("OK", { exact: true }).length).toBeGreaterThan(0);
    for (const l of ["API", "Postgres", "Run reconciler", "Schedule reconciler", "Slack alerts"]) {
      expect(within(section).getByText(l)).toBeInTheDocument();
    }
    expect(within(section).getByText("3 of 4 jobs with workers")).toBeInTheDocument();
  });

  it("workers bar links the jobs without workers", async () => {
    open(
      backend({
        health: { apiVersion: "t", components: allOk, workers: { state: HealthState.DEGRADED, activeJobs: 2, activeJobsWithWorkers: 1, jobsWithoutWorkers: ["busy"] } },
      }),
    );
    expect(await screen.findByText("1 of 2 jobs with workers")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "busy" })).toHaveAttribute("href", "/jobs/busy");
  });

  it("workers bar says when it could not check", async () => {
    open(backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.UNKNOWN } } }));
    expect(await screen.findByText("Could not check")).toBeInTheDocument();
  });

  it("workers bar says when there are no active jobs", async () => {
    open(backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.OK } } }));
    expect(await screen.findByText("No active jobs")).toBeInTheDocument();
  });

  it("runs over time defaults to 24 hours, bucketed per hour in the browser's zone", async () => {
    const b = backend();
    open(b);
    const chart = await card("Runs over time");
    const select = within(chart).getByRole("combobox", { name: "Range" });
    expect(select).toHaveValue("24h");
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalled());
    const req = b.getRunStats.mock.calls[0][0];
    expect(req.timeZone).toBe("America/Sao_Paulo");
    expect(req.bucket).toBe(StatsBucket.HOUR);
    expect(Math.abs(spanMs(req) - day)).toBeLessThan(5000);
  });

  it("changing the range re-queries per day with the right from", async () => {
    const b = backend();
    open(b);
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(1));
    fireEvent.change(screen.getByRole("combobox", { name: "Range" }), { target: { value: "7d" } });
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(2));
    const req = b.getRunStats.mock.calls[1][0];
    expect(Math.abs(spanMs(req) - 7 * day)).toBeLessThan(5000);
    expect(req.bucket).toBe(StatsBucket.DAY);
  });

  it("the range options are the five windows", async () => {
    open(backend());
    const select = await screen.findByRole("combobox", { name: "Range" });
    const labels = within(select)
      .getAllByRole("option")
      .map((o) => o.textContent);
    expect(labels).toEqual(["Last hour", "Last 12 hours", "Last 24 hours", "Last 7 days", "Last 30 days"]);
  });

  it("the chart loads lazily and has its data as a table", async () => {
    const start = Date.parse("2026-12-01T13:00:00Z");
    open(
      backend({
        runStats: {
          total: { succeeded: 4, failed: 1 },
          buckets: [create(RunStatsSchema, { start: timestampFromMs(start), succeeded: 3, failed: 1 }), create(RunStatsSchema, { start: timestampFromMs(start + hour), succeeded: 1 })],
        },
      }),
    );
    const table = await screen.findByRole("table", { name: "Runs over time" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByRole("rowheader")).toHaveTextContent("10:00");
    expect(within(table).getByRole("columnheader", { name: "Succeeded" })).toBeInTheDocument();
  });

  it("run states has one row per state and percentages that add up to 100", async () => {
    open(backend({ runStats: { total: { pending: 1, running: 1, succeeded: 1, failed: 0, cancelled: 0, late: 2 } } }));
    const section = await card("Run states");
    await within(section).findByText("3 runs");
    const rows = within(section).getAllByRole("listitem");
    expect(rows.map((r) => r.getAttribute("data-state"))).toEqual(["succeeded", "failed", "running", "pending", "cancelled"]);
    const pcts = rows.map((r) => Number((within(r).getByText(/%$/).textContent ?? "").replace("%", "")));
    expect(pcts.reduce((a, b) => a + b, 0)).toBe(100);
    expect(within(rows[1]).getByText("0%")).toBeInTheDocument();
    // The count is for the selected range, so the link carries it.
    expect(within(section).getByRole("link", { name: "2 late runs" })).toHaveAttribute("href", "/runs?late=1&range=24h");
  });

  it("links the late count to the runs of the selected range, by time when Runs has no such preset", async () => {
    open(backend({ runStats: { total: { late: 2 } } }));
    const section = await card("Run states");
    await within(section).findByRole("link", { name: "2 late runs" });
    fireEvent.change(screen.getByRole("combobox", { name: "Range" }), { target: { value: "7d" } });
    await waitFor(() => expect(within(section).getByRole("link", { name: "2 late runs" })).toHaveAttribute("href", "/runs?late=1&range=7d"));
    fireEvent.change(screen.getByRole("combobox", { name: "Range" }), { target: { value: "12h" } });
    await waitFor(() =>
      expect(within(section).getByRole("link", { name: "2 late runs" }).getAttribute("href")).toMatch(/^\/runs\?late=1&after=\d{4}-\d{2}-\d{2}T\d{2}%3A\d{2}$/),
    );
  });

  it("splitPercent adds up to 100 and handles zero", () => {
    expect(splitPercent([1, 1, 1])).toEqual([34, 33, 33]);
    expect(splitPercent([0, 0])).toEqual([0, 0]);
    expect(splitPercent([5, 2, 0, 3])).toEqual([50, 20, 0, 30]);
    expect(splitPercent([1, 2, 4, 8, 16]).reduce((a, b) => a + b, 0)).toBe(100);
  });

  it("needs attention merges failed jobs and late or waiting runs, newest first", async () => {
    const now = Date.now();
    const slow = run({ id: "aaaaaaaa-0000-0000-0000-000000000000", jobName: "slow", createdAt: timestampFromMs(now - 3 * hour), startedAt: timestampFromMs(now - 3 * hour) });
    const b = backend({ runs: [slow], jobSummaries: [failedJob("broken", "ffffffff-0000-0000-0000-000000000000", now - hour)] });
    open(b);
    const section = await card("Needs attention");
    expect(await within(section).findByText("slow")).toBeInTheDocument();
    const rows = within(section).getAllByRole("listitem");
    expect(rows.map((r) => within(r).getAllByRole("link")[0].textContent)).toEqual(["broken", "slow"]);
    expect(within(rows[0]).getByText("Failed")).toBeInTheDocument();
    expect(within(rows[0]).getByRole("img", { name: "failed" })).toBeInTheDocument();
    expect(within(rows[0]).getByRole("link", { name: "Run ffffffff-0000-0000-0000-000000000000" })).toHaveAttribute("href", "/runs/ffffffff-0000-0000-0000-000000000000");
    expect(within(rows[1]).getByText("Late")).toBeInTheDocument();
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ late: true }));
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ waitingForApproval: true }));
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ waitingForEvent: true }));
  });

  it("needs attention shows 8 rows, then View all shows the rest", async () => {
    const now = Date.now();
    const jobs = Array.from({ length: 11 }, (_, i) => failedJob(`job${String(i).padStart(2, "0")}`, `run-${i}`, now - i * hour));
    open(backend({ runs: [], jobSummaries: jobs }));
    const section = await card("Needs attention");
    await within(section).findByText("job00");
    expect(within(section).getAllByRole("listitem")).toHaveLength(8);
    fireEvent.click(within(section).getByRole("button", { name: "View all (11)" }));
    expect(within(section).getAllByRole("listitem")).toHaveLength(11);
  });

  it("needs attention says so when empty", async () => {
    open(backend({ runs: [] }));
    expect(await screen.findByText("Nothing needs attention.")).toBeInTheDocument();
  });

  it("upcoming shows each job once at its next run, by day, skipping paused, with words", async () => {
    const t = Date.now();
    const everyMinute = Array.from({ length: 30 }, (_, i) => t + (i + 1) * 60_000);
    open(
      backend({
        scheduledJobs: [
          scheduled("digest", everyMinute),
          scheduled("catalogue", [t + 30 * 60_000, t + day]),
          scheduled("reports", [t + 2 * hour]),
          scheduled("frozen", [t + 2 * 60_000], { paused: true }),
        ],
      }),
    );
    const section = await card("Upcoming");
    const rows = await within(section).findAllByRole("listitem");
    expect(rows.map((r) => within(r).getByRole("link").textContent)).toEqual(["digest", "catalogue", "reports"]);
    expect(within(section).queryByText("frozen")).not.toBeInTheDocument();
    expect(within(rows[0]).getByText("rule of digest")).toBeInTheDocument();
    expect(within(section).queryByText(/\* \* \*/)).not.toBeInTheDocument();
    const today = localDayKey(new Date());
    expect(within(section).getByText(localDayKey(new Date(t + 60_000)) === today ? "Today" : "Tomorrow")).toBeInTheDocument();
  });

  it("upcoming shows at most 8 jobs", async () => {
    const t = Date.now();
    open(backend({ scheduledJobs: Array.from({ length: 10 }, (_, i) => scheduled(`job${i}`, [t + (i + 1) * 60_000])) }));
    const section = await card("Upcoming");
    expect(await within(section).findAllByRole("listitem")).toHaveLength(8);
  });

  it("empty upcoming says so", async () => {
    open(backend());
    expect(await screen.findByText("No runs scheduled in the next 7 days.")).toBeInTheDocument();
  });

  it("coverage warnings are one banner with each distinct text once", async () => {
    const w = "Calendar br has no holidays after 2026-12-31.";
    open(backend({ scheduledJobs: [scheduled("a", [], { warning: w }), scheduled("b", [], { warning: w }), scheduled("c", [], { warning: "Other." })] }));
    expect(await screen.findAllByText(w)).toHaveLength(1);
    expect(screen.getByText("Other.")).toBeInTheDocument();
    expect(screen.getAllByRole("status", { name: "Coverage warnings" })).toHaveLength(1);
  });

  it("a failing stats call shows its own error and Retry while health still renders", async () => {
    const b = backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.OK } } });
    b.getRunStats.mockImplementation(() => {
      throw new ConnectError("stats broke", Code.Internal);
    });
    open(b);
    const chart = await card("Runs over time");
    expect(await within(chart).findByRole("alert")).toBeInTheDocument();
    expect(within(chart).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    const health = await card("Health");
    expect(await within(health).findByText("Slack alerts")).toBeInTheDocument();
    expect(within(health).queryByRole("alert")).not.toBeInTheDocument();
  });

  it("a failing job count shows its own error and Retry while success rate still renders", async () => {
    const b = backend({ runStats: { total: { succeeded: 1 } } });
    b.listJobSummaries.mockImplementation(() => {
      throw new ConnectError("jobs broke", Code.Internal);
    });
    open(b);
    const kpis = await card("Stats");
    expect(await within(kpis).findAllByRole("alert")).not.toHaveLength(0);
    expect(within(kpis).getAllByRole("button", { name: "Retry" }).length).toBeGreaterThan(0);
    const rate = screen.getByRole("link", { name: /Success rate/ });
    await waitFor(() => expect(rate).toHaveTextContent("100%"));
  });
});
