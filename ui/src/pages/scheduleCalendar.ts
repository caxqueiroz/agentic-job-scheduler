import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { localDayKey } from "../time";

// CalEntry is one line of a calendar day. A truncated schedule has no single
// time (at is unset) and says how often it runs instead: every minutes, or 0
// when the gap is unknown.
export type CalEntry = { job: string; at?: Date; label: string; timeZone: string; every?: number };

export type View = "timeline" | "week" | "month";

// timelineSpan is how many days the timeline shows.
export const timelineSpan = 14;

// jobHues are the colours a job's runs are drawn in. Red and grey are left out
// (failed and cancelled), and purple comes last because holidays use it.
export const jobHues = ["pink", "cyan", "blue", "yellow", "green", "teal", "orange", "purple"] as const;
export type JobHue = (typeof jobHues)[number];

// jobHue picks a job's colour from its name (FNV-1a), so a job keeps its colour
// on every view and every visit.
export function jobHue(name: string): JobHue {
  let h = 0x811c9dc5;
  for (let i = 0; i < name.length; i++) {
    h ^= name.charCodeAt(i);
    h = Math.imul(h, 0x01000193) >>> 0;
  }
  return jobHues[h % jobHues.length];
}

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

// spanDays lists n day keys from anchorKey on, in calendar days.
export function spanDays(anchorKey: string, n: number): string[] {
  const start = parseKey(anchorKey) ?? new Date();
  return Array.from({ length: n }, (_, i) => localDayKey(addDays(start, i)));
}

// windowFor is the span the view shows, in local time: the month of the anchor,
// its week from Monday, or 14 days from it. All are under the 32 days
// ListSchedules accepts.
export function windowFor(view: View, anchorKey: string): { from: Date; to: Date } {
  const a = parseKey(anchorKey) ?? new Date();
  if (view === "timeline") {
    const from = new Date(a.getFullYear(), a.getMonth(), a.getDate());
    return { from, to: addDays(from, timelineSpan) };
  }
  if (view === "month") {
    return { from: new Date(a.getFullYear(), a.getMonth(), 1), to: new Date(a.getFullYear(), a.getMonth() + 1, 1) };
  }
  const from = mondayOf(a);
  return { from, to: addDays(from, 7) };
}

// gapMinutes is how often a dense schedule runs, from its first two times; 0
// when it cannot tell.
function gapMinutes(times: Date[]): number {
  return times.length >= 2 ? Math.max(1, Math.round((times[1].getTime() - times[0].getTime()) / 60_000)) : 0;
}

// hhmm is the browser-local wall time of an instant, "05:00".
export function hhmm(at: Date): string {
  return `${pad(at.getHours())}:${pad(at.getMinutes())}`;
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
      const gap = gapMinutes(times);
      const label = gap > 0 ? `${sc.jobName} every ${gap} min` : sc.jobName;
      for (const key of s.runDates) {
        add(key, { job: sc.jobName, label, timeZone: sc.timezone, every: gap });
      }
      continue;
    }
    for (const at of times) {
      add(localDayKey(at), { job: sc.jobName, at, label: `${hhmm(at)} ${sc.jobName}`, timeZone: sc.timezone });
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

// TimelineRow is one job of the timeline. A dense (truncated) schedule has no
// times by day: it runs every `every` minutes on each of denseDays.
export type TimelineRow = {
  job: string;
  description: string;
  calendar: string;
  timeZone: string;
  paused: boolean;
  pauseNote: string;
  coverageWarning: string;
  every: number;
  dense: boolean;
  days: Map<string, Date[]>;
  denseDays: Set<string>;
  holidays: Map<string, string>;
};

// timelineRows makes one row per schedule, paused ones included, by job name.
// Runs go under their browser-local day; holidays are the job's own calendar's.
export function timelineRows(scheduled: ScheduledJob[]): TimelineRow[] {
  const rows: TimelineRow[] = [];
  for (const s of scheduled) {
    const sc = s.schedule;
    if (!sc) {
      continue;
    }
    const times = sc.paused ? [] : s.runTimes.map(timestampDate);
    const row: TimelineRow = {
      job: sc.jobName,
      description: sc.description,
      calendar: sc.calendar,
      timeZone: sc.timezone,
      paused: sc.paused,
      pauseNote: sc.pauseNote,
      coverageWarning: sc.coverageWarning,
      every: s.truncated ? gapMinutes(times) : 0,
      dense: s.truncated && !sc.paused,
      days: new Map(),
      denseDays: new Set(s.truncated && !sc.paused ? s.runDates : []),
      holidays: new Map(s.holidays.map((h) => [h.date, h.name])),
    };
    if (!row.dense) {
      for (const at of times) {
        const key = localDayKey(at);
        row.days.set(key, [...(row.days.get(key) ?? []), at]);
      }
    }
    rows.push(row);
  }
  return rows.sort((a, b) => a.job.localeCompare(b.job));
}
