import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import { none } from "../../format";

const pad = (n: number) => String(n).padStart(2, "0");

// localStamp writes an instant in the browser's zone as Airflow does:
// "2026-01-02 06:00:00".
export function localStamp(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

// stampOf is localStamp of a timestamp, or a dash.
export function stampOf(t: Timestamp | undefined): string {
  return t ? localStamp(timestampMs(t)) : none;
}
