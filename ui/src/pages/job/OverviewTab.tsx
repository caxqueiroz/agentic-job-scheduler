import { durationMs, timestampDate, timestampFromMs, timestampMs, type Duration } from "@bufbuild/protobuf/wkt";
import { Box, Flex, NativeSelect, SimpleGrid, Stack, Text } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { LuTriangleAlert } from "react-icons/lu";
import { useParams } from "react-router";

import { classLabel } from "../../failureClass";
import { formatDuration, none, pusdToUsd } from "../../format";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { StatsBucket, type JobFailure, type RunStats, type TaskStats } from "../../gen/ajs/v1/insights_pb";
import { localDayKey, relativeTime, utcTitle } from "../../time";
import { AppLink } from "../../ui/AppLink";
import { BarChart, LineChart, type ChartRow } from "../../ui/Chart";
import { statusColor } from "../../ui/chartColor";
import { CountBadge } from "../../ui/CountBadge";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { Panel } from "../../ui/Panel";
import { StatusBadge } from "../../ui/StatusBadge";
import { useQuery } from "../../useQuery";
import { useSearchState } from "../../useSearchState";
import { useClients } from "../../useSession";
import { NextRun } from "./JobHeader";

// The ranges the select offers, in days; 30 is the default.
const ranges = [7, 30];
const defaultDays = 30;

// windowStart is local midnight days-1 days ago: with today, exactly that many
// day buckets.
function windowStart(now: Date, days: number): Date {
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1));
}

const ms = (d: Duration | undefined) => (d ? durationMs(d) : undefined);

// useStats is the one 30-day RunStats call behind the tiles and both charts.
function useStats(name: string, days: number) {
  const { insights } = useClients();
  return useQuery(`overview:stats:${name}:${days}`, () => {
    const now = new Date();
    return insights.getRunStats({
      jobName: name,
      from: timestampFromMs(windowStart(now, days).getTime()),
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

const dayOf = (b: RunStats) => (b.start ? localDayKey(new Date(timestampMs(b.start))) : "");

function Charts({ name, days }: { name: string; days: number }) {
  const q = useStats(name, days);
  const total = q.data?.total;
  const empty = q.data !== undefined && (!total || allRuns(total) === 0);
  return (
    <>
      <Panel title="Runs per day" q={q}>
        {(r) => {
          if (empty) return <Text color="fg.muted">{`No runs in the last ${days} days`}</Text>;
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
                { key: "other", label: "Other", color: "state.cancelled.solid" },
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
              return <Text color="fg.muted">{`No successful runs in the last ${days} days`}</Text>;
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

// useFailures is the newest 20 failures (the API's most): the table shows five
// and the stat card's sparkline counts them per day.
function useFailures(name: string) {
  const { insights } = useClients();
  return useQuery(`overview:failures:${name}`, () => insights.listJobFailures({ jobName: name, limit: 20 }));
}

function Failures({ name }: { name: string }) {
  const q = useFailures(name);
  return (
    <Panel title="Recent failures" q={q}>
      {(r) => (
        <DataTable
          columns={failureColumns(new Date())}
          data={r.failures.slice(0, 5)}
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
  { id: "p50", header: "p50", cell: ({ row: { original: t } }) => optDuration(t.durationP50), meta: { align: "end" } },
  { id: "p95", header: "p95", cell: ({ row: { original: t } }) => optDuration(t.durationP95), meta: { align: "end" } },
  {
    id: "failureRate",
    header: "Failure rate",
    meta: { align: "end" },
    cell: ({ row: { original: t } }) => (t.runs > 0 ? `${Math.round((t.failed / t.runs) * 100)}%` : none),
  },
  { id: "trend", header: "Trend", cell: ({ row: { original: t } }) => trend(ms(t.durationP50), ms(t.previousP50)) },
  {
    id: "cost",
    header: "Cost",
    meta: { align: "end" },
    cell: ({ row: { original: t } }) =>
      t.costPusd > 0n ? `$${pusdToUsd(t.costPusd)}${t.costIncomplete ? " (incomplete)" : ""}` : none,
  },
];

function useTaskStats(name: string, days: number) {
  const { insights } = useClients();
  return useQuery(`overview:tasks:${name}:${days}`, () => {
    const now = new Date();
    return insights.getTaskStats({
      jobName: name,
      from: timestampFromMs(windowStart(now, days).getTime()),
      to: timestampFromMs(now.getTime()),
    });
  });
}

function SlowestTasks({ name, days }: { name: string; days: number }) {
  const q = useTaskStats(name, days);
  return (
    <Panel title="Slowest tasks" q={q}>
      {(r) => {
        const top = [...r.tasks].sort((a, b) => (ms(b.durationP50) ?? -1) - (ms(a.durationP50) ?? -1)).slice(0, 5);
        return <DataTable columns={taskColumns} data={top} caption="Slowest tasks" empty="No tasks ran." getRowId={(t) => t.taskId} />;
      }}
    </Panel>
  );
}

// Sparkline is a tiny red line of counts per day. Its label gives the numbers.
function Sparkline({ values, label }: { values: number[]; label: string }) {
  const w = 120;
  const h = 24;
  const max = Math.max(1, ...values);
  const points = values
    .map((v, i) => `${values.length < 2 ? w / 2 : (i / (values.length - 1)) * w},${h - 2 - (v / max) * (h - 4)}`)
    .join(" ");
  return (
    <svg role="img" aria-label={label} width={w} height={h} viewBox={`0 0 ${w} ${h}`} style={{ maxWidth: "100%" }}>
      <polyline fill="none" stroke="var(--chakra-colors-state-failed-solid)" strokeWidth="1.5" strokeLinejoin="round" points={points} />
    </svg>
  );
}

function StatCard({ count, label, values }: { count: number; label: string; values: number[] }) {
  return (
    <Box role="group" aria-label={`${count} ${label}`} borderWidth="1px" borderColor="card.border" bg="card.bg" rounded="md" p="3" minW="0">
      <Flex align="center" gap="2">
        <CountBadge status="failed" count={count} />
        <Text fontSize="13px" fontWeight="semibold">
          {label}
        </Text>
      </Flex>
      <Box mt="2">
        <Sparkline values={values} label={`${label} per day: ${values.join(", ")}`} />
      </Box>
    </Box>
  );
}

// StatCards are "N Failed runs" and "N Failed tasks" with a red count badge
// and a sparkline of failures per day.
function StatCards({ name, days }: { name: string; days: number }) {
  const stats = useStats(name, days);
  const tasks = useTaskStats(name, days);
  const failures = useFailures(name);
  const buckets = stats.data?.buckets ?? [];
  const runsPerDay = buckets.map((b) => b.failed);
  // Failures carry no per-day counts of their own: the newest 20 are bucketed.
  const perDay = new Map<string, number>();
  for (const f of failures.data?.failures ?? []) {
    if (f.finishedAt) {
      const k = localDayKey(new Date(timestampMs(f.finishedAt)));
      perDay.set(k, (perDay.get(k) ?? 0) + 1);
    }
  }
  const tasksPerDay = buckets.map((b) => perDay.get(dayOf(b)) ?? 0);
  const failedTasks = (tasks.data?.tasks ?? []).reduce((n, t) => n + t.failed, 0);
  return (
    <SimpleGrid columns={{ base: 1, sm: 2 }} gap="3" mb="3">
      {stats.error && <Text color="fg.error">{stats.error}</Text>}
      <StatCard count={stats.data?.total?.failed ?? 0} label="Failed runs" values={runsPerDay} />
      <StatCard count={failedTasks} label="Failed tasks" values={tasksPerDay} />
    </SimpleGrid>
  );
}

// LastRuns is the bar chart of the last ten runs: queued time (grey) and run
// time, the run time in the colour of the run's state.
function LastRuns({ name }: { name: string }) {
  const { runs } = useClients();
  const q = useQuery(`overview:last-runs:${name}`, () => runs.listRuns({ jobName: name, pageSize: 10 }));
  return (
    <Panel title="Last 10 runs" q={q}>
      {(r) => {
        if (r.runs.length === 0) return <Text color="fg.muted">No runs yet</Text>;
        // Newest first from the API; the chart reads oldest to newest.
        const rows: ChartRow[] = [...r.runs].reverse().map((run) => {
          const created = run.createdAt ? timestampMs(run.createdAt) : 0;
          const started = run.startedAt ? timestampMs(run.startedAt) : created;
          const finished = run.finishedAt ? timestampMs(run.finishedAt) : started;
          const runSeconds = Math.max(0, Math.round((finished - started) / 100) / 10);
          const at = new Date(created);
          return {
            run: `${localDayKey(at).slice(5)} ${String(at.getHours()).padStart(2, "0")}:${String(at.getMinutes()).padStart(2, "0")}`,
            queued: Math.max(0, Math.round((started - created) / 100) / 10),
            succeeded: run.status === RunStatus.SUCCEEDED ? runSeconds : 0,
            failed: run.status === RunStatus.FAILED ? runSeconds : 0,
            other: run.status !== RunStatus.SUCCEEDED && run.status !== RunStatus.FAILED ? runSeconds : 0,
          };
        });
        return (
          <BarChart
            data={rows}
            xKey="run"
            stacked
            height={180}
            yUnit="s"
            ariaLabel="Last 10 runs"
            series={[
              { key: "queued", label: "Queued time", color: "state.queued.solid" },
              { key: "succeeded", label: "Run time", color: "state.succeeded.solid" },
              { key: "failed", label: "Run time, failed", color: "state.failed.solid" },
              { key: "other", label: "Run time, other", color: "state.running.solid" },
            ]}
          />
        );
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
            <Text color="fg.muted">Your time; hover for {s.timezone}</Text>
            <Box as="ul" ps="5">
              {s.nextRunTimes.slice(0, 5).map((t, i) => (
                <li key={i}>
                  <NextRun at={timestampDate(t)} zone={s.timezone} />
                </li>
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
  const [f, set] = useSearchState({ range: String(defaultDays) });
  const days = ranges.includes(Number(f.range)) ? Number(f.range) : defaultDays;
  const stats = useStats(name, days);
  const now = new Date();
  const from = windowStart(now, days);
  return (
    <>
      <Flex align="center" gap="3" wrap="wrap" mb="3">
        <NativeSelect.Root size="sm" w="40">
          <NativeSelect.Field aria-label="Range" value={String(days)} onChange={(e) => set({ range: e.target.value })}>
            {ranges.map((d) => (
              <option key={d} value={String(d)}>{`Last ${d} days`}</option>
            ))}
          </NativeSelect.Field>
          <NativeSelect.Indicator />
        </NativeSelect.Root>
        <Text fontSize="13px" color="fg.muted">{`${localDayKey(from)} – ${localDayKey(now)}`}</Text>
      </Flex>
      <StatCards name={name} days={days} />
      <LastRuns name={name} />
      <Panel title={`Last ${days} days`} q={stats}>
        {(r) => <Tiles total={r.total} />}
      </Panel>
      <Charts name={name} days={days} />
      <Failures name={name} />
      <SlowestTasks name={name} days={days} />
      <NextRuns name={name} />
    </>
  );
}
