import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Box, Code, Heading, SimpleGrid, Text } from "@chakra-ui/react";
import { LuRecycle } from "react-icons/lu";

import { hasScope } from "../api";
import { Approvals } from "../Approvals";
import { EventWaits } from "../EventWaits";
import { durationBetween, formatCost, formatDuration, formatTime, formatTokens, none, sumUsage } from "../format";
import { Scope } from "../gen/ajs/v1/token_pb";
import { TaskRunStatus, type Approval, type EventWait, type TaskRun } from "../gen/ajs/v1/run_pb";
import { redactText } from "../redact";
import { useClients, useSession } from "../useSession";
import { graphOf, kindLabel, parseSpec } from "../spec";
import { TaskLogsView } from "../TaskLogsView";
import {
  baseTaskId,
  completionOf,
  fanOutFinished,
  instanceIndex,
  isTerminal,
  latestAttempts,
  summarizeTasks,
  summaryLabel,
  taskStatus,
  waitKind,
} from "../status";
import { usePageChrome } from "../shell/pageChrome";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { JsonView } from "../ui/JsonView";
import { PageHeader } from "../ui/PageHeader";
import { Facts, Section } from "../ui/Section";
import { ErrorState, Loading } from "../ui/States";
import { StatusBadge } from "../ui/StatusBadge";
import { useQuery } from "../useQuery";
import { runRefreshMs, useRun } from "./run/useRun";

function ms(t: Timestamp | undefined): number | null {
  return t ? timestampMs(t) : null;
}

// TaskPage is the content of the task panel of a run: id is the run and param
// the task row ("task" or "task[2]").
export function TaskPage({ id, taskId: param }: { id: string; taskId: string }) {
  // The page is per spec task. A fan-out instance id ("task[2]") shows just
  // that instance, with the spec task's settings.
  const taskId = baseTaskId(param);
  const only = instanceIndex(param);
  const { jobs } = useClients();
  const { session } = useSession();
  const res = useRun(id);
  const run = res.run;
  usePageChrome({
    crumbs: [
      ...(run ? [{ label: "Job", value: run.jobName, to: `/jobs/${encodeURIComponent(run.jobName)}` }] : []),
      { label: "Run", value: id.slice(0, 8), to: `/runs/${encodeURIComponent(id)}` },
      { label: "Task", value: param },
    ],
  });
  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const spec = parseSpec(version.data?.version?.spec);
  const task = spec?.tasks.find((t) => t.id === taskId);
  const edges = spec ? graphOf(spec).edges : [];

  const attempts = (res.taskRuns)
    .filter((tr) => baseTaskId(tr.taskId) === taskId && (only === null || instanceIndex(tr.taskId) === only))
    .sort(
      (a, b) =>
        (instanceIndex(a.taskId) ?? -1) - (instanceIndex(b.taskId) ?? -1) || a.attempt - b.attempt,
    );
  const fanOut = task?.fanOut !== undefined || attempts.some((a) => instanceIndex(a.taskId) !== null);
  const summary = summarizeTasks(attempts).get(taskId);
  const completion = completionOf(taskId, edges, summarizeTasks(res.taskRuns), run?.status);
  // A fan-out's total is known only once it has finished (see fanOutFinished).
  const wholeFanOut = fanOut && only === null;
  const finished = wholeFanOut ? fanOutFinished(summary, completion) : true;
  const latest = [...latestAttempts(attempts).values()];
  const errors = latest.filter((a) => a.error !== "");
  const starts = attempts.map((a) => ms(a.startedAt)).filter((x) => x !== null);
  const startMs = starts.length > 0 ? Math.min(...starts) : null;
  const open = !finished || summary === undefined || latest.some((a) => a.finishedAt === undefined);
  const finishes = latest.map((a) => ms(a.finishedAt)).filter((x) => x !== null);
  const finishMs = !open && finishes.length > 0 ? Math.max(...finishes) : null;
  const nowMs = Date.now();
  const allApprovals = res.approvals;
  const allEventWaits = res.eventWaits;
  const [label] = waitKind(summaryLabel(summary, wholeFanOut, completion), taskId, allApprovals, allEventWaits);
  const recorded = summary?.instances.length ?? 0;

  const usage = sumUsage(attempts.map((a) => a.usage));
  const models = [...new Set(attempts.map((a) => [a.provider, a.model].filter(Boolean).join(" ")).filter(Boolean))];
  const approvals = allApprovals.filter((a) => a.taskId === taskId);
  const eventWaits = allEventWaits.filter((w) => w.taskId === taskId);

  const columns = attemptColumns({ fanOut, runId: id, taskId, allApprovals, allEventWaits, nowMs });
  return (
    <>
      <PageHeader
        title={
          <>
            Task{" "}
            <Text as="span" fontFamily="mono">
              {only === null ? taskId : param}
            </Text>
          </>
        }
        badge={(summary || (wholeFanOut && finished)) && <StatusBadge status={label} />}
      >
        {only !== null && (
          <Text mt="2">
            Instance {only} of a fan-out.{" "}
            <AppLink to={`/runs/${id}/tasks/${encodeURIComponent(taskId)}`}>All instances</AppLink>
          </Text>
        )}
        {run && !isTerminal(run.status) && (
          <Text color="fg.muted" mt="2">
            Live: refreshing every {runRefreshMs / 1000}s.
          </Text>
        )}
      </PageHeader>
      {res.error && <ErrorState message={res.error} />}
      {res.loading && !run && <Loading />}

      <Section title="Task">
        <Facts
          items={[
            ["Kind", task ? kindLabel(task.kind) : none],
            ["Function", task?.function ? <Text as="span" fontFamily="mono">{task.function}</Text> : none],
            ["Max attempts", task?.retry?.maximumAttempts ? String(task.retry.maximumAttempts) : none],
            ...(wholeFanOut
              ? [["Instances", finished ? String(recorded) : `${recorded} so far (total not known yet)`] as [string, string]]
              : []),
            ["Started", startMs === null ? none : new Date(startMs).toLocaleString()],
            ["Finished", finishMs === null ? none : new Date(finishMs).toLocaleString()],
            ["Duration", startMs === null ? none : formatDuration((finishMs ?? nowMs) - startMs)],
            ["Cost", formatCost(usage) ?? "none recorded"],
            ["Tokens", formatTokens(usage) ?? none],
            ["Model", models.join(", ") || none],
          ]}
        />
      </Section>

      {approvals.length > 0 && run && (
        <Section title="Approval">
          <Approvals
            runId={run.id}
            approvals={approvals}
            canDecide={hasScope(session?.scopes ?? [], Scope.APPROVE)}
            onDecided={res.reload}
            linkTasks={false}
          />
        </Section>
      )}

      {eventWaits.length > 0 && (
        <Section title="Event">
          <EventWaits waits={eventWaits} />
        </Section>
      )}

      {errors.length > 0 && (
        <Section title="Error">
          {errors.map((a) => (
            <div key={a.taskId}>
              {fanOut && (
                <Text fontFamily="mono" mb="1">
                  {a.taskId}
                </Text>
              )}
              <Code as="pre" display="block" p="3" overflow="auto" whiteSpace="pre-wrap" color="fg.error">
                {redactText(a.error)}
              </Code>
            </div>
          ))}
        </Section>
      )}

      <Section title="Attempts">
        <DataTable
          columns={columns}
          data={attempts}
          caption="Attempts"
          empty={
            wholeFanOut && finished ? "This fan-out had no items, so no attempts ran." : "This task has not started."
          }
          getRowId={(a) => `${a.taskId}#${a.attempt}`}
        />
      </Section>

      <SimpleGrid columns={{ base: 1, md: 2 }} gap="4">
        <Section title="Inputs">
          <AttemptValues
            attempts={attempts}
            fanOut={fanOut}
            valueOf={(a) => a.inputs}
            empty={(a) => (a.status === TaskRunStatus.SKIPPED ? "Skipped, so it had no inputs." : "No inputs recorded.")}
          />
        </Section>
        <Section title="Outputs">
          <AttemptValues
            attempts={attempts.filter((a) => a.status === TaskRunStatus.SUCCEEDED)}
            fanOut={fanOut}
            valueOf={(a) => a.outputs}
            empty={() => "No outputs."}
            none="No attempt has succeeded yet."
          />
        </Section>
      </SimpleGrid>
      <Section title="Logs" id="logs">
        {run && (
          <TaskLogsView
            runId={run.id}
            taskId={taskId}
            instance={only}
            fanOut={fanOut}
            attempts={attempts.map((a) => a.attempt)}
            active={!isTerminal(run.status)}
          />
        )}
      </Section>
    </>
  );
}

type AttemptColumns = {
  fanOut: boolean;
  runId: string;
  taskId: string;
  allApprovals: readonly Approval[];
  allEventWaits: readonly EventWait[];
  nowMs: number;
};

function attemptColumns({ fanOut, runId, taskId, allApprovals, allEventWaits, nowMs }: AttemptColumns): DataColumn<TaskRun>[] {
  const instance: DataColumn<TaskRun>[] = fanOut
    ? [
        {
          id: "instance",
          header: "Instance",
          cell: ({ row: { original: a } }) => (
            <AppLink to={`/runs/${runId}/tasks/${encodeURIComponent(a.taskId)}`} mono>
              {instanceIndex(a.taskId) ?? none}
            </AppLink>
          ),
        },
      ]
    : [];
  return [
    ...instance,
    { id: "attempt", header: "Attempt", cell: ({ row }) => `#${row.original.attempt}` },
    {
      id: "status",
      header: "Status",
      cell: ({ row: { original: a } }) => (
        <>
          <StatusBadge status={waitKind(taskStatus(a.status), taskId, allApprovals, allEventWaits)[0]} />
          {a.reusedFromRunId && (
            <>
              {" "}
              <AppLink to={`/runs/${a.reusedFromRunId}`}>
                <span title="Outputs reused from the retried run">
                  <StatusBadge status="reused" palette="blue" icon={LuRecycle} />
                </span>
              </AppLink>
            </>
          )}
        </>
      ),
    },
    { id: "started", header: "Started", cell: ({ row }) => formatTime(row.original.startedAt) },
    { id: "finished", header: "Finished", cell: ({ row }) => formatTime(row.original.finishedAt) },
    {
      id: "duration",
      header: "Duration",
      cell: ({ row: { original: a } }) => durationBetween(a.startedAt, a.finishedAt, nowMs),
    },
    { id: "cost", header: "Cost", cell: ({ row }) => formatCost(row.original.usage) ?? none },
    { id: "error", header: "Error", cell: ({ row: { original: a } }) => (a.error ? redactText(a.error) : none) },
  ];
}

type AttemptValuesProps = {
  attempts: readonly TaskRun[];
  fanOut: boolean;
  valueOf: (a: TaskRun) => TaskRun["inputs"];
  empty: (a: TaskRun) => string;
  none?: string;
};

// AttemptValues shows a JSON object recorded for each attempt (its inputs or
// outputs) with secret-looking keys redacted. The API stores and returns
// inputs redacted already; JsonView redacts again on the way to the page.
function AttemptValues({ attempts, fanOut, valueOf, empty, none = "No attempt has started yet." }: AttemptValuesProps) {
  if (attempts.length === 0) {
    return <Text color="fg.muted">{none}</Text>;
  }
  return (
    <>
      {attempts.map((a) => {
        const v = valueOf(a);
        const name = `${fanOut ? a.taskId : "Attempt"} #${a.attempt}`;
        return (
          <Box key={`${a.taskId}#${a.attempt}`} role="group" aria-label={name} _notFirst={{ mt: "3" }}>
            <Heading as="h3" size="sm" fontFamily="mono" mb="1">
              {name}
            </Heading>
            {v && Object.keys(v).length > 0 ? <JsonView value={v} /> : <Text color="fg.muted">{empty(a)}</Text>}
          </Box>
        );
      })}
    </>
  );
}
