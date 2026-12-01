import { durationMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Box, Grid, Text } from "@chakra-ui/react";
import { lazy, Suspense, type ReactNode } from "react";
import type { IconType } from "react-icons";
import { LuChartColumn, LuCircleCheck, LuClock, LuDollarSign, LuTimer } from "react-icons/lu";

import { formatDuration, none, pusdToUsd } from "../../format";
import type { RunStats } from "../../gen/ajs/v1/insights_pb";
import { ChartBoundary } from "../../ui/ChartBoundary";
import { EmptyState } from "../../ui/States";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { panelOf, type PanelState } from "../home/panel";
import { HomeCard } from "../home/parts";
import { browserZone, nullIfNotFound, useInsightsParams } from "./params";
import { allRuns, hasRuns, rateText, trendRows, type TrendKind, type TrendRow } from "./trendRows";

// The charts (and recharts) load in their own chunk after the page shows.
const TrendChart = lazy(() => import("./TrendChart"));

const chartHeight = 200;

// Trends is the five trend cards of the page's range and job, from one
// GetRunStats call. A click on a bar opens the runs behind it.
export function Trends() {
  const { range, job } = useInsightsParams();
  const { insights } = useClients();
  const q = useQuery(`insights:trends:${job}:${range.from.getTime()}:${range.to.getTime()}:${range.bucket}`, () =>
    nullIfNotFound(
      job,
      insights.getRunStats({
        jobName: job,
        from: timestampFromMs(range.from.getTime()),
        to: timestampFromMs(range.to.getTime()),
        bucket: range.bucket,
        timeZone: browserZone(),
      }),
    ),
  );
  if (q.data === null) {
    return <EmptyState>{`No job named ${job}`}</EmptyState>;
  }
  const panel = panelOf(q);
  const data = q.data;
  const empty = data !== undefined && !hasRuns(data);
  const rows = data && !empty ? trendRows(data, range) : [];
  const total = data?.total;
  const card = (kind: TrendKind, title: string, icon: IconType, summary: (t: RunStats) => ReactNode) => (
    <TrendCard key={kind} kind={kind} title={title} icon={icon} q={panel} rows={rows} job={job} empty={empty} summary={total && !empty ? summary(total) : null} />
  );
  return (
    <Box as="section" aria-label="Trends">
      <Grid templateColumns={{ base: "minmax(0, 1fr)", lg: "repeat(2, minmax(0, 1fr))" }} gap="4">
        <Box gridColumn={{ lg: "span 2" }}>{card("runs", "Runs", LuChartColumn, runsSummary)}</Box>
        {card("rate", "Success rate", LuCircleCheck, rateSummary)}
        {card("duration", "Duration", LuTimer, durationSummary)}
        {card("late", "Late runs", LuClock, (t) => `${t.late} late`)}
        {card("cost", "Cost", LuDollarSign, costSummary)}
      </Grid>
    </Box>
  );
}

// rateSummary is succeeded over finished; a dash when none finished.
function rateSummary(t: RunStats): string {
  const finished = t.succeeded + t.failed;
  if (finished === 0) return `${none} · no finished runs`;
  return `${rateText(t.succeeded, finished)} of ${finished} finished`;
}

function durationSummary(t: RunStats): string {
  const d = (x: RunStats["durationP50"]) => (x ? formatDuration(durationMs(x)) : none);
  return `p50 ${d(t.durationP50)} · p95 ${d(t.durationP95)}`;
}

// costSummary is the range's cost, exact as the job Overview shows it, and
// marked when some call had no price.
function costSummary(t: RunStats): string {
  return `$${pusdToUsd(t.costPusd)}${t.costIncomplete ? " (incomplete)" : ""}`;
}

// runsSummary is the range's run count: "1 run", "12 runs".
function runsSummary(t: RunStats): string {
  const n = allRuns(t);
  return `${n} ${n === 1 ? "run" : "runs"}`;
}

type CardProps = {
  kind: TrendKind;
  title: string;
  icon: IconType;
  q: PanelState;
  rows: TrendRow[];
  job: string;
  empty: boolean;
  summary: ReactNode;
};

function TrendCard({ kind, title, icon, q, rows, job, empty, summary }: CardProps) {
  return (
    <HomeCard
      title={title}
      icon={icon}
      q={q}
      actions={
        summary && (
          <Text fontSize="12px" color="fg.muted" fontVariantNumeric="tabular-nums">
            {summary}
          </Text>
        )
      }
    >
      {empty ? (
        <Text color="fg.muted" fontSize="13px">
          No runs in this range
        </Text>
      ) : (
        <ChartBoundary>
          <Suspense fallback={<Box h={`${chartHeight + 32}px`} role="status" aria-label="Loading chart" />}>
            <TrendChart kind={kind} rows={rows} job={job} height={chartHeight} />
          </Suspense>
        </ChartBoundary>
      )}
    </HomeCard>
  );
}
