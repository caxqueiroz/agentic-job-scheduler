import { Weekday } from "../../gen/ajs/v1/calendar_pb";

// Calendar dates are civil dates (YYYY-MM-DD). Everything here works in UTC
// so the browser's zone never moves a day.

const pad = (n: number) => String(n).padStart(2, "0");

export function civil(year: number, month: number, day: number): string {
  return `${year}-${pad(month)}-${pad(day)}`;
}

// isCivilDate is true for a real calendar date, such as 2028-02-29 and not 2027-02-29.
export function isCivilDate(s: string): boolean {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s);
  if (!m) return false;
  const d = new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3])));
  return civil(d.getUTCFullYear(), d.getUTCMonth() + 1, d.getUTCDate()) === s;
}

// isoWeekday numbers a date as the API's Weekday does: Monday 1 to Sunday 7.
export function isoWeekday(year: number, month: number, day: number): Weekday {
  const w = new Date(Date.UTC(year, month - 1, day)).getUTCDay();
  return w === 0 ? Weekday.SUNDAY : (w as Weekday);
}

export const weekdayNames: Record<number, string> = {
  [Weekday.MONDAY]: "Monday",
  [Weekday.TUESDAY]: "Tuesday",
  [Weekday.WEDNESDAY]: "Wednesday",
  [Weekday.THURSDAY]: "Thursday",
  [Weekday.FRIDAY]: "Friday",
  [Weekday.SATURDAY]: "Saturday",
  [Weekday.SUNDAY]: "Sunday",
};

export const weekdays = [
  Weekday.MONDAY,
  Weekday.TUESDAY,
  Weekday.WEDNESDAY,
  Weekday.THURSDAY,
  Weekday.FRIDAY,
  Weekday.SATURDAY,
  Weekday.SUNDAY,
] as const;

export function weekdayOf(date: string): string {
  const [y, m, d] = date.split("-").map(Number);
  return weekdayNames[isoWeekday(y, m, d)] ?? "";
}

const monthDay = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric", timeZone: "UTC" });

// shortDate writes a date as "Dec 25".
export function shortDate(date: string): string {
  const [y, m, d] = date.split("-").map(Number);
  return monthDay.format(new Date(Date.UTC(y, m - 1, d)));
}

export const monthNames = [
  "January",
  "February",
  "March",
  "April",
  "May",
  "June",
  "July",
  "August",
  "September",
  "October",
  "November",
  "December",
];

// monthWeeks lays a month out in weeks, Monday first: day numbers, with null padding.
export function monthWeeks(year: number, month: number): (number | null)[][] {
  const lead = isoWeekday(year, month, 1) - 1;
  const days = new Date(Date.UTC(year, month, 0)).getUTCDate();
  const cells: (number | null)[] = [...Array<null>(lead).fill(null), ...Array.from({ length: days }, (_, i) => i + 1)];
  while (cells.length % 7 !== 0) cells.push(null);
  const weeks: (number | null)[][] = [];
  for (let i = 0; i < cells.length; i += 7) weeks.push(cells.slice(i, i + 7));
  return weeks;
}
