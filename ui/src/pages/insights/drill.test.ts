import { describe, expect, it } from "vitest";

import { FailureClass, RunStatus } from "../../gen/ajs/v1/run_pb";
import { readFilters } from "../runsFilters";
import { bucketWindows, runsHref } from "./drill";

const local = (y: number, m: number, d: number, h = 0) => new Date(y, m - 1, d, h);

describe("runsHref", () => {
  it("is the Runs page with job, status and the window as local date-times", () => {
    const from = local(2026, 11, 2);
    const to = local(2026, 11, 3);
    expect(runsHref({ job: "a", statuses: [RunStatus.FAILED], from, to })).toBe(
      "/runs?job=a&status=failed&after=2026-11-02T00%3A00&before=2026-11-03T00%3A00",
    );
  });

  it("carries classes and late, and reads back as the same filters", () => {
    const href = runsHref({ classes: [FailureClass.RATE_LIMIT], late: true, from: local(2026, 11, 2, 9) });
    const f = readFilters(new URLSearchParams(href.split("?")[1]));
    expect(f.classes).toEqual([FailureClass.RATE_LIMIT]);
    expect(f.late).toBe(true);
    expect(f.after).toBe("2026-11-02T09:00");
    expect(f.before).toBe("");
    expect(f.job).toBe("");
  });

  it("with nothing set is the plain Runs page", () => {
    expect(runsHref({})).toBe("/runs");
  });
});

describe("bucketWindows", () => {
  it("runs each bucket to the next one's start and the last to the range's end", () => {
    const starts = [local(2026, 11, 2), local(2026, 11, 3), local(2026, 11, 4)].map((d) => d.getTime());
    const w = bucketWindows(starts, { from: local(2026, 11, 2), to: local(2026, 11, 5) });
    expect(w.map((x) => [x.from.getTime(), x.to.getTime()])).toEqual([
      [local(2026, 11, 2).getTime(), local(2026, 11, 3).getTime()],
      [local(2026, 11, 3).getTime(), local(2026, 11, 4).getTime()],
      [local(2026, 11, 4).getTime(), local(2026, 11, 5).getTime()],
    ]);
  });

  it("clips a week that starts before the range to the range's start", () => {
    // Monday 2026-11-30 holds Wednesday 2026-12-02, the range's start.
    const starts = [local(2026, 11, 30), local(2026, 12, 7)].map((d) => d.getTime());
    const w = bucketWindows(starts, { from: local(2026, 12, 2), to: local(2026, 12, 10) });
    expect(w[0].from.getTime()).toBe(local(2026, 12, 2).getTime());
    expect(w[0].to.getTime()).toBe(local(2026, 12, 7).getTime());
    expect(w[1].to.getTime()).toBe(local(2026, 12, 10).getTime());
  });
});
