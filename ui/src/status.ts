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
  // How many of those latest attempts failed with a retry to follow (see
  // retryPending). Unset for none.
  retrying?: number;
};

// summarizeTasks groups the latest attempt of every row by spec task.
// pending says whether a failed latest attempt will be retried.
export function summarizeTasks(taskRuns: readonly TaskRun[], pending?: (tr: TaskRun) => boolean): Map<string, TaskSummary> {
  const out = new Map<string, TaskSummary>();
  for (const tr of latestAttempts(taskRuns).values()) {
    const id = baseTaskId(tr.taskId);
    const s = out.get(id) ?? { instances: [] };
    if (instanceIndex(tr.taskId) === null) {
      s.task = tr.status;
    } else {
      s.instances.push(tr.status);
    }
    if (pending?.(tr)) {
      s.retrying = (s.retrying ?? 0) + 1;
    }
    out.set(id, s);
  }
  return out;
}

// RetryRule is what the UI knows of a task's retry policy, as policyFor in
// internal/orchestrator/retry.go reads it: maxAttempts counts the first
// attempt and 0 means unlimited.
export type RetryRule = { maxAttempts: number; nonRetryable: readonly string[] };

// Error types the orchestrator fails a task with that are never retried,
// whatever the policy (internal/orchestrator: workflow.go, approval.go,
// event.go). A worker can also mark an error non-retryable; the UI cannot see
// that flag, so such an attempt reads "retrying" until the run moves on.
const neverRetried = [
  "UnsupportedTaskKind",
  "InputBindingError",
  "IdempotencyKeyError",
  "InvalidTaskResult",
  "UnsupportedFanOut",
  "InvalidApprovalConfig",
  "EventNotReceived",
  "EventWaitUnavailable",
  "InvalidEventConfig",
];

// retryPending reports whether a failed attempt will be followed by another:
// the run is still going, the task has attempts left and the error is one
// its policy retries. Without the policy (no spec) it says no.
export function retryPending(tr: TaskRun, rule: RetryRule | undefined, run: RunStatus | undefined): boolean {
  if (!rule || tr.status !== TaskRunStatus.FAILED || (run !== RunStatus.RUNNING && run !== RunStatus.PENDING)) {
    return false;
  }
  if (rule.maxAttempts > 0 && tr.attempt >= rule.maxAttempts) {
    return false;
  }
  return !rule.nonRetryable.includes(tr.errorType) && !neverRetried.includes(tr.errorType);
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
  // A task upstream of this one, directly or through tasks that never ran,
  // failed: this one never runs because of it.
  upstreamFailed: boolean;
  // Likewise one was cancelled. A cancel skips nothing downstream; only the
  // run's shutdown does, so a skip row below a cancelled task is a task the
  // run stopped before, not one a false condition skipped.
  upstreamCancelled: boolean;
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

const upstreamFailedLabel: [string, Tone] = ["upstream failed", "warn"];

// neverRan describes a task with no attempt: on a finished run it never will
// run, because an upstream task failed or for another reason (the run was
// cancelled or failed elsewhere); before that it has not started yet.
function neverRan(c: Completion | undefined): [string, Tone] {
  if (!c?.runFinished) {
    return ["not started", "neutral"];
  }
  return c.upstreamFailed ? upstreamFailedLabel : ["did not run", "neutral"];
}

// summaryLabel describes a task's status. A fan-out records its instances as
// they are dispatched (at most max_parallel at a time) and never records how
// many items it has, so its total is shown only once something proves the
// task finished; until then it is "running" with the instances done so far.
// A failed attempt with a retry to follow is "retrying"; a task that never
// started below a failed task is "upstream failed".
export function summaryLabel(s: TaskSummary | undefined, fanOut: boolean, c?: Completion): [string, Tone] {
  const retrying = s?.retrying ?? 0;
  if (s?.task !== undefined && (!fanOut || s.instances.length === 0)) {
    // A skipped row has no attempt that started (the orchestrator records it
    // without a start time).
    if (s.task === TaskRunStatus.SKIPPED && c?.upstreamFailed) return upstreamFailedLabel;
    if (s.task === TaskRunStatus.SKIPPED && c?.upstreamCancelled) return ["did not run", "neutral"];
    if (retrying > 0) return ["retrying", "warn"];
    return taskStatus(s.task);
  }
  const instances = s?.instances ?? [];
  if (!fanOut) {
    if (instances.length === 0) return neverRan(c);
    return retrying > 0 ? ["retrying", "warn"] : taskStatus(aggregateStatus(instances) ?? TaskRunStatus.UNSPECIFIED);
  }
  const finished = fanOutFinished(s, c);
  if (instances.length === 0) {
    return finished ? ["succeeded (no items)", "ok"] : neverRan(c);
  }
  const done = instances.filter(isDone).length;
  if (finished) {
    const [label, tone] = taskStatus(s?.task ?? aggregateStatus(instances) ?? TaskRunStatus.UNSPECIFIED);
    return [`${label} (${done}/${instances.length})`, tone];
  }
  // Still dispatching: more items may follow. A failed instance fails the
  // task, unless it is waiting for its retry (then it is not done either).
  const failing = instances.filter((st) => st === TaskRunStatus.FAILED).length > retrying;
  return [`${failing ? "failing" : "running"} (${done - retrying} done so far)`, failing ? "bad" : "info"];
}

// failedIn reports whether a task's latest attempts include a failure that
// stands (not one waiting for its retry).
function failedIn(s: TaskSummary | undefined): boolean {
  const failed = [s?.task, ...(s?.instances ?? [])].filter((st) => st === TaskRunStatus.FAILED).length;
  return failed > (s?.retrying ?? 0);
}

// cancelledIn reports whether a task, or one of its instances, was cancelled.
function cancelledIn(s: TaskSummary | undefined): boolean {
  return [s?.task, ...(s?.instances ?? [])].includes(TaskRunStatus.CANCELLED);
}

// noAttemptStarted reports whether a task has no attempt that started: no
// row at all, or only the start-less row of a skip.
function noAttemptStarted(s: TaskSummary | undefined): boolean {
  return s === undefined || (s.instances.length === 0 && s.task === TaskRunStatus.SKIPPED);
}

// upstreamIs reports whether a task upstream of id is one hit says, directly
// or through tasks that never started themselves.
function upstreamIs(
  hit: (s: TaskSummary | undefined) => boolean,
  id: string,
  edges: readonly { from: string; to: string }[],
  summaries: ReadonlyMap<string, TaskSummary>,
  seen = new Set<string>(),
): boolean {
  seen.add(id);
  return edges.some((e) => {
    if (e.to !== id || seen.has(e.from)) return false;
    const u = summaries.get(e.from);
    return hit(u) || (noAttemptStarted(u) && upstreamIs(hit, e.from, edges, summaries, seen));
  });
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
    upstreamFailed: upstreamIs(failedIn, id, edges, summaries),
    upstreamCancelled: upstreamIs(cancelledIn, id, edges, summaries),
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
