import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { TaskRunStatus } from "./gen/ajs/v1/run_pb";
import { t0, taskRun } from "./test/backend";
import { timeline } from "./timeline";

describe("timeline gaps, ticks and now", () => {
  it("puts a retry gap between one attempt's finish and the next attempt's start", () => {
    const tl = timeline(
      [taskRun("lookup", 1, TaskRunStatus.FAILED, 0, 10), taskRun("lookup", 2, TaskRunStatus.SUCCEEDED, 15, 20)],
      t0 + 60_000,
    )!;
    expect(tl.gaps).toEqual([expect.objectContaining({ taskId: "lookup", fromMs: t0 + 10_000, toMs: t0 + 15_000 })]);
    expect(tl.gaps[0].left).toBeCloseTo(50);
    expect(tl.gaps[0].width).toBeCloseTo(25);
  });

  it("has no gap between instances or before a first attempt", () => {
    const tl = timeline(
      [taskRun("a[0]", 1, TaskRunStatus.SUCCEEDED, 0, 5), taskRun("a[1]", 1, TaskRunStatus.SUCCEEDED, 8, 10)],
      t0 + 60_000,
    )!;
    expect(tl.gaps).toEqual([]);
  });

  it.each([
    ["20 s", 20],
    ["90 s", 90],
    ["7 min", 420],
    ["3 h", 3 * 3600],
    ["1 s", 1],
  ])("gives 4 to 6 ticks inside the range for a run of %s", (_name, seconds) => {
    const tl = timeline([taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, seconds)], t0)!;
    expect(tl.ticks.length).toBeGreaterThanOrEqual(4);
    expect(tl.ticks.length).toBeLessThanOrEqual(6);
    for (const tick of tl.ticks) {
      expect(tick.atMs).toBeGreaterThanOrEqual(tl.startMs);
      expect(tick.atMs).toBeLessThanOrEqual(tl.endMs);
      expect(tick.left).toBeGreaterThanOrEqual(0);
      expect(tick.left).toBeLessThanOrEqual(100);
    }
  });

  it("labels ticks with elapsed time for a run under two minutes", () => {
    const tl = timeline([taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, 100)], t0)!;
    expect(tl.ticks.map((t) => t.label)).toEqual(["0s", "20s", "40s", "60s", "80s", "100s"]);
  });

  it("labels 250 ms steps as 0.25 s, not 0.3 s", () => {
    const run = { ...taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, 1), finishedAt: timestampFromMs(t0 + 1300) };
    const tl = timeline([run], t0)!;
    expect(tl.ticks.map((t) => t.label)).toEqual(["0s", "0.25s", "0.5s", "0.75s", "1s", "1.25s"]);
  });

  it("labels ticks with the local time of day for a longer run", () => {
    // vitest runs in America/Sao_Paulo: t0 is 06:00 local.
    const tl = timeline([taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, 600)], t0)!;
    expect(tl.ticks[0].label).toBe("06:00");
    expect(tl.ticks[1].label).toBe("06:02");
  });

  it("draws now only while the run is running, and stretches the range to it", () => {
    const runs = [taskRun("a", 1, TaskRunStatus.SUCCEEDED, 0, 10)];
    expect(timeline(runs, t0 + 20_000)!.now).toBeNull();
    const live = timeline(runs, t0 + 20_000, true)!;
    expect(live.endMs).toBe(t0 + 20_000);
    expect(live.now).toBeCloseTo(100);
  });
});
