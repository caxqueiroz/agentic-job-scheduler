import { Weekday } from "../gen/ajs/v1/calendar_pb";

const short: Record<Weekday, string> = {
  [Weekday.UNSPECIFIED]: "?",
  [Weekday.MONDAY]: "Mon",
  [Weekday.TUESDAY]: "Tue",
  [Weekday.WEDNESDAY]: "Wed",
  [Weekday.THURSDAY]: "Thu",
  [Weekday.FRIDAY]: "Fri",
  [Weekday.SATURDAY]: "Sat",
  [Weekday.SUNDAY]: "Sun",
};

// weekendText shows weekend days as "Sat, Sun".
export function weekendText(days: readonly Weekday[]): string {
  return days.length === 0 ? "none" : days.map((d) => short[d]).join(", ");
}
