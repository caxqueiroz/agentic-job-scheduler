import { isCivilDate } from "./dates";

export type HolidayRow = { date: string; name: string };

// maxHolidays is the most SetHolidays accepts.
export const maxHolidays = 400;

// parsePasted reads lines such as "2027-01-01, New Year's Day" (a comma or a
// tab separates the date from the name). It returns the rows, or the first
// problem. Every date must be a real date of year.
export function parsePasted(text: string, year: number): { rows: HolidayRow[] } | { error: string } {
  const rows: HolidayRow[] = [];
  const lines = text.split(/\r?\n/);
  for (const [i, raw] of lines.entries()) {
    const line = raw.trim();
    if (line === "") continue;
    const cut = line.search(/[,\t]/);
    const date = (cut < 0 ? line : line.slice(0, cut)).trim();
    const name = cut < 0 ? "" : line.slice(cut + 1).trim();
    const problem = checkRow({ date, name }, year);
    if (problem) return { error: `Line ${i + 1}: ${problem}` };
    rows.push({ date, name });
  }
  if (rows.length === 0) return { error: "Paste lines like 2027-01-01, New Year's Day." };
  return { rows };
}

// checkRow returns what is wrong with a row, or null.
export function checkRow(r: HolidayRow, year: number): string | null {
  if (!isCivilDate(r.date)) return `"${r.date}" is not a date (use YYYY-MM-DD).`;
  if (!r.date.startsWith(`${year}-`)) return `${r.date} is not in ${year}.`;
  if (r.name.trim() === "") return `${r.date} needs a name.`;
  return null;
}

// throughFor is the holidays_through to save: the end of the year, or the
// calendar's own date when that is later.
export function throughFor(year: number, existing: string): string {
  const end = `${year}-12-31`;
  return existing > end ? existing : end;
}

// sortRows orders rows by date; rows keep their order within a date.
export function sortRows(rows: readonly HolidayRow[]): HolidayRow[] {
  return [...rows].sort((a, b) => a.date.localeCompare(b.date));
}
