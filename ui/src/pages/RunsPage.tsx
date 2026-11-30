import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Box, Button, Flex, Text } from "@chakra-ui/react";
import { useState } from "react";
import { useSearchParams } from "react-router";

import { RunStatus, RunTrigger } from "../gen/ajs/v1/run_pb";
import { useClients } from "../useSession";
import { filterableRunStatuses, filterableRunTriggers, isTerminal, runStatus, runTrigger } from "../status";
import { usePageChrome } from "../shell/pageChrome";
import { ListTabs } from "../ui/ListTabs";
import { PageHeader } from "../ui/PageHeader";
import { ErrorState, Loading } from "../ui/States";
import { useQuery } from "../useQuery";
import { RunsTable } from "./RunsTable";
import { RunsToolbar } from "./RunsToolbar";
import { ranges, type Filters } from "./runsFilters";

function readFilters(params: URLSearchParams): Filters {
  const valid = new Set<number>(filterableRunStatuses);
  const validTriggers = new Set<number>(filterableRunTriggers);
  return {
    job: params.get("job") ?? "",
    statuses: params
      .getAll("status")
      .map((s) => RunStatus[s.toUpperCase() as keyof typeof RunStatus])
      .filter((s): s is RunStatus => valid.has(s)),
    triggers: params
      .getAll("trigger")
      .map((t) => RunTrigger[t.toUpperCase() as keyof typeof RunTrigger])
      .filter((t): t is RunTrigger => validTriggers.has(t)),
    range: ranges.find((r) => r.key === params.get("range"))?.key ?? "",
    after: params.get("after") ?? "",
    before: params.get("before") ?? "",
    late: params.get("late") === "1",
  };
}

function toParams(f: Filters): URLSearchParams {
  const p = new URLSearchParams();
  if (f.job) p.set("job", f.job);
  for (const s of f.statuses) p.append("status", runStatus(s)[0]);
  for (const t of f.triggers) p.append("trigger", runTrigger(t));
  if (f.range) p.set("range", f.range);
  if (f.after) p.set("after", f.after);
  if (f.before) p.set("before", f.before);
  if (f.late) p.set("late", "1");
  return p;
}

function localTimestamp(v: string) {
  const ms = v ? new Date(v).getTime() : NaN;
  return Number.isNaN(ms) ? undefined : timestampFromMs(ms);
}

// createdAfter is the lower bound of the list: a preset window counts back
// from the moment of the request, so a polled list keeps its window.
function createdAfter(f: Filters, nowMs: number) {
  const r = ranges.find((x) => x.key === f.range);
  return r ? timestampFromMs(nowMs - r.ms) : localTimestamp(f.after);
}

export function RunsPage() {
  usePageChrome({ crumbs: [{ value: "Runs" }] });
  return (
    <>
      <ListTabs current="Runs" />
      <PageHeader title="Runs" hideTitle />
      <RunsBrowser />
    </>
  );
}

// filterKeys are the URL parameters RunsBrowser owns; it leaves the others
// (a job page's ?version=N) as they are.
const filterKeys = ["job", "status", "trigger", "range", "after", "before", "late"];

const pageSizes = [25, 50, 100] as const;

// RunsBrowser is the filter toolbar and the paged list of runs, with its
// filters in the URL. With fixedJob it shows that job's runs only: the job
// search is hidden, a job parameter in the URL is ignored, and every request
// sets jobName.
export function RunsBrowser({ fixedJob }: { fixedJob?: string }) {
  const [params, setParams] = useSearchParams();
  const [pageSize, setPageSize] = useState<number>(50);
  const filters = { ...readFilters(params), ...(fixedJob === undefined ? {} : { job: fixedJob }) };
  const apply = (f: Filters) => {
    const next = new URLSearchParams(params);
    for (const k of filterKeys) next.delete(k);
    for (const [k, v] of toParams(fixedJob === undefined ? f : { ...f, job: "" })) next.append(k, v);
    setParams(next);
  };
  // The list starts over at page 1 when a filter changes, and only then: a
  // job page's own parameters (?pane, ?runs, ?version) keep the page.
  const key = toParams(filters).toString();
  return (
    <>
      <RunsToolbar filters={filters} hideJob={fixedJob !== undefined} onChange={apply} />
      <RunsList
        key={`list:${key}:${pageSize}`}
        filters={filters}
        showJob={fixedJob === undefined}
        pageSize={pageSize}
        onPageSize={setPageSize}
      />
    </>
  );
}

function RunsList({
  filters,
  showJob,
  pageSize,
  onPageSize,
}: {
  filters: Filters;
  showJob: boolean;
  pageSize: number;
  onPageSize: (n: number) => void;
}) {
  const { runs } = useClients();
  const [pages, setPages] = useState<string[]>([""]);
  const pageToken = pages[pages.length - 1];
  // The key holds every input of the fetcher: a new filter or page never
  // shares a cached (or in-flight) list with the old one.
  const list = useQuery(
    `runs:${toParams(filters).toString()}:${pageSize}:${pageToken}`,
    () =>
      runs.listRuns({
        jobName: filters.job,
        statuses: filters.statuses,
        triggers: filters.triggers,
        createdAfter: createdAfter(filters, Date.now()),
        createdBefore: localTimestamp(filters.before),
        late: filters.late,
        pageSize,
        pageToken,
      }),
    // Only the newest page is refreshed live: every 5 s while a shown run is
    // not finished, every 30 s otherwise.
    {
      pollMs: (data) => {
        if (pages.length > 1) return null;
        return data?.runs.some((r) => !isTerminal(r.status)) ? 5000 : 30_000;
      },
    },
  );
  const next = list.data?.nextPageToken ?? "";
  const count = list.data?.runs.length ?? 0;
  return (
    <>
      {list.error && <ErrorState message={list.error} onRetry={list.reload} />}
      {list.loading && !list.data && <Loading />}
      {list.data && (
        <>
          <Flex align="center" gap="3" mb="2" fontSize="13px" color="fg.muted">
            <Text as="span">
              {count}
              {next ? "+" : ""} runs
            </Text>
            {pages.length === 1 && (
              <Flex as="span" align="center" gap="1.5" title="Refreshing automatically">
                <Box
                  aria-hidden
                  boxSize="2"
                  rounded="full"
                  bg="state.succeeded.solid"
                  animation="pulse 2s ease-in-out infinite"
                />
                Live
              </Flex>
            )}
          </Flex>
          <RunsTable runs={list.data.runs} nowMs={Date.now()} showJob={showJob} />
        </>
      )}
      <Flex mt="3" gap="2" align="center" wrap="wrap" fontSize="13px">
        <Button size="xs" variant="outline" disabled={pages.length === 1} onClick={() => setPages(pages.slice(0, -1))}>
          ‹ Newer
        </Button>
        <Button size="xs" variant="outline" disabled={!next} onClick={() => setPages([...pages, next])}>
          Older ›
        </Button>
        <Text as="span" color="fg.muted">
          Page {pages.length}
        </Text>
        <Box ms="auto" as="label" display="flex" alignItems="center" gap="2" color="fg.muted">
          Rows per page
          <select
            aria-label="Rows per page"
            value={pageSize}
            onChange={(e) => onPageSize(Number(e.target.value))}
            style={{
              height: "28px",
              padding: "0 6px",
              borderRadius: "6px",
              border: "1px solid var(--chakra-colors-card-border)",
              background: "var(--chakra-colors-card-bg)",
              color: "inherit",
            }}
          >
            {pageSizes.map((n) => (
              <option key={n} value={n}>
                {n}
              </option>
            ))}
          </select>
        </Box>
      </Flex>
    </>
  );
}
