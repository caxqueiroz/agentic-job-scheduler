import { Box, chakra, NativeSelect, Text } from "@chakra-ui/react";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { useMemo } from "react";
import { useNavigate, useParams } from "react-router";

import type { TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { GraphView } from "../../GraphView";
import { graphOf, parseSpec } from "../../spec";
import { aggregateStatus, baseTaskId, latestAttempts, runStatus } from "../../status";
import { relativeTime } from "../../time";
import { ErrorState, Loading } from "../../ui/States";
import { useQuery } from "../../useQuery";
import { useSearchState } from "../../useSearchState";
import { useClients } from "../../useSession";
import { graphPollMs, selectedRunPollMs } from "./graphPoll";
import { useJobVersion } from "./useJobVersion";

// GraphTab draws the job's DAG coloured by the run picked in the run picker
// (the newest unless ?run= says otherwise). A run is drawn from the version it
// ran on; with no run, the selected version is drawn.
export function GraphTab() {
  const name = useParams().name ?? "";
  const navigate = useNavigate();
  const { jobs, runs } = useClients();
  const sel = useJobVersion(name);
  const [{ run: wanted }, setSearch] = useSearchState({ run: "" });

  const list = useQuery(`graph-runs:${name}`, () => runs.listRuns({ jobName: name, pageSize: 25 }), {
    pollMs: graphPollMs,
  });
  const choices = list.data?.runs ?? [];
  const selected = wanted || choices[0]?.id || "";
  const summary = choices.find((r) => r.id === selected);

  // null stands for "no run": TanStack Query treats undefined data as an error.
  const detail = useQuery(
    `graph-run:${selected}`,
    () => (selected ? runs.getRun({ runId: selected }) : Promise.resolve(null)),
    {
      pollMs: (data) => selectedRunPollMs(data?.run),
    },
  );
  const taskRuns = detail.data?.taskRuns;

  // A run is drawn from the version it ran on, so tasks removed since then
  // are drawn and its failures stay visible. Without a run, the selected
  // version is drawn.
  const runVersion = summary?.jobVersion ?? detail.data?.run?.jobVersion ?? 0;
  const own = useQuery(
    runVersion > 0 ? `version:${name}:${runVersion}` : `version-none:${name}`,
    () => (runVersion > 0 ? jobs.getJobVersion({ jobName: name, version: runVersion }) : Promise.resolve(null)),
  );
  // A run still being looked up (its summary is not in the list and its
  // detail has not arrived) waits rather than flashing the wrong version.
  const waitingForRun = selected !== "" && runVersion === 0 && !detail.error && detail.data === undefined;
  const useOwn = runVersion > 0;
  const ownVersion = own.data?.version;
  const ownSpec = useMemo(() => parseSpec(ownVersion?.spec), [ownVersion]);
  const version = waitingForRun ? undefined : useOwn ? ownVersion : sel.version;
  const spec = waitingForRun ? null : useOwn ? ownSpec : sel.spec;
  const versionError = useOwn ? own.error : sel.error;
  const versionReload = useOwn ? own.reload : undefined;
  // One status per base task. Memoised: GraphView keys its layout on it.
  const statuses = useMemo(() => {
    const byTask = new Map<string, TaskRunStatus[]>();
    for (const tr of latestAttempts(taskRuns ?? []).values()) {
      const id = baseTaskId(tr.taskId);
      byTask.set(id, [...(byTask.get(id) ?? []), tr.status]);
    }
    const out: Record<string, TaskRunStatus> = {};
    for (const [id, sts] of byTask) {
      const s = aggregateStatus(sts);
      if (s !== null) out[id] = s;
    }
    return out;
  }, [taskRuns]);
  const graph = useMemo(() => (spec ? graphOf(spec) : null), [spec]);

  const now = new Date();
  return (
    <Box>
      {list.error && <ErrorState message={list.error} onRetry={list.reload} />}
      {choices.length > 0 && (
        <Box mb="3">
          <chakra.label htmlFor="graph-run" fontSize="sm" color="fg.muted" me="2">
            Run
          </chakra.label>
          <NativeSelect.Root size="sm" w="auto" display="inline-block">
            <NativeSelect.Field id="graph-run" value={selected} onChange={(e) => setSearch({ run: e.target.value })}>
              {!summary && selected && <option value={selected}>{selected.slice(0, 8)}</option>}
              {choices.map((r) => (
                <option key={r.id} value={r.id}>
                  {`${r.id.slice(0, 8)} · ${runStatus(r.status)[0]} · ${relativeTime(new Date(timestampMs(r.createdAt!)), now)}`}
                </option>
              ))}
            </NativeSelect.Field>
            <NativeSelect.Indicator />
          </NativeSelect.Root>
        </Box>
      )}
      {list.data && choices.length === 0 && <Text color="fg.muted">No runs yet.</Text>}
      {detail.error && <ErrorState message={detail.error} onRetry={detail.reload} />}
      {version && !spec && (
        <Text color="fg.muted">The graph is unavailable: this version's spec could not be read.</Text>
      )}
      {versionError && <ErrorState message={versionError} onRetry={versionReload} />}
      {!version && !versionError && (waitingForRun || useOwn || sel.loading) && <Loading />}
      {version && spec && useOwn && (
        <Text fontSize="sm" color="fg.muted" mb="2">
          {`Version ${version.version} \u2014 the version this run used`}
        </Text>
      )}
      {graph && (
        <GraphView
          graph={graph}
          statuses={selected ? statuses : undefined}
          linkFor={selected ? (id) => `/runs/${selected}/tasks/${encodeURIComponent(id)}` : undefined}
          onSelect={selected ? (id) => navigate(`/runs/${selected}/tasks/${encodeURIComponent(id)}`) : undefined}
        />
      )}
    </Box>
  );
}
