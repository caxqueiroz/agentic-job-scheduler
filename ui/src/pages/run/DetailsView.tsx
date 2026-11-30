import { IconButton, Text } from "@chakra-ui/react";
import type { ReactNode } from "react";
import { LuCopy } from "react-icons/lu";

import { formatCost, formatTokens, hasUsage, none, sumUsage } from "../../format";
import type { TaskRun } from "../../gen/ajs/v1/run_pb";
import { AppLink } from "../../ui/AppLink";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { JsonView } from "../../ui/JsonView";
import { Facts, Section } from "../../ui/Section";
import { When } from "../../ui/When";
import { useRunContext } from "./runContext";

// DetailsView is the Details tab of the run's pane: its IDs, its cost by
// task, and its inputs (redacted).
export function DetailsView() {
  const { run, taskRuns, usage, taskHref } = useRunContext();
  const linkFor = (rowId: string) => taskHref(rowId);
  const copy = () => void navigator.clipboard?.writeText(run.id).catch(() => undefined);
  return (
    <>
      <Section title="IDs">
        <Facts
          items={[
            [
              "Run ID",
              <>
                <Text as="span" fontFamily="mono">
                  {run.id}
                </Text>{" "}
                <IconButton aria-label="Copy run ID" title="Copy run ID" size="2xs" variant="ghost" onClick={copy}>
                  <LuCopy />
                </IconButton>
              </>,
            ],
            ["Workflow", <Text as="span" fontFamily="mono">{run.workflowId}</Text>],
            [
              "Job",
              <AppLink to={`/jobs/${encodeURIComponent(run.jobName)}?version=${run.jobVersion}`}>
                {run.jobName} v{run.jobVersion}
              </AppLink>,
            ],
            ["Created", <When at={run.createdAt} />],
            ["Cancel requested", <When at={run.cancelRequestedAt} />],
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

      <Section title="Cost">
        <Facts
          items={[
            ["Total cost", formatCost(usage) ?? "none recorded"],
            ["Tokens", formatTokens(usage) ?? none],
          ]}
        />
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
      meta: { align: "end" },
      cell: ({ row }) => formatTokens(sumUsage(row.original.attempts.map((a) => a.usage))) ?? none,
    },
    {
      id: "cost",
      header: "Cost",
      meta: { align: "end" },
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
