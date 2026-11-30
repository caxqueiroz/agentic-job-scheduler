import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { HealthState, JobSummarySchema, RunBriefSchema, ScheduledJobSchema } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { backend, renderApp, run, type Backend } from "../test/backend";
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

const spanMs = (req: { from?: { seconds: bigint }; to?: { seconds: bigint } }) => (Number(req.to?.seconds) - Number(req.from?.seconds)) * 1000;

describe("HomePage", () => {
  it("stat pills count jobs and link to filtered lists", async () => {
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
    const running = screen.getByRole("link", { name: /Running jobs/ });
    expect(running).toHaveAttribute("href", "/jobs?status=running");
    expect(running).toHaveTextContent("2");
    const active = screen.getByRole("link", { name: /Active jobs/ });
    expect(active).toHaveAttribute("href", "/jobs?scheduled=1");
    expect(active).toHaveTextContent("1");
  });

  it("stat counts page through every job", async () => {
    const jobs = Array.from({ length: 5 }, (_, i) =>
      create(JobSummarySchema, { name: `j${i}`, recentRuns: [create(RunBriefSchema, { id: `r${i}`, status: RunStatus.RUNNING })] }),
    );
    open(backend({ jobSummaries: jobs, summaryPageSize: 2 }));
    const running = await screen.findByRole("link", { name: /Running jobs/ });
    await waitFor(() => expect(running).toHaveTextContent("5"));
  });

  it("health pills show each component's state and hover detail", async () => {
    const components = allOk.map((c) =>
      c.component === "temporal"
        ? component("temporal", HealthState.DOWN, "connection refused")
        : c.component === "orchestrator"
          ? component("orchestrator", HealthState.DEGRADED)
          : c,
    );
    open(backend({ health: { apiVersion: "t", components, workers: { state: HealthState.OK, activeJobs: 4, activeJobsWithWorkers: 3 } } }));
    const heading = await screen.findByRole("heading", { name: "Health" });
    const section = heading.closest("section") as HTMLElement;
    const temporal = await within(section).findByText("Temporal");
    const pill = temporal.closest("[data-state]") as HTMLElement;
    expect(pill).toHaveAttribute("data-state", "down");
    expect(pill).toHaveAttribute("title", "connection refused");
    expect(within(pill).getByRole("img", { name: "Down" })).toBeInTheDocument();
    const degraded = section.querySelector('[data-state="degraded"]') as HTMLElement;
    expect(within(degraded).getByText("Orchestrator")).toBeInTheDocument();
    expect(section.querySelector('[data-state="ok"]')).not.toBeNull();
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

  it("history defaults to 24 hours and asks for stats in UTC", async () => {
    const b = backend();
    open(b);
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalled());
    const req = b.getRunStats.mock.calls[0][0];
    expect(req.timeZone).toBe("UTC");
    expect(Math.abs(spanMs(req) - day)).toBeLessThan(5000);
    expect(screen.getByRole("combobox", { name: "Range" })).toHaveValue("24h");
  });

  it("changing the range re-queries with the right from", async () => {
    const b = backend();
    open(b);
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(1));
    fireEvent.change(screen.getByRole("combobox", { name: "Range" }), { target: { value: "7d" } });
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalledTimes(2));
    expect(Math.abs(spanMs(b.getRunStats.mock.calls[1][0]) - 7 * day)).toBeLessThan(5000);
    await waitFor(() => expect(b.listRuns.mock.calls.filter((c) => c[0].late)).toHaveLength(2));
  });

  it("the range options are the five windows", async () => {
    open(backend());
    const select = await screen.findByRole("combobox", { name: "Range" });
    const labels = within(select)
      .getAllByRole("option")
      .map((o) => o.textContent);
    expect(labels).toEqual(["Last hour", "Last 12 hours", "Last 24 hours", "Last 7 days", "Last 30 days"]);
  });

  it("the runs card has one row per state and percentages that add up to 100", async () => {
    open(backend({ runStats: { total: { pending: 1, running: 1, succeeded: 1, failed: 0, cancelled: 0 } } }));
    const heading = await screen.findByRole("heading", { name: "3 Runs" });
    const card = heading.closest("section") as HTMLElement;
    const rows = within(card).getAllByRole("listitem");
    expect(rows.map((r) => r.getAttribute("data-state"))).toEqual(["pending", "running", "succeeded", "failed", "cancelled"]);
    const pcts = rows.map((r) => Number((within(r).getByText(/%$/).textContent ?? "").replace("%", "")));
    expect(pcts.reduce((a, b) => a + b, 0)).toBe(100);
    expect(within(rows[3]).getByText("0%")).toBeInTheDocument();
  });

  it("splitPercent adds up to 100 and handles zero", () => {
    expect(splitPercent([1, 1, 1])).toEqual([34, 33, 33]);
    expect(splitPercent([0, 0])).toEqual([0, 0]);
    expect(splitPercent([5, 2, 0, 3])).toEqual([50, 20, 0, 30]);
    expect(splitPercent([1, 2, 4, 8, 16]).reduce((a, b) => a + b, 0)).toBe(100);
  });

  it("late and waiting lists late and waiting runs, newest first", async () => {
    const now = Date.now();
    const slow = run({ id: "aaaaaaaa-0000-0000-0000-000000000000", jobName: "slow", createdAt: timestampFromMs(now - 3 * hour), startedAt: timestampFromMs(now - 3 * hour) });
    const gated = run({ id: "bbbbbbbb-0000-0000-0000-000000000000", jobName: "gated", createdAt: timestampFromMs(now - hour), startedAt: timestampFromMs(now - hour) });
    const b = backend({ runs: [slow, gated] });
    open(b);
    const card = (await screen.findByRole("heading", { name: "Late and waiting" })).closest("section") as HTMLElement;
    expect(await within(card).findByText("slow")).toBeInTheDocument();
    const names = within(card)
      .getAllByRole("listitem")
      .map((r) => within(r).getAllByRole("link")[0].textContent);
    expect(names).toEqual(["gated", "slow"]);
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ late: true }));
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ waitingForApproval: true }));
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ waitingForEvent: true }));
  });

  it("late and waiting says so when empty", async () => {
    open(backend({ runs: [] }));
    expect(await screen.findByText("Nothing is late or waiting.")).toBeInTheDocument();
  });

  it("next runs shows the earliest 10 across schedules, skipping paused, with words", async () => {
    const base = Date.now() + hour;
    const a = Array.from({ length: 8 }, (_, i) => base + i * 2 * hour);
    const c = Array.from({ length: 8 }, (_, i) => base + hour + i * 2 * hour);
    open(backend({ scheduledJobs: [scheduled("alpha", a), scheduled("beta", c), scheduled("frozen", [base - 1], { paused: true })] }));
    const table = await screen.findByRole("table", { name: "Next runs" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(10);
    expect(within(table).queryByText("frozen")).not.toBeInTheDocument();
    const names = rows.map((r) => within(r).getAllByRole("link")[0].textContent);
    expect(names).toEqual(["alpha", "beta", "alpha", "beta", "alpha", "beta", "alpha", "beta", "alpha", "beta"]);
    expect(within(rows[0]).getByText("rule of alpha")).toBeInTheDocument();
    expect(within(rows[0]).getByText(/America\/Sao_Paulo/)).toBeInTheDocument();
    expect(within(table).queryByText(/\* \* \*/)).not.toBeInTheDocument();
  });

  it("empty next runs says so", async () => {
    open(backend());
    expect(await screen.findByText("No runs scheduled in the next 7 days.")).toBeInTheDocument();
  });

  it("coverage warning shows once per distinct text", async () => {
    const w = "Calendar br has no holidays after 2026-12-31.";
    open(backend({ scheduledJobs: [scheduled("a", [], { warning: w }), scheduled("b", [], { warning: w }), scheduled("c", [], { warning: "Other." })] }));
    expect(await screen.findAllByText(w)).toHaveLength(1);
    expect(screen.getByText("Other.")).toBeInTheDocument();
  });

  it("a failing history shows its own error and Retry while health still renders", async () => {
    const b = backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.OK } } });
    b.getRunStats.mockImplementation(() => {
      throw new ConnectError("stats broke", Code.Internal);
    });
    open(b);
    const history = (await screen.findByRole("heading", { name: "History" })).closest("section") as HTMLElement;
    expect(await within(history).findByRole("alert")).toBeInTheDocument();
    expect(within(history).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    const health = screen.getByRole("heading", { name: "Health" }).closest("section") as HTMLElement;
    expect(await within(health).findByText("Slack alerts")).toBeInTheDocument();
    expect(within(health).queryByRole("alert")).not.toBeInTheDocument();
  });

  it("a failing stats block shows its own error and Retry", async () => {
    const b = backend();
    b.listJobSummaries.mockImplementation(() => {
      throw new ConnectError("jobs broke", Code.Internal);
    });
    open(b);
    const stats = (await screen.findByRole("heading", { name: "Stats" })).closest("section") as HTMLElement;
    expect(await within(stats).findByRole("alert")).toBeInTheDocument();
    expect(within(stats).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});
