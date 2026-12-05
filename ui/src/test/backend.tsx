// The fake backend of the UI tests. Every answer is a field of Backend that a
// test sets before (or during) the test; every RPC has a vi.fn spy named after
// it that records its request.
//
// Job page tabs (settable answers, then their spies):
//   taskGrid        GetTaskGrid response init     spy getTaskGrid(req)
//   taskStats       GetTaskStats response init    spy getTaskStats(req)
//   jobFailures     JobFailure[] (newest first)   spy listJobFailures(req)
//   failureStats    GetFailureStats response init  spy getFailureStats(req)
//   jobStats        GetJobStats response init     spy getJobStats(req)
//   jobEvents       Record<job, JobEvent[]>       spy listJobEvents(req)
//                   (newest first; honours name, pageSize, pageToken)
//   jobEventWaits   Record<job, EventWait[]>      spy listJobEventWaits(req)
//                   (honours openOnly: only WAITING; pageSize, pageToken)
//   webhooks        Webhook[] (by jobName)        spy listWebhooks(req)
//                   (PermissionDenied unless scopes holds ADMIN, but the
//                   spy still records the call: assert not.toHaveBeenCalled())
//                   (an empty jobName lists every job's webhooks, sorted by
//                   job, each job's run webhook first, then events by name)
//   holdListJobEvents  holds a ListJobEvents answer until its promise settles.
//   holdListJobSummaries  likewise for ListJobSummaries.
//   holdCreateToken  likewise for CreateToken; holdCreateWebhook for
//                   CreateWebhook and CreateEventWebhook.
//   jobsPageError   fails ListJobs after its first page (ListJobs pages when
//                   pageSize is set).
//   insightsError   fails the Insights RPCs; eventsError the two event
//                   RPCs; webhooksError every WebhookService RPC.
//
// Admin page. Every RPC here is PermissionDenied unless scopes holds ADMIN,
// except getTaskQueue, which needs RUN (ADMIN grants it). Each spy records its
// request before the scope check, so a gate test can assert
// not.toHaveBeenCalled().
//   tokens          Token[] (newest first)        spy listTokens(req)
//                   (honours pageSize, pageToken)
//                                                 spy createToken(req)
//                   (adds a token at the front with a new id; answers
//                   secret "ajs_new-secret" and the namespace)
//                                                 spy revokeToken(req)
//                   (sets revokedAt; NotFound for an unknown id)
//   tokensError     fails every TokenService RPC.
//   notification    NotificationSettings          spy getNotificationSettings()
//                   (default slackSet: false)
//                                                 spy setSlackWebhook(req)
//                   (sets slackSet, slackHost "hooks.slack.com", events and
//                   jobs; the URL is not kept)
//                                                 spy deleteSlackWebhook()
//                   (back to not set; NotFound when not set)
//                                                 spy sendTestNotification()
//                   (answers slackStatus 200, set or not)
//   slackTestError  fails SendTestNotification; notificationError fails
//                   every NotificationService RPC.
//   webhooks        (see above)                   spy createWebhook(req)
//                                                 spy createEventWebhook(req)
//                   (replace the job's webhook of the same event, "" for the
//                   run webhook, with a new id; answer secret "whsec_new")
//                                                 spy deleteWebhook(req)
//                                                 spy deleteEventWebhook(req)
//                   (NotFound when there is none); webhooksError fails all.
//   (computed)      task queue "ajs-<jobName>"    spy getTaskQueue(req)
//   taskQueueErrors Record<job, ConnectError>: fails GetTaskQueue for that job.
// Builders: runBrief, taskCell, gridRow, taskStats, jobFailure, jobEvent,
// webhook, token, plus the existing eventWait. renderPage renders a component
// inside the session, like renderApp renders the whole app.
import { create, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport, type Interceptor } from "@connectrpc/connect";
import { vi } from "vitest";

import { App } from "../App";
import {
  AccessGrantSchema,
  AccessService,
  KnownUserSchema,
  ListKnownUsersResponseSchema,
  ListNamespaceAccessResponseSchema,
  type AccessGrant,
  type GrantNamespaceRoleRequest,
  type KnownUser,
  type RevokeNamespaceRoleRequest,
} from "../gen/ajs/v1/access_pb";
import {
  AuthMethod,
  AuthService,
  SwitchNamespaceResponseSchema,
  WhoAmIResponseSchema,
} from "../gen/ajs/v1/auth_pb";
import {
  CalendarSchema,
  CalendarService,
  HolidaySchema,
  Weekday,
  type Calendar,
  type CreateCalendarRequest,
  type DeleteCalendarRequest,
  type SetHolidaysRequest,
  type UpdateCalendarRequest,
} from "../gen/ajs/v1/calendar_pb";
import {
  GetRunStatsResponseSchema,
  GetSystemHealthResponseSchema,
  GetTaskGridResponseSchema,
  GetTaskStatsResponseSchema,
  GridRowSchema,
  InsightsService,
  JobFailureSchema,
  GetFailureStatsResponseSchema,
  GetJobStatsResponseSchema,
  ListJobFailuresResponseSchema,
  ListJobSummariesResponseSchema,
  ListSchedulesResponseSchema,
  RunBriefSchema,
  TaskCellSchema,
  TaskStatsSchema,
  type GetRunStatsRequest,
  type GetTaskGridRequest,
  type GetTaskStatsRequest,
  type GridRow,
  type JobFailure,
  type JobSummary,
  type GetFailureStatsRequest,
  type GetJobStatsRequest,
  type ListJobFailuresRequest,
  type RunBrief,
  type TaskCell,
  type TaskStats,
  type ListJobSummariesRequest,
  type ListSchedulesRequest,
  type ScheduledJob,
} from "../gen/ajs/v1/insights_pb";
import { JobSchema, JobService, JobVersionSchema, type Job, type JobVersion } from "../gen/ajs/v1/job_pb";
import {
  NotificationService,
  NotificationSettingsSchema,
  type NotificationSettings,
  type SetSlackWebhookRequest,
} from "../gen/ajs/v1/notification_pb";
import {
  ApprovalSchema,
  ApprovalStatus,
  EventWaitSchema,
  EventWaitStatus,
  FailureClass,
  FailureExplanationSchema,
  JobEventSchema,
  LlmSummaryStatus,
  LogLevel,
  RunSchema,
  RunService,
  RunStatus,
  RunTrigger,
  TaskLogSchema,
  TaskRunSchema,
  TaskRunStatus,
  UsageSchema,
  type Approval,
  type EventWait,
  type ExplainFailureRequest,
  type FailureExplanation,
  type JobEvent,
  type ListJobEventsRequest,
  type ListJobEventWaitsRequest,
  type ListRunsRequest,
  type ListTaskLogsRequest,
  type RetryRunRequest,
  type SendEventRequest,
  type StartRunRequest,
  type Run,
  type TaskLog,
  type TaskRun,
  type Usage,
} from "../gen/ajs/v1/run_pb";
import { ScheduleService, type JobSchedule } from "../gen/ajs/v1/schedule_pb";
import {
  Scope,
  TokenSchema,
  TokenService,
  type CreateTokenRequest,
  type ListTokensRequest,
  type RevokeTokenRequest,
  type Token,
} from "../gen/ajs/v1/token_pb";
import {
  WebhookSchema,
  WebhookService,
  type CreateEventWebhookRequest,
  type CreateWebhookRequest,
  type DeleteEventWebhookRequest,
  type DeleteWebhookRequest,
  type ListWebhooksRequest,
  type Webhook,
} from "../gen/ajs/v1/webhook_pb";
import { WorkerService, type GetTaskQueueRequest } from "../gen/ajs/v1/worker_pb";
import { hasScope } from "../api";
import { SessionProvider } from "../session";
import type { ReactElement } from "react";
import { renderApp as renderWithProviders } from "./render";

// Synthetic data only.
export const validToken = "ajs_test-token";
export const t0 = Date.UTC(2026, 0, 2, 9, 0, 0);

// A three-task job in the API's spec format (proto3 JSON of ajs.v1.JobSpec).
export const specJSON: JsonObject = {
  specFormat: 1,
  name: "digest",
  description: "Fetch, summarise and publish a digest.",
  schedule: { cron: "0 6 * * *", timezone: "UTC" },
  tasks: [
    { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch", retry: { maximumAttempts: 3 } },
    { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
    { id: "summarize", kind: "TASK_KIND_LLM", function: "digest:summarize" },
  ],
  edges: [
    { from: "fetch", to: "summarize" },
    { from: "summarize", to: "publish" },
  ],
};

export function job(name: string, latest = 2): Job {
  return create(JobSchema, { name, latestVersion: latest, updatedAt: timestampFromMs(t0) });
}

export function version(jobName: string, v: number, spec: JsonObject = specJSON): JobVersion {
  return create(JobVersionSchema, {
    jobName,
    version: v,
    spec,
    codeRef: "registry.example/digest:1",
    specDigest: "ab".repeat(32),
    createdAt: timestampFromMs(t0),
  });
}

export function run(over: Partial<Omit<Run, "$typeName" | "$unknown">> = {}): Run {
  return create(RunSchema, {
    id: "11111111-2222-3333-4444-555555555555",
    jobName: "digest",
    jobVersion: 2,
    status: RunStatus.RUNNING,
    workflowId: "run-11111111-2222-3333-4444-555555555555",
    inputs: { topic: "weather", api_key: "should-not-show" },
    createdAt: timestampFromMs(t0),
    startedAt: timestampFromMs(t0),
    trigger: RunTrigger.MANUAL,
    ...over,
  });
}

export function taskRun(taskId: string, attempt: number, status: TaskRunStatus, startS: number, endS?: number, error = ""): TaskRun {
  return create(TaskRunSchema, {
    taskId,
    attempt,
    status,
    startedAt: timestampFromMs(t0 + startS * 1000),
    finishedAt: endS === undefined ? undefined : timestampFromMs(t0 + endS * 1000),
    error,
  });
}

// usage builds the token use and cost of an attempt or a run.
export function usage(inputTokens: number, outputTokens: number, costUsd: string, complete = true): Usage {
  const [whole, frac = ""] = costUsd.split(".");
  return create(UsageSchema, {
    inputTokens: BigInt(inputTokens),
    outputTokens: BigInt(outputTokens),
    costPusd: BigInt(whole) * 1_000_000_000_000n + BigInt(frac.padEnd(12, "0")),
    costUsd,
    costComplete: complete,
  });
}

export function approval(taskId: string, over: Partial<Omit<Approval, "$typeName" | "$unknown">> = {}): Approval {
  return create(ApprovalSchema, {
    taskId,
    status: ApprovalStatus.WAITING,
    message: "Publish the digest?",
    requestedAt: timestampFromMs(t0 + 30_000),
    onTimeout: "reject",
    ...over,
  });
}

// eventWait builds the wait step of an event task: opened at t0 + 30s with
// a window from t0 and a deadline ten hours later.
export function eventWait(taskId: string, over: Partial<Omit<EventWait, "$typeName" | "$unknown">> = {}): EventWait {
  return create(EventWaitSchema, {
    taskId,
    name: "month_end_close",
    status: EventWaitStatus.WAITING,
    since: timestampFromMs(t0),
    startedAt: timestampFromMs(t0 + 30_000),
    deadline: timestampFromMs(t0 + 30_000 + 10 * 3600_000),
    ...over,
  });
}

// runBrief is a run of the grid's columns, created at t0 + startS seconds.
export function runBrief(id: string, over: Partial<Omit<RunBrief, "$typeName" | "$unknown">> = {}): RunBrief {
  return create(RunBriefSchema, {
    id,
    status: RunStatus.SUCCEEDED,
    createdAt: timestampFromMs(t0),
    startedAt: timestampFromMs(t0),
    finishedAt: timestampFromMs(t0 + 60_000),
    duration: durationFromMs(60_000),
    ...over,
  });
}

// taskCell is one cell of the grid; UNSPECIFIED means the task did not run.
export function taskCell(status: TaskRunStatus, over: Partial<Omit<TaskCell, "$typeName" | "$unknown">> = {}): TaskCell {
  return create(TaskCellSchema, { status, attempts: status === TaskRunStatus.UNSPECIFIED ? 0 : 1, ...over });
}

// gridRow is a task's cells, one per run of the response.
export function gridRow(taskId: string, cells: TaskCell[]): GridRow {
  return create(GridRowSchema, { taskId, cells });
}

// taskStats is the statistics of a task: 10 runs, 1 failed, p50 12 s.
export function taskStats(taskId: string, over: Partial<Omit<TaskStats, "$typeName" | "$unknown">> = {}): TaskStats {
  return create(TaskStatsSchema, {
    taskId,
    runs: 10,
    failed: 1,
    durationP50: durationFromMs(12_000),
    durationP95: durationFromMs(30_000),
    ...over,
  });
}

// jobFailure is a failed run of a job, finished at t0 + 60 s.
export function jobFailure(runId: string, over: Partial<Omit<JobFailure, "$typeName" | "$unknown">> = {}): JobFailure {
  return create(JobFailureSchema, {
    runId,
    finishedAt: timestampFromMs(t0 + 60_000),
    failureClass: FailureClass.RATE_LIMIT,
    taskId: "summarize",
    summary: "Task summarize failed after 2 attempt(s): quota (HTTP 429).",
    ...over,
  });
}

// jobEvent is an event a job received at t0.
export function jobEvent(id: string, name: string, over: Partial<Omit<JobEvent, "$typeName" | "$unknown">> = {}): JobEvent {
  return create(JobEventSchema, { id, name, receivedAt: timestampFromMs(t0), source: "api", ...over });
}

// webhook is a job's run webhook (or, with eventName, an event webhook).
export function webhook(id: string, jobName: string, over: Partial<Omit<Webhook, "$typeName" | "$unknown">> = {}): Webhook {
  return create(WebhookSchema, { id, jobName, path: `/hooks/${id}`, createdAt: timestampFromMs(t0), ...over });
}

// token is an API token of the namespace, created at t0, with scope read.
export function token(id: string, name: string, over: Partial<Omit<Token, "$typeName" | "$unknown">> = {}): Token {
  return create(TokenSchema, { id, name, scopes: [Scope.READ], createdAt: timestampFromMs(t0), ...over });
}

// page serves one page of all: the token is the offset of the next page.
function page<T>(all: T[], pageSize: number, pageToken: string, max = 200): { items: T[]; next: string } {
  const from = Number(pageToken || "0");
  const size = Math.min(pageSize > 0 ? pageSize : 50, max);
  return { items: all.slice(from, from + size), next: from + size < all.length ? String(from + size) : "" };
}

const instanceRow = /^(.*)\[(\d+)\]$/;

// logLine builds a stored log line of a task row ("task" or "task[i]").
export function logLine(taskRowId: string, attempt: number, seq: number, message: string, level = LogLevel.INFO): TaskLog {
  const m = instanceRow.exec(taskRowId);
  return create(TaskLogSchema, {
    taskId: m ? m[1] : taskRowId,
    itemIndex: m ? Number(m[2]) : undefined,
    attempt,
    taskRowId,
    line: { seq: BigInt(seq), time: timestampFromMs(t0 + seq * 1000), level, message },
  });
}

// calendar is a business calendar with two synthetic 2026 holidays, complete
// through the end of 2026.
export function calendar(name: string, over: Partial<Omit<Calendar, "$typeName" | "$unknown">> = {}): Calendar {
  return create(CalendarSchema, {
    name,
    weekendDays: [Weekday.SATURDAY, Weekday.SUNDAY],
    holidaysThrough: "2026-12-31",
    holidays: [
      create(HolidaySchema, { date: "2026-01-01", name: "Synthetic New Year" }),
      create(HolidaySchema, { date: "2026-12-25", name: "Synthetic Winter Day" }),
    ],
    createdAt: timestampFromMs(t0),
    updatedAt: timestampFromMs(t0),
    ...over,
  });
}

// CalendarWrite records one change made through CalendarService.
export type CalendarWrite =
  | { op: "create"; req: CreateCalendarRequest }
  | { op: "update"; req: UpdateCalendarRequest }
  | { op: "setHolidays"; req: SetHolidaysRequest }
  | { op: "delete"; req: DeleteCalendarRequest };

export type Backend = {
  calendars: Calendar[];
  // Changes made through CalendarService, in order (a test reads them); when
  // calendarError is set, every change fails with it and is not applied.
  calendarWrites?: CalendarWrite[];
  calendarError?: ConnectError;
  // The current schedule of each job, by job name; a job without one has none.
  schedules: Record<string, JobSchedule>;
  namespace: string;
  // WhoAmI answers these as the session's token (default id "tok-1").
  tokenId: string;
  tokenName: string;
  scopes: Scope[];
  // Optional SSO test mode: when set, WhoAmI succeeds without a Bearer token
  // (simulating an HttpOnly session cookie) and returns AuthMethod.SSO.
  ssoSession?: {
    userId: string;
    displayName: string;
    availableNamespaces: string[];
    scopesByNamespace?: Record<string, Scope[]>;
  };
  switchNamespace: ReturnType<typeof vi.fn<(ns: string) => void>>;
  accessGrants: AccessGrant[];
  knownUsers: KnownUser[];
  accessError?: ConnectError;
  listNamespaceAccess: ReturnType<typeof vi.fn<() => void>>;
  grantNamespaceRole: ReturnType<typeof vi.fn<(req: GrantNamespaceRoleRequest) => void>>;
  revokeNamespaceRole: ReturnType<typeof vi.fn<(req: RevokeNamespaceRoleRequest) => void>>;
  // Answers of InsightsService. Each can be set before or during a test.
  health: MessageInitShape<typeof GetSystemHealthResponseSchema>;
  jobSummaries: JobSummary[];
  runStats: MessageInitShape<typeof GetRunStatsResponseSchema>;
  scheduledJobs: ScheduledJob[];
  // When set, the call fails with it instead of answering.
  insightsError?: ConnectError;
  // The most jobs ListJobSummaries serves per page, to exercise paging; the
  // page token is the offset of the next page.
  summaryPageSize?: number;
  // pauseSchedule and resumeSchedule record the job name. They flip the paused
  // flag of that job's summary; scheduleError fails them.
  pauseSchedule: ReturnType<typeof vi.fn<(jobName: string, note: string) => void>>;
  resumeSchedule: ReturnType<typeof vi.fn<(jobName: string) => void>>;
  scheduleError?: ConnectError;
  // Job page tabs; see the comment at the top of this file.
  taskGrid: MessageInitShape<typeof GetTaskGridResponseSchema>;
  taskStats: MessageInitShape<typeof GetTaskStatsResponseSchema>;
  failureStats: MessageInitShape<typeof GetFailureStatsResponseSchema>;
  jobStats: MessageInitShape<typeof GetJobStatsResponseSchema>;
  jobFailures: JobFailure[];
  jobEvents: Record<string, JobEvent[]>;
  jobEventWaits: Record<string, EventWait[]>;
  webhooks: Webhook[];
  eventsError?: ConnectError;
  webhooksError?: ConnectError;
  // jobsPageError fails ListJobs for every page after the first.
  jobsPageError?: ConnectError;
  // jobsPageSize makes ListJobs answer pages of this size whatever was asked.
  jobsPageSize?: number;
  getTaskGrid: ReturnType<typeof vi.fn<(req: GetTaskGridRequest) => void>>;
  getTaskStats: ReturnType<typeof vi.fn<(req: GetTaskStatsRequest) => void>>;
  getFailureStats: ReturnType<typeof vi.fn<(req: GetFailureStatsRequest) => void>>;
  getJobStats: ReturnType<typeof vi.fn<(req: GetJobStatsRequest) => void>>;
  listJobFailures: ReturnType<typeof vi.fn<(req: ListJobFailuresRequest) => void>>;
  listJobEvents: ReturnType<typeof vi.fn<(req: ListJobEventsRequest) => void>>;
  listJobEventWaits: ReturnType<typeof vi.fn<(req: ListJobEventWaitsRequest) => void>>;
  listWebhooks: ReturnType<typeof vi.fn<(req: ListWebhooksRequest) => void>>;
  getSystemHealth: ReturnType<typeof vi.fn<() => void>>;
  // Admin page; see the comment at the top of this file.
  tokens: Token[];
  tokensError?: ConnectError;
  listTokens: ReturnType<typeof vi.fn<(req: ListTokensRequest) => void>>;
  createToken: ReturnType<typeof vi.fn<(req: CreateTokenRequest) => void>>;
  revokeToken: ReturnType<typeof vi.fn<(req: RevokeTokenRequest) => void>>;
  notification: NotificationSettings;
  notificationError?: ConnectError;
  slackTestError?: ConnectError;
  getNotificationSettings: ReturnType<typeof vi.fn<() => void>>;
  setSlackWebhook: ReturnType<typeof vi.fn<(req: SetSlackWebhookRequest) => void>>;
  deleteSlackWebhook: ReturnType<typeof vi.fn<() => void>>;
  sendTestNotification: ReturnType<typeof vi.fn<() => void>>;
  createWebhook: ReturnType<typeof vi.fn<(req: CreateWebhookRequest) => void>>;
  createEventWebhook: ReturnType<typeof vi.fn<(req: CreateEventWebhookRequest) => void>>;
  deleteWebhook: ReturnType<typeof vi.fn<(req: DeleteWebhookRequest) => void>>;
  deleteEventWebhook: ReturnType<typeof vi.fn<(req: DeleteEventWebhookRequest) => void>>;
  taskQueueErrors?: Record<string, ConnectError>;
  getTaskQueue: ReturnType<typeof vi.fn<(req: GetTaskQueueRequest) => void>>;
  listJobSummaries: ReturnType<typeof vi.fn<(req: ListJobSummariesRequest) => void>>;
  getRunStats: ReturnType<typeof vi.fn<(req: GetRunStatsRequest) => void>>;
  listSchedules: ReturnType<typeof vi.fn<(req: ListSchedulesRequest) => void>>;
  jobs: Job[];
  versions: JobVersion[];
  runs: Run[];
  taskRuns: TaskRun[];
  usage?: Usage;
  approvals: Approval[];
  eventWaits: EventWait[];
  // Stored log lines in the API's (task, item, attempt, seq) order.
  logs: TaskLog[];
  // The largest log page the fake serves, to exercise paging.
  logPageSize: number;
  listRuns: ReturnType<typeof vi.fn<(req: ListRunsRequest) => void>>;
  // When set, ListRuns waits for the promise it returns before answering, so
  // a test can hold a response in flight.
  holdListRuns?: (req: ListRunsRequest) => Promise<void> | undefined;
  // Likewise for ListJobEvents: the answer waits for the returned promise.
  holdListJobEvents?: (req: ListJobEventsRequest) => Promise<void> | undefined;
  holdListJobSummaries?: (req: ListJobSummariesRequest) => Promise<void> | undefined;
  holdListTokens?: (req: ListTokensRequest) => Promise<void> | undefined;
  holdListWebhooks?: (req: ListWebhooksRequest) => Promise<void> | undefined;
  holdCreateToken?: (req: CreateTokenRequest) => Promise<void> | undefined;
  holdCreateWebhook?: (jobName: string, eventName: string) => Promise<void> | undefined;
  getRun: ReturnType<typeof vi.fn<(runId: string) => void>>;
  cancelRun: ReturnType<typeof vi.fn<(id: string) => void>>;
  listTaskLogs: ReturnType<typeof vi.fn<(req: ListTaskLogsRequest) => void>>;
  approve: ReturnType<typeof vi.fn<(runId: string, taskId: string, comment: string) => void>>;
  reject: ReturnType<typeof vi.fn<(runId: string, taskId: string, comment: string) => void>>;
  // When set, Approve and Reject fail with this message.
  decideError?: string;
  // explanation answers ExplainFailure; explainError fails it.
  explanation?: FailureExplanation;
  explainFailure: ReturnType<typeof vi.fn<(req: ExplainFailureRequest) => void>>;
  // retryRun records RetryRun calls; retryError fails them.
  retryRun: ReturnType<typeof vi.fn<(req: RetryRunRequest) => void>>;
  retryError?: ConnectError;
  authHeaders: string[];
  // startRun records StartRun calls; startRunError fails them. The new run
  // gets id startedRunId.
  startRun: ReturnType<typeof vi.fn<(req: StartRunRequest) => void>>;
  startRunError?: ConnectError;
  startedRunId: string;
  // sendEvent records SendEvent calls; sendEventError fails them; the
  // response delivers to sendEventDeliveredTo.
  sendEvent: ReturnType<typeof vi.fn<(req: SendEventRequest) => void>>;
  sendEventError?: ConnectError;
  sendEventDeliveredTo: string[];
};

export function backend(over: Partial<Backend> = {}): Backend {
  return {
    namespace: "team-a",
    tokenId: "tok-1",
    tokenName: "ui-token",
    health: { apiVersion: "test", components: [] },
    jobSummaries: [],
    runStats: { buckets: [] },
    scheduledJobs: [],
    taskGrid: { runs: [], rows: [] },
    taskStats: { tasks: [] },
    failureStats: {},
    jobStats: { jobs: [] },
    jobFailures: [],
    jobEvents: {},
    jobEventWaits: {},
    webhooks: [],
    getTaskGrid: vi.fn(),
    getTaskStats: vi.fn(),
    getFailureStats: vi.fn(),
    getJobStats: vi.fn(),
    listJobFailures: vi.fn(),
    listJobEvents: vi.fn(),
    listJobEventWaits: vi.fn(),
    listWebhooks: vi.fn(),
    getSystemHealth: vi.fn(),
    tokens: [],
    listTokens: vi.fn(),
    createToken: vi.fn(),
    revokeToken: vi.fn(),
    notification: create(NotificationSettingsSchema, { slackSet: false }),
    getNotificationSettings: vi.fn(),
    setSlackWebhook: vi.fn(),
    deleteSlackWebhook: vi.fn(),
    sendTestNotification: vi.fn(),
    createWebhook: vi.fn(),
    createEventWebhook: vi.fn(),
    deleteWebhook: vi.fn(),
    deleteEventWebhook: vi.fn(),
    getTaskQueue: vi.fn(),
    pauseSchedule: vi.fn(),
    resumeSchedule: vi.fn(),
    listJobSummaries: vi.fn(),
    getRunStats: vi.fn(),
    listSchedules: vi.fn(),
    scopes: [Scope.READ, Scope.RUN],
    switchNamespace: vi.fn(),
    accessGrants: [],
    knownUsers: [],
    listNamespaceAccess: vi.fn(),
    grantNamespaceRole: vi.fn(),
    revokeNamespaceRole: vi.fn(),
    calendars: [],
    schedules: {},
    jobs: [job("digest")],
    versions: [version("digest", 2), version("digest", 1)],
    runs: [run()],
    taskRuns: [
      taskRun("fetch", 1, TaskRunStatus.FAILED, 0, 5, "ConnectionError: upstream timed out"),
      taskRun("fetch", 2, TaskRunStatus.SUCCEEDED, 10, 20),
      taskRun("summarize", 1, TaskRunStatus.RUNNING, 20),
    ],
    approvals: [],
    eventWaits: [],
    logs: [],
    logPageSize: 500,
    listRuns: vi.fn(),
    getRun: vi.fn(),
    cancelRun: vi.fn(),
    listTaskLogs: vi.fn(),
    approve: vi.fn(),
    reject: vi.fn(),
    explainFailure: vi.fn(),
    retryRun: vi.fn(),
    authHeaders: [],
    startRun: vi.fn(),
    startedRunId: "77777777-2222-3333-4444-555555555555",
    sendEvent: vi.fn(),
    sendEventDeliveredTo: [],
    ...over,
  };
}

// failedRunBackend is a run whose summarize task failed twice with a rate
// limit after fetch succeeded, and its explanation.
export function failedRunBackend(over: Partial<Backend> = {}): Backend {
  const failedRun = run({ status: RunStatus.FAILED, error: "task summarize failed: quota (HTTP 429)", finishedAt: timestampFromMs(t0 + 60_000) });
  return backend({
    runs: [failedRun],
    taskRuns: [
      taskRun("fetch", 1, TaskRunStatus.SUCCEEDED, 0, 5),
      taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "quota (HTTP 429)"),
      taskRun("summarize", 2, TaskRunStatus.FAILED, 25, 40, "quota (HTTP 429)"),
      taskRun("publish", 1, TaskRunStatus.SKIPPED, 40, 40),
    ],
    explanation: create(FailureExplanationSchema, {
      runId: failedRun.id,
      jobName: "digest",
      jobVersion: 2,
      status: RunStatus.FAILED,
      summary: "Task summarize failed after 2 attempt(s), classified as rate limit: quota (HTTP 429).",
      classification: FailureClass.RATE_LIMIT,
      suggestedSteps: ["Wait for the provider's rate limit window to pass, then retry from the failed task."],
      runError: "task summarize failed: quota (HTTP 429)",
      path: ["fetch", "summarize"],
      failedTask: {
        taskRowId: "summarize",
        taskId: "summarize",
        attempts: 2,
        error: "quota (HTTP 429)",
        errorType: "RateLimited",
        classification: FailureClass.RATE_LIMIT,
        history: [
          taskRun("summarize", 1, TaskRunStatus.FAILED, 5, 20, "quota (HTTP 429)"),
          taskRun("summarize", 2, TaskRunStatus.FAILED, 25, 40, "quota (HTTP 429) token=should-not-show"),
        ],
        lastLogs: [
          { seq: 0n, message: "calling the provider" },
          { seq: 1n, message: "Authorization: Bearer should-not-show-either" },
        ],
        inputs: { text: "hello", api_key: "should-not-show" },
      },
      runInputs: { topic: "weather" },
      llmSummaryStatus: LlmSummaryStatus.DISABLED,
    }),
    ...over,
  });
}

function unimplemented(): never {
  throw new ConnectError("not in tests", Code.Unimplemented);
}

function notFound(what: string): ConnectError {
  return new ConnectError(`${what} not found`, Code.NotFound);
}

// needScope fails like the API when the token lacks want (admin grants all).
function needScope(b: Backend, want: Scope) {
  if (!hasScope(b.scopes, want)) {
    throw new ConnectError(`token lacks scope ${Scope[want].toLowerCase()}`, Code.PermissionDenied);
  }
}

// nextSeq numbers the tokens and webhooks a backend creates, so new ids are
// unique and the same in every run of a test.
const seqs = new WeakMap<Backend, number>();
function nextSeq(b: Backend): number {
  const n = (seqs.get(b) ?? 0) + 1;
  seqs.set(b, n);
  return n;
}

// byJobThenEvent orders webhooks like ListWebhooks: by job, the run webhook
// ("" event) first, then the event webhooks by event name.
function byJobThenEvent(x: Webhook, y: Webhook): number {
  return x.jobName.localeCompare(y.jobName) || x.eventName.localeCompare(y.eventName);
}

// createHook gives a job a new webhook for eventName ("" for runs), revoking
// the old one of the same kind, like the API.
function createHook(b: Backend, jobName: string, eventName: string) {
  if (b.webhooksError) throw b.webhooksError;
  needScope(b, Scope.ADMIN);
  const n = nextSeq(b);
  const w = webhook(`wh-new-${n}`, jobName, { eventName, createdAt: timestampFromMs(t0 + n * 1000) });
  b.webhooks = [...b.webhooks.filter((x) => !(x.jobName === jobName && x.eventName === eventName)), w];
  return { webhook: w, secret: "whsec_new" };
}

// deleteHook revokes a job's webhook for eventName; NotFound without one.
function deleteHook(b: Backend, jobName: string, eventName: string) {
  if (b.webhooksError) throw b.webhooksError;
  needScope(b, Scope.ADMIN);
  const left = b.webhooks.filter((x) => !(x.jobName === jobName && x.eventName === eventName));
  if (left.length === b.webhooks.length) throw notFound("webhook");
  b.webhooks = left;
  return {};
}

function logToken(l: TaskLog): string {
  return `${l.taskRowId}#${l.attempt}#${l.line?.seq ?? 0n}`;
}

// decide records a decision on a waiting approval, like the workflow would:
// the first decision wins.
function decide(b: Backend, taskId: string, status: ApprovalStatus, comment: string): string {
  if (b.decideError) {
    throw new ConnectError(b.decideError, Code.FailedPrecondition);
  }
  const a = b.approvals.find((x) => x.taskId === taskId);
  if (!a) throw notFound("approval");
  if (a.status === ApprovalStatus.WAITING) {
    a.status = status;
    a.decidedBy = "ui-token";
    a.decidedAt = timestampFromMs(t0 + 60_000);
    a.comment = comment;
  }
  return "req-1";
}

// transportFor serves the API from b. Every call needs validToken.
export function transportFor(b: Backend) {
  return (interceptor: Interceptor) =>
    createRouterTransport(
      (router) => {
        const authed = (header: Headers) => {
          const h = header.get("Authorization") ?? "";
          b.authHeaders.push(h);
          if (b.ssoSession && h === "") {
            return;
          }
          if (h !== `Bearer ${validToken}`) {
            throw new ConnectError("unknown token", Code.Unauthenticated);
          }
        };
        router.service(AuthService, {
          whoAmI(_req, ctx) {
            authed(ctx.requestHeader);
            if (b.ssoSession) {
              return create(WhoAmIResponseSchema, {
                namespace: b.namespace,
                scopes: b.scopes,
                authMethod: AuthMethod.SSO,
                userId: b.ssoSession.userId,
                displayName: b.ssoSession.displayName,
                availableNamespaces: b.ssoSession.availableNamespaces,
              });
            }
            return create(WhoAmIResponseSchema, {
              namespace: b.namespace,
              scopes: b.scopes,
              tokenId: b.tokenId,
              tokenName: b.tokenName,
              authMethod: AuthMethod.TOKEN,
              availableNamespaces: b.namespace ? [b.namespace] : [],
            });
          },
          switchNamespace(req, ctx) {
            authed(ctx.requestHeader);
            b.switchNamespace(req.namespace);
            if (!b.ssoSession) {
              throw new ConnectError("only SSO sessions can switch namespaces", Code.FailedPrecondition);
            }
            if (!b.ssoSession.availableNamespaces.includes(req.namespace)) {
              throw new ConnectError("no access to namespace", Code.PermissionDenied);
            }
            b.namespace = req.namespace;
            if (b.ssoSession.scopesByNamespace?.[req.namespace]) {
              b.scopes = b.ssoSession.scopesByNamespace[req.namespace];
            }
            return create(SwitchNamespaceResponseSchema, { namespace: b.namespace, scopes: b.scopes });
          },
        });
        router.service(AccessService, {
          listNamespaceAccess(_req, ctx) {
            authed(ctx.requestHeader);
            b.listNamespaceAccess();
            if (b.accessError) throw b.accessError;
            needScope(b, Scope.ADMIN);
            return create(ListNamespaceAccessResponseSchema, { namespace: b.namespace, grants: b.accessGrants });
          },
          listKnownUsers(_req, ctx) {
            authed(ctx.requestHeader);
            if (b.accessError) throw b.accessError;
            needScope(b, Scope.ADMIN);
            return create(ListKnownUsersResponseSchema, { users: b.knownUsers });
          },
          grantNamespaceRole(req, ctx) {
            authed(ctx.requestHeader);
            b.grantNamespaceRole(req);
            if (b.accessError) throw b.accessError;
            needScope(b, Scope.ADMIN);
            const u = b.knownUsers.find((x) => x.id === req.subjectId);
            const g = create(AccessGrantSchema, {
              subjectKind: req.subjectKind,
              subjectId: req.subjectId,
              displayName: u?.displayName ?? req.subjectId,
              email: u?.email ?? "",
              role: req.role,
            });
            b.accessGrants = [
              ...b.accessGrants.filter(
                (x) => !(x.subjectKind === g.subjectKind && x.subjectId === g.subjectId && x.role === g.role),
              ),
              g,
            ];
            return { grant: g };
          },
          revokeNamespaceRole(req, ctx) {
            authed(ctx.requestHeader);
            b.revokeNamespaceRole(req);
            if (b.accessError) throw b.accessError;
            needScope(b, Scope.ADMIN);
            b.accessGrants = b.accessGrants.filter(
              (x) => !(x.subjectKind === req.subjectKind && x.subjectId === req.subjectId && x.role === req.role),
            );
            return {};
          },
          disableUser(req, ctx) {
            authed(ctx.requestHeader);
            needScope(b, Scope.ADMIN);
            return { user: create(KnownUserSchema, { id: req.userId }) };
          },
        });
        router.service(InsightsService, {
          getSystemHealth(_req, ctx) {
            authed(ctx.requestHeader);
            b.getSystemHealth();
            if (b.insightsError) throw b.insightsError;
            return create(GetSystemHealthResponseSchema, b.health);
          },
          async listJobSummaries(req, ctx) {
            authed(ctx.requestHeader);
            b.listJobSummaries(req);
            await b.holdListJobSummaries?.(req);
            if (b.insightsError) throw b.insightsError;
            // Filters like the API; the latest run is recentRuns[0].
            const all = b.jobSummaries.filter(
              (j) =>
                j.name.includes(req.nameContains) &&
                (req.latestStatuses.length === 0 || req.latestStatuses.includes(j.recentRuns[0]?.status ?? RunStatus.UNSPECIFIED)) &&
                (req.hasSchedule === undefined || (j.schedule !== undefined) === req.hasSchedule),
            );
            const from = Number(req.pageToken || "0");
            const size = b.summaryPageSize ?? (req.pageSize > 0 ? req.pageSize : all.length);
            const next = from + size < all.length ? String(from + size) : "";
            return create(ListJobSummariesResponseSchema, { jobs: all.slice(from, from + size), nextPageToken: next });
          },
          getRunStats(req, ctx) {
            authed(ctx.requestHeader);
            b.getRunStats(req);
            if (b.insightsError) throw b.insightsError;
            return create(GetRunStatsResponseSchema, b.runStats);
          },
          listSchedules(req, ctx) {
            authed(ctx.requestHeader);
            b.listSchedules(req);
            if (b.insightsError) throw b.insightsError;
            return create(ListSchedulesResponseSchema, { schedules: b.scheduledJobs });
          },
          getTaskGrid(req, ctx) {
            authed(ctx.requestHeader);
            b.getTaskGrid(req);
            if (b.insightsError) throw b.insightsError;
            return create(GetTaskGridResponseSchema, b.taskGrid);
          },
          getTaskStats(req, ctx) {
            authed(ctx.requestHeader);
            b.getTaskStats(req);
            if (b.insightsError) throw b.insightsError;
            return create(GetTaskStatsResponseSchema, b.taskStats);
          },
          getFailureStats(req, ctx) {
            authed(ctx.requestHeader);
            b.getFailureStats(req);
            if (b.insightsError) throw b.insightsError;
            return create(GetFailureStatsResponseSchema, b.failureStats);
          },
          getJobStats(req, ctx) {
            authed(ctx.requestHeader);
            b.getJobStats(req);
            if (b.insightsError) throw b.insightsError;
            return create(GetJobStatsResponseSchema, b.jobStats);
          },
          listJobFailures(req, ctx) {
            authed(ctx.requestHeader);
            b.listJobFailures(req);
            if (b.insightsError) throw b.insightsError;
            const limit = req.limit > 0 ? Math.min(req.limit, 20) : 5;
            return create(ListJobFailuresResponseSchema, { failures: b.jobFailures.slice(0, limit) });
          },
        });
        router.service(WebhookService, {
          async listWebhooks(req, ctx) {
            authed(ctx.requestHeader);
            b.listWebhooks(req);
            await b.holdListWebhooks?.(req);
            if (b.webhooksError) throw b.webhooksError;
            // Like the API: listing webhooks needs admin.
            needScope(b, Scope.ADMIN);
            // An empty job name lists every job's webhooks.
            const hooks = req.jobName === "" ? b.webhooks : b.webhooks.filter((w) => w.jobName === req.jobName);
            return { webhooks: [...hooks].sort(byJobThenEvent) };
          },
          async createWebhook(req, ctx) {
            authed(ctx.requestHeader);
            b.createWebhook(req);
            await b.holdCreateWebhook?.(req.jobName, "");
            return createHook(b, req.jobName, "");
          },
          getWebhook: unimplemented,
          deleteWebhook(req, ctx) {
            authed(ctx.requestHeader);
            b.deleteWebhook(req);
            return deleteHook(b, req.jobName, "");
          },
          async createEventWebhook(req, ctx) {
            authed(ctx.requestHeader);
            b.createEventWebhook(req);
            await b.holdCreateWebhook?.(req.jobName, req.eventName);
            return createHook(b, req.jobName, req.eventName);
          },
          getEventWebhook: unimplemented,
          deleteEventWebhook(req, ctx) {
            authed(ctx.requestHeader);
            b.deleteEventWebhook(req);
            return deleteHook(b, req.jobName, req.eventName);
          },
        });
        router.service(TokenService, {
          async listTokens(req, ctx) {
            authed(ctx.requestHeader);
            b.listTokens(req);
            await b.holdListTokens?.(req);
            if (b.tokensError) throw b.tokensError;
            needScope(b, Scope.ADMIN);
            const p = page(b.tokens, req.pageSize, req.pageToken);
            return { tokens: p.items, nextPageToken: p.next };
          },
          async createToken(req, ctx) {
            authed(ctx.requestHeader);
            b.createToken(req);
            await b.holdCreateToken?.(req);
            if (b.tokensError) throw b.tokensError;
            needScope(b, Scope.ADMIN);
            const n = nextSeq(b);
            const t = token(`tok-new-${n}`, req.name, { scopes: req.scopes, createdAt: timestampFromMs(t0 + n * 1000) });
            b.tokens = [t, ...b.tokens];
            return { token: t, secret: "ajs_new-secret", namespace: b.namespace };
          },
          revokeToken(req, ctx) {
            authed(ctx.requestHeader);
            b.revokeToken(req);
            if (b.tokensError) throw b.tokensError;
            needScope(b, Scope.ADMIN);
            const t = b.tokens.find((x) => x.id === req.id);
            if (!t) throw notFound("token");
            t.revokedAt ??= timestampFromMs(t0 + 3600_000);
            return { token: t };
          },
        });
        router.service(NotificationService, {
          getNotificationSettings(_req, ctx) {
            authed(ctx.requestHeader);
            b.getNotificationSettings();
            if (b.notificationError) throw b.notificationError;
            needScope(b, Scope.ADMIN);
            return { settings: b.notification };
          },
          setSlackWebhook(req, ctx) {
            authed(ctx.requestHeader);
            b.setSlackWebhook(req);
            if (b.notificationError) throw b.notificationError;
            needScope(b, Scope.ADMIN);
            // Like the API, only the URL's host is kept.
            b.notification = create(NotificationSettingsSchema, {
              slackSet: true,
              slackHost: "hooks.slack.com",
              events: req.events,
              jobs: req.jobs,
              updatedAt: timestampFromMs(t0),
            });
            return { settings: b.notification };
          },
          deleteSlackWebhook(_req, ctx) {
            authed(ctx.requestHeader);
            b.deleteSlackWebhook();
            if (b.notificationError) throw b.notificationError;
            needScope(b, Scope.ADMIN);
            if (!b.notification.slackSet) throw notFound("slack webhook");
            b.notification = create(NotificationSettingsSchema, { slackSet: false });
            return {};
          },
          sendTestNotification(_req, ctx) {
            authed(ctx.requestHeader);
            b.sendTestNotification();
            if (b.notificationError) throw b.notificationError;
            needScope(b, Scope.ADMIN);
            if (b.slackTestError) throw b.slackTestError;
            return { slackStatus: 200 };
          },
        });
        router.service(WorkerService, {
          getTaskQueue(req, ctx) {
            authed(ctx.requestHeader);
            b.getTaskQueue(req);
            needScope(b, Scope.RUN);
            const err = b.taskQueueErrors?.[req.jobName];
            if (err) throw err;
            return { taskQueue: `ajs-${req.jobName}` };
          },
          appendTaskLogs: unimplemented,
        });
        router.service(CalendarService, {
          listCalendars(_req, ctx) {
            authed(ctx.requestHeader);
            return { calendars: b.calendars.map((c) => ({ ...c, holidays: [] })) };
          },
          getCalendar(req, ctx) {
            authed(ctx.requestHeader);
            const c = b.calendars.find((x) => x.name === req.name);
            if (!c) throw notFound("calendar");
            const holidays = req.year === 0 ? c.holidays : c.holidays.filter((h) => h.date.startsWith(`${req.year}-`));
            return { calendar: { ...c, holidays } };
          },
          createCalendar(req, ctx) {
            authed(ctx.requestHeader);
            (b.calendarWrites ??= []).push({ op: "create", req });
            if (b.calendarError) throw b.calendarError;
            const c = calendar(req.name, { weekendDays: req.weekendDays, holidays: [], holidaysThrough: "" });
            b.calendars.push(c);
            return { calendar: c };
          },
          updateCalendar(req, ctx) {
            authed(ctx.requestHeader);
            (b.calendarWrites ??= []).push({ op: "update", req });
            if (b.calendarError) throw b.calendarError;
            const c = b.calendars.find((x) => x.name === req.name);
            if (!c) throw notFound("calendar");
            c.weekendDays = req.weekendDays;
            return { calendar: c };
          },
          setHolidays(req, ctx) {
            authed(ctx.requestHeader);
            (b.calendarWrites ??= []).push({ op: "setHolidays", req });
            if (b.calendarError) throw b.calendarError;
            const c = b.calendars.find((x) => x.name === req.name);
            if (!c) throw notFound("calendar");
            c.holidays = [...c.holidays.filter((h) => h.date < req.from || h.date > req.to), ...req.holidays].sort((x, y) =>
              x.date.localeCompare(y.date),
            );
            c.holidaysThrough = req.holidaysThrough;
            return { calendar: c };
          },
          deleteCalendar(req, ctx) {
            authed(ctx.requestHeader);
            (b.calendarWrites ??= []).push({ op: "delete", req });
            if (b.calendarError) throw b.calendarError;
            b.calendars = b.calendars.filter((x) => x.name !== req.name);
            return {};
          },
        });
        router.service(ScheduleService, {
          getSchedule(req, ctx) {
            authed(ctx.requestHeader);
            const s = b.schedules[req.jobName];
            if (!s) throw notFound("schedule");
            return { schedule: s };
          },
          pauseSchedule(req, ctx) {
            authed(ctx.requestHeader);
            b.pauseSchedule(req.jobName, req.note);
            if (b.scheduleError) throw b.scheduleError;
            const s = b.jobSummaries.find((j) => j.name === req.jobName)?.schedule;
            if (s) s.paused = true;
            return { schedule: s };
          },
          resumeSchedule(req, ctx) {
            authed(ctx.requestHeader);
            b.resumeSchedule(req.jobName);
            if (b.scheduleError) throw b.scheduleError;
            const s = b.jobSummaries.find((j) => j.name === req.jobName)?.schedule;
            if (s) s.paused = false;
            return { schedule: s };
          },
        });
        router.service(JobService, {
          listJobs(req, ctx) {
            authed(ctx.requestHeader);
            if (req.pageToken && b.jobsPageError) throw b.jobsPageError;
            // Without a page size, everything; with one, pages of that size.
            if (req.pageSize <= 0) return { jobs: b.jobs };
            const p = page(b.jobs, b.jobsPageSize ?? req.pageSize, req.pageToken, b.jobsPageSize ?? 200);
            return { jobs: p.items, nextPageToken: p.next };
          },
          getJob(req, ctx) {
            authed(ctx.requestHeader);
            const j = b.jobs.find((x) => x.name === req.name);
            if (!j) throw notFound("job");
            return { job: j };
          },
          listJobVersions(req, ctx) {
            authed(ctx.requestHeader);
            // Pages like the API: the token is the offset of the next page.
            const all = b.versions.filter((v) => v.jobName === req.jobName);
            const from = Number(req.pageToken || "0");
            const size = req.pageSize > 0 ? req.pageSize : 50;
            const next = from + size < all.length ? String(from + size) : "";
            return { versions: all.slice(from, from + size), nextPageToken: next };
          },
          getJobVersion(req, ctx) {
            authed(ctx.requestHeader);
            const vs = b.versions.filter((v) => v.jobName === req.jobName);
            const v = req.version === 0 ? vs[0] : vs.find((x) => x.version === req.version);
            if (!v) throw notFound("job version");
            return { version: v };
          },
          deployJobVersion() {
            throw new ConnectError("not in tests", Code.Unimplemented);
          },
        });
        router.service(RunService, {
          async listRuns(req, ctx) {
            authed(ctx.requestHeader);
            b.listRuns(req);
            // Answer from the data as of the request, then wait, so a held
            // answer is the one its caller's namespace would have got.
            const runs = b.runs.filter(
              (r) =>
                (!req.jobName || r.jobName === req.jobName) &&
                (req.statuses.length === 0 || req.statuses.includes(r.status)) &&
                (req.triggers.length === 0 || req.triggers.includes(r.trigger)),
            );
            await b.holdListRuns?.(req);
            const pg = page(runs, req.pageSize, req.pageToken);
            return { runs: pg.items, nextPageToken: pg.next };
          },
          async listJobEvents(req, ctx) {
            authed(ctx.requestHeader);
            b.listJobEvents(req);
            if (b.eventsError) throw b.eventsError;
            const all = (b.jobEvents[req.jobName] ?? []).filter((e) => !req.name || e.name === req.name);
            const p = page(all, req.pageSize, req.pageToken);
            await b.holdListJobEvents?.(req);
            return { events: p.items, nextPageToken: p.next };
          },
          listJobEventWaits(req, ctx) {
            authed(ctx.requestHeader);
            b.listJobEventWaits(req);
            if (b.eventsError) throw b.eventsError;
            const all = (b.jobEventWaits[req.jobName] ?? []).filter((w) => !req.openOnly || w.status === EventWaitStatus.WAITING);
            const p = page(all, req.pageSize, req.pageToken);
            return { waits: p.items, nextPageToken: p.next };
          },
          getRun(req, ctx) {
            authed(ctx.requestHeader);
            b.getRun(req.runId);
            const r = b.runs.find((x) => x.id === req.runId);
            if (!r) throw notFound("run");
            return { run: r, taskRuns: b.taskRuns, usage: b.usage, approvals: b.approvals, eventWaits: b.eventWaits };
          },
          listTaskLogs(req, ctx) {
            authed(ctx.requestHeader);
            b.listTaskLogs(req);
            // Pages like the API: the token names the last line returned, and
            // the last page has no token.
            const all = b.logs.filter(
              (l) =>
                (!req.taskId || l.taskId === req.taskId) &&
                (req.itemIndex === undefined || l.itemIndex === req.itemIndex) &&
                (req.attempt === 0 || l.attempt === req.attempt),
            );
            const after = req.pageToken ? all.findIndex((l) => logToken(l) === req.pageToken) + 1 : 0;
            const size = Math.min(req.pageSize > 0 ? req.pageSize : 50, b.logPageSize);
            const page = all.slice(after, after + size);
            const more = after + size < all.length;
            return { logs: page, nextPageToken: more ? logToken(page[page.length - 1]) : "" };
          },
          approve(req, ctx) {
            authed(ctx.requestHeader);
            b.approve(req.runId, req.taskId, req.comment);
            return { requestId: decide(b, req.taskId, ApprovalStatus.APPROVED, req.comment) };
          },
          reject(req, ctx) {
            authed(ctx.requestHeader);
            b.reject(req.runId, req.taskId, req.comment);
            return { requestId: decide(b, req.taskId, ApprovalStatus.REJECTED, req.comment) };
          },
          cancelRun(req, ctx) {
            authed(ctx.requestHeader);
            b.cancelRun(req.runId);
            const r = b.runs.find((x) => x.id === req.runId);
            if (!r) throw notFound("run");
            r.status = RunStatus.CANCELLING;
            return { run: r };
          },
          startRun(req, ctx) {
            authed(ctx.requestHeader);
            b.startRun(req);
            if (b.startRunError) throw b.startRunError;
            const next = run({ id: b.startedRunId, jobName: req.jobName, jobVersion: req.version || 2, status: RunStatus.RUNNING });
            b.runs.push(next);
            return { run: next };
          },
          sendEvent(req, ctx) {
            authed(ctx.requestHeader);
            b.sendEvent(req);
            if (b.sendEventError) throw b.sendEventError;
            return { eventId: "evt-1", deliveredTo: b.sendEventDeliveredTo };
          },
          explainFailure(req, ctx) {
            authed(ctx.requestHeader);
            b.explainFailure(req);
            if (!b.explanation || b.explanation.runId !== req.runId) throw notFound("run");
            return { explanation: b.explanation };
          },
          retryRun(req, ctx) {
            authed(ctx.requestHeader);
            b.retryRun(req);
            if (b.retryError) throw b.retryError;
            const src = b.runs.find((x) => x.id === req.runId);
            if (!src) throw notFound("run");
            const next = run({
              id: "99999999-2222-3333-4444-555555555555",
              status: RunStatus.RUNNING,
              retryOfRunId: src.id,
              retryFromTaskId: req.fromTaskId,
            });
            b.runs.push(next);
            return { run: next };
          },
        });
      },
      { transport: { interceptors: [interceptor] } },
    );
}

// renderApp renders the app at path, signed in unless signedIn is false.
export function renderApp(b: Backend, path: string, signedIn = true) {
  if (signedIn) {
    sessionStorage.setItem("ajs.token", validToken);
  }
  return renderWithProviders(<App makeTransport={transportFor(b)} />, { initialEntries: [path] });
}

// renderPage renders ui (a page or a component, with its own Routes if it
// reads route params) inside the signed-in session, at path.
export function renderPage(b: Backend, ui: ReactElement, path = "/") {
  sessionStorage.setItem("ajs.token", validToken);
  const makeTransport = transportFor(b);
  return renderWithProviders(
    <SessionProvider makeTransport={makeTransport}>{({ ready, session }) => (ready && session ? ui : null)}</SessionProvider>,
    { initialEntries: [path] },
  );
}
