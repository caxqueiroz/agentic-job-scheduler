import { fromJson, type JsonObject } from "@bufbuild/protobuf";

import { IdempotencyMode, JobSpecSchema, TaskKind, type JobSpec, type TaskSpec } from "./gen/ajs/v1/jobspec_pb";
import type { RetryRule } from "./status";

export type GraphTask = {
  id: string;
  kind: TaskKind;
  fanOut: boolean;
  // Unset where a graph is built by hand (tests): no retry is then assumed.
  retry?: RetryRule;
};

export type GraphEdge = {
  from: string;
  to: string;
  conditional: boolean;
};

export type JobGraph = {
  tasks: GraphTask[];
  edges: GraphEdge[];
};

// parseSpec decodes a job version's spec (proto3 JSON of ajs.v1.JobSpec).
// It returns null when the spec is missing or does not decode.
export function parseSpec(spec: JsonObject | undefined): JobSpec | null {
  if (!spec) {
    return null;
  }
  try {
    return fromJson(JobSpecSchema, spec, { ignoreUnknownFields: true });
  } catch {
    return null;
  }
}

// graphOf returns the tasks and edges of a spec. Edges to unknown tasks and
// duplicates are dropped.
export function graphOf(spec: JobSpec): JobGraph {
  const tasks = spec.tasks
    .filter((t) => t.id !== "")
    .map((t) => ({ id: t.id, kind: t.kind, fanOut: t.fanOut !== undefined, retry: retryRuleOf(t) }));
  const ids = new Set(tasks.map((t) => t.id));
  const seen = new Set<string>();
  const edges: GraphEdge[] = [];
  for (const e of spec.edges) {
    const key = `${e.from}\u0000${e.to}`;
    if (!ids.has(e.from) || !ids.has(e.to) || seen.has(key)) {
      continue;
    }
    seen.add(key);
    edges.push({ from: e.from, to: e.to, conditional: e.condition !== undefined });
  }
  return { tasks, edges };
}

// retryRuleOf reads a task's retry policy as the orchestrator does
// (policyFor in internal/orchestrator/retry.go): a task that is not
// idempotent runs once, and approvals and event waits are never retried.
function retryRuleOf(t: TaskSpec): RetryRule {
  const once = t.idempotency?.mode === IdempotencyMode.NOT_IDEMPOTENT || t.kind === TaskKind.APPROVAL || t.kind === TaskKind.EVENT;
  return { maxAttempts: once ? 1 : (t.retry?.maximumAttempts ?? 0), nonRetryable: t.retry?.nonRetryableErrors ?? [] };
}

// scheduleOf writes a spec's schedule as the spec states it, cron included,
// or returns null when the job only runs when triggered. Only the Code tab
// and the Details tab's Cron row show it; everywhere else the UI shows the
// server's words (JobSchedule.description, from Describe in
// internal/schedules/schedules.go), which never show cron.
export function scheduleOf(spec: JobSpec | null): string | null {
  const s = spec?.schedule;
  const cron = s?.cron;
  if (!s || (!cron && !s.businessDay)) {
    return null;
  }
  if (!s.calendar) {
    return s.timezone ? `${cron} (${s.timezone})` : (cron ?? null);
  }
  const where = `${s.timezone || "UTC"}, calendar ${s.calendar}`;
  const b = s.businessDay;
  if (!b) {
    return `${cron} on business days, ${where}`;
  }
  const nth = b.n === -1 ? "last" : b.n < 0 ? `${ordinal(-b.n)} to last` : ordinal(b.n);
  return `${nth} business day of the month at ${b.at}, ${where}`;
}

// ordinal writes n as 1st, 2nd, 3rd, 4th, ..., 11th, 12th, 13th, 21st.
export function ordinal(n: number): string {
  const teen = n % 100 >= 11 && n % 100 <= 13;
  const suffix = teen ? "th" : ({ 1: "st", 2: "nd", 3: "rd" } as Record<number, string>)[n % 10] ?? "th";
  return `${n}${suffix}`;
}

export type Position = { x: number; y: number };

// layout places tasks in layers: a task's layer is one more than the deepest
// task it depends on. Tasks on a cycle (an invalid spec) go in a final layer.
export function layout(graph: JobGraph, dx = 220, dy = 90): Map<string, Position> {
  const incoming = new Map<string, string[]>();
  const outgoing = new Map<string, string[]>();
  for (const t of graph.tasks) {
    incoming.set(t.id, []);
    outgoing.set(t.id, []);
  }
  for (const e of graph.edges) {
    incoming.get(e.to)?.push(e.from);
    outgoing.get(e.from)?.push(e.to);
  }

  const layer = new Map<string, number>();
  const remaining = new Map<string, number>();
  for (const [id, ins] of incoming) {
    remaining.set(id, ins.length);
  }
  let ready = graph.tasks.filter((t) => remaining.get(t.id) === 0).map((t) => t.id);
  for (const id of ready) {
    layer.set(id, 0);
  }
  while (ready.length > 0) {
    const next: string[] = [];
    for (const id of ready) {
      for (const to of outgoing.get(id) ?? []) {
        layer.set(to, Math.max(layer.get(to) ?? 0, (layer.get(id) ?? 0) + 1));
        const left = (remaining.get(to) ?? 0) - 1;
        remaining.set(to, left);
        if (left === 0) {
          next.push(to);
        }
      }
    }
    ready = next;
  }
  const maxLayer = Math.max(-1, ...layer.values());
  for (const t of graph.tasks) {
    if (!layer.has(t.id)) {
      layer.set(t.id, maxLayer + 1);
    }
  }

  const rows = new Map<number, number>();
  const out = new Map<string, Position>();
  for (const t of graph.tasks) {
    const l = layer.get(t.id) ?? 0;
    const row = rows.get(l) ?? 0;
    rows.set(l, row + 1);
    out.set(t.id, { x: l * dx, y: row * dy });
  }
  return out;
}

export function kindLabel(kind: TaskKind): string {
  switch (kind) {
    case TaskKind.PYTHON:
      return "python";
    case TaskKind.LLM:
      return "llm";
    case TaskKind.TOOL:
      return "tool";
    case TaskKind.APPROVAL:
      return "approval";
    default:
      return "task";
  }
}
