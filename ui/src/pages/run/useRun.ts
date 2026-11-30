import { useMemo } from "react";

import type { GetRunResponse } from "../../gen/ajs/v1/run_pb";
import { isTerminal } from "../../status";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";

// A run that is not finished refreshes every runRefreshMs; a finished one
// does not refresh.
export const runRefreshMs = 5000;

export function pollRun(res: GetRunResponse | undefined): number | null {
  const s = res?.run?.status;
  return s === undefined || !isTerminal(s) ? runRefreshMs : null;
}

// useRun reads a run with its task attempts, approvals and event waits.
// The query key is run:<id>, so every user of one run shares one request.
export function useRun(id: string) {
  const { runs } = useClients();
  const res = useQuery(`run:${id}`, () => runs.getRun({ runId: id }), { pollMs: pollRun });
  const data = res.data;
  return useMemo(
    () => ({
      run: data?.run,
      taskRuns: data?.taskRuns ?? [],
      approvals: data?.approvals ?? [],
      eventWaits: data?.eventWaits ?? [],
      usage: data?.usage,
      loading: res.loading,
      error: res.error,
      reload: res.reload,
    }),
    [data, res.loading, res.error, res.reload],
  );
}

export type RunData = ReturnType<typeof useRun>;
