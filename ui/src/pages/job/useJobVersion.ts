import type { JobSpec } from "../../gen/ajs/v1/jobspec_pb";
import type { JobVersion } from "../../gen/ajs/v1/job_pb";
import { useMemo } from "react";
import { useSearchParams } from "react-router";

import { parseSpec } from "../../spec";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";

export type JobVersionState = {
  // The version being shown: the selected one, or the latest.
  version: JobVersion | undefined;
  // Its decoded spec; null while loading or when the spec cannot be read.
  spec: JobSpec | null;
  // The version in ?version=N; 0 means the latest.
  selected: number;
  // Select a version (0: the latest). Other query parameters are kept.
  setSelected: (n: number) => void;
  // The load state of the version, for the shell to show.
  loading: boolean;
  error: string | null;
};

// useJobVersion loads the selected version of a job. The selection lives in
// the URL as ?version=N, so it survives a reload and moving between tabs.
export function useJobVersion(name: string): JobVersionState {
  const { jobs } = useClients();
  const [params, setParams] = useSearchParams();
  const selected = Math.max(0, Math.trunc(Number(params.get("version") ?? "0")) || 0);
  const q = useQuery(`version:${name}:${selected}`, () => jobs.getJobVersion({ jobName: name, version: selected }));
  const version = q.data?.version;
  const spec = useMemo(() => parseSpec(version?.spec), [version]);
  const setSelected = (n: number) => {
    const next = new URLSearchParams(params);
    if (n > 0) next.set("version", String(n));
    else next.delete("version");
    setParams(next);
  };
  return { version, spec, selected, setSelected, loading: q.loading, error: q.error };
}
