import {
  ApprovalStatus,
  EventWaitStatus,
  LogLevel,
  RunStatus,
  RunTrigger,
  TaskRunStatus,
  type Approval,
  type EventWait,
  type TaskRun,
} from "./gen/ajs/v1/run_pb";

// Task logs refresh every runPollMs while their run goes on (the run itself
// refreshes more slowly: see runRefreshMs in pages/run/useRun.ts).
export const runPollMs = 2000;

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
  [TaskRunStatus.WAITING]: ["waiting", "info"],
};

export function runStatus(s: RunStatus): [string, Tone] {
  return runStatuses[s] ?? runStatuses[RunStatus.UNSPECIFIED];
}

export function taskStatus(s: TaskRunStatus): [string, Tone] {
  return taskStatuses[s] ?? taskStatuses[TaskRunStatus.UNSPECIFIED];
}

const runTriggers: Record<RunTrigger, string> = {
  [RunTrigger.UNSPECIFIED]: "unknown",
  [RunTrigger.MANUAL]: "manual",
  [RunTrigger.SCHEDULE]: "schedule",
  [RunTrigger.WEBHOOK]: "webhook",
  [RunTrigger.AGENT]: "agent",
  [RunTrigger.API]: "api",
};

// runTrigger names what started a run.
export function runTrigger(t: RunTrigger): string {
  return runTriggers[t] ?? runTriggers[RunTrigger.UNSPECIFIED];
}

// Triggers a run can be filtered by, in display order.
export const filterableRunTriggers = [
  RunTrigger.MANUAL,
  RunTrigger.SCHEDULE,
  RunTrigger.WEBHOOK,
  RunTrigger.AGENT,
  RunTrigger.API,
];

const approvalStatuses: Record<ApprovalStatus, [string, Tone]> = {
  [ApprovalStatus.UNSPECIFIED]: ["unknown", "neutral"],
  [ApprovalStatus.WAITING]: ["waiting", "info"],
  [ApprovalStatus.APPROVED]: ["approved", "ok"],
  [ApprovalStatus.REJECTED]: ["rejected", "bad"],
  [ApprovalStatus.TIMED_OUT]: ["timed out", "warn"],
  [ApprovalStatus.CANCELLED]: ["cancelled", "warn"],
};

export function approvalStatus(s: ApprovalStatus): [string, Tone] {
  return approvalStatuses[s] ?? approvalStatuses[ApprovalStatus.UNSPECIFIED];
}

const eventWaitStatuses: Record<EventWaitStatus, [string, Tone]> = {
  [EventWaitStatus.UNSPECIFIED]: ["unknown", "neutral"],
  [EventWaitStatus.WAITING]: ["waiting", "info"],
  [EventWaitStatus.RECEIVED]: ["received", "ok"],
  [EventWaitStatus.TIMED_OUT]: ["timed out", "warn"],
  [EventWaitStatus.CANCELLED]: ["cancelled", "warn"],
};

export function eventWaitStatus(s: EventWaitStatus): [string, Tone] {
  return eventWaitStatuses[s] ?? eventWaitStatuses[EventWaitStatus.UNSPECIFIED];
}

// waitKind says what a waiting task row waits for: its event wait or its
// approval, matched by the spec task's id. The generic "waiting" label of a
// task row is replaced; any other label is returned unchanged.
export function waitKind(
  label: [string, Tone],
  taskId: string,
  approvals: readonly Approval[],
  eventWaits: readonly EventWait[],
): [string, Tone] {
  if (label[0] !== taskStatus(TaskRunStatus.WAITING)[0]) {
    return label;
  }
  if (eventWaits.some((w) => w.taskId === taskId)) {
    return ["waiting for event", label[1]];
  }
  return approvals.some((a) => a.taskId === taskId) ? ["waiting for approval", label[1]] : label;
}

const logLevels: Record<LogLevel, [string, Tone]> = {
  [LogLevel.UNSPECIFIED]: ["info", "neutral"],
  [LogLevel.DEBUG]: ["debug", "neutral"],
  [LogLevel.INFO]: ["info", "neutral"],
  [LogLevel.WARN]: ["warn", "warn"],
  [LogLevel.ERROR]: ["error", "bad"],
};

export function logLevel(l: LogLevel): [string, Tone] {
  return logLevels[l] ?? logLevels[LogLevel.UNSPECIFIED];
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
  for (const s of [TaskRunStatus.RUNNING, TaskRunStatus.WAITING, TaskRunStatus.PENDING, TaskRunStatus.FAILED, TaskRunStatus.CANCELLED]) {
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
  // Latest attempt of the row recorded under the task's own id. For a plain
  // task that is its status; for a fan-out it is task-level evidence (the
  // orchestrator writes it when the whole task is skipped or fails before
  // any item starts).
  task?: TaskRunStatus;
  // Latest attempt of each fan-out instance recorded so far ("id[i]").
  instances: TaskRunStatus[];
};

// summarizeTasks groups the latest attempt of every row by spec task.
export function summarizeTasks(taskRuns: readonly TaskRun[]): Map<string, TaskSummary> {
  const out = new Map<string, TaskSummary>();
  for (const tr of latestAttempts(taskRuns).values()) {
    const id = baseTaskId(tr.taskId);
    const s = out.get(id) ?? { instances: [] };
    if (instanceIndex(tr.taskId) === null) {
      s.task = tr.status;
    } else {
      s.instances.push(tr.status);
    }
    out.set(id, s);
  }
  return out;
}

function isDone(s: TaskRunStatus): boolean {
  return s !== TaskRunStatus.RUNNING && s !== TaskRunStatus.PENDING && s !== TaskRunStatus.WAITING;
}

// Evidence that no more instances of a fan-out will be recorded.
export type Completion = {
  // The run has finished: every dispatched item is recorded.
  runFinished: boolean;
  // The run succeeded, so every task completed (or was skipped, which is
  // recorded under the task's own id).
  runSucceeded: boolean;
  // A task downstream of this one has started, which needs this one done.
  downstreamStarted: boolean;
};

// fanOutFinished reports whether the evidence shows a fan-out task has
// finished, so its recorded instances are all of them. Without any instance
// rows only a succeeded run or a started successor proves that (an empty
// fan-out); a failed run may simply never have reached the task.
export function fanOutFinished(s: TaskSummary | undefined, c: Completion | undefined): boolean {
  if (s?.task !== undefined || (c?.downstreamStarted ?? false)) {
    return true;
  }
  return (s?.instances.length ?? 0) > 0 ? (c?.runFinished ?? false) : (c?.runSucceeded ?? false);
}

// summaryLabel describes a task's status. A fan-out records its instances as
// they are dispatched (at most max_parallel at a time) and never records how
// many items it has, so its total is shown only once something proves the
// task finished; until then it is "running" with the instances done so far.
export function summaryLabel(s: TaskSummary | undefined, fanOut: boolean, c?: Completion): [string, Tone] {
  if (s?.task !== undefined && (!fanOut || s.instances.length === 0)) {
    return taskStatus(s.task);
  }
  const instances = s?.instances ?? [];
  if (!fanOut) {
    return instances.length > 0 ? taskStatus(aggregateStatus(instances) ?? TaskRunStatus.UNSPECIFIED) : ["not started", "neutral"];
  }
  const finished = fanOutFinished(s, c);
  if (instances.length === 0) {
    return finished ? ["succeeded (no items)", "ok"] : ["not started", "neutral"];
  }
  const done = instances.filter(isDone).length;
  if (finished) {
    const [label, tone] = taskStatus(s?.task ?? aggregateStatus(instances) ?? TaskRunStatus.UNSPECIFIED);
    return [`${label} (${done}/${instances.length})`, tone];
  }
  // Still dispatching: more items may follow. A failed instance fails the task.
  const failing = instances.includes(TaskRunStatus.FAILED);
  return [`${failing ? "failing" : "running"} (${done} done so far)`, failing ? "bad" : "info"];
}

// completionOf collects the evidence for task id from its graph and the run.
export function completionOf(
  id: string,
  edges: readonly { from: string; to: string }[],
  summaries: ReadonlyMap<string, TaskSummary>,
  run: RunStatus | undefined,
): Completion {
  return {
    runFinished: run !== undefined && isTerminal(run),
    runSucceeded: run === RunStatus.SUCCEEDED,
    downstreamStarted: edges.some((e) => {
      if (e.from !== id) return false;
      const d = summaries.get(e.to);
      // A skipped successor is not evidence: skips spread without this task finishing.
      const started = [...(d?.instances ?? []), ...(d?.task !== undefined ? [d.task] : [])];
      return started.some((st) => st !== TaskRunStatus.SKIPPED);
    }),
  };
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

// attemptLabel names a task-run attempt: a failed attempt that a later
// attempt follows is "retrying" rather than "failed".
export function attemptLabel(s: TaskRunStatus, laterAttemptExists: boolean): [string, Tone] {
  return s === TaskRunStatus.FAILED && laterAttemptExists ? ["retrying", "warn"] : taskStatus(s);
}
