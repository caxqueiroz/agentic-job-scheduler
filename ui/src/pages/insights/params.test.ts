import { describe, expect, it } from "vitest";

import { StatsBucket } from "../../gen/ajs/v1/insights_pb";
import { localDayKey } from "../../time";
import { resolveRange } from "./params";

// 2026-12-01 15:30 local.
const now = new Date(2026, 11, 1, 15, 30);
const day = (d: Date) => localDayKey(d);
const at = (y: number, m: number, d: number) => new Date(y, m - 1, d).getTime();

describe("resolveRange", () => {
  it("30d ends at the start of tomorrow and starts 30 days before, by day", () => {
    const { range, error } = resolveRange({ range: "30d", from: "", to: "" }, now);
    expect(error).toBeNull();
    expect(range.key).toBe("30d");
    expect(day(range.from)).toBe("2026-11-02");
    expect(day(range.to)).toBe("2026-12-02");
    expect(range.from.getTime()).toBe(at(2026, 11, 2));
    expect(range.to.getTime()).toBe(at(2026, 12, 2));
    expect(range.bucket).toBe(StatsBucket.DAY);
  });

  it("defaults to 30d, also for an unknown key", () => {
    expect(resolveRange({ range: "", from: "", to: "" }, now).range.key).toBe("30d");
    expect(resolveRange({ range: "5y", from: "", to: "" }, now).range.key).toBe("30d");
  });

  it.each([
    ["7d", "2026-11-25", StatsBucket.DAY],
    ["90d", "2026-09-03", StatsBucket.DAY],
    ["12m", "2025-12-02", StatsBucket.WEEK],
  ] as const)("%s starts on %s with its bucket", (key, from, bucket) => {
    const { range, error } = resolveRange({ range: key, from: "", to: "" }, now);
    expect(error).toBeNull();
    expect(day(range.from)).toBe(from);
    expect(day(range.to)).toBe("2026-12-02");
    expect(range.bucket).toBe(bucket);
  });

  it("a custom range includes its to day, by day up to 120 days", () => {
    const { range, error } = resolveRange({ range: "custom", from: "2026-10-01", to: "2026-10-31" }, now);
    expect(error).toBeNull();
    expect(range.key).toBe("custom");
    expect(range.from.getTime()).toBe(at(2026, 10, 1));
    expect(range.to.getTime()).toBe(at(2026, 11, 1));
    expect(range.bucket).toBe(StatsBucket.DAY);
  });

  it("a one-day custom range is valid", () => {
    const { range, error } = resolveRange({ range: "custom", from: "2026-10-01", to: "2026-10-01" }, now);
    expect(error).toBeNull();
    expect(range.to.getTime()).toBe(at(2026, 10, 2));
  });

  it("a custom range over 120 days is by week", () => {
    const { range, error } = resolveRange({ range: "custom", from: "2026-01-01", to: "2026-06-30" }, now);
    expect(error).toBeNull();
    expect(range.bucket).toBe(StatsBucket.WEEK);
  });

  it("a custom range with from after to gives an error message", () => {
    const { error } = resolveRange({ range: "custom", from: "2026-11-10", to: "2026-11-01" }, now);
    expect(error).toMatch(/after/);
  });

  it("a custom range over 400 days gives an error message", () => {
    const { error } = resolveRange({ range: "custom", from: "2025-01-01", to: "2026-11-30" }, now);
    expect(error).toMatch(/400 days/);
  });

  it("a custom range of exactly 400 days is valid", () => {
    // 2025-10-28 + 400 days is 2026-12-02; the to day is the day before.
    expect(resolveRange({ range: "custom", from: "2025-10-28", to: "2026-12-01" }, now).error).toBeNull();
  });

  it("a custom range with a missing or bad date gives an error message", () => {
    expect(resolveRange({ range: "custom", from: "", to: "2026-11-01" }, now).error).toMatch(/Pick/);
    expect(resolveRange({ range: "custom", from: "2026-02-30", to: "2026-03-01" }, now).error).toMatch(/Pick/);
  });
});
