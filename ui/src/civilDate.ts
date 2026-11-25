// Civil dates ("2026-12-25") name a day, not an instant. Reading one with
// new Date("2026-12-25") gives UTC midnight, which shows as the day before
// west of UTC, so these helpers never let the browser's time zone in.

function parts(s: string): [number, number, number] | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s);
  return m ? [Number(m[1]), Number(m[2]), Number(m[3])] : null;
}

const formatter = new Intl.DateTimeFormat("en-US", {
  weekday: "short",
  month: "short",
  day: "numeric",
  year: "numeric",
  timeZone: "UTC",
});

// formatCivilDate shows a YYYY-MM-DD date, e.g. "Fri, Dec 25, 2026". Anything
// else is shown as it is.
export function formatCivilDate(s: string): string {
  const p = parts(s);
  return p ? formatter.format(new Date(Date.UTC(p[0], p[1] - 1, p[2]))) : s;
}

// daysUntil counts the days from today's local date to s (negative when s is
// past). NaN when s is not a date.
export function daysUntil(s: string, today: Date): number {
  const p = parts(s);
  if (!p) return NaN;
  const from = Date.UTC(today.getFullYear(), today.getMonth(), today.getDate());
  return Math.round((Date.UTC(p[0], p[1] - 1, p[2]) - from) / 86_400_000);
}

// yearOf returns the year of a YYYY-MM-DD date.
export function yearOf(s: string): number {
  return parts(s)?.[0] ?? NaN;
}
