import { describe, expect, it } from "vitest";

import { StatsBucket } from "../../gen/ajs/v1/insights_pb";
import { localDayKey } from "../../time";
import { colorStep, colorSteps, columnsFor, dayColumns, dayTotals, hourGrid, jobDayGrid, monthGrid, monthsIn, weekColumns } from "./heatmaps";

const local = (y: number, m: number, d: number, h = 0) => new Date(y, m - 1, d, h);
const keys = (cols: { from: Date }[]) => cols.map((c) => localDayKey(c.from));

describe("dayColumns", () => {
  it("is one column per local day of [from, to)", () => {
    const cols = dayColumns({ from: local(2026, 11, 1), to: local(2026, 11, 4) });
    expect(keys(cols)).toEqual(["2026-11-01", "2026-11-02", "2026-11-03"]);
    expect(cols[2].to.getTime()).toBe(local(2026, 11, 4).getTime());
  });
});

describe("weekColumns", () => {
  it("starts weeks on Monday and clips the first and last to the range", () => {
    // 2026-11-04 is a Wednesday; 2026-11-20 a Friday.
    const cols = weekColumns({ from: local(2026, 11, 4), to: local(2026, 11, 20) });
    expect(keys(cols)).toEqual(["2026-11-04", "2026-11-09", "2026-11-16"]);
    expect(cols[0].to.getTime()).toBe(local(2026, 11, 9).getTime());
    expect(cols[2].to.getTime()).toBe(local(2026, 11, 20).getTime());
  });

  it("is chosen for a weekly range", () => {
    const range = { from: local(2026, 1, 5), to: local(2026, 3, 2) };
    expect(columnsFor({ ...range, bucket: StatsBucket.WEEK })).toHaveLength(8);
    expect(columnsFor({ ...range, bucket: StatsBucket.DAY })).toHaveLength(56);
  });
});

describe("jobDayGrid", () => {
  it("has a row per job with zeros on the days without failures", () => {
    const cols = dayColumns({ from: local(2026, 11, 1), to: local(2026, 11, 5) });
    const grid = jobDayGrid(
      [
        { job: "job-b", day: local(2026, 11, 2), failed: 1 },
        { job: "job-a", day: local(2026, 11, 1), failed: 2 },
        { job: "job-a", day: local(2026, 11, 4), failed: 3 },
      ],
      cols,
    );
    expect(grid).toEqual([
      { job: "job-a", counts: [2, 0, 0, 3] },
      { job: "job-b", counts: [0, 1, 0, 0] },
    ]);
  });

  it("sums the days of each week when the columns are weeks", () => {
    const cols = weekColumns({ from: local(2026, 11, 2), to: local(2026, 11, 16) });
    const grid = jobDayGrid(
      [
        { job: "job-a", day: local(2026, 11, 2), failed: 1 },
        { job: "job-a", day: local(2026, 11, 8), failed: 2 },
        { job: "job-a", day: local(2026, 11, 9), failed: 4 },
        { job: "job-a", day: local(2026, 11, 15), failed: 8 },
      ],
      cols,
    );
    expect(grid).toEqual([{ job: "job-a", counts: [3, 12] }]);
  });

  it("drops cells outside the range", () => {
    const cols = dayColumns({ from: local(2026, 11, 1), to: local(2026, 11, 3) });
    expect(jobDayGrid([{ job: "job-a", day: local(2026, 11, 5), failed: 1 }], cols)).toEqual([{ job: "job-a", counts: [0, 0] }]);
  });
});

describe("colorStep", () => {
  it("is 0 for no failures and the top step for the maximum", () => {
    expect(colorStep(0, 10)).toBe(0);
    expect(colorStep(0, 0)).toBe(0);
    expect(colorStep(10, 10)).toBe(colorSteps);
    expect(colorStep(1, 1)).toBe(colorSteps);
  });

  it("gives any failure at least the first step", () => {
    expect(colorStep(1, 1000)).toBe(1);
    expect(colorStep(500, 1000)).toBe(2);
    expect(colorStep(501, 1000)).toBe(3);
  });
});

describe("hourGrid", () => {
  it("is 7 rows by 24 hours, zero where nothing failed", () => {
    const g = hourGrid([
      { weekday: 0, hour: 9, failed: 3 },
      { weekday: 6, hour: 23, failed: 1 },
    ]);
    expect(g).toHaveLength(7);
    expect(g.every((r) => r.length === 24)).toBe(true);
    expect(g[0][9]).toBe(3);
    expect(g[6][23]).toBe(1);
    expect(g.flat().reduce((a, b) => a + b, 0)).toBe(4);
  });
});

describe("dayTotals", () => {
  it("sums every job's failures per local day", () => {
    const t = dayTotals([
      { job: "job-a", day: local(2026, 11, 3), failed: 2 },
      { job: "job-b", day: local(2026, 11, 3), failed: 1 },
      { job: "job-a", day: local(2026, 11, 4), failed: 5 },
    ]);
    expect(t.get("2026-11-03")).toBe(3);
    expect(t.get("2026-11-04")).toBe(5);
  });
});

describe("monthsIn", () => {
  it("lists the months a range touches", () => {
    expect(monthsIn({ from: local(2026, 10, 20), to: local(2026, 12, 2) })).toEqual([
      { year: 2026, month: 10 },
      { year: 2026, month: 11 },
      { year: 2026, month: 12 },
    ]);
  });

  it("keeps the most recent three", () => {
    expect(monthsIn({ from: local(2025, 12, 2), to: local(2026, 4, 1) })).toEqual([
      { year: 2026, month: 1 },
      { year: 2026, month: 2 },
      { year: 2026, month: 3 },
    ]);
  });
});

describe("monthGrid", () => {
  it("starts on Monday, with nulls before the 1st and after the last day", () => {
    // November 2026 starts on a Sunday.
    const weeks = monthGrid(2026, 11);
    expect(weeks[0]).toEqual([null, null, null, null, null, null, "2026-11-01"]);
    expect(weeks[1][0]).toBe("2026-11-02");
    const last = weeks[weeks.length - 1];
    expect(last[0]).toBe("2026-11-30");
    expect(last.slice(1)).toEqual([null, null, null, null, null, null]);
    expect(weeks.every((w) => w.length === 7)).toBe(true);
  });

  it("has a full first week for a month that starts on Monday", () => {
    // June 2026 starts on a Monday.
    expect(monthGrid(2026, 6)[0][0]).toBe("2026-06-01");
  });
});
