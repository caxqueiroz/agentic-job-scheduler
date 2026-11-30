import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { HealthState, JobSummarySchema, RunBriefSchema, ScheduledJobSchema } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { backend, renderApp, run, type Backend } from "../test/backend";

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

describe("HomePage", () => {
  it("renders every health tile in order", async () => {
    open(backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.OK } } }));
    const heading = await screen.findByRole("heading", { name: "Health" });
    const section = heading.closest("section") as HTMLElement;
    await waitFor(() => expect(within(section).getByText("Slack alerts")).toBeInTheDocument());
    const labels = ["API", "Postgres", "Temporal", "Orchestrator", "Workers", "Run reconciler", "Schedule reconciler", "Slack alerts"];
    const pos = labels.map((l) => section.textContent?.indexOf(l) ?? -1);
    expect(pos.every((p) => p >= 0)).toBe(true);
    expect([...pos].sort((x, y) => x - y)).toEqual(pos);
  });

  it("workers tile says how many active jobs have workers", async () => {
    open(
      backend({
        health: {
          apiVersion: "t",
          components: allOk,
          workers: { state: HealthState.DEGRADED, activeJobs: 2, activeJobsWithWorkers: 1, jobsWithoutWorkers: ["busy"] },
        },
      }),
    );
    expect(await screen.findByText("1 of 2 active jobs have workers polling")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "busy" })).toHaveAttribute("href", "/jobs/busy");
  });

  it("workers tile says No active jobs when there are none", async () => {
    open(backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.OK } } }));
    expect(await screen.findByText("No active jobs")).toBeInTheDocument();
  });

  it("workers tile says Could not check when the state is unknown", async () => {
    open(backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.UNKNOWN } } }));
    expect(await screen.findByText("Could not check")).toBeInTheDocument();
    expect(screen.queryByText("No active jobs")).not.toBeInTheDocument();
  });

  it("asks for the stats in UTC, whatever the browser zone", async () => {
    const b = backend();
    open(b);
    await waitFor(() => expect(b.getRunStats).toHaveBeenCalled());
    expect(b.getRunStats).toHaveBeenCalledWith(expect.objectContaining({ timeZone: "UTC" }));
  });

  it("temporal down still renders the rest", async () => {
    const components = allOk.map((c) =>
      c.component === "temporal"
        ? component("temporal", HealthState.DOWN)
        : c.component === "orchestrator"
          ? component("orchestrator", HealthState.UNKNOWN)
          : c,
    );
    open(backend({ health: { apiVersion: "t", components, workers: { state: HealthState.UNKNOWN } }, runStats: { total: { succeeded: 7 } } }));
    expect(await screen.findByText("Down")).toBeInTheDocument();
    expect(screen.getAllByText("Unknown").length).toBeGreaterThanOrEqual(2);
    const last24 = (await screen.findByRole("heading", { name: "Last 24 hours" })).closest("section") as HTMLElement;
    expect(await within(last24).findByText("7")).toBeInTheDocument();
  });

  it("24h tiles link to filtered runs", async () => {
    open(backend({ runStats: { total: { failed: 3, late: 2 } } }));
    const failed = await screen.findByRole("link", { name: /Failed/ });
    const href = failed.getAttribute("href") ?? "";
    expect(href).toContain("/runs?");
    expect(href).toContain("status=failed");
    expect(href).toContain("after=");
    expect(failed).toHaveTextContent("3");
    const late = screen.getByRole("link", { name: /Late/ });
    expect(late.getAttribute("href")).toContain("late=1&after=");
    // The Runs page's datetime-local field takes local YYYY-MM-DDTHH:mm.
    expect(new URL(href, "http://x").searchParams.get("after")).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/);
  });

  it("failing now lists jobs whose latest run failed", async () => {
    const id = "abcdef12-0000-0000-0000-000000000000";
    const b = backend({
      jobSummaries: [
        create(JobSummarySchema, {
          name: "nightly",
          recentRuns: [create(RunBriefSchema, { id, status: RunStatus.FAILED, finishedAt: timestampFromMs(Date.now() - 2 * hour) })],
        }),
      ],
    });
    open(b);
    const link = await screen.findByRole("link", { name: "nightly" });
    expect(link).toHaveAttribute("href", "/jobs/nightly");
    expect(screen.getByRole("link", { name: "abcdef12" })).toHaveAttribute("href", `/runs/${id}`);
    expect(screen.getByText("2h ago")).toBeInTheDocument();
    expect(b.listJobSummaries).toHaveBeenCalledWith(expect.objectContaining({ latestStatuses: [RunStatus.FAILED], recentRuns: 1 }));
  });

  it("empty failing now says so", async () => {
    open(backend());
    expect(await screen.findByText("No job's latest run failed.")).toBeInTheDocument();
  });

  it("late runs are listed", async () => {
    const b = backend({ runs: [run({ id: "99999999-0000-0000-0000-000000000000", jobName: "slow", status: RunStatus.RUNNING, lateAt: timestampFromMs(Date.now() - 2 * hour) })] });
    open(b);
    const late = (await screen.findByRole("heading", { name: "Late runs" })).closest("section") as HTMLElement;
    expect(await within(late).findByText("slow")).toBeInTheDocument();
    expect(within(late).getByText(/^2 ?h/)).toBeInTheDocument();
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ late: true, pageSize: 10 }));
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ waitingForApproval: true, pageSize: 10 }));
    expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ waitingForEvent: true, pageSize: 10 }));
  });

  it("next runs shows the earliest 10 across schedules, skipping paused", async () => {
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

  it("a failing section shows its own error and Retry", async () => {
    const b = backend({ health: { apiVersion: "t", components: allOk, workers: { state: HealthState.OK } } });
    b.getRunStats.mockImplementation(() => {
      throw new ConnectError("stats broke", Code.Internal);
    });
    open(b);
    const last24 = (await screen.findByRole("heading", { name: "Last 24 hours" })).closest("section") as HTMLElement;
    expect(await within(last24).findByRole("alert")).toBeInTheDocument();
    expect(within(last24).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    const health = screen.getByRole("heading", { name: "Health" }).closest("section") as HTMLElement;
    expect(await within(health).findByText("Slack alerts")).toBeInTheDocument();
    expect(within(health).queryByRole("alert")).not.toBeInTheDocument();
  });
});
