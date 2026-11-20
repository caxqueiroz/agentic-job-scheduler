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

// latestAttempts returns, per task, its attempt with the highest number.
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
