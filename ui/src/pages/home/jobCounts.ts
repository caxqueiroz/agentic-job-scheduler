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

export type JobCounts = { failed: number; running: number; active: number; failedJobs: JobSummary[] };

// jobCounts counts jobs whose latest run failed or is running, and jobs that
// have a schedule which is not paused. failedJobs feeds Needs attention.
export async function jobCounts(insights: Clients["insights"]): Promise<JobCounts> {
  const [failed, running, scheduled] = await Promise.all([
    listAllJobs(insights, { latestStatuses: [RunStatus.FAILED] }),
    listAllJobs(insights, { latestStatuses: [RunStatus.RUNNING] }),
    listAllJobs(insights, { hasSchedule: true }),
  ]);
  return { failed: failed.length, running: running.length, active: scheduled.filter((j) => j.schedule && !j.schedule.paused).length, failedJobs: failed };
}
