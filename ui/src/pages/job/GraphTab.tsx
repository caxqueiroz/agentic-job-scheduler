import { Box, chakra, NativeSelect, Text } from "@chakra-ui/react";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { useMemo } from "react";
import { useParams } from "react-router";

import type { TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { GraphView } from "../../GraphView";
import { graphOf } from "../../spec";
import { aggregateStatus, baseTaskId, isTerminal, latestAttempts, runStatus } from "../../status";
import { relativeTime } from "../../time";
import { Section } from "../../ui/Section";
import { ErrorState, Loading } from "../../ui/States";
import { useQuery } from "../../useQuery";
import { useSearchState } from "../../useSearchState";
import { useClients } from "../../useSession";
import { useJobVersion } from "./useJobVersion";

// GraphTab draws the job's DAG from the selected version's spec, coloured by
// the run picked in the run picker (the newest unless ?run= says otherwise).
export function GraphTab() {
  const name = useParams().name ?? "";
  const { runs } = useClients();
  const { version, spec } = useJobVersion(name);
  const [{ run: wanted }, setSearch] = useSearchState({ run: "" });

  const list = useQuery(`graph-runs:${name}`, () => runs.listRuns({ jobName: name, pageSize: 25 }), {
    pollMs: (data) => (data?.runs.some((r) => !isTerminal(r.status)) ? 5000 : null),
  });
  const choices = list.data?.runs ?? [];
  const selected = wanted || choices[0]?.id || "";
  const summary = choices.find((r) => r.id === selected);

  const detail = useQuery(
    `graph-run:${selected}`,
    () => (selected ? runs.getRun({ runId: selected }) : Promise.resolve(undefined)),
    {
      pollMs: (data) => (data?.run && !isTerminal(data.run.status) ? 5000 : null),
    },
  );
  const taskRuns = detail.data?.taskRuns;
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
    <Section title="Graph">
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
      {!version && <Loading />}
      {graph && (
        <GraphView
          graph={graph}
          statuses={selected ? statuses : undefined}
          linkFor={selected ? (id) => `/runs/${selected}/tasks/${encodeURIComponent(id)}` : undefined}
        />
      )}
    </Section>
  );
}
