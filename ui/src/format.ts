import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { Usage } from "./gen/ajs/v1/run_pb";

export const none = "—";

const pusdPerUsd = 1_000_000_000_000n;

// pusdToUsd renders pico-USD as an exact decimal USD string, e.g. "0.0675".
export function pusdToUsd(pusd: bigint): string {
  const neg = pusd < 0n;
  const abs = neg ? -pusd : pusd;
  const whole = abs / pusdPerUsd;
  const frac = (abs % pusdPerUsd).toString().padStart(12, "0").replace(/0+$/, "");
  return `${neg ? "-" : ""}${whole}${frac ? `.${frac}` : ""}`;
}

// UsageTotal is token use and cost summed over attempts.
export type UsageTotal = { inputTokens: bigint; outputTokens: bigint; costPusd: bigint; complete: boolean };

// hasUsage reports whether u records any token use or cost.
export function hasUsage(u: Usage | UsageTotal | undefined): boolean {
  return u !== undefined && (u.inputTokens > 0n || u.outputTokens > 0n || u.costPusd > 0n);
}

// sumUsage adds up the recorded usage of attempts; it is complete only when
// every attempt with usage priced all its calls.
export function sumUsage(usages: readonly (Usage | undefined)[]): UsageTotal {
  const out: UsageTotal = { inputTokens: 0n, outputTokens: 0n, costPusd: 0n, complete: true };
  for (const u of usages) {
    if (!u || !hasUsage(u)) continue;
    out.inputTokens += u.inputTokens;
    out.outputTokens += u.outputTokens;
    out.costPusd += u.costPusd;
    out.complete &&= u.costComplete;
  }
  return out;
}

// formatCost renders a cost as "$0.0675", noting when some calls had no
// price. It returns null when nothing was recorded.
export function formatCost(u: Usage | UsageTotal | undefined): string | null {
  if (!u || !hasUsage(u)) {
    return null;
  }
  const complete = "costComplete" in u ? u.costComplete : u.complete;
  const usd = "costUsd" in u && u.costUsd ? u.costUsd : pusdToUsd(u.costPusd);
  return `$${usd}${complete ? "" : " (partial: some calls had no price)"}`;
}

// formatTokens renders token use as "1,200 in / 300 out".
export function formatTokens(u: Usage | UsageTotal | undefined): string | null {
  if (!u || !hasUsage(u)) {
    return null;
  }
  const n = (x: bigint) => x.toLocaleString("en-US");
  return `${n(u.inputTokens)} in / ${n(u.outputTokens)} out`;
}

export function formatTime(t: Timestamp | undefined): string {
  if (!t) {
    return none;
  }
  return new Date(timestampMs(t)).toLocaleString();
}

// formatInZone renders a time as wall-clock time in an IANA time zone, e.g.
// "Tue, Dec 1, 2026, 10:00", whatever the browser's zone.
export function formatInZone(t: Timestamp | undefined, timeZone: string): string {
  if (!t) {
    return none;
  }
  const opts: Intl.DateTimeFormatOptions = {
    weekday: "short",
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  };
  try {
    return new Intl.DateTimeFormat("en-US", { ...opts, timeZone }).format(timestampMs(t));
  } catch {
    return new Intl.DateTimeFormat("en-US", { ...opts, timeZone: "UTC" }).format(timestampMs(t));
  }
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
