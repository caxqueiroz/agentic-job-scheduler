import type { ListRunsResponse, Run } from "../../gen/ajs/v1/run_pb";
import { isTerminal } from "../../status";

// graphPollMs polls every 5 s while any listed run is not finished, else every 30 s
// (so new runs still appear in the picker).
export function graphPollMs(data: ListRunsResponse | undefined): number {
  return data?.runs.some((r) => !isTerminal(r.status)) ? 5000 : 30_000;
}

// selectedRunPollMs polls the run shown in the graph every 5 s until it finishes, then every 30 s.
export function selectedRunPollMs(run: Run | undefined): number {
  return run && !isTerminal(run.status) ? 5000 : 30_000;
}
