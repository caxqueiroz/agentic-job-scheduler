import { create } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { screen, waitFor, within } from "@testing-library/react";
import { Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { FailureClass } from "../../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../../gen/ajs/v1/schedule_pb";
import { backend, jobFailure, renderPage, t0, taskStats } from "../../test/backend";
import { localDayKey } from "../../time";
import { OverviewTab } from "./OverviewTab";

function show(b: ReturnType<typeof backend>) {
  return renderPage(
    b,
    <Routes>
      <Route path="/jobs/:name/overview" element={<OverviewTab />} />
    </Routes>,
    "/jobs/digest/overview",
  );
}

// thirtyDays is 30 day buckets at local midnights, today last.
function thirtyDays(over: (i: number) => Record<string, unknown> = () => ({})) {
  const today = new Date();
  return Array.from({ length: 30 }, (_, i) => ({
    start: timestampFromMs(new Date(today.getFullYear(), today.getMonth(), today.getDate() - 29 + i).getTime()),
    ...over(i),
  }));
}

const stats = (total: Record<string, unknown>, buckets = thirtyDays()) => ({ buckets, total });

describe("OverviewTab", () => {
  it("asks for 30 local-midnight day buckets in the browser's zone, and the same window for task stats", async () => {
    const b = backend({ runStats: stats({ succeeded: 1 }) });
    show(b);
    await screen.findByText("Success rate");
    const req = b.getRunStats.mock.calls[0][0];
    const from = new Date(Number(req.from!.seconds) * 1000);
    const today = new Date();
    expect(localDayKey(from)).toBe(localDayKey(new Date(today.getFullYear(), today.getMonth(), today.getDate() - 29)));
    expect([from.getHours(), from.getMinutes()]).toEqual([0, 0]);
    expect(req.jobName).toBe("digest");
    expect(req.timeZone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
    await screen.findByText("Slowest tasks");
    await waitFor(() => expect(b.getTaskStats).toHaveBeenCalled());
    expect(b.getTaskStats.mock.calls[0][0].from!.seconds).toBe(req.from!.seconds);
  });

  it("shows the success rate, runs, failures, p50 and cost per run", async () => {
    show(
      backend({
        runStats: stats({
          succeeded: 8,
          failed: 2,
          durationP50: durationFromMs(12_000),
          costPusd: 500_000_000_000n,
        }),
      }),
    );
    const tile = async (label: string) => (await screen.findByText(label)).parentElement!;
    expect(within(await tile("Success rate")).getByText("80%")).toBeInTheDocument();
    expect(within(await tile("Runs")).getByText("10")).toBeInTheDocument();
    expect(within(await tile("Failures")).getByText("2")).toBeInTheDocument();
    expect(within(await tile("p50 duration")).getByText("12.0s")).toBeInTheDocument();
    expect(within(await tile("Cost per run")).getByText("$0.05")).toBeInTheDocument();
  });

  it("shows a dash for the success rate when nothing finished", async () => {
    show(backend({ runStats: stats({ running: 1 }) }));
    const label = await screen.findByText("Success rate");
    expect(within(label.parentElement!).getByText("—")).toBeInTheDocument();
  });

  it("marks an incomplete cost", async () => {
    show(backend({ runStats: stats({ succeeded: 10, costPusd: 1_000_000_000_000n, costIncomplete: true }) }));
    expect(await screen.findByText("$0.1 (incomplete)")).toBeInTheDocument();
  });

  it("gives the charts one row per day", async () => {
    show(
      backend({
        runStats: stats(
          { succeeded: 3, failed: 1 },
          thirtyDays((i) => (i === 29 ? { succeeded: 3, failed: 1, durationP50: durationFromMs(5000), durationP95: durationFromMs(9000) } : {})),
        ),
      }),
    );
    const runs = await screen.findByRole("table", { name: "Runs per day" });
    const rows = within(runs).getAllByRole("row");
    expect(rows).toHaveLength(31);
    expect(within(rows[0]).getAllByRole("columnheader").map((c) => c.textContent)).toEqual(["day", "Succeeded", "Failed", "Other"]);
    expect(within(rows[30]).getAllByRole("cell").map((c) => c.textContent)).toEqual(["3", "1", "0"]);

    const dur = await screen.findByRole("table", { name: "Duration p50 and p95" });
    const drows = within(dur).getAllByRole("row");
    expect(drows).toHaveLength(31);
    // A day without a p50 is a gap, not zero.
    expect(within(drows[1]).getAllByRole("cell").map((c) => c.textContent)).toEqual(["", ""]);
    expect(within(drows[30]).getAllByRole("cell").map((c) => c.textContent)).toEqual(["5.0s", "9.0s"]);
  });

  it("shows no chart for a job without runs", async () => {
    show(backend({ runStats: stats({}) }));
    expect(await screen.findByText("No runs in the last 30 days")).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: "Runs per day" })).not.toBeInTheDocument();
    expect(screen.queryByRole("table", { name: "Duration p50 and p95" })).not.toBeInTheDocument();
  });

  it("lists recent failures with class badge, task, summary and run link", async () => {
    const b = backend({ jobFailures: [jobFailure("run-abcdef123456", { failureClass: FailureClass.RATE_LIMIT })] });
    show(b);
    const table = await screen.findByRole("table", { name: "Recent failures" });
    expect(within(table).getByText("rate limit")).toBeInTheDocument();
    expect(within(table).getByText("summarize")).toBeInTheDocument();
    expect(within(table).getByText(/quota \(HTTP 429\)/)).toBeInTheDocument();
    expect(within(table).getByRole("link", { name: "run-abcd" })).toHaveAttribute("href", "/runs/run-abcdef123456");
    expect(b.listJobFailures.mock.calls[0][0]).toMatchObject({ jobName: "digest", limit: 5 });
  });

  it("says so when there are no failures", async () => {
    show(backend());
    expect(await screen.findByText("No failures.")).toBeInTheDocument();
  });

  it("reads the trend of the slowest tasks as text", async () => {
    show(
      backend({
        taskStats: {
          tasks: [
            taskStats("slow", { durationP50: durationFromMs(20_000), previousP50: durationFromMs(10_000) }),
            taskStats("quick", { durationP50: durationFromMs(5_000), previousP50: durationFromMs(10_000) }),
            taskStats("flat", { durationP50: durationFromMs(10_500), previousP50: durationFromMs(10_000) }),
            taskStats("new", { durationP50: durationFromMs(1_000) }),
          ],
        },
      }),
    );
    const table = await screen.findByRole("table", { name: "Slowest tasks" });
    const row = (task: string) => within(table).getByText(task).closest("tr")!;
    expect(within(row("slow")).getByText("slower by 100%")).toBeInTheDocument();
    expect(within(row("quick")).getByText("faster by 50%")).toBeInTheDocument();
    expect(within(row("flat")).getByText("steady")).toBeInTheDocument();
    expect(within(row("new")).getByText("steady")).toBeInTheDocument();
    expect(within(row("slow")).getByText("10%")).toBeInTheDocument();
    // Slowest first.
    expect(within(table).getAllByRole("row")[1]).toBe(row("slow"));
  });

  it("shows only the five slowest tasks", async () => {
    const tasks = Array.from({ length: 7 }, (_, i) => taskStats(`t${i}`, { durationP50: durationFromMs((i + 1) * 1000) }));
    show(backend({ taskStats: { tasks } }));
    const table = await screen.findByRole("table", { name: "Slowest tasks" });
    expect(within(table).getAllByRole("row")).toHaveLength(6);
    expect(within(table).queryByText("t0")).not.toBeInTheDocument();
  });

  it("shows the next five runs in the schedule's zone, with a link to the Schedule tab", async () => {
    const nextRunTimes = Array.from({ length: 7 }, (_, i) => timestampFromMs(t0 + i * 86_400_000));
    show(
      backend({
        schedules: {
          digest: create(JobScheduleSchema, { description: "daily", timezone: "America/Sao_Paulo", nextRunTimes }),
        },
      }),
    );
    const section = (await screen.findByRole("heading", { name: "Next runs" })).closest("section")!;
    expect(await within(section).findAllByRole("listitem")).toHaveLength(5);
    expect(within(section).getByText(/Jan 2, 2026, 06:00/)).toBeInTheDocument();
    expect(within(section).getByText(/America\/Sao_Paulo/)).toBeInTheDocument();
    expect(within(section).getByRole("link", { name: "Schedule" })).toHaveAttribute("href", "/jobs/digest/schedule");
  });

  it("says there is no schedule when getSchedule answers NotFound", async () => {
    show(backend());
    expect(await screen.findByText("No schedule.")).toBeInTheDocument();
  });

  it("lets one failing block show its own error while the others work", async () => {
    show(
      backend({
        insightsError: new ConnectError("insights down", Code.Unavailable),
        schedules: { digest: create(JobScheduleSchema, { timezone: "UTC", nextRunTimes: [timestampFromMs(t0)] }) },
      }),
    );
    const section = (await screen.findByRole("heading", { name: "Next runs" })).closest("section")!;
    expect(await within(section).findByText(/Jan 2, 2026, 09:00/)).toBeInTheDocument();
    expect((await screen.findAllByText(/insights down/)).length).toBeGreaterThanOrEqual(3);
    expect(screen.getAllByRole("button", { name: "Retry" }).length).toBeGreaterThanOrEqual(3);
  });
});
