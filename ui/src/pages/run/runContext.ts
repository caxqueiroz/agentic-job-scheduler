import { useCallback, useMemo } from "react";
import { useOutletContext } from "react-router";

import type { Run, TaskRun } from "../../gen/ajs/v1/run_pb";
import type { JobSpec } from "../../gen/ajs/v1/jobspec_pb";
import type { JobGraph } from "../../spec";
import {
  baseTaskId,
  completionOf,
  instanceIndex,
  retryPending,
  summarizeTasks,
  summaryLabel,
  taskStatus,
  waitKind,
  type Tone,
} from "../../status";
import type { RunData } from "./useRun";

// What the run page gives its right pane through the Outlet, and its left
// pane through props: the run (loaded once, by the page), its version's spec
// and graph, and links that keep the page's query (?pane and the rest).
export type RunContext = Omit<RunData, "run"> & {
  run: Run;
  spec: JobSpec | null;
  graph: JobGraph | null;
  specLoading: boolean;
  // The task view of a task row, at an attempt when given.
  taskHref: (rowId: string, attempt?: number) => string;
  // The run view (no task open).
  runHref: string;
};

// useRunContext is the run of the page a pane is shown in.
export function useRunContext(): RunContext {
  return useOutletContext<RunContext>();
}

// retryPendingIn says whether a failed attempt of the run will be retried,
// by its task's retry policy in the run's graph.
export function retryPendingIn(ctx: Pick<RunContext, "run" | "graph">): (tr: TaskRun) => boolean {
  const rules = new Map((ctx.graph?.tasks ?? []).map((t) => [t.id, t.retry]));
  return (tr) => retryPending(tr, rules.get(baseTaskId(tr.taskId)), ctx.run.status);
}

// useTaskState is the state label of a spec task in the run: fan-out
// instances roll up to their task, a waiting task says what it waits for, a
// failed attempt with a retry to follow is "retrying", and a task that never
// ran below a failed one is "upstream failed".
export function useTaskState(ctx: Pick<RunContext, "run" | "taskRuns" | "graph" | "approvals" | "eventWaits">) {
  const { run, taskRuns, graph, approvals, eventWaits } = ctx;
  const summaries = useMemo(() => summarizeTasks(taskRuns, retryPendingIn({ run, graph })), [taskRuns, run, graph]);
  return useCallback(
    (taskId: string): [string, Tone] =>
      waitKind(
        summaryLabel(
          summaries.get(taskId),
          graph?.tasks.find((t) => t.id === taskId)?.fanOut ?? false,
          completionOf(taskId, graph?.edges ?? [], summaries, run.status),
        ),
        taskId,
        approvals,
        eventWaits,
      ),
    [summaries, graph, run.status, approvals, eventWaits],
  );
}

// useRowState is the state label of one task-run row (its latest attempt):
// a plain task's row says what its task does (useTaskState); a fan-out
// instance's row is its attempt's status, or "retrying".
export function useRowState(ctx: Pick<RunContext, "run" | "taskRuns" | "graph" | "approvals" | "eventWaits">) {
  const stateOf = useTaskState(ctx);
  const pending = retryPendingIn(ctx);
  return (tr: TaskRun): [string, Tone] => {
    if (instanceIndex(tr.taskId) === null) return stateOf(tr.taskId);
    if (pending(tr)) return ["retrying", "warn"];
    return waitKind(taskStatus(tr.status), baseTaskId(tr.taskId), ctx.approvals, ctx.eventWaits);
  };
}
