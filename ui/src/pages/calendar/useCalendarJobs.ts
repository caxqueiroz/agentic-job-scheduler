import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import type { ScheduledJob } from "../../gen/ajs/v1/insights_pb";
import { useQuery, type Query } from "../../useQuery";
import { useClients } from "../../useSession";

const windowMs = 31 * 24 * 3_600_000;

// useScheduledJobs loads every schedule with the next 31 days of runs.
export function useScheduledJobs(): Query<ScheduledJob[]> {
  const { insights } = useClients();
  return useQuery("calendar-jobs", async () => {
    const now = Date.now();
    const res = await insights.listSchedules({ from: timestampFromMs(now), to: timestampFromMs(now + windowMs) });
    return res.schedules;
  });
}

// jobsUsing picks the scheduled jobs that run on the named calendar, by job name.
export function jobsUsing(all: readonly ScheduledJob[] | undefined, calendar: string): ScheduledJob[] {
  return (all ?? [])
    .filter((s) => s.schedule?.calendar === calendar)
    .sort((a, b) => (a.schedule?.jobName ?? "").localeCompare(b.schedule?.jobName ?? ""));
}
