import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Alert, Badge, Box, Button, Flex, Grid, Icon, IconButton, Input, Link, NativeSelect, Switch, Text, VisuallyHidden } from "@chakra-ui/react";
import type { SortingState } from "@tanstack/react-table";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { LuCalendarClock, LuLayoutGrid, LuList, LuPause, LuPlay, LuSearch } from "react-icons/lu";
import { Link as RouterLink } from "react-router";

import { errorMessage, hasScope } from "../api";
import { none } from "../format";
import type { JobSummary, RunBrief } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { filterableRunStatuses, runStatus } from "../status";
import { stamp, utcTitle, zoneTime } from "../time";
import { AppLink } from "../ui/AppLink";
import { linkStyle } from "../theme";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { usePageChrome } from "../shell/pageChrome";
import { isMac } from "../shell/shortcut";
import { ListTabs } from "../ui/ListTabs";
import { PageHeader } from "../ui/PageHeader";
import { RunBars } from "../ui/RunBars";
import { EmptyState, ErrorState, Loading } from "../ui/States";
import { StateIcon } from "../ui/StateIcon";
import { StatusBadge } from "../ui/StatusBadge";
import { TriggerDialog } from "../TriggerDialog";
import { useQuery } from "../useQuery";
import { useSearchState } from "../useSearchState";
import { useClients, useSession } from "../useSession";

const pollMs = () => 30_000;
const pageSize = 500;
const day = 24 * 3_600_000;
const defaults = { q: "", status: "", scheduled: "", paused: "", view: "cards", sort: "name", desc: "" };
const maxAutoPages = 10;
const noRunScope = "Needs a token with the run scope";

// statusByName maps a status name of the URL to its RunStatus; an unknown name
// is no filter.
function statusByName(name: string): RunStatus | undefined {
  return filterableRunStatuses.find((s) => runStatus(s)[0] === name);
}

// successRate is succeeded over succeeded plus failed, or null with neither.
function successRate(j: JobSummary): number | null {
  const done = j.succeeded + j.failed;
  return done === 0 ? null : j.succeeded / done;
}

const nextMs = (j: JobSummary) => (j.nextRunAt ? timestampDate(j.nextRunAt).getTime() : undefined);
// A run is dated by its start, as on the run page, or by its creation until
// it starts.
const runAt = (r: RunBrief | undefined) => r?.startedAt ?? r?.createdAt;
const latestMs = (j: JobSummary) => {
  const at = runAt(j.recentRuns[0]);
  return at ? timestampDate(at).getTime() : undefined;
};

// sortJobs orders the cards like the table's header sort: a job with no value
// for the key is last in either direction.
function sortJobs(rows: JobSummary[], key: string, desc: boolean): JobSummary[] {
  const value = (j: JobSummary): string | number | undefined => {
    switch (key) {
      case "next":
        return nextMs(j);
      case "latest":
        return latestMs(j);
      case "success":
        return successRate(j) ?? undefined;
      default:
        return j.name;
    }
  };
  return [...rows].sort((a, b) => {
    const x = value(a);
    const y = value(b);
    if (x === undefined || y === undefined) {
      return x === y ? 0 : x === undefined ? 1 : -1;
    }
    const c = x < y ? -1 : x > y ? 1 : 0;
    return desc ? -c : c;
  });
}

type Quick = { label: string; icon: ReactNode; set: Partial<typeof defaults>; active: (f: typeof defaults) => boolean };
const clear = { status: "", scheduled: "", paused: "" };
const pillIcon = (as: typeof LuPause) => <Icon as={as} boxSize="14px" color="fg.muted" aria-hidden="true" />;
const quickFilters: Quick[] = [
  { label: "All", icon: null, set: clear, active: (f) => !f.status && !f.scheduled && !f.paused },
  { label: "Failed", icon: <StateIcon status="failed" size={14} />, set: { ...clear, status: "failed" }, active: (f) => f.status === "failed" },
  { label: "Running", icon: <StateIcon status="running" size={14} />, set: { ...clear, status: "running" }, active: (f) => f.status === "running" },
  { label: "Succeeded", icon: <StateIcon status="succeeded" size={14} />, set: { ...clear, status: "succeeded" }, active: (f) => f.status === "succeeded" },
  { label: "Paused", icon: pillIcon(LuPause), set: { ...clear, paused: "1" }, active: (f) => !f.status && f.paused === "1" },
  { label: "Scheduled", icon: pillIcon(LuCalendarClock), set: { ...clear, scheduled: "1" }, active: (f) => !f.status && !f.paused && f.scheduled === "1" },
];

export function JobsPage() {
  const { insights, schedules } = useClients();
  const { session } = useSession();
  const canRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const [f, set] = useSearchState(defaults);

  // The search box types freely and writes to the URL after a pause.
  const [text, setText] = useState(f.q);
  useEffect(() => {
    if (text === f.q) {
      return;
    }
    const t = setTimeout(() => set({ q: text }), 300);
    return () => clearTimeout(t);
  }, [text, f.q, set]);

  const status = statusByName(f.status);
  const paused = f.paused === "1";
  // Paused is a filter of the loaded rows on top of the schedule filter.
  const scheduled = f.scheduled === "1" || paused;
  const filterKey = `${f.q}|${status ?? ""}|${scheduled}`;
  const [triggerJob, setTriggerJob] = useState<string | null>(null);
  const [pause, setPause] = useState<{ error: string | null }>({ error: null });

  const request = (pageToken: string) => {
    return insights.listJobSummaries({
      nameContains: f.q,
      latestStatuses: status === undefined ? [] : [status],
      hasSchedule: scheduled ? true : undefined,
      rangeFrom: timestampFromMs(Date.now() - 30 * day),
      recentRuns: 14,
      pageSize,
      pageToken,
    });
  };
  const first = useQuery(`jobs:${filterKey}`, () => request(""), { pollMs });

  // Later pages are kept with the filter they were fetched for.
  const [more, setMore] = useState<{ key: string; rows: JobSummary[]; next: string | null; busy: boolean; error: string | null; pages: number }>({
    key: "",
    pages: 0,
    rows: [],
    next: null,
    busy: false,
    error: null,
  });
  const extra = more.key === filterKey ? more : null;
  // A response for an older filter is dropped, not shown under the new one.
  const keyNow = useRef(filterKey);
  keyNow.current = filterKey;
  const loadMore = async (token: string) => {
    setMore({ key: filterKey, rows: extra?.rows ?? [], next: token, busy: true, error: null, pages: extra?.pages ?? 0 });
    const key = filterKey;
    // A stale answer is dropped, but its page is no longer loading: coming
    // back to that filter offers Load more again instead of a stuck spinner.
    const settle = () => setMore((m) => (m.key === key ? { ...m, busy: false } : m));
    try {
      const res = await request(token);
      if (keyNow.current !== key) {
        settle();
        return;
      }
      setMore((m) => ({ key: filterKey, rows: [...(m.key === filterKey ? m.rows : []), ...res.jobs], next: res.nextPageToken, busy: false, error: null, pages: (m.key === filterKey ? m.pages : 0) + 1 }));
    } catch (err) {
      if (keyNow.current !== key) {
        settle();
        return;
      }
      setMore((m) => ({ ...m, busy: false, error: errorMessage(err) }));
    }
  };
  const nextToken = extra ? extra.next : (first.data?.nextPageToken ?? "");

  // Paused is filtered over loaded rows, so while it is set the remaining
  // pages load by themselves, up to maxAutoPages in all.
  const loadedPages = 1 + (extra?.pages ?? 0);
  const capped = paused && !!nextToken && loadedPages >= maxAutoPages;
  const autoLoading = paused && !!nextToken && !capped && !extra?.error;
  const busy = extra?.busy ?? false;
  useEffect(() => {
    if (autoLoading && first.data && !busy && nextToken) {
      void loadMore(nextToken);
    }
  });

  const rows = useMemo(() => {
    const all = [...(first.data?.jobs ?? []), ...(extra?.rows ?? [])];
    const seen = new Set<string>();
    return all.filter((j) => !seen.has(j.name) && seen.add(j.name) && (!paused || j.schedule?.paused));
  }, [first.data, extra, paused]);
  const cards = useMemo(() => sortJobs(rows, f.sort, f.desc === "1"), [rows, f.sort, f.desc]);

  const toggle = async (j: JobSummary, active: boolean) => {
    setPause({ error: null });
    try {
      if (active) {
        await schedules.resumeSchedule({ jobName: j.name });
      } else {
        await schedules.pauseSchedule({ jobName: j.name, note: "" });
      }
      first.reload();
    } catch (err) {
      setPause({ error: `Couldn't ${active ? "resume" : "pause"} ${j.name}: ${errorMessage(err)}` });
    }
  };

  const columns = useMemo(() => jobColumns(canRun, toggle, setTriggerJob), [canRun, schedules, first.reload]); // eslint-disable-line react-hooks/exhaustive-deps
  const sorting: SortingState = [{ id: f.sort, desc: f.desc === "1" }];
  usePageChrome({ crumbs: [{ value: "Jobs" }] });
  const filtered = f.q !== "" || status !== undefined || scheduled;
  const table = f.view === "table";

  const openPalette = () => document.dispatchEvent(new KeyboardEvent("keydown", { key: "k", metaKey: isMac(), ctrlKey: !isMac(), bubbles: true }));

  return (
    <>
      <ListTabs current="Jobs" />
      <PageHeader title="Jobs" hideTitle />
      <Box position="relative" mb="3">
        <Box position="absolute" insetStart="3" top="0" bottom="0" display="flex" alignItems="center" color="fg.muted" pointerEvents="none">
          <LuSearch aria-hidden="true" />
        </Box>
        <Input type="search" aria-label="Search jobs" value={text} onChange={(e) => setText(e.target.value)} placeholder="Search jobs" ps="9" pe="44" />
        <Button size="xs" variant="ghost" position="absolute" insetEnd="2" top="50%" transform="translateY(-50%)" onClick={openPalette}>
          Advanced search {isMac() ? "⌘K" : "Ctrl K"}
        </Button>
      </Box>
      <Flex gap="2" wrap="wrap" mb="3" role="group" aria-label="Quick filters">
        {quickFilters.map((q) => {
          const on = q.active(f);
          return (
            <Button
              key={q.label}
              size="xs"
              rounded="full"
              variant="outline"
              aria-pressed={on}
              bg={on ? "brand.tint" : undefined}
              borderColor={on ? "brand.solid" : "card.border"}
              onClick={() => set(q.set)}
            >
              {q.icon && <span aria-hidden="true">{q.icon}</span>}
              {q.label}
            </Button>
          );
        })}
      </Flex>
      <Flex gap="3" align="center" wrap="wrap" mb="3">
        <Text fontSize="sm" fontWeight="semibold">
          {rows.length} {rows.length === 1 ? "job" : "jobs"}
        </Text>
        <Flex gap="1" role="group" aria-label="View">
          <IconButton size="xs" variant={table ? "ghost" : "subtle"} aria-label="Card view" aria-pressed={!table} onClick={() => set({ view: "cards" })}>
            <LuLayoutGrid />
          </IconButton>
          <IconButton size="xs" variant={table ? "subtle" : "ghost"} aria-label="Table view" aria-pressed={table} onClick={() => set({ view: "table" })}>
            <LuList />
          </IconButton>
        </Flex>
        <NativeSelect.Root size="sm" w="44" ms="auto">
          <NativeSelect.Field aria-label="Sort by" value={f.sort} onChange={(e) => set({ sort: e.target.value, desc: e.target.value === "latest" ? "1" : "" })}>
            <option value="name">Name</option>
            <option value="latest">Latest run</option>
            <option value="next">Next run</option>
            <option value="success">Success rate</option>
          </NativeSelect.Field>
          <NativeSelect.Indicator />
        </NativeSelect.Root>
      </Flex>
      {pause.error && (
        <Alert.Root status="error" mb="4" role="alert">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{pause.error}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      )}
      {first.error && <ErrorState message={first.error} onRetry={first.reload} />}
      {first.loading && !first.data ? (
        <Loading />
      ) : (
        first.data &&
        (rows.length === 0 && nextToken ? null : table ? (
          <DataTable
            columns={columns}
            data={rows}
            caption="Jobs"
            empty={filtered ? "No job matches." : "No jobs deployed yet."}
            getRowId={(j) => j.name}
            sorting={sorting}
            onSortingChange={(s) => set({ sort: s[0]?.id ?? "name", desc: s[0]?.desc ? "1" : "" })}
          />
        ) : cards.length === 0 ? (
          <EmptyState>{filtered ? "No job matches." : "No jobs deployed yet."}</EmptyState>
        ) : (
          <Flex direction="column" gap="3" role="list" aria-label="Jobs">
            {cards.map((j) => (
              <JobCard key={j.name} j={j} canRun={canRun} toggle={toggle} onTrigger={setTriggerJob} />
            ))}
          </Flex>
        ))
      )}
      {extra?.error && <ErrorState message={extra.error} />}
      {(extra?.busy || autoLoading) && <Loading />}
      {autoLoading && <Text fontSize="sm" color="fg.muted">Loading more…</Text>}
      {capped && (
        <Text fontSize="sm" color="fg.muted" role="status">
          Showing the first {rows.length} paused jobs; refine the search.
        </Text>
      )}
      {nextToken && !extra?.busy && !autoLoading && !capped && (
        <Button mt="3" variant="outline" onClick={() => void loadMore(nextToken)}>
          Load more
        </Button>
      )}
      {triggerJob !== null && <TriggerDialog jobName={triggerJob} open onClose={() => setTriggerJob(null)} />}
    </>
  );
}

function nextRun(j: JobSummary) {
  if (!j.nextRunAt) {
    return none;
  }
  const at = timestampDate(j.nextRunAt);
  const zone = j.schedule?.timezone ?? "";
  const title = zone ? `${utcTitle(at)} · ${zoneTime(at, zone)}` : utcTitle(at);
  return <span title={title}>{stamp(at)}</span>;
}

function PauseSwitch({ j, canRun, toggle }: { j: JobSummary; canRun: boolean; toggle: (j: JobSummary, active: boolean) => Promise<void> }) {
  if (!j.schedule) {
    return null;
  }
  const active = !j.schedule.paused;
  // Worded as on the job page (Active or Paused). Its name, "Active:
  // nightly", also says which job, since every card and row has a switch:
  // readers get that, sighted users the word.
  const word = active ? "Active" : "Paused";
  return (
    <Switch.Root size="sm" checked={active} disabled={!canRun} title={canRun ? undefined : noRunScope} onCheckedChange={() => void toggle(j, !active)}>
      <Switch.HiddenInput />
      <Switch.Control />
      <Switch.Label>
        <span aria-hidden="true">{word}</span>
        <VisuallyHidden>{`${word}: ${j.name}`}</VisuallyHidden>
      </Switch.Label>
    </Switch.Root>
  );
}

function CardField({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Box minW="0">
      <Text fontSize="xs" color="fg.muted" mb="1">
        {label}
      </Text>
      <Box fontSize="13px" minW="0">
        {children}
      </Box>
    </Box>
  );
}

// TriggerAction is the ▷ Trigger button of a job: it opens the trigger dialog,
// and is disabled, with the reason, without the run scope.
function TriggerAction({ name, canRun, onTrigger }: { name: string; canRun: boolean; onTrigger: (name: string) => void }) {
  return (
    <Button size="xs" variant="outline" flexShrink={0} aria-label={`Trigger ${name}`} disabled={!canRun} title={canRun ? undefined : noRunScope} onClick={() => onTrigger(name)}>
      <LuPlay aria-hidden="true" /> Trigger
    </Button>
  );
}

const truncate = { display: "block", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" } as const;

// JobCard is one job as an Airflow Dag card: a grey header strip with the name,
// the pause switch and Trigger, then Schedule, Latest run, Next run and the
// recent-run bars.
function JobCard({ j, canRun, toggle, onTrigger }: { j: JobSummary; canRun: boolean; toggle: (j: JobSummary, active: boolean) => Promise<void>; onTrigger: (name: string) => void }) {
  const to = `/jobs/${encodeURIComponent(j.name)}`;
  const latest = j.recentRuns[0];
  const at = runAt(latest);
  const latestAt = at ? timestampDate(at) : undefined;
  return (
    <Box role="listitem" data-job-card={j.name} bg="card.bg" borderWidth="1px" borderColor="card.border" rounded="md" overflow="hidden">
      <Flex align="center" gap="3" px="3" py="2" bg="bg.muted" borderBottomWidth="1px" borderColor="card.border">
        <Link asChild fontWeight="semibold" fontSize="14px" minW="0" flex="1" css={linkStyle}>
          <RouterLink to={to} title={j.name} style={truncate}>
            {j.name}
          </RouterLink>
        </Link>
        <PauseSwitch j={j} canRun={canRun} toggle={toggle} />
        <TriggerAction name={j.name} canRun={canRun} onTrigger={onTrigger} />
      </Flex>
      <Grid templateColumns={{ base: "repeat(2, minmax(0, 1fr))", md: "minmax(0,2fr) minmax(0,1.5fr) minmax(0,1.5fr) auto" }} gap="3" p="3" alignItems="center">
        <CardField label="Schedule">
          {j.schedule ? (
            <Flex gap="2" align="center" minW="0">
              <Icon as={LuCalendarClock} boxSize="14px" color="fg.muted" aria-hidden="true" flexShrink={0} />
              <Text as="span" minW="0">
                {j.schedule.description}
              </Text>
              {j.schedule.paused && <Badge>Paused</Badge>}
            </Flex>
          ) : (
            none
          )}
        </CardField>
        <CardField label="Latest run">
          {latest && latestAt ? (
            <Flex gap="2" align="center">
              <Link asChild css={linkStyle}>
                <RouterLink to={`/runs/${latest.id}`} title={utcTitle(latestAt)}>
                  {stamp(latestAt)}
                </RouterLink>
              </Link>
              <StateIcon status={runStatus(latest.status)[0]} />
            </Flex>
          ) : (
            none
          )}
        </CardField>
        <CardField label="Next run">{nextRun(j)}</CardField>
        <Box justifySelf="end" gridColumn={{ base: "1 / -1", md: "auto" }}>
          <RunBars runs={j.recentRuns} height={40} />
        </Box>
      </Grid>
    </Box>
  );
}

function jobColumns(canRun: boolean, toggle: (j: JobSummary, active: boolean) => Promise<void>, onTrigger: (name: string) => void): DataColumn<JobSummary>[] {
  return [
    {
      id: "name",
      header: "Job",
      enableSorting: true,
      accessorFn: (j) => j.name,
      cell: ({ row }) => <AppLink to={`/jobs/${encodeURIComponent(row.original.name)}`}>{row.original.name}</AppLink>,
    },
    {
      id: "schedule",
      header: "Schedule",
      cell: ({ row }) => {
        const s = row.original.schedule;
        if (!s) {
          return none;
        }
        return (
          <Flex gap="2" align="center">
            <Text as="span">{s.description}</Text>
            {s.paused && <Badge>Paused</Badge>}
          </Flex>
        );
      },
    },
    {
      id: "next",
      header: "Next run",
      enableSorting: true,
      sortUndefined: "last",
      sortDescFirst: false,
      accessorFn: (j) => (j.nextRunAt ? timestampDate(j.nextRunAt).getTime() : undefined),
      cell: ({ row }) => nextRun(row.original),
    },
    {
      id: "latest",
      header: "Latest",
      enableSorting: true,
      sortUndefined: "last",
      sortDescFirst: false,
      accessorFn: (j) => latestMs(j),
      cell: ({ row }) => {
        const r = row.original.recentRuns[0];
        return r ? <StatusBadge status={runStatus(r.status)[0]} /> : none;
      },
    },
    { id: "runs", header: "Recent runs", cell: ({ row }) => <RunBars runs={row.original.recentRuns} /> },
    {
      id: "success",
      header: "Success (30d)",
      enableSorting: true,
      sortUndefined: "last",
      sortDescFirst: false,
      accessorFn: (j) => successRate(j) ?? undefined,
      cell: ({ row }) => {
        const j = row.original;
        const rate = successRate(j);
        if (rate === null) {
          return none;
        }
        const title = `${j.succeeded} succeeded, ${j.failed} failed, ${j.cancelled} cancelled`;
        return <span title={title}>{`${Math.round(rate * 100)}% · ${j.succeeded} of ${j.succeeded + j.failed}`}</span>;
      },
    },
    {
      id: "active",
      header: "Active",
      cell: ({ row }) => (row.original.schedule ? <PauseSwitch j={row.original} canRun={canRun} toggle={toggle} /> : none),
    },
    {
      id: "trigger",
      header: "Trigger",
      cell: ({ row }) => <TriggerAction name={row.original.name} canRun={canRun} onTrigger={onTrigger} />,
    },
  ];
}
