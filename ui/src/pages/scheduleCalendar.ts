import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { localDayKey } from "../time";

// CalEntry is one line of a calendar day. A truncated schedule has no single
// time (at is unset) and says how often it runs instead.
export type CalEntry = { job: string; at?: Date; label: string; timeZone: string };

const pad = (n: number) => String(n).padStart(2, "0");

// parseKey reads a YYYY-MM-DD key as local midnight; null for anything else.
export function parseKey(key: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(key);
  if (!m) {
    return null;
  }
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
  return localDayKey(d) === key ? d : null;
}

// addDays moves a local date by n calendar days (never by 24 h, so a
// daylight-saving change does not shift the day).
export function addDays(d: Date, n: number): Date {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n);
}

// mondayOf is the Monday on or before d.
function mondayOf(d: Date): Date {
  return addDays(d, -((d.getDay() + 6) % 7));
}

// monthGrid lays out a month (month is 1 to 12) in weeks that start on Monday,
// with the days of the neighbouring months marked inMonth: false.
export function monthGrid(year: number, month: number): Array<Array<{ key: string; inMonth: boolean }>> {
  const first = new Date(year, month - 1, 1);
  const last = new Date(year, month, 0);
  const start = mondayOf(first);
  // Count in calendar days: millisecond spans gain an hour across a fall-back.
  const weeks = Math.ceil((((first.getDay() + 6) % 7) + last.getDate()) / 7);
  return Array.from({ length: weeks }, (_, w) =>
    Array.from({ length: 7 }, (_, i) => {
      const d = addDays(start, w * 7 + i);
      return { key: localDayKey(d), inMonth: d.getMonth() === first.getMonth() };
    }),
  );
}

// weekDays lists the 7 day keys of the week (Monday first) holding anchorKey.
export function weekDays(anchorKey: string): string[] {
  const start = mondayOf(parseKey(anchorKey) ?? new Date());
  return Array.from({ length: 7 }, (_, i) => localDayKey(addDays(start, i)));
}

// windowFor is the span the view shows, in local time: the month of the anchor,
// or its week from Monday. Both are under the 32 days ListSchedules accepts.
export function windowFor(view: "week" | "month", anchorKey: string): { from: Date; to: Date } {
  const a = parseKey(anchorKey) ?? new Date();
  if (view === "month") {
    return { from: new Date(a.getFullYear(), a.getMonth(), 1), to: new Date(a.getFullYear(), a.getMonth() + 1, 1) };
  }
  const from = mondayOf(a);
  return { from, to: addDays(from, 7) };
}

// placeRuns files the runs of the active schedules under the browser-local day
// of each run, sorted by time. A truncated schedule (more runs than the server
// lists) gets one "every N min" entry on each of its run dates, so a dense
// schedule shows on every day.
export function placeRuns(scheduled: ScheduledJob[]): Map<string, CalEntry[]> {
  const days = new Map<string, CalEntry[]>();
  const add = (key: string, e: CalEntry) => {
    const list = days.get(key);
    if (list) {
      list.push(e);
    } else {
      days.set(key, [e]);
    }
  };
  for (const s of scheduled) {
    const sc = s.schedule;
    if (!sc || sc.paused) {
      continue;
    }
    const times = s.runTimes.map(timestampDate);
    if (s.truncated) {
      const gap = times.length >= 2 ? Math.max(1, Math.round((times[1].getTime() - times[0].getTime()) / 60_000)) : 0;
      const label = gap > 0 ? `${sc.jobName} every ${gap} min` : sc.jobName;
      for (const key of s.runDates) {
        add(key, { job: sc.jobName, label, timeZone: sc.timezone });
      }
      continue;
    }
    for (const at of times) {
      add(localDayKey(at), { job: sc.jobName, at, label: `${pad(at.getHours())}:${pad(at.getMinutes())} ${sc.jobName}`, timeZone: sc.timezone });
    }
  }
  for (const list of days.values()) {
    list.sort((a, b) => (a.at?.getTime() ?? -1) - (b.at?.getTime() ?? -1));
  }
  return days;
}

// holidaysByDay names the holidays of each day as "<calendar>: <name>", once
// each even when several schedules share the calendar.
export function holidaysByDay(scheduled: ScheduledJob[]): Map<string, string[]> {
  const days = new Map<string, string[]>();
  for (const s of scheduled) {
    const cal = s.schedule?.calendar ?? "";
    for (const h of s.holidays) {
      const name = cal ? `${cal}: ${h.name}` : h.name;
      const list = days.get(h.date) ?? [];
      if (!list.includes(name)) {
        list.push(name);
      }
      days.set(h.date, list);
    }
  }
  return days;
}
