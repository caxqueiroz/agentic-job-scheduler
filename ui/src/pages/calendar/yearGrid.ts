import { daysUntil } from "../../civilDate";
import type { Weekday } from "../../gen/ajs/v1/calendar_pb";
import { civil, isoWeekday } from "./dates";
import type { HolidayRow } from "./holidays";

const dayMs = 86_400_000;

function fromUTC(ms: number): string {
  const d = new Date(ms);
  return civil(d.getUTCFullYear(), d.getUTCMonth() + 1, d.getUTCDate());
}

// yearWeeks lays a year out as GitHub does: one column per week, Monday
// first, seven rows. Days outside the year are null. Most years need 53
// columns; a leap year that starts on a Sunday needs 54.
export function yearWeeks(year: number): (string | null)[][] {
  const first = Date.UTC(year, 0, 1);
  const start = first - (isoWeekday(year, 1, 1) - 1) * dayMs;
  const end = Date.UTC(year, 11, 31);
  const weeks: (string | null)[][] = [];
  for (let monday = start; monday <= end; monday += 7 * dayMs) {
    const week: (string | null)[] = [];
    for (let i = 0; i < 7; i++) {
      const t = monday + i * dayMs;
      week.push(t < first || t > end ? null : fromUTC(t));
    }
    weeks.push(week);
  }
  return weeks;
}

// monthColumns gives, for each month, the week column that holds its 1st.
export function monthColumns(weeks: readonly (readonly (string | null)[])[]): number[] {
  const cols: number[] = [];
  weeks.forEach((w, i) => {
    for (const d of w) if (d?.endsWith("-01")) cols.push(i);
  });
  return cols;
}

export type DayKind = "business" | "weekend" | "holiday";

// dayKind classes a date: a holiday wins over a weekend day.
export function dayKind(date: string, weekend: readonly Weekday[], holidays: ReadonlyMap<string, string>): DayKind {
  if (holidays.has(date)) return "holiday";
  const [y, m, d] = date.split("-").map(Number);
  return weekend.includes(isoWeekday(y, m, d)) ? "weekend" : "business";
}

// businessDays counts the days of year that are neither weekend days nor
// holidays. A holiday on a weekend day counts once.
export function businessDays(year: number, weekend: readonly Weekday[], holidays: readonly HolidayRow[]): number {
  const names = new Map(holidays.map((h) => [h.date, h.name]));
  let n = 0;
  for (const d of yearWeeks(year).flat()) if (d !== null && dayKind(d, weekend, names) === "business") n++;
  return n;
}

export type Upcoming = HolidayRow & { days: number };

// upcomingHolidays lists the next holidays from today's local date on, in
// date order, at most limit of them.
export function upcomingHolidays(holidays: readonly HolidayRow[], today: Date, limit: number): Upcoming[] {
  return holidays
    .map((h) => ({ date: h.date, name: h.name, days: daysUntil(h.date, today) }))
    .filter((h) => h.days >= 0)
    .sort((a, b) => a.date.localeCompare(b.date))
    .slice(0, limit);
}

// inDays says how far ahead a day is: "today", "tomorrow", "in 24 days".
export function inDays(n: number): string {
  if (n === 0) return "today";
  if (n === 1) return "tomorrow";
  return `in ${n} days`;
}
