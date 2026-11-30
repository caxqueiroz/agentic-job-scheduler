import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { JobSummarySchema, RunBriefSchema, RunStatsSchema, ScheduledJobSchema, StatsBucket } from "../../gen/ajs/v1/insights_pb";
import { RunSchema, RunStatus } from "../../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../../gen/ajs/v1/schedule_pb";
import { attentionItems, hasMore } from "./attention";
import { chartRows, statsBucket, successRate } from "./stats";
import { upcomingGroups } from "./upcoming";

const hour = 3_600_000;
// Tests run in America/Sao_Paulo (UTC-3, no DST): 2026-12-01 10:00 local.
const now = new Date("2026-12-01T13:00:00Z");

const bucket = (startMs: number, over: { succeeded?: number; failed?: number; running?: number; pending?: number; cancelled?: number; cancelling?: number } = {}) =>
  create(RunStatsSchema, { start: timestampFromMs(startMs), ...over });

describe("stats", () => {
  it("buckets per hour up to 24 hours and per day after", () => {
    expect(statsBucket("1h")).toBe(StatsBucket.HOUR);
    expect(statsBucket("12h")).toBe(StatsBucket.HOUR);
    expect(statsBucket("24h")).toBe(StatsBucket.HOUR);
    expect(statsBucket("7d")).toBe(StatsBucket.DAY);
    expect(statsBucket("30d")).toBe(StatsBucket.DAY);
  });

  it("chart rows label hours and days in the zone and fold cancelling into cancelled", () => {
    const rows = chartRows([bucket(now.getTime(), { succeeded: 2, failed: 1, cancelled: 1, cancelling: 2, pending: 3 })], StatsBucket.HOUR, "America/Sao_Paulo");
    expect(rows).toEqual([{ time: "10:00", succeeded: 2, failed: 1, running: 0, queued: 3, cancelled: 3 }]);
    const days = chartRows([bucket(Date.parse("2026-11-30T03:00:00Z"))], StatsBucket.DAY, "America/Sao_Paulo");
    expect(days[0].time).toBe("Nov 30");
  });

  it("success rate is succeeded over finished, with one point per bucket", () => {
    const total = create(RunStatsSchema, { succeeded: 3, failed: 1, cancelled: 5 });
    const r = successRate(total, [bucket(0, { succeeded: 1, failed: 1 }), bucket(hour), bucket(2 * hour, { succeeded: 2 })]);
    expect(r.percent).toBe(75);
    expect(r.finished).toBe(4);
    expect(r.points).toEqual([50, null, 100]);
  });

  it("success rate with no finished runs is null", () => {
    expect(successRate(create(RunStatsSchema, {}), []).percent).toBeNull();
    expect(successRate(undefined, []).percent).toBeNull();
  });
});

describe("attentionItems", () => {
  const r = (id: string, job: string, atMs: number) => create(RunSchema, { id, jobName: job, createdAt: timestampFromMs(atMs), startedAt: timestampFromMs(atMs) });

  it("merges failed jobs, late runs and waiting runs, newest first, once per run", () => {
    const failed = create(JobSummarySchema, {
      name: "broken",
      recentRuns: [create(RunBriefSchema, { id: "f1", status: RunStatus.FAILED, createdAt: timestampFromMs(5 * hour), finishedAt: timestampFromMs(6 * hour) })],
    });
    const items = attentionItems({
      failedJobs: [failed],
      late: [r("l1", "slow", 2 * hour)],
      approval: [r("a1", "gated", 4 * hour), r("l1", "slow", 2 * hour)],
      event: [r("e1", "hook", 3 * hour)],
    });
    expect(items.map((i) => [i.job, i.reason, i.runId])).toEqual([
      ["broken", "Failed", "f1"],
      ["gated", "Waiting for approval", "a1"],
      ["hook", "Waiting for event", "e1"],
      ["slow", "Late", "l1"],
    ]);
    expect(items[0].at).toBe(6 * hour);
  });
});

describe("hasMore", () => {
  it("is true when any answered list has another page", () => {
    expect(hasMore([{ nextPageToken: "" }, undefined, { nextPageToken: "x" }])).toBe(true);
    expect(hasMore([{ nextPageToken: "" }, undefined])).toBe(false);
  });
});

describe("upcomingGroups", () => {
  const sched = (job: string, times: number[], paused = false) =>
    create(ScheduledJobSchema, {
      schedule: create(JobScheduleSchema, { jobName: job, timezone: "UTC", paused, description: `rule of ${job}` }),
      runTimes: times.map(timestampFromMs),
    });

  it("takes each job once at its next run, skips paused ones, and groups them by local day", () => {
    const t = now.getTime();
    // 10:00 local now: +1h and +13h are today, +15h is tomorrow, +40h the day after.
    const groups = upcomingGroups(
      [sched("a", [t + hour, t + 2 * hour, t + 3 * hour]), sched("b", [t + 13 * hour]), sched("c", [t + 15 * hour]), sched("d", [t + 40 * hour]), sched("p", [t + 2 * hour], true)],
      now,
      8,
    );
    expect(groups.map((g) => g.label)).toEqual(["Today", "Tomorrow", "Thu, Dec 3"]);
    expect(groups[0].items.map((u) => u.job)).toEqual(["a", "b"]);
    expect(groups[0].items[0].rule).toBe("rule of a");
    expect(groups[0].items[0].time).toBe("11:00");
  });

  it("stops at the limit", () => {
    const t = now.getTime();
    const jobs = Array.from({ length: 20 }, (_, i) => sched(`j${i}`, [t + (i + 1) * 60_000]));
    const groups = upcomingGroups(jobs, now, 8);
    expect(groups.flatMap((g) => g.items).map((u) => u.job)).toEqual(["j0", "j1", "j2", "j3", "j4", "j5", "j6", "j7"]);
  });
});
