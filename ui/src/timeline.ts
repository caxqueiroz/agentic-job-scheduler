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

export type Timeline = {
  startMs: number;
  endMs: number;
  bars: Bar[];
};

function ms(t: Timestamp | undefined): number | null {
  return t ? timestampMs(t) : null;
}

// Narrow bars stay visible.
const minWidth = 0.5;

// timeline lays out one bar per attempt that has started, ordered by start
// time. Attempts without a finish time run to now.
export function timeline(taskRuns: readonly TaskRun[], nowMs: number): Timeline | null {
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
  const endMs = Math.max(...spans.map((s) => s.end));
  const total = Math.max(endMs - startMs, 1);
  return {
    startMs,
    endMs,
    bars: spans.map((s) => {
      const left = ((s.start - startMs) / total) * 100;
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
  };
}
