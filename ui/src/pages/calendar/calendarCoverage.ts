import { daysUntil } from "../../civilDate";

// warnDays is how early the holiday list's end is flagged.
export const warnDays = 60;

export type Coverage = { tone: "green" | "amber" | "red"; text: string; days: number | null };

// coverageOf says how far a calendar's holiday list reaches: red when empty,
// amber when it ends within 60 days (or has ended), else green.
export function coverageOf(through: string, today: Date): Coverage {
  if (!through) {
    return { tone: "red", text: "No holidays entered", days: null };
  }
  const days = daysUntil(through, today);
  if (Number.isNaN(days) || days > warnDays) {
    return { tone: "green", text: `Holidays through ${through}`, days };
  }
  return { tone: "amber", text: days < 0 ? `Ended ${-days} days ago` : `Ends in ${days} days`, days };
}
