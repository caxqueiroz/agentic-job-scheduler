import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Box, Flex, Grid, Heading, Icon, Link, NativeSelect, Stack, Text, VisuallyHidden } from "@chakra-ui/react";
import { Component, lazy, Suspense, useState, type ReactNode } from "react";
import type { IconType } from "react-icons";
import { LuActivity, LuCalendarClock, LuChartColumn, LuChartPie, LuCircleCheck, LuTriangleAlert, LuX } from "react-icons/lu";
import { Link as RouterLink } from "react-router";

import { StatsBucket, type JobSummary } from "../gen/ajs/v1/insights_pb";
import { usePageChrome } from "../shell/pageChrome";
import { statusStyle } from "../theme";
import { CountBadge } from "../ui/CountBadge";
import { PageHeader } from "../ui/PageHeader";
import { StateIcon } from "../ui/StateIcon";
import { useQuery, type Query } from "../useQuery";
import { useClients } from "../useSession";
import { Health } from "./home/Health";
import { jobList, type JobListKind } from "./home/jobCounts";
import { NeedsAttention, Upcoming } from "./home/Lists";
import { panelOf } from "./home/panel";
import { HomeCard, HomeLink, InlineError } from "./home/parts";
import { splitPercent } from "./home/percent";
import { defaultRange, rangeMs, rangeText, ranges, type RangeKey } from "./home/range";
import { HourBars } from "./home/Sparkline";
import { browserZone, chartRows, statsBucket, successRate, useRunStats } from "./home/stats";
import { ranges as runRanges } from "./runsFilters";

// The chart (and recharts) loads in its own chunk after the page shows.
const RunsChart = lazy(() => import("./home/RunsChart"));

const pollMs = () => 30_000;
const day = 24 * 3_600_000;
const chartHeight = 220;

// upcoming is one call for the coverage banner and the Upcoming card.
function useUpcoming() {
  const { insights } = useClients();
  return useQuery(
    "home:upcoming",
    () => {
      const now = Date.now();
      return insights.listSchedules({ from: timestampFromMs(now), to: timestampFromMs(now + 7 * day) });
    },
    { pollMs },
  );
}

// useJobList is one card's own listing; a failing one breaks only that card.
function useJobList(kind: JobListKind) {
  const { insights } = useClients();
  return useQuery(`home:jobs:${kind}`, () => jobList(insights, kind), { pollMs });
}

export function HomePage() {
  usePageChrome({ crumbs: [{ value: "Home" }] });
  const [range, setRange] = useState<RangeKey>(defaultRange);
  // Failed jobs feed both their card and Needs attention.
  const failed = useJobList("failed");
  const upcoming = useUpcoming();
  return (
    <>
      <PageHeader title="Home" />
      <Stack gap="4">
        <Coverage q={upcoming} />
        <Kpis failed={failed} />
        <RunsOverTime range={range} setRange={setRange} />
        <Grid templateColumns={{ base: "minmax(0, 1fr)", lg: "repeat(2, minmax(0, 1fr))" }} gap="4" alignItems="stretch">
          <RunStates range={range} />
          <Health />
        </Grid>
        <Grid templateColumns={{ base: "minmax(0, 1fr)", lg: "repeat(2, minmax(0, 1fr))" }} gap="4" alignItems="stretch">
          <NeedsAttention failedJobs={failed} />
          <Upcoming q={upcoming} />
        </Grid>
      </Stack>
    </>
  );
}

// Coverage is one compact banner with every distinct coverage warning.
function Coverage({ q }: { q: Query<{ schedules: { schedule?: { coverageWarning: string } }[] }> }) {
  const warnings = [...new Set((q.data?.schedules ?? []).map((s) => s.schedule?.coverageWarning ?? "").filter((w) => w !== ""))];
  if (warnings.length === 0) {
    return null;
  }
  return (
    <Flex
      role="status"
      aria-label="Coverage warnings"
      align="flex-start"
      gap="2"
      px="3"
      py="2"
      rounded="md"
      borderWidth="1px"
      borderColor="orange.muted"
      bg="orange.subtle"
      color="orange.fg"
      fontSize="13px"
    >
      <Icon as={LuTriangleAlert} aria-hidden="true" boxSize="4" mt="0.5" flexShrink={0} />
      <Flex wrap="wrap" columnGap="3" rowGap="0.5" minW="0">
        {warnings.map((w, i) => (
          <Text as="span" key={w}>
            {i > 0 && (
              <Box as="span" aria-hidden="true" mr="3" opacity={0.5}>
                ·
              </Box>
            )}
            {w}
          </Text>
        ))}
      </Flex>
    </Flex>
  );
}

type KpiProps = {
  to: string;
  label: string;
  icon: IconType;
  // A colour token for the icon chip and the number.
  color: string;
  value: ReactNode;
  caption: ReactNode;
  // A full-width strip along the bottom (the hourly bars); the caption then
  // sits beside the number.
  footer?: ReactNode;
  error?: string | null;
  onRetry?: () => void;
};

const kpiBox = {
  display: "flex",
  flexDirection: "column",
  alignItems: "stretch",
  justifyContent: "flex-start",
  gap: "1",
  bg: "card.bg",
  borderWidth: "1px",
  borderColor: "card.border",
  rounded: "md",
  px: "4",
  py: "3",
  minW: "0",
  color: "fg",
} as const;

// Kpi is a stat card: label, a 28 px number and a caption, with an icon
// chip. It opens the list behind the number; on error it is not a link and
// holds its own Retry.
function Kpi({ to, label, icon, color, value, caption, footer, error, onRetry }: KpiProps) {
  const captionText = (
    <Text as="span" fontSize="12px" color="fg.muted" truncate title={typeof caption === "string" ? caption : undefined}>
      {caption}
    </Text>
  );
  const strip = !error && footer;
  const body = (
    <>
      <Flex align="center" justify="space-between" gap="2">
        <Text as="span" fontSize="12px" fontWeight="semibold" color="fg.muted" truncate>
          {label}
        </Text>
        <Flex as="span" aria-hidden="true" align="center" justify="center" boxSize="24px" rounded="md" bg={color} color="white" flexShrink={0}>
          <Icon as={icon} boxSize="3.5" />
        </Flex>
      </Flex>
      <Flex align="baseline" gap="2" minW="0">
        <Text as="span" fontSize="28px" fontWeight="semibold" lineHeight="34px" color={error ? "fg.muted" : color} fontVariantNumeric="tabular-nums" flexShrink={0}>
          {error ? "—" : value}
        </Text>
        {strip && captionText}
      </Flex>
      {/* The bottom row is 32 px in every card, so the cards line up. */}
      <Flex align="flex-end" gap="2" h="32px" minW="0">
        {error && onRetry ? <InlineError message={error} onRetry={onRetry} /> : strip ? footer : captionText}
      </Flex>
    </>
  );
  if (error) {
    return <Box css={kpiBox}>{body}</Box>;
  }
  return (
    <Link asChild css={kpiBox} textDecoration="none" transition="border-color 0.15s, box-shadow 0.15s" _hover={{ textDecoration: "none", borderColor: color, boxShadow: "sm" }}>
      <RouterLink to={to}>{body}</RouterLink>
    </Link>
  );
}

const pad = (n: number) => String(n).padStart(2, "0");

// localInput is an instant as the Runs page's "Created after" field value.
function localInput(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// lateHref is the Runs page of the late runs in a Home range: the same
// preset where Runs has one, else the window's start as "Created after".
function lateHref(range: RangeKey): string {
  const q = new URLSearchParams({ late: "1" });
  if (runRanges.some((r) => r.key === range)) q.set("range", range);
  else q.set("after", localInput(new Date(Date.now() - rangeMs(range))));
  return `/runs?${q.toString()}`;
}

function Kpis({ failed }: { failed: Query<JobSummary[]> }) {
  const running = useJobList("running");
  const scheduled = useJobList("scheduled");
  const stats = useRunStats("24h");
  const n = (q: Query<JobSummary[]>) => (q.data === undefined ? "…" : q.data.length);
  const paused = scheduled.data?.filter((j) => j.schedule?.paused).length ?? 0;
  const rate = successRate(stats.data?.total, stats.data?.buckets ?? []);
  const hours = chartRows(stats.data?.buckets ?? [], StatsBucket.HOUR, browserZone()).map((r) => ({ label: r.time, succeeded: r.succeeded, failed: r.failed }));
  const after = new URLSearchParams({ after: localInput(new Date(Date.now() - day)) });
  return (
    <Box as="section" aria-labelledby="home-stats">
      <VisuallyHidden>
        <Heading as="h2" id="home-stats">
          Stats
        </Heading>
      </VisuallyHidden>
      <Grid templateColumns={{ base: "repeat(2, minmax(0, 1fr))", xl: "repeat(4, minmax(0, 1fr))" }} gap={{ base: "3", md: "4" }}>
        <Kpi to="/jobs?status=failed" label="Failed jobs" icon={LuX} color="state.failed.solid" value={n(failed)} caption="Latest run failed" error={failed.error} onRetry={failed.reload} />
        <Kpi
          to="/jobs?status=running"
          label="Running now"
          icon={LuActivity}
          color="state.running.solid"
          value={n(running)}
          caption="Latest run in progress"
          error={running.error}
          onRetry={running.reload}
        />
        {/* The number is what the link lists: every scheduled job, paused
            ones included; the caption splits it. */}
        <Kpi
          to="/jobs?scheduled=1"
          label="Scheduled jobs"
          icon={LuCalendarClock}
          color="brand.solid"
          value={n(scheduled)}
          caption={scheduled.data === undefined ? "" : `${scheduled.data.length - paused} active · ${paused} paused`}
          error={scheduled.error}
          onRetry={scheduled.reload}
        />
        <Kpi
          to={`/runs?${after}`}
          label="Success rate (24 h)"
          icon={LuCircleCheck}
          color="state.succeeded.solid"
          value={stats.data === undefined ? "…" : rate.percent === null ? "—" : `${rate.percent}%`}
          caption={rate.finished === 0 ? "No finished runs" : `of ${rate.finished} finished runs`}
          footer={stats.data && <HourBars bars={hours} label="Hourly runs, succeeded and failed" />}
          error={stats.error}
          onRetry={stats.reload}
        />
      </Grid>
    </Box>
  );
}

// ChartBoundary keeps a chart chunk that fails to load inside its card.
class ChartBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    if (this.state.failed) {
      return (
        <Text color="fg.muted" fontSize="13px" role="alert">
          The chart could not be loaded. Reload the page to try again.
        </Text>
      );
    }
    return this.props.children;
  }
}

function RunsOverTime({ range, setRange }: { range: RangeKey; setRange: (r: RangeKey) => void }) {
  const q = useRunStats(range);
  const rows = chartRows(q.data?.buckets ?? [], statsBucket(range), browserZone());
  return (
    <HomeCard
      title="Runs over time"
      icon={LuChartColumn}
      q={panelOf(q)}
      actions={
        <Flex align="center" gap="3" minW="0">
          <Text fontSize="12px" color="fg.muted" display={{ base: "none", md: "block" }} fontVariantNumeric="tabular-nums">
            {rangeText(range, new Date())}
          </Text>
          <NativeSelect.Root size="xs" w="auto">
            <NativeSelect.Field aria-label="Range" value={range} onChange={(e) => setRange(e.target.value as RangeKey)} fontSize="12px">
              {ranges.map((r) => (
                <option key={r.key} value={r.key}>
                  {r.label}
                </option>
              ))}
            </NativeSelect.Field>
            <NativeSelect.Indicator />
          </NativeSelect.Root>
        </Flex>
      }
    >
      <ChartBoundary>
        <Suspense fallback={<Box h={`${chartHeight + 32}px`} role="status" aria-label="Loading chart" />}>
          <RunsChart rows={rows} height={chartHeight} />
        </Suspense>
      </ChartBoundary>
    </HomeCard>
  );
}

const runStates = [
  { name: "succeeded", label: "Succeeded" },
  { name: "failed", label: "Failed" },
  { name: "running", label: "Running" },
  { name: "pending", label: "Pending" },
  { name: "cancelled", label: "Cancelled" },
] as const;

function RunStates({ range }: { range: RangeKey }) {
  const q = useRunStats(range);
  const t = q.data?.total;
  // Cancelling runs count with cancelled; the five rows add up to the total.
  const counts = t ? [t.succeeded, t.failed, t.running, t.pending, t.cancelled + t.cancelling] : [0, 0, 0, 0, 0];
  const total = counts.reduce((a, b) => a + b, 0);
  const pcts = splitPercent(counts);
  const label = ranges.find((r) => r.key === range)?.label ?? "";
  return (
    <HomeCard
      title="Run states"
      icon={LuChartPie}
      q={panelOf(q)}
      actions={
        q.data && (
          <Text fontSize="12px" color="fg.muted">
            <Text as="span" fontWeight="semibold" color="fg">{`${total} runs`}</Text> · {label}
          </Text>
        )
      }
    >
      <Stack as="ul" gap="3" listStyleType="none" m="0" p="0">
        {runStates.map((s, i) => (
          <Box as="li" key={s.name} data-state={s.name}>
            <Flex align="center" gap="2" fontSize="13px">
              <CountBadge status={s.name} count={counts[i]} />
              <span>{s.label}</span>
              <Text as="span" ml="auto" color="fg.muted" fontVariantNumeric="tabular-nums">
                {pcts[i]}%
              </Text>
            </Flex>
            <Box mt="1.5" h="4px" rounded="full" bg="card.border" overflow="hidden">
              <Box h="full" w={`${pcts[i]}%`} bg={`state.${statusStyle(s.name).state}.solid`} />
            </Box>
          </Box>
        ))}
      </Stack>
      <Flex mt="4" pt="3" borderTopWidth="1px" borderColor="card.border" align="center" gap="2" fontSize="13px">
        <StateIcon status="late" />
        <span>Late</span>
        <Text as="span" color="fg.muted" fontSize="12px">
          went past the job's late limit
        </Text>
        <Box ml="auto" fontWeight="semibold" fontVariantNumeric="tabular-nums">
          <HomeLink to={lateHref(range)} label={`${t?.late ?? 0} late runs`}>
            {t?.late ?? 0}
          </HomeLink>
        </Box>
      </Flex>
    </HomeCard>
  );
}
