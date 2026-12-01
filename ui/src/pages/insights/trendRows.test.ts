import { create } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { GetRunStatsResponseSchema } from "../../gen/ajs/v1/insights_pb";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { readFilters } from "../runsFilters";
import { hasRuns, runSeries, trendRows } from "./trendRows";

const local = (y: number, m: number, d: number) => new Date(y, m - 1, d);
const range = { from: local(2026, 11, 2), to: local(2026, 11, 4) };

const stats = create(GetRunStatsResponseSchema, {
  buckets: [
    {
      start: timestampFromMs(local(2026, 11, 2).getTime()),
      succeeded: 3,
      failed: 1,
      cancelled: 1,
      cancelling: 1,
      late: 2,
      durationP50: durationFromMs(12_000),
      durationP95: durationFromMs(30_000),
      costPusd: 1_500_000_000_000n,
      costIncomplete: true,
    },
    { start: timestampFromMs(local(2026, 11, 3).getTime()), running: 2 },
  ],
  total: { succeeded: 3, failed: 1, running: 2, cancelled: 1, cancelling: 1 },
});

describe("trendRows", () => {
  it("is one row per bucket with its local day and window", () => {
    const rows = trendRows(stats, range);
    expect(rows.map((r) => r.day)).toEqual(["2026-11-02", "2026-11-03"]);
    expect(rows[1].window.from.getTime()).toBe(local(2026, 11, 3).getTime());
    expect(rows[1].window.to.getTime()).toBe(local(2026, 11, 4).getTime());
  });

  it("counts, rate, durations, late and cost in dollars", () => {
    const [a] = trendRows(stats, range);
    expect(a).toMatchObject({ succeeded: 3, failed: 1, cancelled: 2, late: 2, rate: 75, p50: 12_000, p95: 30_000, cost: 1.5, costIncomplete: true });
  });

  it("leaves a gap (no value) where nothing finished or nothing succeeded", () => {
    const [, b] = trendRows(stats, range);
    expect(b.rate).toBeUndefined();
    expect(b.p50).toBeUndefined();
    expect(b.p95).toBeUndefined();
    expect(b.cost).toBe(0);
  });
});

describe("hasRuns", () => {
  it("is false with no total or a zero total", () => {
    expect(hasRuns(create(GetRunStatsResponseSchema, {}))).toBe(false);
    expect(hasRuns(create(GetRunStatsResponseSchema, { total: {} }))).toBe(false);
    expect(hasRuns(stats)).toBe(true);
  });
});

describe("runSeries", () => {
  it("drills cancelled into cancelled and cancelling", () => {
    const cancelled = runSeries.find((s) => s.label === "Cancelled");
    expect(cancelled?.statuses).toEqual([RunStatus.CANCELLED, RunStatus.CANCELLING]);
    const params = new URLSearchParams(cancelled?.href({ job: "a", window: range }).split("?")[1]);
    expect(readFilters(params).statuses).toEqual([RunStatus.CANCELLED, RunStatus.CANCELLING]);
    expect(params.get("job")).toBe("a");
  });
});
