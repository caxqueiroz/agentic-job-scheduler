import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Grid } from "@chakra-ui/react";
import type { ReactNode } from "react";
import { LuDollarSign, LuOctagonAlert, LuSnail, LuTimer, LuTrendingUp } from "react-icons/lu";

import { formatDuration, none } from "../../format";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { AppLink } from "../../ui/AppLink";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { panelOf, type PanelState } from "../home/panel";
import { HomeCard } from "../home/parts";
import { runsHref } from "./drill";
import { dollars, jobBoards, taskBoards, type JobRow, type TaskRow } from "./leaders";
import { browserZone, nullIfNotFound, type InsightsRange } from "./params";

const empty = "Nothing to rank in this range";
const end = { align: "end" } as const;

const dur = (ms: number | null) => (ms !== null && ms > 0 ? formatDuration(ms) : none);
const cost = (r: { costPusd: bigint; costIncomplete: boolean }) => `${dollars(r.costPusd)}${r.costIncomplete ? " (incomplete)" : ""}`;

// Leaderboards ranks the jobs of the range (four tables) or, with a job, its
// tasks (two tables). Names open the job; a failure count opens the failed
// runs behind it.
export function Leaderboards({ range, job }: { range: InsightsRange; job: string }) {
  return job === "" ? <JobLeaders range={range} /> : <TaskLeaders range={range} job={job} />;
}

const columnsGrid = { base: "1fr", lg: "repeat(2, minmax(0, 1fr))" };

function JobLeaders({ range }: { range: InsightsRange }) {
  const { insights } = useClients();
  const from = range.from.getTime();
  const to = range.to.getTime();
  const q = useQuery(`insights:jobstats:${from}:${to}`, () =>
    insights.getJobStats({ from: timestampFromMs(from), to: timestampFromMs(to), timeZone: browserZone() }),
  );
  const panel = panelOf(q);
  const b = jobBoards(q.data?.jobs ?? []);
  const name: DataColumn<JobRow> = {
    id: "name",
    header: "Job",
    cell: ({ row }) => <AppLink to={`/jobs/${encodeURIComponent(row.original.name)}`}>{row.original.name}</AppLink>,
  };
  const failed: DataColumn<JobRow> = {
    id: "failed",
    header: "Failed",
    meta: end,
    cell: ({ row: { original: r } }) => <AppLink to={runsHref({ job: r.name, statuses: [RunStatus.FAILED], from: range.from, to: range.to })}>{r.failed}</AppLink>,
  };
  const num = (id: string, header: string, text: (r: JobRow) => string): DataColumn<JobRow> => ({ id, header, meta: end, cell: ({ row }) => text(row.original) });
  const table = (caption: string, rows: JobRow[], columns: DataColumn<JobRow>[]) => (
    <DataTable columns={columns} data={rows} caption={caption} empty={empty} getRowId={(r) => r.name} />
  );
  return (
    <Grid templateColumns={columnsGrid} gap="4">
      <Board title="Top failing" icon={LuOctagonAlert} q={panel}>
        {table("Top failing", b.failing, [name, failed, num("pct", "Failure rate", (r) => `${r.failurePct.toFixed(1)}%`)])}
      </Board>
      <Board title="Slowest" icon={LuTimer} q={panel}>
        {table("Slowest", b.slowest, [name, num("p95", "p95", (r) => dur(r.p95)), num("p50", "p50", (r) => dur(r.p50))])}
      </Board>
      <Board title="Getting slower" icon={LuTrendingUp} q={panel}>
        {table("Getting slower", b.slowing, [name, num("growth", "Change in p50", (r) => `+${Math.round(r.growthPct ?? 0)}%`), num("p50", "p50", (r) => dur(r.p50))])}
      </Board>
      <Board title="Most expensive" icon={LuDollarSign} q={panel}>
        {table("Most expensive", b.expensive, [name, num("cost", "Cost", cost)])}
      </Board>
    </Grid>
  );
}

function TaskLeaders({ range, job }: { range: InsightsRange; job: string }) {
  const { insights } = useClients();
  const from = range.from.getTime();
  const to = range.to.getTime();
  const q = useQuery(`insights:taskstats:${job}:${from}:${to}`, () =>
    nullIfNotFound(job, insights.getTaskStats({ jobName: job, from: timestampFromMs(from), to: timestampFromMs(to) })),
  );
  const panel = panelOf(q);
  const b = taskBoards(q.data?.tasks ?? []);
  // An unknown job: Trends says so, once.
  if (q.data === null) return null;
  const name: DataColumn<TaskRow> = { id: "name", header: "Task", cell: ({ row }) => row.original.name };
  const table = (caption: string, rows: TaskRow[], columns: DataColumn<TaskRow>[]) => (
    <DataTable columns={columns} data={rows} caption={caption} empty={empty} getRowId={(r) => r.name} />
  );
  return (
    <Grid templateColumns={columnsGrid} gap="4">
      <Board title="Slowest tasks" icon={LuSnail} q={panel}>
        {table("Slowest tasks", b.slowest, [name, { id: "p95", header: "p95", meta: end, cell: ({ row }) => dur(row.original.p95) }])}
      </Board>
      <Board title="Most expensive tasks" icon={LuDollarSign} q={panel}>
        {table("Most expensive tasks", b.expensive, [name, { id: "cost", header: "Cost", meta: end, cell: ({ row }) => cost(row.original) }])}
      </Board>
    </Grid>
  );
}

function Board({ title, icon, q, children }: { title: string; icon: Parameters<typeof HomeCard>[0]["icon"]; q: PanelState; children: ReactNode }) {
  return (
    <HomeCard title={title} icon={icon} q={q}>
      {children}
    </HomeCard>
  );
}
