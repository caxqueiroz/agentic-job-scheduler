import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { Alert, Box, Flex, Heading, Icon, Link, NativeSelect, Stack, Text } from "@chakra-ui/react";
import { useState, type ReactNode } from "react";
import type { IconType } from "react-icons";
import { LuActivity, LuCheck, LuChevronRight, LuCircleHelp, LuClock, LuHeart, LuHouse, LuMinus, LuTriangleAlert, LuX } from "react-icons/lu";
import { Link as RouterLink } from "react-router";

import { HealthState, StatsBucket, type ComponentHealth, type ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { type Run } from "../gen/ajs/v1/run_pb";
import { usePageChrome } from "../shell/pageChrome";
import { relativeTime, utcTitle, zoneTime } from "../time";
import { AppLink } from "../ui/AppLink";
import { CountBadge } from "../ui/CountBadge";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { PageHeader } from "../ui/PageHeader";
import { StateIcon } from "../ui/StateIcon";
import { ErrorState, Loading } from "../ui/States";
import { useQuery, type Query } from "../useQuery";
import { useClients } from "../useSession";
import { jobCounts } from "./home/jobCounts";
import { splitPercent } from "./home/percent";
import { defaultRange, rangeMs, rangeText, ranges, type RangeKey } from "./home/range";

const pollMs = () => 30_000;
const day = 24 * 3_600_000;
const jobLink = (name: string) => `/jobs/${encodeURIComponent(name)}`;

// upcoming is one call for the coverage warnings and the Next runs list.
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

export function HomePage() {
  usePageChrome({ crumbs: [{ value: "Home" }] });
  return (
    <>
      <PageHeader title="Home" />
      <Coverage />
      <Stats />
      <Health />
      <History />
      <NextRuns />
    </>
  );
}

// Label is a section: a small icon and a 12 px muted title above its content.
function Label({ title, icon, children }: { title: string; icon: IconType; children: ReactNode }) {
  return (
    <Box as="section" mb="4" minW="0">
      <Flex align="center" gap="1.5" mb="2" color="fg.muted">
        <Icon as={icon} aria-hidden="true" boxSize="3.5" />
        <Heading as="h2" fontSize="12px" fontWeight="semibold">
          {title}
        </Heading>
      </Flex>
      {children}
    </Box>
  );
}

// Card is a bordered box. Its error, with Retry, stays in it.
function Card({ title, q, children }: { title: ReactNode; q?: { error: string | null; reload: () => void; loading: boolean; ready: boolean }; children: ReactNode }) {
  return (
    <Box as="section" bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" p="3" minW="0">
      <Heading as="h3" fontSize="15px" fontWeight="semibold" mb="2">
        {title}
      </Heading>
      {q?.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q && q.loading && !q.ready && <Loading />}
      {(!q || q.ready) && children}
    </Box>
  );
}

const ready = (q: Query<unknown>) => ({ error: q.error, reload: q.reload, loading: q.loading, ready: q.data !== undefined });

function Coverage() {
  const q = useUpcoming();
  const warnings = [...new Set((q.data?.schedules ?? []).map((s) => s.schedule?.coverageWarning ?? "").filter((w) => w !== ""))];
  if (warnings.length === 0) {
    return null;
  }
  return (
    <Stack gap="2" mb="4">
      {warnings.map((w) => (
        <Alert.Root key={w} status="warning">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{w}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      ))}
    </Stack>
  );
}

const pillCss = {
  display: "inline-flex",
  alignItems: "center",
  gap: "2",
  rounded: "full",
  borderWidth: "1px",
  borderColor: "card.border",
  bg: "card.bg",
  color: "fg",
  fontSize: "13px",
  fontWeight: "medium",
  pl: "1",
  pr: "2",
  py: "1",
  textDecoration: "none",
  _hover: { bg: "brand.tint", textDecoration: "none" },
} as const;

// BlueCount is the count badge of Active jobs, which has no run state.
function BlueCount({ count }: { count: number }) {
  return (
    <Box as="span" aria-label={`${count} active`} display="inline-flex" alignItems="center" rounded="full" px="2" py="0.5" fontSize="12px" fontWeight="semibold" lineHeight="16px" bg="brand.solid" color="white">
      {count}
    </Box>
  );
}

function StatPill({ to, label, children }: { to: string; label: string; children: ReactNode }) {
  return (
    <Link asChild css={pillCss}>
      <RouterLink to={to}>
        {children}
        <span>{label}</span>
        <Icon as={LuChevronRight} aria-hidden="true" boxSize="3.5" color="fg.muted" />
      </RouterLink>
    </Link>
  );
}

function Stats() {
  const { insights } = useClients();
  const q = useQuery("home:job-counts", () => jobCounts(insights), { pollMs });
  return (
    <Label title="Stats" icon={LuHouse}>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data && (
        <Flex gap="2" wrap="wrap">
          <StatPill to="/jobs?status=failed" label="Failed jobs">
            <CountBadge status="failed" count={q.data.failed} />
          </StatPill>
          <StatPill to="/jobs?status=running" label="Running jobs">
            <CountBadge status="running" count={q.data.running} />
          </StatPill>
          <StatPill to="/jobs?scheduled=1" label="Active jobs">
            <BlueCount count={q.data.active} />
          </StatPill>
        </Flex>
      )}
    </Label>
  );
}

const healthLabels: [string, string][] = [
  ["api", "API"],
  ["postgres", "Postgres"],
  ["temporal", "Temporal"],
  ["orchestrator", "Orchestrator"],
  ["run_reconciler", "Run reconciler"],
  ["schedule_reconciler", "Schedule reconciler"],
  ["slack_sender", "Slack alerts"],
];

type HealthLook = { key: string; word: string; icon: IconType; fill: string | null };

const looks: Record<HealthState, HealthLook> = {
  [HealthState.UNSPECIFIED]: { key: "unknown", word: "Unknown", icon: LuCircleHelp, fill: null },
  [HealthState.OK]: { key: "ok", word: "OK", icon: LuCheck, fill: "state.succeeded.solid" },
  [HealthState.DEGRADED]: { key: "degraded", word: "Degraded", icon: LuTriangleAlert, fill: "state.retrying.solid" },
  [HealthState.DOWN]: { key: "down", word: "Down", icon: LuX, fill: "state.failed.solid" },
  [HealthState.UNKNOWN]: { key: "unknown", word: "Unknown", icon: LuCircleHelp, fill: null },
  [HealthState.OFF]: { key: "off", word: "Off", icon: LuMinus, fill: null },
};

// HealthPill is a component and its state: icon, word and fill, so colour is
// never the only signal. Its detail shows on hover.
function HealthPill({ label, state, detail }: { label: string; state: HealthState; detail: string }) {
  const look = looks[state] ?? looks[HealthState.UNSPECIFIED];
  return (
    <Flex
      data-state={look.key}
      title={detail || look.word}
      align="center"
      gap="1.5"
      rounded="full"
      px="2.5"
      py="0.5"
      fontSize="12px"
      fontWeight="medium"
      lineHeight="20px"
      bg={look.fill ?? "transparent"}
      color={look.fill ? "white" : "fg"}
      borderWidth={look.fill ? undefined : "1px"}
      borderColor="card.border"
    >
      <Box as="span" role="img" aria-label={look.word} display="inline-flex">
        <Icon as={look.icon} aria-hidden="true" boxSize="3.5" />
      </Box>
      <span>{label}</span>
    </Flex>
  );
}

function Health() {
  const { insights } = useClients();
  const q = useQuery("home:health", () => insights.getSystemHealth({}), { pollMs });
  return (
    <Label title="Health" icon={LuHeart}>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data && (
        <Flex gap="2" wrap="wrap" align="center">
          {(() => {
            const byName = new Map<string, ComponentHealth>(q.data.components.map((c) => [c.component, c]));
            return healthLabels.map(([key, label]) => {
              const c = byName.get(key);
              return <HealthPill key={key} label={label} state={c?.state ?? HealthState.UNKNOWN} detail={c?.detail ?? ""} />;
            });
          })()}
          <WorkersBar workers={q.data.workers} />
        </Flex>
      )}
    </Label>
  );
}

// WorkersBar is a wide bar like Airflow's Pool Slots: the fill is the share of
// active jobs that have workers polling.
function WorkersBar({ workers: w }: { workers: { state: HealthState; activeJobs: number; activeJobsWithWorkers: number; jobsWithoutWorkers: string[] } | undefined }) {
  const state = w?.state ?? HealthState.UNKNOWN;
  const look = looks[state] ?? looks[HealthState.UNSPECIFIED];
  let text: string;
  if (!w || state === HealthState.UNKNOWN) {
    text = "Could not check";
  } else if (w.activeJobs === 0) {
    text = "No active jobs";
  } else {
    text = `${w.activeJobsWithWorkers} of ${w.activeJobs} jobs with workers`;
  }
  const share = w && w.activeJobs > 0 ? Math.round((w.activeJobsWithWorkers / w.activeJobs) * 100) : 0;
  const empty = !w || w.activeJobs === 0 || state === HealthState.UNKNOWN;
  return (
    <Box flex="1" minW="64" title="Workers">
      <Box position="relative" rounded="md" overflow="hidden" borderWidth="1px" borderColor="card.border" h="28px" bg="card.bg">
        <Box position="absolute" inset="0" w={empty ? "0%" : `${share}%`} bg={look.fill ?? "state.queued.solid"} />
        <Flex position="relative" align="center" gap="1.5" h="full" px="2.5" fontSize="12px" fontWeight="semibold" color={empty ? "fg" : "white"}>
          <Icon as={look.icon} aria-hidden="true" boxSize="3.5" />
          <span>Workers</span>
          <span>{text}</span>
        </Flex>
      </Box>
      {w && w.jobsWithoutWorkers.length > 0 && (
        <Text fontSize="12px" mt="1">
          Without workers:{" "}
          {w.jobsWithoutWorkers.map((n, i) => (
            <span key={n}>
              {i > 0 && ", "}
              <AppLink to={jobLink(n)}>{n}</AppLink>
            </span>
          ))}
        </Text>
      )}
    </Box>
  );
}

const runStates = [
  { name: "pending", label: "Pending" },
  { name: "running", label: "Running" },
  { name: "succeeded", label: "Succeeded" },
  { name: "failed", label: "Failed" },
  { name: "cancelled", label: "Cancelled" },
] as const;

function History() {
  const [range, setRange] = useState<RangeKey>(defaultRange);
  return (
    <Label title="History" icon={LuClock}>
      <Flex align="center" gap="3" mb="3" wrap="wrap">
        <NativeSelect.Root size="sm" w="auto">
          <NativeSelect.Field aria-label="Range" value={range} onChange={(e) => setRange(e.target.value as RangeKey)}>
            {ranges.map((r) => (
              <option key={r.key} value={r.key}>
                {r.label}
              </option>
            ))}
          </NativeSelect.Field>
          <NativeSelect.Indicator />
        </NativeSelect.Root>
        <Text fontSize="13px" color="fg.muted">
          {rangeText(range, new Date())}
        </Text>
      </Flex>
      <Flex gap="4" direction={{ base: "column", lg: "row" }} align="stretch">
        <Box flex="1" minW="0">
          <RunsCard range={range} />
        </Box>
        <Box flex="1" minW="0">
          <LateAndWaiting range={range} />
        </Box>
      </Flex>
    </Label>
  );
}

function RunsCard({ range }: { range: RangeKey }) {
  const { insights } = useClients();
  const q = useQuery(
    `home:stats:${range}`,
    () => {
      const now = Date.now();
      return insights.getRunStats({
        from: timestampFromMs(now - rangeMs(range)),
        to: timestampFromMs(now),
        bucket: range === "30d" || range === "7d" ? StatsBucket.DAY : StatsBucket.HOUR,
        // Only total is read, so the zone does not matter; UTC never fails.
        timeZone: "UTC",
      });
    },
    { pollMs },
  );
  const t = q.data?.total;
  // Cancelling runs count with cancelled; the five rows add up to the total.
  const counts = t ? [t.pending, t.running, t.succeeded, t.failed, t.cancelled + t.cancelling] : [0, 0, 0, 0, 0];
  const total = counts.reduce((a, b) => a + b, 0);
  const pcts = splitPercent(counts);
  return (
    <Card title={`${total} Runs`} q={ready(q)}>
      <Stack as="ul" gap="2" listStyleType="none" m="0" p="0">
        {runStates.map((s, i) => (
          <Box as="li" key={s.name} data-state={s.name}>
            <Flex align="center" gap="2" fontSize="13px">
              <CountBadge status={s.name} count={counts[i]} />
              <span>{s.label}</span>
              <Text as="span" ml="auto" color="fg.muted">
                {pcts[i]}%
              </Text>
            </Flex>
            <Box mt="1" h="3px" rounded="full" bg="card.border" overflow="hidden">
              <Box h="full" w={`${pcts[i]}%`} bg={`state.${s.name === "pending" ? "queued" : s.name}.solid`} />
            </Box>
          </Box>
        ))}
      </Stack>
    </Card>
  );
}

type Item = { run: Run; kind: "late" | "waiting for approval" | "waiting for event"; at: number };

const kindText: Record<Item["kind"], string> = { late: "Late", "waiting for approval": "Awaiting approval", "waiting for event": "Awaiting event" };

function LateAndWaiting({ range }: { range: RangeKey }) {
  const { runs } = useClients();
  const late = useQuery(`home:late:${range}`, () => runs.listRuns({ late: true, createdAfter: timestampFromMs(Date.now() - rangeMs(range)), pageSize: 10 }), { pollMs });
  const approval = useQuery("home:waiting:approval", () => runs.listRuns({ waitingForApproval: true, pageSize: 10 }), { pollMs });
  const event = useQuery("home:waiting:event", () => runs.listRuns({ waitingForEvent: true, pageSize: 10 }), { pollMs });
  const all = [late, approval, event];
  const done = all.every((q) => q.data !== undefined);
  const failed = all.find((q) => q.error);

  const seen = new Set<string>();
  const items: Item[] = [];
  const add = (q: Query<{ runs: Run[] }>, kind: Item["kind"]) => {
    for (const r of q.data?.runs ?? []) {
      const t = r.startedAt ?? r.createdAt;
      if (seen.has(r.id)) continue;
      seen.add(r.id);
      items.push({ run: r, kind, at: t ? timestampMs(t) : 0 });
    }
  };
  add(late, "late");
  add(approval, "waiting for approval");
  add(event, "waiting for event");
  items.sort((a, b) => b.at - a.at);
  const now = new Date();

  return (
    <Card
      title="Late and waiting"
      q={{ error: failed?.error ?? null, reload: () => all.forEach((q) => q.reload()), loading: all.some((q) => q.loading), ready: done }}
    >
      {items.length === 0 ? (
        <Text color="fg.muted" fontSize="13px">
          Nothing is late or waiting.
        </Text>
      ) : (
        <Stack as="ul" gap="2" listStyleType="none" m="0" p="0">
          {items.slice(0, 10).map(({ run: r, kind, at }) => {
            const d = new Date(at);
            return (
              <Flex as="li" key={r.id} align="center" gap="2" fontSize="13px" minW="0">
                <StateIcon status={kind} />
                <Box minW="0" truncate title={r.jobName}>
                  <AppLink to={jobLink(r.jobName)}>{r.jobName}</AppLink>
                </Box>
                <Text as="span" color="fg.muted" flexShrink={0}>
                  {kindText[kind]}
                </Text>
                <Text as="span" ml="auto" color="fg.muted" flexShrink={0} title={at ? utcTitle(d) : undefined}>
                  {at ? relativeTime(d, now) : "—"}
                </Text>
                <AppLink to={`/runs/${r.id}`} mono label={`Run ${r.id}`}>
                  {r.id.slice(0, 8)}
                </AppLink>
              </Flex>
            );
          })}
        </Stack>
      )}
    </Card>
  );
}

type Upcoming = { job: string; at: Date; zone: string; rule: string };

function nextRuns(schedules: readonly ScheduledJob[]): Upcoming[] {
  return schedules
    .flatMap((s) =>
      !s.schedule || s.schedule.paused
        ? []
        : s.runTimes.map((t) => ({
            job: s.schedule?.jobName ?? "",
            at: new Date(timestampMs(t)),
            zone: s.schedule?.timezone ?? "UTC",
            rule: s.schedule?.description ?? "",
          })),
    )
    .sort((a, b) => a.at.getTime() - b.at.getTime())
    .slice(0, 10);
}

function NextRuns() {
  const q = useUpcoming();
  return (
    <Label title="Next runs" icon={LuActivity}>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data && <NextRunsTable schedules={q.data.schedules} />}
    </Label>
  );
}

function NextRunsTable({ schedules }: { schedules: readonly ScheduledJob[] }) {
  const now = new Date();
  const columns: DataColumn<Upcoming>[] = [
    { id: "job", header: "Job", cell: ({ row: { original: u } }) => <AppLink to={jobLink(u.job)}>{u.job}</AppLink> },
    {
      id: "when",
      header: "When",
      cell: ({ row: { original: u } }) => (
        <span title={utcTitle(u.at)}>
          {relativeTime(u.at, now)}
          <Text as="span" color="fg.muted">
            {" "}
            ({zoneTime(u.at, u.zone)})
          </Text>
        </span>
      ),
    },
    { id: "rule", header: "Schedule", cell: ({ row: { original: u } }) => u.rule },
  ];
  return (
    <DataTable
      columns={columns}
      data={nextRuns(schedules)}
      caption="Next runs"
      empty="No runs scheduled in the next 7 days."
      getRowId={(u) => `${u.job}@${u.at.getTime()}`}
    />
  );
}
