import { Text } from "@chakra-ui/react";
import { useMemo } from "react";

import { durationBetween, formatTime, lateText } from "../format";
import type { Run } from "../gen/ajs/v1/run_pb";
import { runStatus, runTrigger } from "../status";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { StatusBadge } from "../ui/StatusBadge";

type Props = {
  runs: readonly Run[];
  nowMs: number;
  showJob?: boolean;
};

function runColumns(nowMs: number, showJob: boolean): DataColumn<Run>[] {
  const job: DataColumn<Run>[] = showJob
    ? [
        {
          id: "job",
          header: "Job",
          cell: ({ row: { original: r } }) => (
            <>
              <AppLink to={`/jobs/${encodeURIComponent(r.jobName)}`}>{r.jobName}</AppLink>
              <Text as="span" color="fg.muted">
                {" "}
                v{r.jobVersion}
              </Text>
            </>
          ),
        },
      ]
    : [];
  return [
    {
      id: "run",
      header: "Run",
      cell: ({ row: { original: r } }) => (
        <AppLink to={`/runs/${r.id}`} mono>
          {r.id.slice(0, 8)}
        </AppLink>
      ),
    },
    ...job,
    {
      id: "status",
      header: "Status",
      cell: ({ row: { original: r } }) => (
        <StatusBadge status={runStatus(r.status)[0]} late={lateText(r, nowMs)} />
      ),
    },
    { id: "trigger", header: "Trigger", cell: ({ row }) => runTrigger(row.original.trigger) },
    { id: "created", header: "Created", cell: ({ row }) => formatTime(row.original.createdAt) },
    {
      id: "duration",
      header: "Duration",
      cell: ({ row: { original: r } }) => durationBetween(r.startedAt, r.finishedAt, nowMs),
    },
  ];
}

export function RunsTable({ runs, nowMs, showJob = true }: Props) {
  const columns = useMemo(() => runColumns(nowMs, showJob), [nowMs, showJob]);
  return <DataTable columns={columns} data={runs} caption="Runs" empty="No runs." getRowId={(r) => r.id} />;
}
