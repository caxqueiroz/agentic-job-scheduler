import { create } from "@bufbuild/protobuf";
import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { JobStatsSchema, TaskStatsSchema, type JobStats } from "../../gen/ajs/v1/insights_pb";
import { dollars, jobBoards, taskBoards, topN } from "./leaders";

type Over = Partial<{ runs: number; failed: number; p50: number; p95: number; prev: number; cost: bigint }>;
const job = (name: string, o: Over = {}): JobStats =>
  create(JobStatsSchema, {
    jobName: name,
    runs: o.runs ?? 10,
    failed: o.failed ?? 0,
    durationP50: durationFromMs(o.p50 ?? 1000),
    durationP95: durationFromMs(o.p95 ?? 2000),
    previousP50: o.prev === undefined ? undefined : durationFromMs(o.prev),
    costPusd: o.cost ?? 0n,
  });
const names = (rows: { name: string }[]) => rows.map((r) => r.name);

describe("dollars", () => {
  it.each([
    [5_000_000_000n, "$0.01"],
    [1n, "<$0.01"],
    [4_999_999_999n, "<$0.01"],
    [0n, "$0.00"],
    [500_000_000_000n, "$0.50"],
    [1_234_560_000_000_000n, "$1,234.56"],
  ])("%s is %s", (pusd, want) => {
    expect(dollars(pusd)).toBe(want);
  });
});

describe("jobBoards", () => {
  it("ranks failing by failed count, drops jobs with none, ties by name", () => {
    const b = jobBoards([job("c", { failed: 2 }), job("ok"), job("b", { failed: 5 }), job("a", { failed: 2 })]);
    expect(names(b.failing)).toEqual(["b", "a", "c"]);
    expect(b.failing[0].failurePct).toBe(50);
  });

  it("ranks slowest by p95", () => {
    const b = jobBoards([job("b", { p95: 5000 }), job("a", { p95: 5000 }), job("c", { p95: 9000 })]);
    expect(names(b.slowest)).toEqual(["c", "a", "b"]);
  });

  it("ranks getting slower by growth, without a previous p50 or a speed-up", () => {
    const b = jobBoards([
      job("up", { p50: 1420, prev: 1000 }),
      job("more", { p50: 3000, prev: 1000 }),
      job("fast", { p50: 500, prev: 1000 }),
      job("flat", { p50: 1000, prev: 1000 }),
      job("new", { p50: 9000 }),
    ]);
    expect(names(b.slowing)).toEqual(["more", "up"]);
    expect(b.slowing[1].growthPct).toBeCloseTo(42);
  });

  it("ranks expensive by cost, ties by name", () => {
    const b = jobBoards([job("b", { cost: 5n }), job("a", { cost: 5n }), job("c", { cost: 9n })]);
    expect(names(b.expensive)).toEqual(["c", "a", "b"]);
  });

  it("leaves jobs without a p95 out of slowest", () => {
    const b = jobBoards([job("a", { p95: 5000 }), create(JobStatsSchema, { jobName: "none", runs: 3 })]);
    expect(names(b.slowest)).toEqual(["a"]);
  });

  it("leaves jobs that cost nothing out of expensive, unless some call had no price", () => {
    const unpriced = create(JobStatsSchema, { jobName: "unpriced", costIncomplete: true });
    const b = jobBoards([job("a", { cost: 5n }), job("free"), unpriced]);
    expect(names(b.expensive)).toEqual(["a", "unpriced"]);
  });

  it("ranks expensive by exact cost, past what a float holds", () => {
    const big = 2n ** 60n;
    const b = jobBoards([job("a", { cost: big }), job("b", { cost: big + 1n })]);
    expect(names(b.expensive)).toEqual(["b", "a"]);
  });

  it("keeps the top ten", () => {
    const many = Array.from({ length: 15 }, (_, i) => job(`j${String(i).padStart(2, "0")}`, { failed: i + 1 }));
    expect(jobBoards(many).failing).toHaveLength(topN);
  });
});

describe("taskBoards", () => {
  it("ranks tasks by p95 and by cost", () => {
    const t = (taskId: string, p95: number, cost: bigint) => create(TaskStatsSchema, { taskId, durationP95: durationFromMs(p95), costPusd: cost });
    const b = taskBoards([t("a", 1, 9n), t("b", 5, 1n)]);
    expect(names(b.slowest)).toEqual(["b", "a"]);
    expect(names(b.expensive)).toEqual(["a", "b"]);
  });

  it("leaves tasks without a p95 or a cost out, and ranks cost exactly", () => {
    const big = 2n ** 60n;
    const b = taskBoards([
      create(TaskStatsSchema, { taskId: "a", durationP95: durationFromMs(10), costPusd: big }),
      create(TaskStatsSchema, { taskId: "b", costPusd: big + 1n }),
      create(TaskStatsSchema, { taskId: "free", durationP95: durationFromMs(5) }),
    ]);
    expect(names(b.slowest)).toEqual(["a", "free"]);
    expect(names(b.expensive)).toEqual(["b", "a"]);
  });
});
