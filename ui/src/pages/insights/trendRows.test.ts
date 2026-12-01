import { create } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { GetRunStatsResponseSchema } from "../../gen/ajs/v1/insights_pb";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { readFilters } from "../runsFilters";
import { hasRuns, rateText, runSeries, trendRows, usd } from "./trendRows";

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

describe("rateText", () => {
  it.each([
    [1320, 1320, "100%"],
    [0, 1320, "0%"],
    [1316, 1320, "99.7%"],
    [3, 4, "75.0%"],
    // Never rounds up to 100% or down to 0% while some run failed or succeeded.
    [99_999, 100_000, "99.9%"],
    [1, 100_000, "0.1%"],
  ])("%i of %i is %s", (succeeded, finished, want) => {
    expect(rateText(succeeded, finished)).toBe(want);
  });
});

describe("trendRows rate", () => {
  it("is not 100 while a run of the bucket failed", () => {
    const r = create(GetRunStatsResponseSchema, { buckets: [{ start: timestampFromMs(range.from.getTime()), succeeded: 9_999, failed: 1 }] });
    expect(trendRows(r, range)[0].rate).toBe(99.9);
  });
});

describe("usd", () => {
  it.each([
    [0, "$0"],
    [1.2e-7, "$0.00000012"],
    [0.000_004_56, "$0.0000046"],
    [0.5, "$0.5"],
    [0.0675, "$0.068"],
    [0.996, "$1.00"],
    [1.5, "$1.50"],
    [12_345.678, "$12,345.68"],
    [1e21, "$1,000,000,000,000,000,000,000.00"],
  ])("%s is %s", (v, want) => {
    expect(usd(v)).toBe(want);
  });
});
