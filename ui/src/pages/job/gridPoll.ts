import type { GetTaskGridResponse } from "../../gen/ajs/v1/insights_pb";
import { isTerminal } from "../../status";

// gridPollMs polls every 5 s while any shown run is not finished, else every 30 s.
export function gridPollMs(data: GetTaskGridResponse | undefined): number {
  return data?.runs.some((r) => !isTerminal(r.status)) ? 5000 : 30_000;
}

// The numbers of runs the grid's Options menu offers; 25 is the default.
export const runCounts = [10, 25, 50, 100];
export const defaultRuns = 25;
