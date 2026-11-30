import { Text } from "@chakra-ui/react";
import { useCallback, useMemo } from "react";

import { GraphView } from "../../GraphView";
import { graphOf, parseSpec } from "../../spec";
import { completionOf, summarizeTasks, summaryLabel, waitKind, type Tone } from "../../status";
import { Section } from "../../ui/Section";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { useRunContext } from "./runContext";

// RunGraphView is the Graph tab: today's task graph, until the real one
// replaces it.
export function RunGraphView() {
  const { run, taskRuns, approvals, eventWaits } = useRunContext();
  const { jobs } = useClients();
  const version = useQuery(`run-version:${run.jobName}@${run.jobVersion}`, () =>
    jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }),
  );
  const graph = useMemo(() => {
    const spec = parseSpec(version.data?.version?.spec);
    return spec ? graphOf(spec) : null;
  }, [version.data]);
  // Fan-out instances ("task[0]", "task[1]", ...) roll up to their spec task.
  const summaries = useMemo(() => summarizeTasks(taskRuns), [taskRuns]);
  const statusOf = useCallback(
    (taskId: string): [string, Tone] =>
      waitKind(
        summaryLabel(
          summaries.get(taskId),
          graph?.tasks.find((t) => t.id === taskId)?.fanOut ?? false,
          completionOf(taskId, graph?.edges ?? [], summaries, run.status),
        ),
        taskId,
        approvals,
        eventWaits,
      ),
    [summaries, graph, run.status, approvals, eventWaits],
  );
  const linkFor = useCallback((rowId: string) => `/runs/${run.id}/tasks/${encodeURIComponent(rowId)}`, [run.id]);
  return (
    <Section title="Graph">
      {graph ? (
        <GraphView graph={graph} statusOf={statusOf} linkFor={linkFor} />
      ) : (
        <Text color="fg.muted">{version.loading ? "Loading…" : "The graph is unavailable for this version."}</Text>
      )}
    </Section>
  );
}
