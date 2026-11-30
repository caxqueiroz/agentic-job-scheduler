import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { TaskRun } from "./gen/ajs/v1/run_pb";

export type Bar = {
  taskId: string;
  attempt: number;
  // Offset and width as percentages of the timeline.
  left: number;
  width: number;
  startMs: number;
  endMs: number;
  // True while the attempt has no finish time (it is drawn up to now).
  open: boolean;
};

// Gap is the wait between one attempt of a task row finishing and its next
// attempt starting: the retry backoff.
export type Gap = {
  taskId: string;
  fromMs: number;
  toMs: number;
  left: number;
  width: number;
};

// Tick is a mark on the time axis.
export type Tick = { atMs: number; left: number; label: string };

export type Timeline = {
  startMs: number;
  endMs: number;
  bars: Bar[];
  gaps: Gap[];
  ticks: Tick[];
  // Where now is, as a percentage, while the run is running; else null.
  now: number | null;
};

function ms(t: Timestamp | undefined): number | null {
  return t ? timestampMs(t) : null;
}

// Narrow bars stay visible.
const minWidth = 0.5;

const second = 1000;
const minute = 60 * second;
const hour = 60 * minute;
// Tick steps, smallest first.
const steps = [
  100, 200, 250, 500,
  second, 2 * second, 5 * second, 10 * second, 15 * second, 20 * second, 30 * second,
  minute, 2 * minute, 5 * minute, 10 * minute, 15 * minute, 20 * minute, 30 * minute,
  hour, 2 * hour, 3 * hour, 6 * hour, 12 * hour, 24 * hour,
];
// Runs shorter than this get elapsed-time labels ("30s"), longer ones the
// local time of day.
const elapsedBelow = 2 * minute;

const pad = (n: number) => String(n).padStart(2, "0");

function tickLabel(atMs: number, startMs: number, total: number, step: number): string {
  if (total < elapsedBelow) {
    const off = atMs - startMs;
    return off % second === 0 ? `${off / second}s` : `${Number((off / second).toFixed(2))}s`;
  }
  const d = new Date(atMs);
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  return step % minute === 0 ? hm : `${hm}:${pad(d.getSeconds())}`;
}

// ticks marks 4 to 6 points from startMs on a round step, or 6 evenly
// spaced points when no round step fits.
function ticksOf(startMs: number, total: number): Tick[] {
  const count = (step: number) => Math.floor(total / step) + 1;
  let step = steps.find((s) => count(s) <= 6) ?? total / 5;
  if (count(step) < 4) step = total / 5;
  const out: Tick[] = [];
  for (let off = 0; off <= total + 1e-6 && out.length < 6; off += step) {
    const atMs = startMs + off;
    out.push({ atMs, left: (off / total) * 100, label: tickLabel(atMs, startMs, total, step) });
  }
  return out;
}

// timeline lays out one bar per attempt that has started, ordered by start
// time, the retry waits between a row's attempts, and an axis. Attempts
// without a finish time run to now; while the run is running the range
// reaches now and now is marked.
export function timeline(taskRuns: readonly TaskRun[], nowMs: number, running = false): Timeline | null {
  const spans = taskRuns
    .map((tr) => {
      const start = ms(tr.startedAt);
      if (start === null) {
        return null;
      }
      const finish = ms(tr.finishedAt);
      return { tr, start, end: Math.max(start, finish ?? nowMs), open: finish === null };
    })
    .filter((s) => s !== null)
    .sort((a, b) => a.start - b.start || a.tr.taskId.localeCompare(b.tr.taskId) || a.tr.attempt - b.tr.attempt);
  if (spans.length === 0) {
    return null;
  }
  const startMs = Math.min(...spans.map((s) => s.start));
  const endMs = Math.max(...spans.map((s) => s.end), running ? nowMs : -Infinity);
  const total = Math.max(endMs - startMs, 1);
  const pct = (t: number) => ((t - startMs) / total) * 100;

  const gaps: Gap[] = [];
  const byRow = new Map<string, typeof spans>();
  for (const s of spans) byRow.set(s.tr.taskId, [...(byRow.get(s.tr.taskId) ?? []), s]);
  for (const [taskId, row] of byRow) {
    const sorted = [...row].sort((a, b) => a.tr.attempt - b.tr.attempt);
    for (let i = 1; i < sorted.length; i++) {
      const prev = sorted[i - 1];
      const next = sorted[i];
      if (!prev.open && next.start > prev.end) {
        gaps.push({ taskId, fromMs: prev.end, toMs: next.start, left: pct(prev.end), width: pct(next.start) - pct(prev.end) });
      }
    }
  }

  return {
    startMs,
    endMs,
    bars: spans.map((s) => {
      const left = pct(s.start);
      const width = Math.max(((s.end - s.start) / total) * 100, minWidth);
      return {
        taskId: s.tr.taskId,
        attempt: s.tr.attempt,
        left: Math.min(left, 100 - minWidth),
        width: Math.min(width, 100 - Math.min(left, 100 - minWidth)),
        startMs: s.start,
        endMs: s.end,
        open: s.open,
      };
    }),
    gaps,
    ticks: ticksOf(startMs, total),
    now: running ? pct(nowMs) : null,
  };
}
