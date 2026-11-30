import { describe, expect, it } from "vitest";

import { Weekday } from "../../gen/ajs/v1/calendar_pb";
import { businessDays, inDays, monthColumns, upcomingHolidays, yearWeeks } from "./yearGrid";

const satSun = [Weekday.SATURDAY, Weekday.SUNDAY];

describe("yearWeeks", () => {
  it("lays 2026 out in Monday-first week columns", () => {
    const w = yearWeeks(2026);
    expect(w).toHaveLength(53);
    expect(w.every((c) => c.length === 7)).toBe(true);
    // 2026-01-01 is a Thursday: row 3 of the first column.
    expect(w[0]).toEqual([null, null, null, "2026-01-01", "2026-01-02", "2026-01-03", "2026-01-04"]);
    expect(w[52]).toEqual(["2026-12-28", "2026-12-29", "2026-12-30", "2026-12-31", null, null, null]);
    expect(w.flat().filter((d) => d !== null)).toHaveLength(365);
  });

  it("needs 54 columns for a leap year that starts on a Sunday", () => {
    const w = yearWeeks(2040);
    expect(w).toHaveLength(54);
    expect(w[0][6]).toBe("2040-01-01");
    expect(w[53][0]).toBe("2040-12-31");
    expect(w.flat().filter((d) => d !== null)).toHaveLength(366);
  });
});

describe("monthColumns", () => {
  it("gives the column where each month starts", () => {
    const cols = monthColumns(yearWeeks(2026));
    expect(cols).toHaveLength(12);
    expect(cols[0]).toBe(0);
    // 2026-02-01 is a Sunday in the week of Jan 26: column 4.
    expect(cols[1]).toBe(4);
    expect(cols[11]).toBe(48);
  });
});

describe("businessDays", () => {
  it.each([
    { name: "no holidays", holidays: [], want: 261 },
    { name: "a weekday holiday", holidays: ["2026-12-25"], want: 260 },
    { name: "a holiday on a Saturday counts once", holidays: ["2026-12-26"], want: 261 },
    { name: "another year's holiday is ignored", holidays: ["2027-01-01"], want: 261 },
  ])("$name", ({ holidays, want }) => {
    expect(businessDays(2026, satSun, holidays.map((date) => ({ date, name: "Synthetic" })))).toBe(want);
  });

  it("counts every day with no weekend", () => {
    expect(businessDays(2026, [], [])).toBe(365);
  });
});

describe("upcomingHolidays", () => {
  const hs = [
    { date: "2026-01-01", name: "Synthetic New Year" },
    { date: "2026-12-01", name: "Synthetic Today" },
    { date: "2026-12-25", name: "Synthetic Winter Day" },
    { date: "2027-01-01", name: "Synthetic New Year 2027" },
  ];
  it("lists holidays from today on, across the year's end, with the days to go", () => {
    const got = upcomingHolidays(hs, new Date(2026, 11, 1, 12), 3);
    expect(got.map((h) => [h.date, h.days])).toEqual([
      ["2026-12-01", 0],
      ["2026-12-25", 24],
      ["2027-01-01", 31],
    ]);
  });
  it("stops at the limit", () => {
    expect(upcomingHolidays(hs, new Date(2026, 11, 1, 12), 1)).toHaveLength(1);
  });
});

describe("inDays", () => {
  it.each([
    [0, "today"],
    [1, "tomorrow"],
    [24, "in 24 days"],
  ])("%i -> %s", (n, want) => {
    expect(inDays(n)).toBe(want);
  });
});
