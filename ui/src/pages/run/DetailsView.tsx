import { Text } from "@chakra-ui/react";
import type { ReactNode } from "react";

import { hasScope } from "../../api";
import { Approvals } from "../../Approvals";
import { EventWaits } from "../../EventWaits";
import { durationBetween, formatCost, formatTime, formatTokens, hasUsage, none, sumUsage } from "../../format";
import { ApprovalStatus, type TaskRun } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { runTrigger } from "../../status";
import { AppLink } from "../../ui/AppLink";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { JsonView } from "../../ui/JsonView";
import { Facts, Section } from "../../ui/Section";
import { useSession } from "../../useSession";
import { useRunContext } from "./runContext";

// DetailsView is the Details tab: the run's facts, approvals, event waits,
// cost by task and inputs.
export function DetailsView() {
  const { run, approvals, eventWaits, taskRuns, usage, reload } = useRunContext();
  const { session } = useSession();
  const linkFor = (rowId: string) => `/runs/${run.id}/tasks/${encodeURIComponent(rowId)}`;
  const waiting = approvals.filter((a) => a.status === ApprovalStatus.WAITING).length;
  const nowMs = Date.now();
  return (
    <>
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
          <Approvals
            runId={run.id}
            approvals={approvals}
            canDecide={hasScope(session?.scopes ?? [], Scope.APPROVE)}
            onDecided={reload}
          />
        </Section>
      )}

      {eventWaits.length > 0 && (
        <Section title="Events">
          <EventWaits waits={eventWaits} runId={run.id} />
        </Section>
      )}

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
