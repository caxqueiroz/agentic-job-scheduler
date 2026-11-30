import { timestampDate, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Alert, Badge, Button, Checkbox, Field, Flex, Input, NativeSelect, Switch, Text } from "@chakra-ui/react";
import type { SortingState } from "@tanstack/react-table";
import { useEffect, useMemo, useState } from "react";

import { errorMessage, hasScope } from "../api";
import { none } from "../format";
import type { JobSummary } from "../gen/ajs/v1/insights_pb";
import { RunStatus } from "../gen/ajs/v1/run_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { filterableRunStatuses, runStatus } from "../status";
import { relativeTime, utcTitle, zoneTime } from "../time";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { usePageChrome } from "../shell/pageChrome";
import { PageHeader } from "../ui/PageHeader";
import { RunBars } from "../ui/RunBars";
import { ErrorState, Loading } from "../ui/States";
import { StatusBadge } from "../ui/StatusBadge";
import { useQuery } from "../useQuery";
import { useSearchState } from "../useSearchState";
import { useClients, useSession } from "../useSession";

const pollMs = () => 30_000;
const pageSize = 500;
const day = 24 * 3_600_000;
const defaults = { q: "", status: "", scheduled: "", sort: "name", desc: "" };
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
  const scheduled = f.scheduled === "1";
  const filterKey = `${f.q}|${status ?? ""}|${scheduled}`;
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
  const [more, setMore] = useState<{ key: string; rows: JobSummary[]; next: string | null; busy: boolean; error: string | null }>({
    key: "",
    rows: [],
    next: null,
    busy: false,
    error: null,
  });
  const extra = more.key === filterKey ? more : null;
  const loadMore = async (token: string) => {
    setMore({ key: filterKey, rows: extra?.rows ?? [], next: token, busy: true, error: null });
    try {
      const res = await request(token);
      setMore((m) => ({ key: filterKey, rows: [...(m.key === filterKey ? m.rows : []), ...res.jobs], next: res.nextPageToken, busy: false, error: null }));
    } catch (err) {
      setMore((m) => ({ ...m, busy: false, error: errorMessage(err) }));
    }
  };
  const nextToken = extra ? extra.next : (first.data?.nextPageToken ?? "");

  const rows = useMemo(() => {
    const all = [...(first.data?.jobs ?? []), ...(extra?.rows ?? [])];
    const seen = new Set<string>();
    return all.filter((j) => !seen.has(j.name) && seen.add(j.name));
  }, [first.data, extra]);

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

  const columns = useMemo(() => jobColumns(canRun, toggle), [canRun, schedules, first.reload]); // eslint-disable-line react-hooks/exhaustive-deps
  const sorting: SortingState = [{ id: f.sort, desc: f.desc === "1" }];
  usePageChrome({ crumbs: [{ label: "Page", value: "Jobs" }] });
  const filtered = f.q !== "" || status !== undefined || scheduled;

  return (
    <>
      <PageHeader title="Jobs" />
      <Flex gap="4" wrap="wrap" align="flex-end" mb="4">
        <Field.Root w="64">
          <Field.Label>Search</Field.Label>
          <Input type="search" value={text} onChange={(e) => setText(e.target.value)} placeholder="Job name" />
        </Field.Root>
        <Field.Root w="44">
          <Field.Label>Latest status</Field.Label>
          <NativeSelect.Root>
            <NativeSelect.Field value={f.status} onChange={(e) => set({ status: e.target.value })}>
              <option value="">Any</option>
              {filterableRunStatuses.map((s) => (
                <option key={s} value={runStatus(s)[0]}>
                  {runStatus(s)[0]}
                </option>
              ))}
            </NativeSelect.Field>
            <NativeSelect.Indicator />
          </NativeSelect.Root>
        </Field.Root>
        <Checkbox.Root checked={scheduled} onCheckedChange={(e) => set({ scheduled: e.checked === true ? "1" : "" })}>
          <Checkbox.HiddenInput />
          <Checkbox.Control />
          <Checkbox.Label>Scheduled only</Checkbox.Label>
        </Checkbox.Root>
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
        first.data && (
          <DataTable
            columns={columns}
            data={rows}
            caption="Jobs"
            empty={filtered ? "No job matches." : "No jobs deployed yet."}
            getRowId={(j) => j.name}
            sorting={sorting}
            onSortingChange={(s) => set({ sort: s[0]?.id ?? "name", desc: s[0]?.desc ? "1" : "" })}
          />
        )
      )}
      {extra?.error && <ErrorState message={extra.error} />}
      {extra?.busy && <Loading />}
      {nextToken && !extra?.busy && (
        <Button mt="3" variant="outline" onClick={() => void loadMore(nextToken)}>
          Load more
        </Button>
      )}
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
  return <span title={title}>{relativeTime(at, new Date())}</span>;
}

function jobColumns(canRun: boolean, toggle: (j: JobSummary, active: boolean) => Promise<void>): DataColumn<JobSummary>[] {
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
      cell: ({ row }) => {
        const j = row.original;
        if (!j.schedule) {
          return none;
        }
        const active = !j.schedule.paused;
        return (
          <Switch.Root
            checked={active}
            disabled={!canRun}
            title={canRun ? undefined : noRunScope}
            onCheckedChange={() => void toggle(j, !active)}
          >
            <Switch.HiddenInput />
            <Switch.Control />
            <Switch.Label>Active</Switch.Label>
          </Switch.Root>
        );
      },
    },
  ];
}
