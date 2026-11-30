import { useCallback, useMemo } from "react";
import { useOutletContext } from "react-router";

import type { Run } from "../../gen/ajs/v1/run_pb";
import type { JobSpec } from "../../gen/ajs/v1/jobspec_pb";
import type { JobGraph } from "../../spec";
import { completionOf, summarizeTasks, summaryLabel, waitKind, type Tone } from "../../status";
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

// useTaskState is the state label of a spec task in the run: fan-out
// instances roll up to their task, and a waiting task says what it waits for.
export function useTaskState(ctx: Pick<RunContext, "run" | "taskRuns" | "graph" | "approvals" | "eventWaits">) {
  const { run, taskRuns, graph, approvals, eventWaits } = ctx;
  const summaries = useMemo(() => summarizeTasks(taskRuns), [taskRuns]);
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
