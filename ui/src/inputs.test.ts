import type { JsonObject } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { formatCost, formatTokens, pusdToUsd, sumUsage } from "./format";
import { RunStatus, TaskRunStatus, type TaskRun } from "./gen/ajs/v1/run_pb";
import { mergeItemOutputs, ownOutputs, resolveTaskInputs, taskOutputsOf, type RunData } from "./inputs";
import { redact, redacted } from "./redact";
import { parseSpec } from "./spec";
import { taskRun, usage } from "./test/backend";

// Synthetic data only.

function done(taskId: string, attempt: number, outputs: JsonObject, status = TaskRunStatus.SUCCEEDED): TaskRun {
  return Object.assign(taskRun(taskId, attempt, status, 0, 1), { outputs });
}

// fetch -> summarize (fan-out over fetch.docs) -> publish.
const specJSON: JsonObject = {
  tasks: [
    {
      id: "fetch",
      kind: "TASK_KIND_PYTHON",
      inputs: {
        topic: { jobInput: { field: "topic" } },
        limit: { jobInput: { field: "limit" } },
        api_key: { jobInput: { field: "api_key" } },
        mode: { literal: "daily" },
      },
      outputs: [{ name: "docs" }],
    },
    {
      id: "summarize",
      kind: "TASK_KIND_LLM",
      inputs: { doc: { item: {} }, style: { literal: { tone: "plain" } } },
      fanOut: { items: { taskOutput: { task: "fetch", output: "docs" } }, itemInput: "doc" },
      outputs: [{ name: "summary" }, { name: "tokens" }],
    },
    {
      id: "publish",
      kind: "TASK_KIND_TOOL",
      inputs: {
        summaries: { taskOutput: { task: "summarize", output: "summary" } },
        missing: { taskOutput: { task: "fetch", output: "not_returned" } },
      },
    },
    {
      id: "each_topic",
      kind: "TASK_KIND_PYTHON",
      inputs: { t: { item: {} } },
      fanOut: { items: { jobInput: { field: "topics" } }, itemInput: "t" },
    },
  ],
  edges: [
    { from: "fetch", to: "summarize" },
    { from: "summarize", to: "publish" },
  ],
};

function data(taskRuns: TaskRun[], status = RunStatus.RUNNING, inputs: JsonObject = {}): RunData {
  return {
    spec: parseSpec(specJSON)!,
    inputs: { topic: "weather", api_key: "should-not-show", topics: ["rain", "snow"], ...inputs },
    taskRuns,
    status,
  };
}

const fetched = done("fetch", 1, { docs: ["d0", "d1", "d2"] });

describe("resolveTaskInputs", () => {
  it("resolves job inputs and literals, leaving out job inputs the run did not set", () => {
    const got = resolveTaskInputs(data([]), "fetch", null)!;
    expect(got.args).toEqual({ topic: "weather", api_key: "should-not-show", mode: "daily" });
    expect(got.args).not.toHaveProperty("limit");
    expect(got.unavailable).toEqual([]);
    expect(redact(got.args)).toEqual({ topic: "weather", api_key: redacted, mode: "daily" });
  });

  it("gives the item of a fan-out instance from an upstream output list", () => {
    const got = resolveTaskInputs(data([fetched]), "summarize", 1)!;
    expect(got.args).toEqual({ doc: "d1", style: { tone: "plain" } });
  });

  it("gives the item from a job input list, and says when the index is past the end", () => {
    expect(resolveTaskInputs(data([]), "each_topic", 1)!.args).toEqual({ t: "snow" });
    expect(resolveTaskInputs(data([]), "each_topic", 5)!.unavailable).toEqual([["t", "item 5 is not in the list"]]);
  });

  it("marks the item as per-instance on the whole fan-out", () => {
    const got = resolveTaskInputs(data([fetched]), "summarize", null)!;
    expect(got.args).toEqual({ style: { tone: "plain" } });
    expect(got.perItem).toEqual(["doc"]);
  });

  it.each([
    ["has not run", []],
    ["is running", [taskRun("fetch", 1, TaskRunStatus.RUNNING, 0)]],
    ["failed", [done("fetch", 1, {}, TaskRunStatus.FAILED)]],
  ])("does not resolve an upstream output when the upstream %s", (_name, runs) => {
    const got = resolveTaskInputs(data(runs), "summarize", 0)!;
    expect(got.args).toEqual({ style: { tone: "plain" } });
    expect(got.unavailable).toEqual([["doc", "task fetch has not succeeded"]]);
  });

  it("reads a key the upstream did not return as null", () => {
    const got = resolveTaskInputs(
      data([fetched, done("summarize[0]", 1, { summary: "s0" }), done("publish", 1, {})], RunStatus.RUNNING),
      "publish",
      null,
    )!;
    expect(got.args).toEqual({ missing: null, summaries: ["s0"] });
  });

  it("returns null for a task that is not in the spec", () => {
    expect(resolveTaskInputs(data([]), "nope", null)).toBeNull();
  });
});

describe("taskOutputsOf", () => {
  it("takes the succeeded attempt of a plain task", () => {
    const runs = [done("fetch", 1, {}, TaskRunStatus.FAILED), done("fetch", 2, { docs: ["x"] })];
    expect(taskOutputsOf(data(runs), "fetch")).toEqual({ value: { docs: ["x"] } });
  });

  it("merges a finished fan-out by item index, latest attempt per item, null for missing outputs", () => {
    const runs = [
      fetched,
      done("summarize[2]", 1, { summary: "s2", tokens: 3 }),
      done("summarize[0]", 1, { summary: "s0" }),
      done("summarize[1]", 1, {}, TaskRunStatus.FAILED),
      done("summarize[1]", 2, { summary: "s1", tokens: 1, extra: true }),
      taskRun("publish", 1, TaskRunStatus.RUNNING, 2),
    ];
    expect(taskOutputsOf(data(runs), "summarize")).toEqual({
      value: { extra: [null, true, null], summary: ["s0", "s1", "s2"], tokens: [null, 1, 3] },
    });
  });

  it("gives empty lists for the declared outputs of an empty fan-out", () => {
    const runs = [done("fetch", 1, { docs: [] }), done("publish", 1, {})];
    expect(taskOutputsOf(data(runs, RunStatus.SUCCEEDED), "summarize")).toEqual({ value: { summary: [], tokens: [] } });
  });

  it.each([
    ["more items may still be dispatched", [fetched, done("summarize[0]", 1, { summary: "s0" })], RunStatus.RUNNING],
    ["the run failed before a successor started", [fetched, done("summarize[0]", 1, { summary: "s0" })], RunStatus.FAILED],
    ["only a skipped successor is recorded", [fetched, taskRun("publish", 1, TaskRunStatus.SKIPPED, 1, 1)], RunStatus.RUNNING],
  ])("is not available while %s", (_name, runs, status) => {
    expect(taskOutputsOf(data(runs, status), "summarize")).toEqual({ unavailable: "fan-out summarize has not finished" });
  });

  it("is not available when an instance did not succeed", () => {
    const runs = [fetched, done("summarize[0]", 1, {}, TaskRunStatus.FAILED), taskRun("publish", 1, TaskRunStatus.RUNNING, 2)];
    expect(taskOutputsOf(data(runs), "summarize")).toEqual({ unavailable: "fan-out summarize has not succeeded" });
  });

  it("is not available when the whole fan-out was skipped", () => {
    const runs = [fetched, taskRun("summarize", 1, TaskRunStatus.SKIPPED, 1, 1)];
    expect(taskOutputsOf(data(runs, RunStatus.SUCCEEDED), "summarize")).toEqual({
      unavailable: "task summarize has not succeeded",
    });
  });
});

describe("ownOutputs and mergeItemOutputs", () => {
  it("shows one instance's outputs", () => {
    const runs = [fetched, done("summarize[1]", 1, { summary: "s1" })];
    expect(ownOutputs(data(runs), "summarize", 1)).toEqual({ value: { summary: "s1" } });
    expect(ownOutputs(data(runs), "summarize", 0)).toEqual({ unavailable: "this instance has not succeeded" });
  });

  it("orders names and fills gaps with null", () => {
    expect(mergeItemOutputs(["b"], [{ a: 1 }, undefined, { b: 2 }])).toEqual({ a: [1, null, null], b: [null, null, 2] });
  });
});

describe("cost formatting", () => {
  it("renders pico-USD exactly", () => {
    expect(pusdToUsd(67_500_000_000n)).toBe("0.0675");
    expect(pusdToUsd(2_000_000_000_000n)).toBe("2");
    expect(pusdToUsd(1n)).toBe("0.000000000001");
  });

  it("sums attempts and notes a partial cost", () => {
    const total = sumUsage([usage(1000, 200, "0.05"), undefined, usage(200, 100, "0.0175", false)]);
    expect(formatCost(total)).toBe("$0.0675 (partial: some calls had no price)");
    expect(formatTokens(total)).toBe("1,200 in / 300 out");
    expect(formatCost(sumUsage([undefined]))).toBeNull();
    expect(formatCost(usage(10, 5, "0.001"))).toBe("$0.001");
  });
});
