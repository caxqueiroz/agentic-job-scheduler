import type { ComponentType } from "react";
import { LuBot, LuClock, LuCode, LuMousePointerClick, LuWebhook } from "react-icons/lu";

import { FailureClass, RunStatus, RunTrigger } from "../gen/ajs/v1/run_pb";
import { filterableRunStatuses, filterableRunTriggers, runStatus, runTrigger } from "../status";

// Filters live in the URL: job, status, trigger and class (repeated; class is
// the lowercase FailureClass name without its prefix, e.g. rate_limit, or
// unspecified for an unknown cause), range (a preset
// time window), after and before (local date-time strings from
// <input type="datetime-local">), and late=1 for late runs only.
export type Filters = {
  job: string;
  statuses: RunStatus[];
  triggers: RunTrigger[];
  classes: FailureClass[];
  range: RangeKey | "";
  after: string;
  before: string;
  late: boolean;
};

export const noFilters: Filters = { job: "", statuses: [], triggers: [], classes: [], range: "", after: "", before: "", late: false };

export const ranges = [
  { key: "1h", label: "Last hour", ms: 3_600_000 },
  { key: "24h", label: "Last 24 hours", ms: 86_400_000 },
  { key: "7d", label: "Last 7 days", ms: 7 * 86_400_000 },
  { key: "30d", label: "Last 30 days", ms: 30 * 86_400_000 },
] as const;
export type RangeKey = (typeof ranges)[number]["key"];

export function isFiltered(f: Filters, hideJob: boolean): boolean {
  return (
    (!hideJob && f.job !== "") ||
    f.statuses.length > 0 ||
    f.triggers.length > 0 ||
    f.classes.length > 0 ||
    f.range !== "" ||
    f.after !== "" ||
    f.before !== "" ||
    f.late
  );
}

export const triggerIcons: Record<RunTrigger, ComponentType<{ "aria-hidden"?: boolean }>> = {
  [RunTrigger.UNSPECIFIED]: LuCode,
  [RunTrigger.MANUAL]: LuMousePointerClick,
  [RunTrigger.SCHEDULE]: LuClock,
  [RunTrigger.WEBHOOK]: LuWebhook,
  [RunTrigger.AGENT]: LuBot,
  [RunTrigger.API]: LuCode,
};

// lateShort is how late a run is, compact: "<1m", "3m", "2h 5m", "3d 4h".
export function lateShort(ms: number): string {
  const mins = Math.floor(ms / 60_000);
  if (mins < 1) return "<1m";
  if (mins < 60) return `${mins}m`;
  if (mins < 24 * 60) return `${Math.floor(mins / 60)}h${mins % 60 ? ` ${mins % 60}m` : ""}`;
  const h = Math.floor((mins % (24 * 60)) / 60);
  return `${Math.floor(mins / (24 * 60))}d${h ? ` ${h}h` : ""}`;
}


// Every class has a URL name, unspecified included: Insights links its
// "unknown cause" bar to class=unspecified (failed runs the classifier could
// not class). The Cause menu leaves it out but still counts it as a filter.
const classNames = Object.entries(FailureClass).filter((e): e is [string, FailureClass] => typeof e[1] === "number");

function classParam(c: FailureClass): string {
  return (classNames.find((e) => e[1] === c)?.[0] ?? "").toLowerCase();
}

// readFilters decodes the filters from URL parameters; unknown values drop.
export function readFilters(params: URLSearchParams): Filters {
  const valid = new Set<number>(filterableRunStatuses);
  const validTriggers = new Set<number>(filterableRunTriggers);
  return {
    job: params.get("job") ?? "",
    statuses: params
      .getAll("status")
      .map((s) => RunStatus[s.toUpperCase() as keyof typeof RunStatus])
      .filter((s): s is RunStatus => valid.has(s)),
    triggers: params
      .getAll("trigger")
      .map((t) => RunTrigger[t.toUpperCase() as keyof typeof RunTrigger])
      .filter((t): t is RunTrigger => validTriggers.has(t)),
    classes: params
      .getAll("class")
      .map((c) => classNames.find((e) => e[0].toLowerCase() === c)?.[1])
      .filter((c): c is FailureClass => c !== undefined),
    range: ranges.find((r) => r.key === params.get("range"))?.key ?? "",
    after: params.get("after") ?? "",
    before: params.get("before") ?? "",
    late: params.get("late") === "1",
  };
}

// filtersToParams encodes the filters as URL parameters, in a stable order.
export function filtersToParams(f: Filters): URLSearchParams {
  const p = new URLSearchParams();
  if (f.job) p.set("job", f.job);
  for (const s of f.statuses) p.append("status", runStatus(s)[0]);
  for (const t of f.triggers) p.append("trigger", runTrigger(t));
  for (const c of f.classes) p.append("class", classParam(c));
  if (f.range) p.set("range", f.range);
  if (f.after) p.set("after", f.after);
  if (f.before) p.set("before", f.before);
  if (f.late) p.set("late", "1");
  return p;
}
