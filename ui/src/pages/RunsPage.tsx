import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { useState, type FormEvent } from "react";
import { useSearchParams } from "react-router";

import { ErrorBox, Loading } from "../components";
import { RunStatus, RunTrigger } from "../gen/ajs/v1/run_pb";
import { useClients } from "../useSession";
import { filterableRunStatuses, filterableRunTriggers, runStatus, runTrigger } from "../status";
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
  const [params, setParams] = useSearchParams();
  const filters = readFilters(params);
  return (
    <>
      <h1>Runs</h1>
      <FilterForm key={`form:${params.toString()}`} initial={filters} onApply={(f) => setParams(toParams(f))} />
      <RunsList key={`list:${params.toString()}`} filters={filters} />
    </>
  );
}

function RunsList({ filters }: { filters: Filters }) {
  const { runs } = useClients();
  const [pages, setPages] = useState<string[]>([""]);
  const pageToken = pages[pages.length - 1];
  const list = useQuery(
    `runs:${pageToken}`,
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
    // Only the newest page is refreshed live.
    { pollMs: () => (pages.length === 1 ? 5000 : null) },
  );
  return (
    <>
      <ErrorBox message={list.error} />
      <Loading show={list.loading && !list.data} />
      {list.data && <RunsTable runs={list.data.runs} nowMs={Date.now()} />}
      <div className="pager">
        {pages.length > 1 && (
          <button type="button" onClick={() => setPages([""])}>
            Newest
          </button>
        )}
        {list.data?.nextPageToken && (
          <button type="button" onClick={() => setPages([...pages, list.data?.nextPageToken ?? ""])}>
            Older
          </button>
        )}
      </div>
    </>
  );
}

function FilterForm({ initial, onApply }: { initial: Filters; onApply: (f: Filters) => void }) {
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
    <form className="filters" onSubmit={submit} aria-label="Filter runs">
      <label>
        Job
        <input value={f.job} onChange={(e) => setF({ ...f, job: e.target.value })} placeholder="any" />
      </label>
      <fieldset>
        <legend>Status</legend>
        {filterableRunStatuses.map((s) => (
          <label key={s} className="check">
            <input type="checkbox" checked={f.statuses.includes(s)} onChange={() => toggle(s)} />
            {runStatus(s)[0]}
          </label>
        ))}
      </fieldset>
      <fieldset>
        <legend>Trigger</legend>
        {filterableRunTriggers.map((t) => (
          <label key={t} className="check">
            <input type="checkbox" checked={f.triggers.includes(t)} onChange={() => toggleTrigger(t)} />
            {runTrigger(t)}
          </label>
        ))}
      </fieldset>
      <label>
        Created after
        <input type="datetime-local" value={f.after} onChange={(e) => setF({ ...f, after: e.target.value })} />
      </label>
      <label>
        Created before
        <input type="datetime-local" value={f.before} onChange={(e) => setF({ ...f, before: e.target.value })} />
      </label>
      <label className="check">
        <input type="checkbox" checked={f.late} onChange={(e) => setF({ ...f, late: e.target.checked })} />
        Late only
      </label>
      <div className="actions">
        <button type="submit">Apply</button>
        <button type="button" onClick={() => onApply(noFilters)}>
          Clear
        </button>
      </div>
    </form>
  );
}
