import { durationMs, timestampMs } from "@bufbuild/protobuf/wkt";

import type { GetRunStatsResponse, RunStats } from "../../gen/ajs/v1/insights_pb";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { localDayKey } from "../../time";
import { statusColor } from "../../ui/chartColor";
import { bucketWindows, runsHref, type Window } from "./drill";

// TrendRow is one bucket of the trend charts. A value left out is a gap in
// its line: no run finished (rate) or none succeeded (durations).
export type TrendRow = {
  // The bucket's first local day, YYYY-MM-DD (the axis shortens it).
  day: string;
  window: Window;
  succeeded: number;
  failed: number;
  running: number;
  pending: number;
  // Cancelling runs count with cancelled.
  cancelled: number;
  // Succeeded over finished (succeeded plus failed), in percent.
  rate?: number;
  // Of succeeded runs, in milliseconds.
  p50?: number;
  p95?: number;
  late: number;
  // In dollars.
  cost: number;
  costIncomplete: boolean;
};

export type TrendKind = "runs" | "rate" | "duration" | "late" | "cost";

const pusdPerUsd = 1e12;

// usd is a dollar amount for an axis or a tooltip: cents from a dollar up,
// two significant digits below, never in scientific notation ("1.2e-7").
export function usd(v: number): string {
  if (v === 0) return "$0";
  // 0.996 rounds to two digits as 1.0, so it shows in cents.
  const cents = Math.abs(Number(v.toPrecision(2))) >= 1;
  const opts: Intl.NumberFormatOptions = cents ? { minimumFractionDigits: 2, maximumFractionDigits: 2 } : { maximumSignificantDigits: 2 };
  return `$${v.toLocaleString("en-US", opts)}`;
}

// ratePercent is succeeded over finished in percent, to one decimal. It is
// 100 only when none failed and 0 only when none succeeded: 1 failure in
// 100,000 is 99.9, not 100.
export function ratePercent(succeeded: number, finished: number): number {
  if (succeeded === finished) return 100;
  if (succeeded === 0) return 0;
  return Math.min(99.9, Math.max(0.1, Math.round((succeeded * 1000) / finished) / 10));
}

// rateText is ratePercent as text: "100%", "0%", or one decimal ("99.7%").
export function rateText(succeeded: number, finished: number): string {
  const p = ratePercent(succeeded, finished);
  return p === 100 || p === 0 ? `${p}%` : `${p.toFixed(1)}%`;
}

export const allRuns = (s: RunStats) => s.pending + s.running + s.cancelling + s.succeeded + s.failed + s.cancelled;

// hasRuns reports whether the range holds any run at all.
export function hasRuns(r: GetRunStatsResponse): boolean {
  return r.total !== undefined && allRuns(r.total) > 0;
}

// trendRows is one row per bucket of the response, with its drill window.
export function trendRows(r: GetRunStatsResponse, range: Window): TrendRow[] {
  const starts = r.buckets.map((b) => (b.start ? timestampMs(b.start) : range.from.getTime()));
  const windows = bucketWindows(starts, range);
  return r.buckets.map((b, i) => {
    const finished = b.succeeded + b.failed;
    const row: TrendRow = {
      day: localDayKey(new Date(starts[i])),
      window: windows[i],
      succeeded: b.succeeded,
      failed: b.failed,
      running: b.running,
      pending: b.pending,
      cancelled: b.cancelled + b.cancelling,
      late: b.late,
      cost: Number(b.costPusd) / pusdPerUsd,
      costIncomplete: b.costIncomplete,
    };
    if (finished > 0) row.rate = ratePercent(b.succeeded, finished);
    if (b.durationP50) row.p50 = durationMs(b.durationP50);
    if (b.durationP95) row.p95 = durationMs(b.durationP95);
    return row;
  });
}

type Count = "succeeded" | "failed" | "running" | "pending" | "cancelled";

export type RunSeries = {
  // recharts sorts legend items by key, so the keys carry the stack order.
  key: string;
  field: Count;
  label: string;
  color: string;
  // The statuses a click on this series filters the Runs page by.
  statuses: RunStatus[];
  href: (at: { job: string; window: Window }) => string;
};

const series = (key: string, field: Count, label: string, color: string, statuses: RunStatus[]): RunSeries => ({
  key,
  field,
  label,
  color,
  statuses,
  href: ({ job, window }) => runsHref({ job, statuses, from: window.from, to: window.to }),
});

// runSeries is the stack of the Runs chart, bottom first, as on Home.
export const runSeries: RunSeries[] = [
  series("s1_succeeded", "succeeded", "Succeeded", statusColor("succeeded"), [RunStatus.SUCCEEDED]),
  series("s2_failed", "failed", "Failed", statusColor("failed"), [RunStatus.FAILED]),
  series("s3_running", "running", "Running", statusColor("running"), [RunStatus.RUNNING]),
  series("s4_pending", "pending", "Pending", statusColor("pending"), [RunStatus.PENDING]),
  series("s5_cancelled", "cancelled", "Cancelled", statusColor("cancelled"), [RunStatus.CANCELLED, RunStatus.CANCELLING]),
];
