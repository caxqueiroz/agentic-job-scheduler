import { timestampMs } from "@bufbuild/protobuf/wkt";

import type { ScheduledJob } from "../../gen/ajs/v1/insights_pb";
import { localDayKey } from "../../time";

export type Upcoming = { job: string; at: Date; time: string; rule: string };
export type UpcomingGroup = { label: string; items: Upcoming[] };

const pad = (n: number) => String(n).padStart(2, "0");
const dayLabel = new Intl.DateTimeFormat("en-US", { weekday: "short", month: "short", day: "numeric" });

// upcomingGroups is the next limit jobs to run, each once at its next run,
// across schedules that are not paused, grouped by the browser's day:
// "Today", "Tomorrow", then "Thu, Dec 3". A dense schedule (every minute)
// takes one row; its words say how often it runs.
export function upcomingGroups(schedules: readonly ScheduledJob[], now: Date, limit: number): UpcomingGroup[] {
  const runs = schedules
    .flatMap((s) => {
      const next = s.runTimes[0];
      if (!s.schedule || s.schedule.paused || !next) return [];
      const at = new Date(timestampMs(next));
      return [{ job: s.schedule.jobName, at, time: `${pad(at.getHours())}:${pad(at.getMinutes())}`, rule: s.schedule.description }];
    })
    .sort((a, b) => a.at.getTime() - b.at.getTime())
    .slice(0, limit);
  const today = localDayKey(now);
  const tomorrow = localDayKey(new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1, 12));
  const groups: UpcomingGroup[] = [];
  for (const u of runs) {
    const key = localDayKey(u.at);
    const label = key === today ? "Today" : key === tomorrow ? "Tomorrow" : dayLabel.format(u.at);
    const last = groups[groups.length - 1];
    if (last && last.label === label) {
      last.items.push(u);
    } else {
      groups.push({ label, items: [u] });
    }
  }
  return groups;
}
