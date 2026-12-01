import { Code, ConnectError } from "@connectrpc/connect";
import { useCallback, useMemo } from "react";

import { StatsBucket } from "../../gen/ajs/v1/insights_pb";
import { localDayKey } from "../../time";
import { useSearchState } from "../../useSearchState";

// The browser's IANA zone; every aggregate request sends it.
export { browserZone } from "../home/stats";

export type InsightsRangeKey = "7d" | "30d" | "90d" | "12m" | "custom";

// InsightsRange is the window of the page: runs created in [from, to), cut
// into buckets in the browser's zone.
export type InsightsRange = { key: InsightsRangeKey; from: Date; to: Date; bucket: StatsBucket };

export const insightsRanges: { key: InsightsRangeKey; label: string }[] = [
  { key: "7d", label: "Last 7 days" },
  { key: "30d", label: "Last 30 days" },
  { key: "90d", label: "Last 90 days" },
  { key: "12m", label: "Last 12 months" },
  { key: "custom", label: "Custom" },
];

export const defaultRangeKey: InsightsRangeKey = "30d";

const presetDays: Partial<Record<InsightsRangeKey, number>> = { "7d": 7, "30d": 30, "90d": 90 };
const day = 86_400_000;
// The API refuses longer ranges.
const maxRangeMs = 400 * day;
// Longer custom ranges are drawn by week: hundreds of daily bars are unreadable.
const maxDailyDays = 120;

// parseDay reads a local YYYY-MM-DD as its local midnight; null when it is not
// a real date (2026-02-30).
function parseDay(s: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s);
  if (!m) return null;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return localDayKey(d) === s ? d : null;
}

export type RangeParams = { range: string; from: string; to: string };

// resolveRange turns the URL's range, from and to into the window. A preset
// ends at the start of tomorrow (local), so today is in it. A custom range
// covers its from and to days, both included. error is set, with a 30-day
// fallback range, when a custom range cannot be asked for.
export function resolveRange(p: RangeParams, now: Date): { range: InsightsRange; error: string | null } {
  const tomorrow = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
  const preset = (key: InsightsRangeKey): InsightsRange => {
    const from =
      key === "12m"
        ? new Date(tomorrow.getFullYear() - 1, tomorrow.getMonth(), tomorrow.getDate())
        : new Date(tomorrow.getFullYear(), tomorrow.getMonth(), tomorrow.getDate() - (presetDays[key] ?? 30));
    return { key, from, to: tomorrow, bucket: key === "12m" ? StatsBucket.WEEK : StatsBucket.DAY };
  };
  if (p.range !== "custom") {
    const key = insightsRanges.some((r) => r.key === p.range) ? (p.range as InsightsRangeKey) : defaultRangeKey;
    return { range: preset(key), error: null };
  }
  const fallback = preset(defaultRangeKey);
  const from = parseDay(p.from);
  const last = parseDay(p.to);
  if (!from || !last) {
    return { range: fallback, error: "Pick a from date and a to date." };
  }
  if (from > last) {
    return { range: fallback, error: "The from date is after the to date." };
  }
  const to = new Date(last.getFullYear(), last.getMonth(), last.getDate() + 1);
  if (to.getTime() - from.getTime() > maxRangeMs) {
    return { range: fallback, error: "Pick a range of at most 400 days." };
  }
  const days = Math.round((to.getTime() - from.getTime()) / day);
  return { range: { key: "custom", from, to, bucket: days > maxDailyDays ? StatsBucket.WEEK : StatsBucket.DAY }, error: null };
}

// nullIfNotFound is the answer of an Insights call, or null when the API
// says the job filter names no job: NotFound, or InvalidArgument for a name
// no job can have ("Bad Name"). Without a job filter, and for other errors,
// the error passes through.
export async function nullIfNotFound<T>(job: string, p: Promise<T>): Promise<T | null> {
  try {
    return await p;
  } catch (err) {
    const code = ConnectError.from(err).code;
    if (job !== "" && (code === Code.NotFound || code === Code.InvalidArgument)) return null;
    throw err;
  }
}

// lastDay is the last day a range covers, as YYYY-MM-DD.
export function lastDay(r: InsightsRange): string {
  return localDayKey(new Date(r.to.getFullYear(), r.to.getMonth(), r.to.getDate() - 1));
}

const defaults = { range: defaultRangeKey as string, from: "", to: "", job: "" };

export type InsightsParams = {
  range: InsightsRange;
  // Empty: every job.
  job: string;
  // Why the custom range cannot be asked for; null when it can. While it is
  // set, nothing asks the API.
  error: string | null;
  // The custom from and to as the URL has them (YYYY-MM-DD), for the inputs.
  custom: { from: string; to: string };
  // A preset clears from and to; custom takes them (YYYY-MM-DD, local).
  setRange: (key: InsightsRangeKey, custom?: { from: string; to: string }) => void;
  setJob: (job: string) => void;
};

// useInsightsParams is the page's range and job filter, kept in the URL:
// range=7d|30d|90d|12m|custom (default 30d), from and to for custom, and job.
// range keeps its identity while the window is the same.
export function useInsightsParams(): InsightsParams {
  const [state, update] = useSearchState(defaults);
  // The day is part of the key, so the window moves on at midnight.
  const today = localDayKey(new Date());
  const resolved = useMemo(
    () => resolveRange(state, new Date()),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- today stands for now
    [state.range, state.from, state.to, today],
  );
  const setRange = useCallback(
    (key: InsightsRangeKey, custom?: { from: string; to: string }) =>
      update(key === "custom" ? { range: key, from: custom?.from ?? "", to: custom?.to ?? "" } : { range: key, from: "", to: "" }),
    [update],
  );
  const setJob = useCallback((job: string) => update({ job }), [update]);
  return {
    range: resolved.range,
    job: state.job,
    error: resolved.error,
    custom: { from: state.from, to: state.to },
    setRange,
    setJob,
  };
}
