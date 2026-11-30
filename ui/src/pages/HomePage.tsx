import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { Alert, Box, Flex, SimpleGrid, Stack, Text } from "@chakra-ui/react";
import type { ReactNode } from "react";

import { lateText } from "../format";
import { HealthState, StatsBucket, type ComponentHealth, type RunStats, type ScheduledJob } from "../gen/ajs/v1/insights_pb";
import { RunStatus, type Run } from "../gen/ajs/v1/run_pb";
import { runStatus } from "../status";
import { relativeTime, utcTitle, zoneTime } from "../time";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { HealthTile } from "../ui/HealthTile";
import { PageHeader } from "../ui/PageHeader";
import { Section } from "../ui/Section";
import { StatusBadge } from "../ui/StatusBadge";
import { ErrorState, Loading } from "../ui/States";
import { useQuery, type Query } from "../useQuery";
import { useClients } from "../useSession";

const pollMs = () => 30_000;
const day = 24 * 3_600_000;
const jobLink = (name: string) => `/jobs/${encodeURIComponent(name)}`;

// Panel is a Section that loads on its own: its error, with Retry, stays here.
function Panel<T>({ title, q, children }: { title: string; q: Query<T>; children: (data: T) => ReactNode }) {
  return (
    <Section title={title}>
      {q.error && <ErrorState message={q.error} onRetry={q.reload} />}
      {q.loading && !q.data && <Loading />}
      {q.data !== undefined && children(q.data)}
    </Section>
  );
}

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
  return (
    <>
      <PageHeader title="Home" />
      <Coverage />
      <Health />
      <Last24h />
      <Failing />
      <LateRuns />
      <Flex gap="4" direction={{ base: "column", lg: "row" }}>
        <Box flex="1" minW="0">
          <Waiting title="Waiting for approval" filter="approval" />
        </Box>
        <Box flex="1" minW="0">
          <Waiting title="Waiting for an event" filter="event" />
        </Box>
      </Flex>
      <NextRuns />
    </>
  );
}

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

const healthLabels: [string, string][] = [
  ["api", "API"],
  ["postgres", "Postgres"],
  ["temporal", "Temporal"],
  ["orchestrator", "Orchestrator"],
  ["workers", "Workers"],
  ["run_reconciler", "Run reconciler"],
  ["schedule_reconciler", "Schedule reconciler"],
  ["slack_sender", "Slack alerts"],
];

function Health() {
  const { insights } = useClients();
  const q = useQuery("home:health", () => insights.getSystemHealth({}), { pollMs });
  return (
    <Panel title="Health" q={q}>
      {(h) => {
        const byName = new Map<string, ComponentHealth>(h.components.map((c) => [c.component, c]));
        const w = h.workers;
        return (
          <SimpleGrid columns={{ base: 1, sm: 2, lg: 4 }} gap="3">
            {healthLabels.map(([key, label]) => {
              if (key === "workers") {
                const detail =
                  !w || w.state === HealthState.UNKNOWN
                    ? "Could not check"
                    : w.activeJobs === 0
                      ? "No active jobs"
                      : `${w.activeJobsWithWorkers} of ${w.activeJobs} active jobs have workers polling`;
                return (
                  <Box key={key}>
                    <HealthTile label={label} state={w?.state ?? HealthState.UNKNOWN} detail={detail} />
                    {w && w.jobsWithoutWorkers.length > 0 && (
                      <Text fontSize="sm" mt="1">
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
              const c = byName.get(key);
              return (
                <HealthTile
                  key={key}
                  label={label}
                  state={c?.state ?? HealthState.UNKNOWN}
                  detail={c?.detail ?? ""}
                  lastOkAt={c?.lastOkAt ? new Date(timestampMs(c.lastOkAt)) : undefined}
                />
              );
            })}
          </SimpleGrid>
        );
      }}
    </Panel>
  );
}

const countTiles: { label: string; status?: RunStatus; count: (t: RunStats) => number }[] = [
  { label: "Succeeded", status: RunStatus.SUCCEEDED, count: (t) => t.succeeded },
  { label: "Failed", status: RunStatus.FAILED, count: (t) => t.failed },
  { label: "Running", status: RunStatus.RUNNING, count: (t) => t.running },
  { label: "Pending", status: RunStatus.PENDING, count: (t) => t.pending },
  { label: "Cancelled", status: RunStatus.CANCELLED, count: (t) => t.cancelled },
  { label: "Late", count: (t) => t.late },
];

// localDateTime writes an instant as local YYYY-MM-DDTHH:mm, the value of the
// Runs page's <input type="datetime-local">.
function localDateTime(ms: number): string {
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// runsLink uses the filters of RunsPage: status (by name) or late=1, and after.
function runsLink(status: RunStatus | undefined, afterMs: number): string {
  const p = new URLSearchParams();
  if (status === undefined) {
    p.set("late", "1");
  } else {
    p.set("status", runStatus(status)[0]);
  }
  p.set("after", localDateTime(afterMs));
  return `/runs?${p.toString()}`;
}

function Last24h() {
  const { insights } = useClients();
  const q = useQuery(
    "home:stats",
    () => {
      const now = Date.now();
      return insights.getRunStats({
        from: timestampFromMs(now - day),
        to: timestampFromMs(now),
        bucket: StatsBucket.HOUR,
        // Only total is read, so the zone does not matter; UTC never fails.
        timeZone: "UTC",
      });
    },
    { pollMs },
  );
  return (
    <Panel title="Last 24 hours" q={q}>
      {(r) => {
        const total = r.total;
        const after = Date.now() - day;
        return (
          <SimpleGrid columns={{ base: 2, sm: 3, lg: 6 }} gap="3">
            {countTiles.map((t) => (
              <Box key={t.label} borderWidth="1px" rounded="md" p="3" bg="bg.panel">
                <AppLink to={runsLink(t.status, after)}>
                  {t.label}
                  <Text as="span" display="block" fontSize="2xl" fontWeight="semibold" color="fg">
                    {total ? t.count(total) : 0}
                  </Text>
                </AppLink>
              </Box>
            ))}
          </SimpleGrid>
        );
      }}
    </Panel>
  );
}

type Failed = { job: string; runID: string; at: Date | null };

const failedColumns = (now: Date): DataColumn<Failed>[] => [
  { id: "job", header: "Job", cell: ({ row: { original: f } }) => <AppLink to={jobLink(f.job)}>{f.job}</AppLink> },
  {
    id: "failed",
    header: "Failed",
    cell: ({ row: { original: f } }) =>
      f.at ? <span title={utcTitle(f.at)}>{relativeTime(f.at, now)}</span> : "—",
  },
  {
    id: "run",
    header: "Run",
    cell: ({ row: { original: f } }) => (
      <AppLink to={`/runs/${f.runID}`} mono>
        {f.runID.slice(0, 8)}
      </AppLink>
    ),
  },
];

function Failing() {
  const { insights } = useClients();
  const q = useQuery(
    "home:failing",
    () => insights.listJobSummaries({ latestStatuses: [RunStatus.FAILED], recentRuns: 1 }),
    { pollMs },
  );
  return (
    <Panel title="Failing now" q={q}>
      {(r) => {
        const rows: Failed[] = r.jobs.flatMap((j) => {
          const latest = j.recentRuns[0];
          const t = latest?.finishedAt ?? latest?.createdAt;
          return latest ? [{ job: j.name, runID: latest.id, at: t ? new Date(timestampMs(t)) : null }] : [];
        });
        return (
          <DataTable
            columns={failedColumns(new Date())}
            data={rows}
            caption="Failing now"
            empty="No job's latest run failed."
            getRowId={(f) => f.job}
          />
        );
      }}
    </Panel>
  );
}

const jobCol: DataColumn<Run> = {
  id: "job",
  header: "Job",
  cell: ({ row: { original: r } }) => <AppLink to={jobLink(r.jobName)}>{r.jobName}</AppLink>,
};
const runCol: DataColumn<Run> = {
  id: "run",
  header: "Run",
  cell: ({ row: { original: r } }) => (
    <AppLink to={`/runs/${r.id}`} mono>
      {r.id.slice(0, 8)}
    </AppLink>
  ),
};

function LateRuns() {
  const { runs } = useClients();
  const q = useQuery(
    "home:late",
    () => runs.listRuns({ late: true, createdAfter: timestampFromMs(Date.now() - day), pageSize: 10 }),
    { pollMs },
  );
  return (
    <Panel title="Late runs" q={q}>
      {(r) => {
        const now = Date.now();
        const columns: DataColumn<Run>[] = [
          jobCol,
          runCol,
          { id: "status", header: "Status", cell: ({ row: { original: x } }) => <StatusBadge status={runStatus(x.status)[0]} /> },
          { id: "late", header: "Late by", cell: ({ row: { original: x } }) => lateText(x, now)?.replace(/^late by /, "") ?? "—" },
        ];
        return <DataTable columns={columns} data={r.runs} caption="Late runs" empty="No late runs in the last 24 hours." getRowId={(x) => x.id} />;
      }}
    </Panel>
  );
}

function Waiting({ title, filter }: { title: string; filter: "approval" | "event" }) {
  const { runs } = useClients();
  const q = useQuery(
    `home:waiting:${filter}`,
    () => runs.listRuns(filter === "approval" ? { waitingForApproval: true, pageSize: 10 } : { waitingForEvent: true, pageSize: 10 }),
    { pollMs },
  );
  return (
    <Panel title={title} q={q}>
      {(r) => {
        const now = new Date();
        const columns: DataColumn<Run>[] = [
          jobCol,
          runCol,
          {
            id: "since",
            header: "Since",
            cell: ({ row: { original: x } }) => {
              const at = x.startedAt ?? x.createdAt;
              if (!at) return "—";
              const d = new Date(timestampMs(at));
              return <span title={utcTitle(d)}>{relativeTime(d, now)}</span>;
            },
          },
        ];
        return <DataTable columns={columns} data={r.runs} caption={title} empty="Nothing is waiting." getRowId={(x) => x.id} />;
      }}
    </Panel>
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
    <Panel title="Next runs" q={q}>
      {(r) => {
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
          { id: "rule", header: "Rule", cell: ({ row: { original: u } }) => u.rule },
        ];
        return (
          <DataTable
            columns={columns}
            data={nextRuns(r.schedules)}
            caption="Next runs"
            empty="No runs scheduled in the next 7 days."
            getRowId={(u) => `${u.job}@${u.at.getTime()}`}
          />
        );
      }}
    </Panel>
  );
}
