const hour = 3_600_000;

export type RangeKey = "1h" | "12h" | "24h" | "7d" | "30d";

export const ranges: { key: RangeKey; label: string; ms: number }[] = [
  { key: "1h", label: "Last hour", ms: hour },
  { key: "12h", label: "Last 12 hours", ms: 12 * hour },
  { key: "24h", label: "Last 24 hours", ms: 24 * hour },
  { key: "7d", label: "Last 7 days", ms: 7 * 24 * hour },
  { key: "30d", label: "Last 30 days", ms: 30 * 24 * hour },
];

export const defaultRange: RangeKey = "24h";

export function rangeMs(key: RangeKey): number {
  return ranges.find((r) => r.key === key)?.ms ?? 24 * hour;
}

const pad = (n: number) => String(n).padStart(2, "0");

// localStamp writes an instant as YYYY-MM-DD HH:mm in the browser's zone.
function localStamp(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// rangeText is the resolved window, "2026-12-01 10:00 - 2026-12-02 10:00".
export function rangeText(key: RangeKey, now: Date): string {
  return `${localStamp(new Date(now.getTime() - rangeMs(key)))} - ${localStamp(now)}`;
}
