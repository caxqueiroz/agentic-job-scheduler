import type { ComponentType } from "react";
import { LuBot, LuClock, LuCode, LuMousePointerClick, LuWebhook } from "react-icons/lu";

import { RunStatus, RunTrigger } from "../gen/ajs/v1/run_pb";

// Filters live in the URL: job, status and trigger (repeated), range (a preset
// time window), after and before (local date-time strings from
// <input type="datetime-local">), and late=1 for late runs only.
export type Filters = {
  job: string;
  statuses: RunStatus[];
  triggers: RunTrigger[];
  range: RangeKey | "";
  after: string;
  before: string;
  late: boolean;
};

export const noFilters: Filters = { job: "", statuses: [], triggers: [], range: "", after: "", before: "", late: false };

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

