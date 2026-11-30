import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Button, Checkbox, chakra, Field, Fieldset, HStack, Input, Wrap } from "@chakra-ui/react";
import { useState, type FormEvent } from "react";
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

// Filters live in the URL: job, status and trigger (repeated), after and
// before (local date-time strings from <input type="datetime-local">), and
// late=1 for late runs only.
type Filters = { job: string; statuses: RunStatus[]; triggers: RunTrigger[]; after: string; before: string; late: boolean };

const noFilters: Filters = { job: "", statuses: [], triggers: [], after: "", before: "", late: false };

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
  if (f.after) p.set("after", f.after);
  if (f.before) p.set("before", f.before);
  if (f.late) p.set("late", "1");
  return p;
}

function localTimestamp(v: string) {
  const ms = v ? new Date(v).getTime() : NaN;
  return Number.isNaN(ms) ? undefined : timestampFromMs(ms);
}

export function RunsPage() {
  usePageChrome({ crumbs: [{ value: "Runs" }] });
  return (
    <>
      <ListTabs current="Runs" />
      <PageHeader title="Runs" />
      <RunsBrowser />
    </>
  );
}

// filterKeys are the URL parameters RunsBrowser owns; it leaves the others
// (a job page's ?version=N) as they are.
const filterKeys = ["job", "status", "trigger", "after", "before", "late"];

// RunsBrowser is the filter form and the paged list of runs, with its filters
// in the URL. With fixedJob it shows that job's runs only: the Job field is
// hidden, a job parameter in the URL is ignored, and every request sets
// jobName.
export function RunsBrowser({ fixedJob }: { fixedJob?: string }) {
  const [params, setParams] = useSearchParams();
  const filters = { ...readFilters(params), ...(fixedJob === undefined ? {} : { job: fixedJob }) };
  const apply = (f: Filters) => {
    const next = new URLSearchParams(params);
    for (const k of filterKeys) next.delete(k);
    for (const [k, v] of toParams(fixedJob === undefined ? f : { ...f, job: "" })) next.append(k, v);
    setParams(next);
  };
  const key = params.toString();
  return (
    <>
      <FilterForm key={`form:${key}`} initial={filters} onApply={apply} hideJob={fixedJob !== undefined} />
      <RunsList key={`list:${key}`} filters={filters} showJob={fixedJob === undefined} />
    </>
  );
}

function RunsList({ filters, showJob }: { filters: Filters; showJob: boolean }) {
  const { runs } = useClients();
  const [pages, setPages] = useState<string[]>([""]);
  const pageToken = pages[pages.length - 1];
  // The key holds every input of the fetcher: a new filter or page never
  // shares a cached (or in-flight) list with the old one.
  const list = useQuery(
    `runs:${toParams(filters).toString()}:${pageToken}`,
    () =>
      runs.listRuns({
        jobName: filters.job,
        statuses: filters.statuses,
        triggers: filters.triggers,
        createdAfter: localTimestamp(filters.after),
        createdBefore: localTimestamp(filters.before),
        late: filters.late,
        pageSize: 50,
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
  return (
    <>
      {list.error && <ErrorState message={list.error} onRetry={list.reload} />}
      {list.loading && !list.data && <Loading />}
      {list.data && <RunsTable runs={list.data.runs} nowMs={Date.now()} showJob={showJob} />}
      <HStack mt="3" gap="2">
        {pages.length > 1 && (
          <Button variant="outline" onClick={() => setPages([""])}>
            Newest
          </Button>
        )}
        {list.data?.nextPageToken && (
          <Button variant="outline" onClick={() => setPages([...pages, list.data?.nextPageToken ?? ""])}>
            Older
          </Button>
        )}
      </HStack>
    </>
  );
}

function Check({ label, checked, onChange }: { label: string; checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <Checkbox.Root checked={checked} onCheckedChange={(e) => onChange(e.checked === true)}>
      <Checkbox.HiddenInput />
      <Checkbox.Control />
      <Checkbox.Label>{label}</Checkbox.Label>
    </Checkbox.Root>
  );
}

function FilterForm({ initial, onApply, hideJob }: { initial: Filters; onApply: (f: Filters) => void; hideJob: boolean }) {
  const [f, setF] = useState(initial);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    onApply(f);
  };
  const toggle = (s: RunStatus) =>
    setF((cur) => ({
      ...cur,
      statuses: cur.statuses.includes(s) ? cur.statuses.filter((x) => x !== s) : [...cur.statuses, s],
    }));
  const toggleTrigger = (t: RunTrigger) =>
    setF((cur) => ({
      ...cur,
      triggers: cur.triggers.includes(t) ? cur.triggers.filter((x) => x !== t) : [...cur.triggers, t],
    }));
  return (
    <chakra.form onSubmit={submit} aria-label="Filter runs" mb="4">
      <Wrap gap="4" align="flex-start">
        {!hideJob && (
          <Field.Root w="44">
            <Field.Label>Job</Field.Label>
            <Input value={f.job} onChange={(e) => setF({ ...f, job: e.target.value })} placeholder="any" />
          </Field.Root>
        )}
        <Fieldset.Root w="auto">
          <Fieldset.Legend>Status</Fieldset.Legend>
          <Wrap gap="3">
            {filterableRunStatuses.map((s) => (
              <Check key={s} label={runStatus(s)[0]} checked={f.statuses.includes(s)} onChange={() => toggle(s)} />
            ))}
          </Wrap>
        </Fieldset.Root>
        <Fieldset.Root w="auto">
          <Fieldset.Legend>Trigger</Fieldset.Legend>
          <Wrap gap="3">
            {filterableRunTriggers.map((t) => (
              <Check key={t} label={runTrigger(t)} checked={f.triggers.includes(t)} onChange={() => toggleTrigger(t)} />
            ))}
          </Wrap>
        </Fieldset.Root>
        <Field.Root w="56">
          <Field.Label>Created after</Field.Label>
          <Input type="datetime-local" value={f.after} onChange={(e) => setF({ ...f, after: e.target.value })} />
        </Field.Root>
        <Field.Root w="56">
          <Field.Label>Created before</Field.Label>
          <Input type="datetime-local" value={f.before} onChange={(e) => setF({ ...f, before: e.target.value })} />
        </Field.Root>
        <Check label="Late only" checked={f.late} onChange={(late) => setF({ ...f, late })} />
      </Wrap>
      <HStack mt="3" gap="2">
        <Button type="submit">Apply</Button>
        <Button type="button" variant="outline" onClick={() => onApply(noFilters)}>
          Clear
        </Button>
      </HStack>
    </chakra.form>
  );
}
