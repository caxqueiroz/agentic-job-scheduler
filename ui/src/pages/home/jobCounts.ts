import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import type { Clients } from "../../api";
import type { JobSummary } from "../../gen/ajs/v1/insights_pb";
import { RunStatus } from "../../gen/ajs/v1/run_pb";

const pageSize = 500;
const window = 30 * 24 * 3_600_000;

// listAllJobs pages through every job that matches the filter, with the same
// filters as the Jobs page, so the count is the length of the list it opens.
async function listAllJobs(insights: Clients["insights"], filter: { latestStatuses?: RunStatus[]; hasSchedule?: boolean }): Promise<JobSummary[]> {
  const jobs: JobSummary[] = [];
  let token = "";
  do {
    const r = await insights.listJobSummaries({
      latestStatuses: filter.latestStatuses ?? [],
      hasSchedule: filter.hasSchedule,
      rangeFrom: timestampFromMs(Date.now() - window),
      recentRuns: 1,
      pageSize,
      pageToken: token,
    });
    jobs.push(...r.jobs);
    token = r.nextPageToken;
  } while (token !== "");
  return jobs;
}

export type JobListKind = "failed" | "running" | "scheduled";

const filters: Record<JobListKind, { latestStatuses?: RunStatus[]; hasSchedule?: boolean }> = {
  failed: { latestStatuses: [RunStatus.FAILED] },
  running: { latestStatuses: [RunStatus.RUNNING] },
  scheduled: { hasSchedule: true },
};

// jobList is every job behind one Home card: jobs whose latest run failed,
// jobs whose latest run is running, or jobs with a schedule (paused or not,
// like the Jobs page's Scheduled filter). One listing per card, so a listing
// that fails breaks only its own card.
export function jobList(insights: Clients["insights"], kind: JobListKind): Promise<JobSummary[]> {
  return listAllJobs(insights, filters[kind]);
}
