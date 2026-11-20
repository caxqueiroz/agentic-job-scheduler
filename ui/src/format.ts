import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

export const none = "—";

export function formatTime(t: Timestamp | undefined): string {
  if (!t) {
    return none;
  }
  return new Date(timestampMs(t)).toLocaleString();
}

// formatDuration renders milliseconds as e.g. "850ms", "12.3s", "4m 05s", "2h 03m".
export function formatDuration(ms: number): string {
  if (ms < 0) {
    return none;
  }
  if (ms < 1000) {
    return `${Math.round(ms)}ms`;
  }
  const s = ms / 1000;
  if (s < 60) {
    return `${s.toFixed(1)}s`;
  }
  const m = Math.floor(s / 60);
  if (m < 60) {
    return `${m}m ${String(Math.floor(s % 60)).padStart(2, "0")}s`;
  }
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}m`;
}

// durationBetween formats the time from start to finish (or to now while
// still open).
export function durationBetween(start: Timestamp | undefined, finish: Timestamp | undefined, nowMs: number): string {
  if (!start) {
    return none;
  }
  return formatDuration((finish ? timestampMs(finish) : nowMs) - timestampMs(start));
}
