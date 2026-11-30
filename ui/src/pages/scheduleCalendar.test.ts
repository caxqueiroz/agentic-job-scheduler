import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, it } from "vitest";

import { HolidaySchema } from "../gen/ajs/v1/calendar_pb";
import { ScheduledJobSchema, type ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { JobScheduleSchema } from "../gen/ajs/v1/schedule_pb";
import { holidaysByDay, jobHue, jobHues, monthGrid, placeRuns, spanDays, timelineRows, weekDays, windowFor } from "./scheduleCalendar";

// The tests build instants with local-time constructors, so they hold in any
// browser zone (vitest pins one west of UTC; see vitest.config.ts).
const local = (y: number, m: number, d: number, h = 0, min = 0) => new Date(y, m - 1, d, h, min);

type Over = { job?: string; zone?: string; paused?: boolean; pauseNote?: string; description?: string; calendar?: string; times?: Date[]; truncated?: boolean; dates?: string[]; holidays?: [string, string][] };

function sj(o: Over = {}): ScheduledJob {
  return create(ScheduledJobSchema, {
    schedule: create(JobScheduleSchema, {
      jobName: o.job ?? "nightly",
      timezone: o.zone ?? "UTC",
      paused: o.paused ?? false,
      pauseNote: o.pauseNote ?? "",
      description: o.description ?? "",
      calendar: o.calendar ?? "",
    }),
    runTimes: (o.times ?? []).map((t) => timestampFromMs(t.getTime())),
    truncated: o.truncated ?? false,
    runDates: o.dates ?? [],
    holidays: (o.holidays ?? []).map(([date, name]) => create(HolidaySchema, { date, name })),
  });
}

describe("monthGrid", () => {
  it("starts on the Monday before the 1st and covers the month", () => {
    const g = monthGrid(2026, 12);
    expect(g).toHaveLength(5);
    expect(g[0][0]).toEqual({ key: "2026-11-30", inMonth: false });
    expect(g[0][1]).toEqual({ key: "2026-12-01", inMonth: true });
    expect(g.every((w) => w.length === 7)).toBe(true);
    const inMonth = g.flat().filter((d) => d.inMonth);
    expect(inMonth).toHaveLength(31);
    expect(inMonth[30].key).toBe("2026-12-31");
  });

  it("uses 4 to 6 rows", () => {
    expect(monthGrid(2027, 2)).toHaveLength(4);
    expect(monthGrid(2026, 8)).toHaveLength(6);
  });
});

describe("weekDays", () => {
  it("lists the 7 days from the Monday of the anchor", () => {
    expect(weekDays("2026-12-03")).toEqual(["2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-05", "2026-12-06"]);
    expect(weekDays("2026-11-30")[0]).toBe("2026-11-30");
    expect(weekDays("2026-12-06")[0]).toBe("2026-11-30");
  });
});

describe("windowFor", () => {
  it("covers a local month", () => {
    expect(windowFor("month", "2026-12-15")).toEqual({ from: local(2026, 12, 1), to: local(2027, 1, 1) });
  });
  it("covers a local week from Monday", () => {
    const w = windowFor("week", "2026-12-03");
    expect(w.from).toEqual(local(2026, 11, 30));
    expect(w.to).toEqual(local(2026, 12, 7));
  });
  it("covers 14 local days from the anchor for the timeline", () => {
    expect(windowFor("timeline", "2026-12-03")).toEqual({ from: local(2026, 12, 3), to: local(2026, 12, 17) });
  });
});

describe("spanDays", () => {
  it("lists n day keys from the anchor, across a month end", () => {
    const d = spanDays("2026-12-25", 14);
    expect(d).toHaveLength(14);
    expect(d[0]).toBe("2026-12-25");
    expect(d[7]).toBe("2027-01-01");
    expect(d[13]).toBe("2027-01-07");
  });
});

describe("jobHue", () => {
  it("is stable and one of the 8 hues", () => {
    expect(jobHues).toHaveLength(8);
    expect(new Set(jobHues).size).toBe(8);
    expect(jobHue("catalogue")).toBe(jobHue("catalogue"));
    for (const n of ["a", "nightly", "x".repeat(300), ""]) {
      expect(jobHues).toContain(jobHue(n));
    }
  });
  it("gives the demo jobs three different hues", () => {
    expect(new Set(["digest", "catalogue", "client_reports"].map(jobHue)).size).toBe(3);
  });
});

describe("timelineRows", () => {
  it("makes one row per schedule by name, paused ones too", () => {
    const rows = timelineRows([
      sj({ job: "weekly", paused: true, pauseNote: "freeze", calendar: "us", holidays: [["2026-12-25", "Christmas"]] }),
      sj({ job: "catalogue", calendar: "br", description: "Every day at 05:00", times: [local(2026, 12, 2, 5), local(2026, 12, 2, 16), local(2026, 12, 3, 5)] }),
    ]);
    expect(rows.map((r) => r.job)).toEqual(["catalogue", "weekly"]);
    const [cat, weekly] = rows;
    expect(cat).toMatchObject({ description: "Every day at 05:00", calendar: "br", paused: false, every: 0 });
    expect(cat.days.get("2026-12-02")).toEqual([local(2026, 12, 2, 5), local(2026, 12, 2, 16)]);
    expect(cat.days.get("2026-12-03")).toEqual([local(2026, 12, 3, 5)]);
    expect(weekly).toMatchObject({ paused: true, pauseNote: "freeze", calendar: "us" });
    expect(weekly.holidays.get("2026-12-25")).toBe("Christmas");
    expect(weekly.days.size).toBe(0);
  });

  it("files runs under the browser-local day", () => {
    const at = local(2026, 12, 2, 1, 30);
    const [r] = timelineRows([sj({ zone: "Pacific/Kiritimati", times: [at] })]);
    expect([...r.days.keys()]).toEqual(["2026-12-02"]);
  });

  it("marks a truncated schedule dense with its gap and run dates", () => {
    const [r] = timelineRows([
      sj({ job: "digest", truncated: true, times: [local(2026, 12, 1, 0, 0), local(2026, 12, 1, 0, 1)], dates: ["2026-12-01", "2026-12-02"] }),
    ]);
    expect(r.every).toBe(1);
    expect([...r.denseDays]).toEqual(["2026-12-01", "2026-12-02"]);
    expect(r.days.size).toBe(0);
  });
});

describe("placeRuns", () => {
  it("puts a run under its browser-local day, not the schedule's", () => {
    // A zone 14 hours ahead of most browsers: the run is on another date there.
    const at = local(2026, 12, 2, 1, 30);
    const m = placeRuns([sj({ job: "nightly", zone: "Pacific/Kiritimati", times: [at] })]);
    expect([...m.keys()]).toEqual(["2026-12-02"]);
    expect(m.get("2026-12-02")).toEqual([{ job: "nightly", at, label: "01:30 nightly", timeZone: "Pacific/Kiritimati" }]);
  });

  it("sorts a day's entries by time", () => {
    const m = placeRuns([
      sj({ job: "b", times: [local(2026, 12, 2, 9)] }),
      sj({ job: "a", times: [local(2026, 12, 2, 8), local(2026, 12, 2, 10)] }),
    ]);
    expect(m.get("2026-12-02")?.map((e) => e.label)).toEqual(["08:00 a", "09:00 b", "10:00 a"]);
  });

  it("gives a truncated schedule one entry per run date", () => {
    const m = placeRuns([
      sj({
        job: "ping",
        truncated: true,
        times: [local(2026, 12, 1, 0, 0), local(2026, 12, 1, 0, 1)],
        dates: ["2026-12-01", "2026-12-02", "2026-12-03"],
      }),
    ]);
    expect([...m.keys()]).toEqual(["2026-12-01", "2026-12-02", "2026-12-03"]);
    for (const k of m.keys()) {
      expect(m.get(k)).toEqual([{ job: "ping", label: "ping every 1 min", timeZone: "UTC", every: 1 }]);
    }
  });

  it("skips paused schedules", () => {
    expect(placeRuns([sj({ paused: true, times: [local(2026, 12, 2, 8)] })]).size).toBe(0);
  });
});

describe("holidaysByDay", () => {
  it("names holidays with their calendar and drops duplicates", () => {
    const h: [string, string][] = [["2026-12-25", "Christmas"]];
    const m = holidaysByDay([
      sj({ job: "a", calendar: "br", holidays: h }),
      sj({ job: "b", calendar: "br", holidays: h }),
      sj({ job: "c", calendar: "us", holidays: h }),
    ]);
    expect(m.get("2026-12-25")).toEqual(["br: Christmas", "us: Christmas"]);
  });
});

describe("in a zone with daylight saving", () => {
  const env = (globalThis as unknown as { process: { env: Record<string, string | undefined> } }).process.env;
  const original = env.TZ;
  afterEach(() => {
    if (original === undefined) delete env.TZ;
    else env.TZ = original;
  });

  it("monthGrid counts rows in calendar days across a fall-back", () => {
    env.TZ = "Australia/Sydney";
    expect(monthGrid(2028, 4)).toHaveLength(5);
  });

  it("windowFor stays within 32 days", () => {
    env.TZ = "Australia/Sydney";
    for (const [view, key] of [["month", "2028-04-15"], ["month", "2028-10-15"], ["week", "2028-04-02"], ["week", "2028-10-01"], ["timeline", "2028-03-25"], ["timeline", "2028-09-25"]] as const) {
      const w = windowFor(view, key);
      expect((w.to.getTime() - w.from.getTime()) / 3_600_000).toBeLessThanOrEqual(768);
    }
  });

  it("spanDays steps by calendar days across a change", () => {
    env.TZ = "Australia/Sydney";
    expect(spanDays("2028-03-30", 5)).toEqual(["2028-03-30", "2028-03-31", "2028-04-01", "2028-04-02", "2028-04-03"]);
    expect(spanDays("2028-09-30", 3)).toEqual(["2028-09-30", "2028-10-01", "2028-10-02"]);
  });
});
