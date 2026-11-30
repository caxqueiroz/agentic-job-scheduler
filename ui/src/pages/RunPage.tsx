import { Button, Text } from "@chakra-ui/react";
import { useCallback, useMemo, useState, type ReactNode } from "react";
import { useParams } from "react-router";

import { errorMessage, hasScope } from "../api";
import { Approvals } from "../Approvals";
import { EventWaits } from "../EventWaits";
import { FailureView } from "../FailureView";
import { durationBetween, formatCost, formatTime, formatTokens, hasUsage, lateText, none, sumUsage } from "../format";
import { GraphView } from "../GraphView";
import { ApprovalStatus, RunStatus, type TaskRun } from "../gen/ajs/v1/run_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { redactText } from "../redact";
import { useClients, useSession } from "../useSession";
import { graphOf, parseSpec } from "../spec";
import {
  canCancel,
  completionOf,
  isTerminal,
  pollWhileRunning,
  runPollMs,
  runStatus,
  runTrigger,
  summarizeTasks,
  summaryLabel,
  waitKind,
  type Tone,
} from "../status";
import { TimelineView } from "../TimelineView";
import { AppLink } from "../ui/AppLink";
import { Crumbs } from "../ui/Crumbs";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { JsonView } from "../ui/JsonView";
import { PageHeader } from "../ui/PageHeader";
import { Facts, Section } from "../ui/Section";
import { ErrorState, Loading } from "../ui/States";
import { StatusBadge } from "../ui/StatusBadge";
import { useQuery } from "../useQuery";

export function RunPage() {
  const id = useParams().id ?? "";
  const { runs, jobs } = useClients();
  const { session } = useSession();
  const res = useQuery(`run:${id}`, () => runs.getRun({ runId: id }), { pollMs: pollWhileRunning });
  const run = res.data?.run;
  const taskRuns = useMemo(() => res.data?.taskRuns ?? [], [res.data]);

  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const graph = useMemo(() => {
    const spec = parseSpec(version.data?.version?.spec);
    return spec ? graphOf(spec) : null;
  }, [version.data]);

  // Fan-out instances ("task[0]", "task[1]", ...) roll up to their spec task.
  const summaries = useMemo(() => summarizeTasks(taskRuns), [taskRuns]);
  const runState = res.data?.run?.status;
  const approvalList = useMemo(() => res.data?.approvals ?? [], [res.data]);
  const eventWaits = useMemo(() => res.data?.eventWaits ?? [], [res.data]);
  const statusOf = useCallback(
    (taskId: string): [string, Tone] =>
      waitKind(
        summaryLabel(
          summaries.get(taskId),
          graph?.tasks.find((t) => t.id === taskId)?.fanOut ?? false,
          completionOf(taskId, graph?.edges ?? [], summaries, runState),
        ),
        taskId,
        approvalList,
        eventWaits,
      ),
    [summaries, graph, runState, approvalList, eventWaits],
  );
  // The graph links to spec tasks, the timeline to the instance of a fan-out
  // ("task[2]"); the task page resolves both to the spec task.
  const linkFor = useCallback((rowId: string) => `/runs/${id}/tasks/${encodeURIComponent(rowId)}`, [id]);

  const [cancelError, setCancelError] = useState<string | null>(null);
  const [cancelling, setCancelling] = useState(false);
  const cancel = async () => {
    if (!window.confirm("Cancel this run?")) {
      return;
    }
    setCancelling(true);
    setCancelError(null);
    try {
      await runs.cancelRun({ runId: id });
      res.reload();
    } catch (err) {
      setCancelError(errorMessage(err));
    } finally {
      setCancelling(false);
    }
  };

  if (!run) {
    return (
      <>
        <PageHeader title="Run" />
        {res.error && <ErrorState message={res.error} />}
        {res.loading && <Loading />}
      </>
    );
  }

  const [label] = runStatus(run.status);
  const scopes = session?.scopes ?? [];
  const mayRun = hasScope(scopes, Scope.RUN);
  const mayCancel = canCancel(run.status) && mayRun;
  const failed = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const approvals = res.data?.approvals ?? [];
  const waiting = approvals.filter((a) => a.status === ApprovalStatus.WAITING).length;
  const usage = res.data?.usage;
  const nowMs = Date.now();
  const late = lateText(run, nowMs);
  return (
    <>
      <Crumbs items={[{ label: "Runs", to: "/runs" }]} />
      <PageHeader
        title={
          <>
            Run{" "}
            <Text as="span" fontFamily="mono">
              {run.id.slice(0, 8)}
            </Text>
          </>
        }
        badge={<StatusBadge status={label} late={late} />}
        actions={
          mayCancel && (
            <Button colorPalette="red" variant="outline" onClick={() => void cancel()} disabled={cancelling}>
              Cancel run
            </Button>
          )
        }
      >
        {!isTerminal(run.status) && (
          <Text color="fg.muted" mt="2">
            Live: refreshing every {runPollMs / 1000}s.
          </Text>
        )}
      </PageHeader>
      {(cancelError ?? res.error) && <ErrorState message={cancelError ?? res.error ?? ""} />}
      {failed ? (
        <FailureView runId={run.id} mayRetry={mayRun} approvals={approvalList} eventWaits={eventWaits} />
      ) : (
        run.error && <ErrorState message={redactText(run.error)} />
      )}

      <Section title="Summary">
        <Facts
          items={[
            [
              "Job",
              <AppLink to={`/jobs/${encodeURIComponent(run.jobName)}?version=${run.jobVersion}`}>
                {run.jobName} v{run.jobVersion}
              </AppLink>,
            ],
            ["Created", formatTime(run.createdAt)],
            ["Started", formatTime(run.startedAt)],
            ["Finished", formatTime(run.finishedAt)],
            ["Duration", durationBetween(run.startedAt, run.finishedAt, nowMs)],
            ["Cancel requested", run.cancelRequestedAt ? formatTime(run.cancelRequestedAt) : none],
            ["Trigger", runTrigger(run.trigger)],
            ["Total cost", formatCost(usage) ?? "none recorded"],
            ["Tokens", formatTokens(usage) ?? none],
            ["Approvals", approvals.length === 0 ? none : waiting > 0 ? `${waiting} waiting` : `${approvals.length} decided`],
            ["Workflow", <Text as="span" fontFamily="mono">{run.workflowId}</Text>],
            ...(run.retryOfRunId
              ? ([
                  [
                    "Retry of",
                    <>
                      <AppLink to={`/runs/${run.retryOfRunId}`} mono>
                        {run.retryOfRunId.slice(0, 8)}
                      </AppLink>
                      {run.retryFromTaskId && (
                        <>
                          {" "}
                          from task{" "}
                          <Text as="span" fontFamily="mono">{run.retryFromTaskId}</Text>
                        </>
                      )}
                    </>,
                  ],
                ] as [string, ReactNode][])
              : []),
          ]}
        />
      </Section>

      {approvals.length > 0 && (
        <Section title="Approvals">
          <Approvals runId={run.id} approvals={approvals} canDecide={hasScope(scopes, Scope.APPROVE)} onDecided={res.reload} />
        </Section>
      )}

      {eventWaits.length > 0 && (
        <Section title="Events">
          <EventWaits waits={eventWaits} runId={run.id} />
        </Section>
      )}

      <Section title="Graph">
        {graph ? (
          <GraphView graph={graph} statusOf={statusOf} linkFor={linkFor} />
        ) : (
          <Text color="fg.muted">{version.loading ? "Loading…" : "The graph is unavailable for this version."}</Text>
        )}
      </Section>

      <Section title="Timeline">
        <TimelineView taskRuns={taskRuns} nowMs={nowMs} linkFor={linkFor} approvals={approvalList} eventWaits={eventWaits} />
      </Section>

      <Section title="Cost by task">
        <TaskCosts taskRuns={taskRuns} linkFor={linkFor} />
      </Section>

      <Section title="Inputs">
        <JsonView value={run.inputs} />
      </Section>
    </>
  );
}

type CostRow = { rowId: string; attempts: TaskRun[] };

function costColumns(linkFor: (rowId: string) => string): DataColumn<CostRow>[] {
  return [
    {
      id: "task",
      header: "Task",
      cell: ({ row }) => (
        <AppLink to={linkFor(row.original.rowId)} mono>
          {row.original.rowId}
        </AppLink>
      ),
    },
    {
      id: "model",
      header: "Model",
      cell: ({ row }) => {
        const models = [
          ...new Set(row.original.attempts.map((a) => [a.provider, a.model].filter(Boolean).join(" ")).filter(Boolean)),
        ];
        return models.join(", ") || none;
      },
    },
    {
      id: "tokens",
      header: "Tokens",
      cell: ({ row }) => formatTokens(sumUsage(row.original.attempts.map((a) => a.usage))) ?? none,
    },
    {
      id: "cost",
      header: "Cost",
      cell: ({ row }) => formatCost(sumUsage(row.original.attempts.map((a) => a.usage))) ?? none,
    },
  ];
}

// TaskCosts lists the token use and cost of each task row that recorded
// any, summed over its attempts (failed ones included, like the run total).
function TaskCosts({ taskRuns, linkFor }: { taskRuns: readonly TaskRun[]; linkFor: (rowId: string) => string }) {
  const rows = new Map<string, TaskRun[]>();
  for (const tr of taskRuns) {
    if (hasUsage(tr.usage)) rows.set(tr.taskId, [...(rows.get(tr.taskId) ?? []), tr]);
  }
  return (
    <DataTable
      columns={costColumns(linkFor)}
      data={[...rows].map(([rowId, attempts]) => ({ rowId, attempts }))}
      caption="Cost by task"
      empty="No task recorded token use or cost."
      getRowId={(r) => r.rowId}
    />
  );
}
