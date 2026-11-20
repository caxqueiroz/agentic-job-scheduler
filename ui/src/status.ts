import { RunStatus, TaskRunStatus, type GetRunResponse, type TaskRun } from "./gen/ajs/v1/run_pb";

// A run page refreshes every runPollMs until the run finishes.
export const runPollMs = 2000;

export function pollWhileRunning(res: GetRunResponse | undefined): number | null {
  const s = res?.run?.status;
  return s === undefined || !isTerminal(s) ? runPollMs : null;
}

export type Tone = "neutral" | "info" | "ok" | "bad" | "warn";

const runStatuses: Record<RunStatus, [string, Tone]> = {
  [RunStatus.UNSPECIFIED]: ["unknown", "neutral"],
  [RunStatus.PENDING]: ["pending", "neutral"],
  [RunStatus.RUNNING]: ["running", "info"],
  [RunStatus.CANCELLING]: ["cancelling", "warn"],
  [RunStatus.SUCCEEDED]: ["succeeded", "ok"],
  [RunStatus.FAILED]: ["failed", "bad"],
  [RunStatus.CANCELLED]: ["cancelled", "warn"],
};

const taskStatuses: Record<TaskRunStatus, [string, Tone]> = {
  [TaskRunStatus.UNSPECIFIED]: ["unknown", "neutral"],
  [TaskRunStatus.PENDING]: ["pending", "neutral"],
  [TaskRunStatus.RUNNING]: ["running", "info"],
  [TaskRunStatus.SUCCEEDED]: ["succeeded", "ok"],
  [TaskRunStatus.FAILED]: ["failed", "bad"],
  [TaskRunStatus.CANCELLED]: ["cancelled", "warn"],
  [TaskRunStatus.SKIPPED]: ["skipped", "neutral"],
};

export function runStatus(s: RunStatus): [string, Tone] {
  return runStatuses[s] ?? runStatuses[RunStatus.UNSPECIFIED];
}

export function taskStatus(s: TaskRunStatus): [string, Tone] {
  return taskStatuses[s] ?? taskStatuses[TaskRunStatus.UNSPECIFIED];
}

// Statuses a run can be filtered by, in display order.
export const filterableRunStatuses = [
  RunStatus.PENDING,
  RunStatus.RUNNING,
  RunStatus.CANCELLING,
  RunStatus.SUCCEEDED,
  RunStatus.FAILED,
  RunStatus.CANCELLED,
];

export function isTerminal(s: RunStatus): boolean {
  return s === RunStatus.SUCCEEDED || s === RunStatus.FAILED || s === RunStatus.CANCELLED;
}

// A run can be cancelled until it finishes or a cancel is already requested.
export function canCancel(s: RunStatus): boolean {
  return s === RunStatus.PENDING || s === RunStatus.RUNNING;
}

// A fan-out task runs once per item; the orchestrator records each instance
// under "<task id>[<item index>]" (internal/orchestrator taskRowID).
const instanceRow = /^(.*)\[(\d+)\]$/;

// baseTaskId returns the spec task a task-run row belongs to.
export function baseTaskId(rowId: string): string {
  return instanceRow.exec(rowId)?.[1] ?? rowId;
}

// instanceIndex returns the fan-out item index of a row, or null.
export function instanceIndex(rowId: string): number | null {
  const m = instanceRow.exec(rowId);
  return m ? Number(m[2]) : null;
}

// aggregateStatus combines the latest attempts of a task's instances: any
// instance still running or pending keeps the task so, then a failure wins,
// then a cancellation; the task succeeded only when no instance did worse.
export function aggregateStatus(statuses: readonly TaskRunStatus[]): TaskRunStatus | null {
  if (statuses.length === 0) {
    return null;
  }
  for (const s of [TaskRunStatus.RUNNING, TaskRunStatus.PENDING, TaskRunStatus.FAILED, TaskRunStatus.CANCELLED]) {
    if (statuses.includes(s)) {
      return s;
    }
  }
  if (statuses.includes(TaskRunStatus.SUCCEEDED)) {
    return TaskRunStatus.SUCCEEDED;
  }
  return statuses.every((s) => s === TaskRunStatus.SKIPPED) ? TaskRunStatus.SKIPPED : TaskRunStatus.UNSPECIFIED;
}

export type TaskSummary = {
  status: TaskRunStatus;
  // Rows (one per fan-out instance, or one for a plain task).
  instances: number;
  done: number;
};

// summarizeTasks groups the latest attempt of every row by spec task.
export function summarizeTasks(taskRuns: readonly TaskRun[]): Map<string, TaskSummary> {
  const byTask = new Map<string, TaskRunStatus[]>();
  for (const tr of latestAttempts(taskRuns).values()) {
    const id = baseTaskId(tr.taskId);
    byTask.set(id, [...(byTask.get(id) ?? []), tr.status]);
  }
  const out = new Map<string, TaskSummary>();
  for (const [id, statuses] of byTask) {
    out.set(id, {
      status: aggregateStatus(statuses) ?? TaskRunStatus.UNSPECIFIED,
      instances: statuses.length,
      done: statuses.filter((s) => s !== TaskRunStatus.RUNNING && s !== TaskRunStatus.PENDING).length,
    });
  }
  return out;
}

// summaryLabel describes a task's status, with instance progress for fan-outs.
export function summaryLabel(s: TaskSummary | undefined, fanOut: boolean): [string, Tone] {
  if (!s) {
    return ["not started", "neutral"];
  }
  const [label, tone] = taskStatus(s.status);
  return fanOut || s.instances > 1 ? [`${label} (${s.done}/${s.instances})`, tone] : [label, tone];
}

// latestAttempts returns, per task-run row, its attempt with the highest number.
export function latestAttempts(taskRuns: readonly TaskRun[]): Map<string, TaskRun> {
  const out = new Map<string, TaskRun>();
  for (const tr of taskRuns) {
    const cur = out.get(tr.taskId);
    if (!cur || tr.attempt > cur.attempt) {
      out.set(tr.taskId, tr);
    }
  }
  return out;
}
