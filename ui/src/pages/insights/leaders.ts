import { durationMs } from "@bufbuild/protobuf/wkt";

import type { JobStats, TaskStats } from "../../gen/ajs/v1/insights_pb";

// How many rows each leaderboard keeps.
export const topN = 10;

const pusdPerCent = 10_000_000_000n;

// dollars is a cost in whole cents ("$0.05"), or "<$0.01" when something was
// spent but less than half a cent. Money is a bigint in pico-USD; no floats.
// (The Trends cards' usd() keeps two significant digits instead; a ranking
// wants one fixed width.)
export function dollars(pusd: bigint): string {
  if (pusd <= 0n) return "$0.00";
  const cents = (pusd + pusdPerCent / 2n) / pusdPerCent;
  if (cents === 0n) return "<$0.01";
  const s = cents.toString().padStart(3, "0");
  return `$${BigInt(s.slice(0, -2)).toLocaleString("en-US")}.${s.slice(-2)}`;
}

const ms = (d: JobStats["durationP95"]): number => (d ? durationMs(d) : 0);

// ranked is the top rows by key, biggest first, ties by name.
function ranked<T extends { name: string }>(rows: readonly T[], key: (r: T) => number): T[] {
  return [...rows].sort((a, b) => key(b) - key(a) || a.name.localeCompare(b.name)).slice(0, topN);
}

type Costed = { name: string; costPusd: bigint; costIncomplete: boolean };

// byCost is the top rows by cost, biggest first, ties by name, compared as
// bigints (a float loses pico-dollars past 2^53). A row that cost nothing is
// left out unless some call had no price.
function byCost<T extends Costed>(rows: readonly T[]): T[] {
  return rows
    .filter((r) => r.costPusd !== 0n || r.costIncomplete)
    .sort((a, b) => (a.costPusd === b.costPusd ? a.name.localeCompare(b.name) : a.costPusd < b.costPusd ? 1 : -1))
    .slice(0, topN);
}

// bySpeed is the top rows by p95, slowest first; a row without one is left out.
function bySpeed<T extends { name: string; p95: number | null }>(rows: readonly T[]): T[] {
  return ranked(
    rows.filter((r) => r.p95 !== null),
    (r) => r.p95 ?? 0,
  );
}

export type JobRow = {
  name: string;
  runs: number;
  failed: number;
  // Failed over runs, in percent.
  failurePct: number;
  p50: number;
  // null: no run succeeded, so there is no p95.
  p95: number | null;
  // Growth of p50 over the previous period, in percent; null without one.
  growthPct: number | null;
  costPusd: bigint;
  costIncomplete: boolean;
};

export type TaskRow = { name: string; p95: number | null; costPusd: bigint; costIncomplete: boolean };

export function jobRow(j: JobStats): JobRow {
  const p50 = ms(j.durationP50);
  const before = j.previousP50 ? durationMs(j.previousP50) : 0;
  return {
    name: j.jobName,
    runs: j.runs,
    failed: j.failed,
    failurePct: j.runs > 0 ? (j.failed * 100) / j.runs : 0,
    p50,
    p95: j.durationP95 ? durationMs(j.durationP95) : null,
    growthPct: before > 0 ? ((p50 - before) * 100) / before : null,
    costPusd: j.costPusd,
    costIncomplete: j.costIncomplete,
  };
}

export type JobBoards = { failing: JobRow[]; slowest: JobRow[]; slowing: JobRow[]; expensive: JobRow[] };

// jobBoards are the four job leaderboards.
export function jobBoards(jobs: readonly JobStats[]): JobBoards {
  const rows = jobs.map(jobRow);
  return {
    failing: ranked(
      rows.filter((r) => r.failed > 0),
      (r) => r.failed,
    ),
    slowest: bySpeed(rows),
    slowing: ranked(
      rows.filter((r) => r.growthPct !== null && r.growthPct > 0),
      (r) => r.growthPct ?? 0,
    ),
    expensive: byCost(rows),
  };
}

export function taskRow(t: TaskStats): TaskRow {
  return { name: t.taskId, p95: t.durationP95 ? durationMs(t.durationP95) : null, costPusd: t.costPusd, costIncomplete: t.costIncomplete };
}

// taskBoards are the two task leaderboards of one job.
export function taskBoards(tasks: readonly TaskStats[]): { slowest: TaskRow[]; expensive: TaskRow[] } {
  const rows = tasks.map(taskRow);
  return { slowest: bySpeed(rows), expensive: byCost(rows) };
}
