import { toJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";

import type { InputBinding, JobSpec, TaskSpec } from "./gen/ajs/v1/jobspec_pb";
import { RunStatus, TaskRunStatus, type TaskRun } from "./gen/ajs/v1/run_pb";
import { graphOf } from "./spec";
import { baseTaskId, completionOf, instanceIndex, latestAttempts, summarizeTasks } from "./status";

// The API does not store the arguments a task received. The UI works them
// out from the job spec the way the orchestrator does
// (internal/orchestrator/graph.go: Args, binding, FanOutItems,
// MergeItemOutputs), from the run inputs and the recorded outputs.

export type RunData = {
  spec: JobSpec;
  inputs: JsonObject;
  taskRuns: readonly TaskRun[];
  status: RunStatus | undefined;
};

// Outputs is a task's outputs, or why they are not available.
export type Outputs = { value: JsonObject } | { unavailable: string };

function taskOf(spec: JobSpec, id: string): TaskSpec | undefined {
  return spec.tasks.find((t) => t.id === id);
}

// latestSucceeded returns the outputs of row's latest attempt when it
// succeeded, else null.
function latestSucceeded(taskRuns: readonly TaskRun[], row: string): JsonObject | null {
  const latest = latestAttempts(taskRuns.filter((tr) => tr.taskId === row)).get(row);
  return latest?.status === TaskRunStatus.SUCCEEDED ? (latest.outputs ?? {}) : null;
}

// taskOutputsOf returns the outputs of task id as downstream tasks see them.
// A plain task's are its succeeded attempt's outputs. A fan-out's are one
// list per output, ordered by item index, with null for an item that lacks
// the output; an empty fan-out gives an empty list per declared output.
// A fan-out's outputs are known only once it has succeeded: every recorded
// instance succeeded and a successor started or the run succeeded.
export function taskOutputsOf(d: RunData, id: string): Outputs {
  const task = taskOf(d.spec, id);
  if (!task) {
    return { unavailable: `task ${id} is not in the job spec` };
  }
  if (task.fanOut === undefined) {
    const out = latestSucceeded(d.taskRuns, id);
    return out ? { value: out } : { unavailable: `task ${id} has not succeeded` };
  }

  const summaries = summarizeTasks(d.taskRuns);
  const summary = summaries.get(id);
  if (summary?.task !== undefined) {
    // A row under the task's own id: the whole fan-out failed or was skipped.
    return { unavailable: `task ${id} has not succeeded` };
  }
  const c = completionOf(id, graphOf(d.spec).edges, summaries, d.status);
  if (!c.downstreamStarted && !c.runSucceeded) {
    return { unavailable: `fan-out ${id} has not finished` };
  }
  const items: (JsonObject | undefined)[] = [];
  for (const tr of latestAttempts(d.taskRuns).values()) {
    const i = instanceIndex(tr.taskId);
    if (i === null || baseTaskId(tr.taskId) !== id) continue;
    if (tr.status !== TaskRunStatus.SUCCEEDED) {
      return { unavailable: `fan-out ${id} has not succeeded` };
    }
    items[i] = tr.outputs ?? {};
  }
  return { value: mergeItemOutputs(task.outputs.map((o) => o.name), Array.from(items)) };
}

// mergeItemOutputs mirrors MergeItemOutputs: every declared output and every
// returned key becomes a list ordered by item index.
export function mergeItemOutputs(declared: readonly string[], items: readonly (JsonObject | undefined)[]): JsonObject {
  const names = new Set(declared);
  for (const o of items) {
    for (const k of Object.keys(o ?? {})) names.add(k);
  }
  const out: JsonObject = {};
  for (const name of [...names].sort()) {
    out[name] = items.map((o) => o?.[name] ?? null);
  }
  return out;
}

// One resolved binding: a value, absent (a job input the run did not set, so
// the function's default applies), or not available yet.
type Binding = { value: JsonValue } | { absent: true } | { unavailable: string };

function resolve(d: RunData, b: InputBinding | undefined, item: Binding | null): Binding {
  const src = b?.source;
  switch (src?.case) {
    case undefined:
      return { unavailable: "binding has no source" };
    case "jobInput": {
      const field = src.value.field;
      return Object.hasOwn(d.inputs, field) ? { value: d.inputs[field] } : { absent: true };
    }
    case "literal":
      return { value: toJson(ValueSchema, src.value) };
    case "taskOutput": {
      const up = taskOutputsOf(d, src.value.task);
      // A key the upstream did not return reads as null, like a Go map.
      return "value" in up ? { value: up.value[src.value.output] ?? null } : up;
    }
    case "item":
      return item ?? { unavailable: "the item of a fan-out instance" };
  }
}

// fanOutItem resolves item index of task's fan-out list.
function fanOutItem(d: RunData, task: TaskSpec, index: number): Binding {
  const list = resolve(d, task.fanOut?.items, null);
  if ("unavailable" in list) {
    return list;
  }
  if ("absent" in list || list.value === null) {
    return { unavailable: "the fan-out items are missing" };
  }
  if (!Array.isArray(list.value)) {
    return { unavailable: "the fan-out items are not a list" };
  }
  return index < list.value.length ? { value: list.value[index] } : { unavailable: `item ${index} is not in the list` };
}

export type TaskInputs = {
  // Arguments that are known, by parameter name.
  args: JsonObject;
  // Arguments not known yet, with the reason.
  unavailable: [string, string][];
  // Arguments that are the fan-out item, which differs per instance (shown
  // on the page of the whole fan-out).
  perItem: string[];
};

// resolveTaskInputs works out the arguments of task id, or of one instance
// of a fan-out when instance is set.
export function resolveTaskInputs(d: RunData, id: string, instance: number | null): TaskInputs | null {
  const task = taskOf(d.spec, id);
  if (!task) {
    return null;
  }
  const out: TaskInputs = { args: {}, unavailable: [], perItem: [] };
  const fanOut = task.fanOut !== undefined;
  const item = fanOut && instance !== null ? fanOutItem(d, task, instance) : null;
  for (const name of Object.keys(task.inputs).sort()) {
    const b = task.inputs[name];
    if (fanOut && instance === null && b.source.case === "item") {
      out.perItem.push(name);
      continue;
    }
    const v = resolve(d, b, item);
    if ("value" in v) {
      out.args[name] = v.value;
    } else if ("unavailable" in v) {
      out.unavailable.push([name, v.unavailable]);
    }
  }
  return out;
}

// ownOutputs returns the outputs to show on a task's page: those of the
// task or the instance, or the merged lists of a whole fan-out.
export function ownOutputs(d: RunData, id: string, instance: number | null): Outputs {
  if (instance !== null) {
    const out = latestSucceeded(d.taskRuns, `${id}[${instance}]`);
    return out ? { value: out } : { unavailable: "this instance has not succeeded" };
  }
  return taskOutputsOf(d, id);
}
