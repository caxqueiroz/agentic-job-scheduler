import { durationMs, timestampFromMs, timestampMs, type Duration } from "@bufbuild/protobuf/wkt";
import { Box, SimpleGrid, Stack, Text } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { LuTriangleAlert } from "react-icons/lu";
import { useParams } from "react-router";

import { classLabel } from "../../failureClass";
import { formatDuration, formatInZone, none, pusdToUsd } from "../../format";
import { StatsBucket, type JobFailure, type RunStats, type TaskStats } from "../../gen/ajs/v1/insights_pb";
import { localDayKey, relativeTime, utcTitle } from "../../time";
import { AppLink } from "../../ui/AppLink";
import { BarChart, LineChart, type ChartRow } from "../../ui/Chart";
import { statusColor } from "../../ui/chartColor";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { Panel } from "../../ui/Panel";
import { StatusBadge } from "../../ui/StatusBadge";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";

const days = 30;

// windowStart is local midnight 29 days ago: with today, exactly 30 day buckets.
function windowStart(now: Date): Date {
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1));
}

const ms = (d: Duration | undefined) => (d ? durationMs(d) : undefined);

// useStats is the one 30-day RunStats call behind the tiles and both charts.
function useStats(name: string) {
  const { insights } = useClients();
  return useQuery(`overview:stats:${name}`, () => {
    const now = new Date();
    return insights.getRunStats({
      jobName: name,
      from: timestampFromMs(windowStart(now).getTime()),
      to: timestampFromMs(now.getTime()),
      bucket: StatsBucket.DAY,
      timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    });
  });
}

const finishedRuns = (s: RunStats) => s.succeeded + s.failed + s.cancelled;
const allRuns = (s: RunStats) => finishedRuns(s) + s.pending + s.running + s.cancelling;

function Tile({ label, value }: { label: string; value: string }) {
  return (
    <Box borderWidth="1px" rounded="md" p="3" bg="bg.panel" minW="0">
      <Text fontSize="sm" color="fg.muted">
        {label}
      </Text>
      <Text fontSize="2xl" fontWeight="semibold" overflowWrap="anywhere">
        {value}
      </Text>
    </Box>
  );
}

function Tiles({ total }: { total: RunStats | undefined }) {
  const t = total;
  const decided = t ? t.succeeded + t.failed : 0;
  const finished = t ? finishedRuns(t) : 0;
  let cost = none;
  if (t && finished > 0) {
    cost = `$${pusdToUsd(t.costPusd / BigInt(finished))}${t.costIncomplete ? " (incomplete)" : ""}`;
  }
  const p50 = ms(t?.durationP50);
  return (
    <SimpleGrid columns={{ base: 2, md: 3, lg: 5 }} gap="3">
      <Tile label="Success rate" value={t && decided > 0 ? `${Math.round((t.succeeded / decided) * 100)}%` : none} />
      <Tile label="Runs" value={String(t ? allRuns(t) : 0)} />
      <Tile label="Failures" value={String(t?.failed ?? 0)} />
      <Tile label="p50 duration" value={p50 === undefined ? none : formatDuration(p50)} />
      <Tile label="Cost per run" value={cost} />
    </SimpleGrid>
  );
}

const emptyText = "No runs in the last 30 days";

const dayOf = (b: RunStats) => (b.start ? localDayKey(new Date(timestampMs(b.start))) : "");

function Charts({ name }: { name: string }) {
  const q = useStats(name);
  const total = q.data?.total;
  const empty = q.data !== undefined && (!total || allRuns(total) === 0);
  return (
    <>
      <Panel title="Runs per day" q={q}>
        {(r) => {
          if (empty) return <Text color="fg.muted">{emptyText}</Text>;
          const rows: ChartRow[] = r.buckets.map((b) => ({
            day: dayOf(b),
            succeeded: b.succeeded,
            failed: b.failed,
            other: b.pending + b.running + b.cancelling + b.cancelled,
          }));
          return (
            <BarChart
              data={rows}
              xKey="day"
              stacked
              ariaLabel="Runs per day"
              series={[
                { key: "succeeded", label: "Succeeded", color: statusColor("succeeded") },
                { key: "failed", label: "Failed", color: statusColor("failed") },
                { key: "other", label: "Other", color: "gray.solid" },
              ]}
            />
          );
        }}
      </Panel>
      {!empty && (
        <Panel title="Duration" q={q}>
          {(r) => {
            const rows: ChartRow[] = r.buckets.map((b) => {
              const row: ChartRow = { day: dayOf(b) };
              // A day without a p50 has no key at all: a gap, not zero.
              const p50 = ms(b.durationP50);
              const p95 = ms(b.durationP95);
              if (p50 !== undefined) row.p50 = p50;
              if (p95 !== undefined) row.p95 = p95;
              return row;
            });
            if (!rows.some((row) => "p50" in row)) {
              return <Text color="fg.muted">No successful runs in the last 30 days</Text>;
            }
            return (
              <LineChart
                data={rows}
                xKey="day"
                ariaLabel="Duration p50 and p95"
                valueFormat={formatDuration}
                series={[
                  { key: "p50", label: "p50", color: "blue.solid" },
                  { key: "p95", label: "p95", color: "orange.solid" },
                ]}
              />
            );
          }}
        </Panel>
      )}
    </>
  );
}

const failureColumns = (now: Date): DataColumn<JobFailure>[] => [
  {
    id: "when",
    header: "When",
    cell: ({ row: { original: f } }) => {
      if (!f.finishedAt) return none;
      const at = new Date(timestampMs(f.finishedAt));
      return <span title={utcTitle(at)}>{relativeTime(at, now)}</span>;
    },
  },
  {
    id: "class",
    header: "Class",
    cell: ({ row: { original: f } }) => <StatusBadge status={classLabel(f.failureClass)} palette="red" icon={LuTriangleAlert} />,
  },
  { id: "task", header: "Task", cell: ({ row: { original: f } }) => f.taskId || none },
  { id: "summary", header: "Summary", cell: ({ row: { original: f } }) => f.summary || none },
  {
    id: "run",
    header: "Run",
    cell: ({ row: { original: f } }) => (
      <AppLink to={`/runs/${f.runId}`} mono>
        {f.runId.slice(0, 8)}
      </AppLink>
    ),
  },
];

function Failures({ name }: { name: string }) {
  const { insights } = useClients();
  const q = useQuery(`overview:failures:${name}`, () => insights.listJobFailures({ jobName: name, limit: 5 }));
  return (
    <Panel title="Recent failures" q={q}>
      {(r) => (
        <DataTable
          columns={failureColumns(new Date())}
          data={r.failures}
          caption="Recent failures"
          empty="No failures."
          getRowId={(f) => f.runId}
        />
      )}
    </Panel>
  );
}

// trend says how a task's p50 moved against the previous period, in words.
function trend(p50: number | undefined, previous: number | undefined): string {
  if (p50 === undefined || previous === undefined || previous <= 0) return "steady";
  const pct = Math.round(Math.abs(p50 / previous - 1) * 100);
  if (p50 > previous * 1.1) return `slower by ${pct}%`;
  if (p50 < previous * 0.9) return `faster by ${pct}%`;
  return "steady";
}

const optDuration = (d: Duration | undefined) => {
  const v = ms(d);
  return v === undefined ? none : formatDuration(v);
};

const taskColumns: DataColumn<TaskStats>[] = [
  { id: "task", header: "Task", cell: ({ row: { original: t } }) => t.taskId },
  { id: "p50", header: "p50", cell: ({ row: { original: t } }) => optDuration(t.durationP50) },
  { id: "p95", header: "p95", cell: ({ row: { original: t } }) => optDuration(t.durationP95) },
  {
    id: "failureRate",
    header: "Failure rate",
    cell: ({ row: { original: t } }) => (t.runs > 0 ? `${Math.round((t.failed / t.runs) * 100)}%` : none),
  },
  { id: "trend", header: "Trend", cell: ({ row: { original: t } }) => trend(ms(t.durationP50), ms(t.previousP50)) },
  {
    id: "cost",
    header: "Cost",
    cell: ({ row: { original: t } }) =>
      t.costPusd > 0n ? `$${pusdToUsd(t.costPusd)}${t.costIncomplete ? " (incomplete)" : ""}` : none,
  },
];

function SlowestTasks({ name }: { name: string }) {
  const { insights } = useClients();
  const q = useQuery(`overview:tasks:${name}`, () => {
    const now = new Date();
    return insights.getTaskStats({
      jobName: name,
      from: timestampFromMs(windowStart(now).getTime()),
      to: timestampFromMs(now.getTime()),
    });
  });
  return (
    <Panel title="Slowest tasks" q={q}>
      {(r) => {
        const top = [...r.tasks].sort((a, b) => (ms(b.durationP50) ?? -1) - (ms(a.durationP50) ?? -1)).slice(0, 5);
        return <DataTable columns={taskColumns} data={top} caption="Slowest tasks" empty="No tasks ran." getRowId={(t) => t.taskId} />;
      }}
    </Panel>
  );
}

function NextRuns({ name }: { name: string }) {
  const { schedules } = useClients();
  const q = useQuery(`schedule:${name}`, () =>
    schedules.getSchedule({ jobName: name }).then(
      (r) => r.schedule ?? null,
      (err) => {
        if (ConnectError.from(err).code === Code.NotFound) return null;
        throw err;
      },
    ),
  );
  return (
    <Panel title="Next runs" q={q}>
      {(s) => {
        if (!s) return <Text color="fg.muted">No schedule.</Text>;
        const link = <AppLink to={`/jobs/${encodeURIComponent(name)}/schedule`}>Schedule</AppLink>;
        if (s.nextRunTimesUnavailable) return <Text color="fg.muted">Next runs unavailable. {link}</Text>;
        if (s.nextRunTimes.length === 0) return <Text color="fg.muted">No runs are due. {link}</Text>;
        return (
          <Stack gap="1">
            <Text color="fg.muted">Times in {s.timezone}</Text>
            <Box as="ul" ps="5">
              {s.nextRunTimes.slice(0, 5).map((t, i) => (
                <li key={i}>{formatInZone(t, s.timezone)}</li>
              ))}
            </Box>
            {link}
          </Stack>
        );
      }}
    </Panel>
  );
}

export function OverviewTab() {
  const name = useParams().name ?? "";
  const stats = useStats(name);
  return (
    <>
      <Panel title="Last 30 days" q={stats}>
        {(r) => <Tiles total={r.total} />}
      </Panel>
      <Charts name={name} />
      <Failures name={name} />
      <SlowestTasks name={name} />
      <NextRuns name={name} />
    </>
  );
}
