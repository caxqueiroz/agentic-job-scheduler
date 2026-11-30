import type { ListRunsResponse } from "../../gen/ajs/v1/run_pb";
import { isTerminal } from "../../status";

// graphPollMs polls every 5 s while any listed run is not finished, else every 30 s
// (so new runs still appear in the picker).
export function graphPollMs(data: ListRunsResponse | undefined): number {
  return data?.runs.some((r) => !isTerminal(r.status)) ? 5000 : 30_000;
}
