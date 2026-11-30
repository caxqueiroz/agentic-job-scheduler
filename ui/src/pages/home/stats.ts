import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";

import type { Clients } from "../../api";
import { StatsBucket, type GetRunStatsResponse, type RunStats } from "../../gen/ajs/v1/insights_pb";
import { useQuery, type Query } from "../../useQuery";
import { useClients } from "../../useSession";
import { rangeMs, type RangeKey } from "./range";

// statsBucket is one bar per hour up to a day, and one per day after.
export function statsBucket(range: RangeKey): StatsBucket {
  return range === "7d" || range === "30d" ? StatsBucket.DAY : StatsBucket.HOUR;
}

// browserZone is the IANA zone of the browser, so buckets cut at its midnight.
export function browserZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
}

function fetchStats(insights: Clients["insights"], range: RangeKey): Promise<GetRunStatsResponse> {
  const now = Date.now();
  return insights.getRunStats({
    from: timestampFromMs(now - rangeMs(range)),
    to: timestampFromMs(now),
    bucket: statsBucket(range),
    timeZone: browserZone(),
  });
}

// useRunStats is the run stats of a range. The key is the range alone, so
// the chart, Run states and the Success rate card share one call per range.
export function useRunStats(range: RangeKey): Query<GetRunStatsResponse> {
  const { insights } = useClients();
  return useQuery(`home:stats:${range}`, () => fetchStats(insights, range), { pollMs: () => 30_000 });
}

export type ChartRow = { time: string; succeeded: number; failed: number; running: number; queued: number; cancelled: number };

// chartRows is one row per bucket, labelled "14:00" (hour) or "Nov 30" (day)
// in zone. Cancelling runs count with cancelled.
export function chartRows(buckets: readonly RunStats[], bucket: StatsBucket, zone: string): ChartRow[] {
  const fmt =
    bucket === StatsBucket.HOUR
      ? new Intl.DateTimeFormat("en-GB", { timeZone: zone, hour: "2-digit", minute: "2-digit", hourCycle: "h23" })
      : new Intl.DateTimeFormat("en-US", { timeZone: zone, month: "short", day: "numeric" });
  return buckets.map((b) => ({
    time: b.start ? fmt.format(new Date(timestampMs(b.start))) : "",
    succeeded: b.succeeded,
    failed: b.failed,
    running: b.running,
    queued: b.pending,
    cancelled: b.cancelled + b.cancelling,
  }));
}

export type SuccessRate = { percent: number | null; finished: number; points: (number | null)[] };

const rate = (s: RunStats): number | null => (s.succeeded + s.failed > 0 ? (s.succeeded * 100) / (s.succeeded + s.failed) : null);

// successRate is succeeded over finished (succeeded plus failed; a cancel is
// someone's choice, not a failure), overall and per bucket. null: none finished.
export function successRate(total: RunStats | undefined, buckets: readonly RunStats[]): SuccessRate {
  const r = total ? rate(total) : null;
  // A rate that rounds to 100 while some run failed shows 99.
  const percent = r === null ? null : Math.round(r) === 100 && total && total.failed > 0 ? 99 : Math.round(r);
  return {
    percent,
    finished: total ? total.succeeded + total.failed : 0,
    points: buckets.map(rate),
  };
}
