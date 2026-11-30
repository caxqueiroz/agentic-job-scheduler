import { describe, expect, it } from "vitest";

import { coverageOf } from "./calendarCoverage";
import { isCivilDate, monthWeeks, shortDate } from "./dates";

const today = new Date(2026, 11, 1, 12);

describe("coverageOf", () => {
  it("is red with no holidays and green far ahead", () => {
    expect(coverageOf("", today)).toMatchObject({ tone: "red", text: "No holidays entered" });
    expect(coverageOf("2027-12-31", today)).toMatchObject({ tone: "green", text: "Holidays through 2027-12-31" });
  });

  it("turns amber at 60 days and stays green at 61", () => {
    expect(coverageOf("2027-01-30", today)).toMatchObject({ tone: "amber", text: "Ends in 60 days", days: 60 });
    expect(coverageOf("2027-01-31", today)).toMatchObject({ tone: "green" });
  });

  it("counts the last days, and says when the list has ended", () => {
    expect(coverageOf("2026-12-31", today)).toMatchObject({ tone: "amber", text: "Ends in 30 days" });
    expect(coverageOf("2026-11-29", today)).toMatchObject({ tone: "amber", text: "Ended 2 days ago" });
  });
});

describe("dates", () => {
  it("validates real dates only", () => {
    expect(isCivilDate("2028-02-29")).toBe(true);
    expect(isCivilDate("2027-02-29")).toBe(false);
    expect(isCivilDate("2027-1-1")).toBe(false);
  });
  it("lays months out Monday first", () => {
    const weeks = monthWeeks(2026, 12); // Dec 1 2026 is a Tuesday
    expect(weeks[0]).toEqual([null, 1, 2, 3, 4, 5, 6]);
    expect(weeks.at(-1)).toEqual([28, 29, 30, 31, null, null, null]);
  });
  it("writes short dates", () => {
    expect(shortDate("2026-12-25")).toBe("Dec 25");
  });
});
