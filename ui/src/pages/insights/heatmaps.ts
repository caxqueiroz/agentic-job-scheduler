import { StatsBucket } from "../../gen/ajs/v1/insights_pb";
import { localDayKey } from "../../time";
import type { Window } from "./drill";

// The cell maths of the failure heatmaps. Days are local calendar days of
// the browser's zone (the zone the stats were asked in); stepping is by
// calendar date, never by 24 h, so DST days stay one column each.

// addDays is the local midnight n calendar days after d's local date.
function addDays(d: Date, n: number): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
}

// A column of the job heatmap: a day or a week, as the window [from, to).
export type Column = { from: Date; to: Date };

// dayColumns is one column per local day of the range.
export function dayColumns(range: Window): Column[] {
  const cols: Column[] = [];
  for (let d = range.from; d < range.to; d = addDays(d, 1)) {
    const next = addDays(d, 1);
    cols.push({ from: d, to: next < range.to ? next : range.to });
  }
  return cols;
}

// weekColumns is one column per Monday-to-Sunday week of the range, the
// first and the last clipped to it.
export function weekColumns(range: Window): Column[] {
  const cols: Column[] = [];
  const monday = addDays(range.from, -((range.from.getDay() + 6) % 7));
  for (let w = monday; w < range.to; w = addDays(w, 7)) {
    const next = addDays(w, 7);
    cols.push({ from: w > range.from ? w : range.from, to: next < range.to ? next : range.to });
  }
  return cols;
}

// columnsFor is the job heatmap's columns: weeks when the range is shown by
// week (12m and long custom ranges), days otherwise.
export function columnsFor(range: Window & { bucket: StatsBucket }): Column[] {
  return range.bucket === StatsBucket.WEEK ? weekColumns(range) : dayColumns(range);
}

export type JobDay = { job: string; day: Date; failed: number };
export type GridRow = { job: string; counts: number[] };

// jobDayGrid is a row per job, by name, with a count per column: the sum of
// the job's failures on the column's days, zero where there were none.
// Days outside the columns are left out.
export function jobDayGrid(cells: readonly JobDay[], columns: readonly Column[]): GridRow[] {
  const colOf = new Map<string, number>();
  columns.forEach((c, i) => {
    for (let d = c.from; d < c.to; d = addDays(d, 1)) colOf.set(localDayKey(d), i);
  });
  const rows = new Map<string, number[]>();
  for (const c of cells) {
    let counts = rows.get(c.job);
    if (!counts) {
      counts = columns.map(() => 0);
      rows.set(c.job, counts);
    }
    const i = colOf.get(localDayKey(c.day));
    if (i !== undefined) counts[i] += c.failed;
  }
  return [...rows.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([job, counts]) => ({ job, counts }));
}

// colorSteps is the number of shades of the red ramp above zero.
export const colorSteps = 4;

// colorStep is the shade of a count, 0 (none) to colorSteps (the maximum).
// Any failure gets at least the first shade.
export function colorStep(count: number, max: number): number {
  if (count <= 0 || max <= 0) return 0;
  return Math.min(colorSteps, Math.max(1, Math.ceil((count / max) * colorSteps)));
}

// hourGrid is 7 rows (Monday first) of 24 local hours.
export function hourGrid(cells: readonly { weekday: number; hour: number; failed: number }[]): number[][] {
  const g = Array.from({ length: 7 }, () => Array.from({ length: 24 }, () => 0));
  for (const c of cells) {
    if (c.weekday >= 0 && c.weekday < 7 && c.hour >= 0 && c.hour < 24) g[c.weekday][c.hour] += c.failed;
  }
  return g;
}

// dayTotals is every job's failures per local day, keyed YYYY-MM-DD.
export function dayTotals(cells: readonly JobDay[]): Map<string, number> {
  const t = new Map<string, number>();
  for (const c of cells) {
    const k = localDayKey(c.day);
    t.set(k, (t.get(k) ?? 0) + c.failed);
  }
  return t;
}

export type Month = { year: number; month: number }; // month 1-12

export const maxMonths = 3;

// monthsIn is the months the range touches, the most recent maxMonths.
export function monthsIn(range: Window): Month[] {
  const last = addDays(range.to, -1);
  const months: Month[] = [];
  for (let d = new Date(range.from.getFullYear(), range.from.getMonth(), 1); d <= last; d = new Date(d.getFullYear(), d.getMonth() + 1, 1)) {
    months.push({ year: d.getFullYear(), month: d.getMonth() + 1 });
  }
  return months.slice(-maxMonths);
}

const pad = (n: number) => String(n).padStart(2, "0");

// monthGrid lays a month out in weeks, Monday first, as YYYY-MM-DD dates;
// the days before the 1st and after the last day are null.
export function monthGrid(year: number, month: number): (string | null)[][] {
  const lead = (new Date(year, month - 1, 1).getDay() + 6) % 7;
  const days = new Date(year, month, 0).getDate();
  const cells: (string | null)[] = Array.from({ length: lead }, () => null);
  for (let d = 1; d <= days; d++) cells.push(`${year}-${pad(month)}-${pad(d)}`);
  while (cells.length % 7 !== 0) cells.push(null);
  const weeks: (string | null)[][] = [];
  for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7));
  return weeks;
}
