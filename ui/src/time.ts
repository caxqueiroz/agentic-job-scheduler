import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import { none } from "./format";

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

// relativeTime says how far at is from now: "now" within 30 s, else
// "in 3h 5m" or "4m ago". It shows at most two adjacent units, days to
// minutes, and drops a zero second unit.
export function relativeTime(at: Date, now: Date): string {
  const delta = at.getTime() - now.getTime();
  if (Math.abs(delta) <= 30_000) {
    return "now";
  }
  const total = Math.max(1, Math.round(Math.abs(delta) / minute));
  const d = Math.floor(total / (day / minute));
  const h = Math.floor((total % (day / minute)) / (hour / minute));
  const m = total % (hour / minute);
  const units: [number, string][] = [[d, "d"], [h, "h"], [m, "m"]];
  const first = units.findIndex(([n]) => n > 0);
  const parts = units.slice(first, first + 2).filter(([n], i) => i === 0 || n > 0);
  const text = parts.map(([n, u]) => `${n}${u}`).join(" ");
  return delta > 0 ? `in ${text}` : `${text} ago`;
}

const pad = (n: number) => String(n).padStart(2, "0");

// utcTitle writes an instant in UTC for a hover title: "2026-12-01 13:00 UTC".
export function utcTitle(at: Date): string {
  return `${at.getUTCFullYear()}-${pad(at.getUTCMonth() + 1)}-${pad(at.getUTCDate())} ${pad(at.getUTCHours())}:${pad(at.getUTCMinutes())} UTC`;
}

// zoneTime writes the wall time of an instant in an IANA zone: "10:00 America/Sao_Paulo".
export function zoneTime(at: Date, timeZone: string): string {
  const t = new Intl.DateTimeFormat("en-GB", { timeZone, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(at);
  return `${t} ${timeZone}`;
}

// stamp writes an instant as the app shows every time: YYYY-MM-DD HH:mm:ss
// in the browser's zone, as Airflow does ("2026-01-02 06:00:00"). Pair it
// with utcTitle for the UTC hover. Without seconds it stops at the minute.
export function stamp(at: Date | number, opts: { seconds?: boolean } = {}): string {
  const d = typeof at === "number" ? new Date(at) : at;
  const minutes = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  return opts.seconds === false ? minutes : `${minutes}:${pad(d.getSeconds())}`;
}

// stampOf is the stamp of a timestamp, or a dash when it is unset.
export function stampOf(t: Timestamp | undefined): string {
  return t ? stamp(timestampMs(t)) : none;
}

// localDayKey is the date of an instant in the browser's zone, as YYYY-MM-DD.
export function localDayKey(at: Date): string {
  return `${at.getFullYear()}-${pad(at.getMonth() + 1)}-${pad(at.getDate())}`;
}
