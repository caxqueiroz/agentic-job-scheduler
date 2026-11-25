import { Code, ConnectError } from "@connectrpc/connect";
import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";

import { errorMessage } from "../api";
import { ErrorBox, Facts, Loading, Section } from "../components";
import { formatInZone, formatTime } from "../format";
import type { JobVersion } from "../gen/ajs/v1/job_pb";
import type { JobSchedule } from "../gen/ajs/v1/schedule_pb";
import { GraphView } from "../GraphView";
import { useClients } from "../useSession";
import { graphOf, parseSpec, scheduleOf } from "../spec";
import { useQuery } from "../useQuery";
import { RunsTable } from "./RunsTable";

export function JobPage() {
  const name = useParams().name ?? "";
  const [params, setParams] = useSearchParams();
  const { jobs, runs, schedules } = useClients();

  const wanted = Number(params.get("version") ?? "0") || 0;
  const version = useQuery(`version:${name}:${wanted}`, () => jobs.getJobVersion({ jobName: name, version: wanted }));
  // A job without a schedule answers not_found: there is nothing to show.
  const current = useQuery(`schedule:${name}`, () =>
    schedules.getSchedule({ jobName: name }).then(
      (r) => r.schedule ?? null,
      (err: unknown) => {
        if (ConnectError.from(err).code === Code.NotFound) return null;
        throw err;
      },
    ),
  );
  const recent = useQuery(`recent:${name}`, () => runs.listRuns({ jobName: name, pageSize: 10 }), {
    pollMs: () => 5000,
  });

  const v = version.data?.version;
  const spec = useMemo(() => parseSpec(version.data?.version?.spec), [version.data]);
  const graph = useMemo(() => (spec ? graphOf(spec) : null), [spec]);
  const schedule = scheduleOf(spec);

  return (
    <>
      <p className="crumbs">
        <Link to="/jobs">Jobs</Link> /
      </p>
      <h1>{name}</h1>
      {spec?.description && <p>{spec.description}</p>}
      <ErrorBox message={version.error} />

      <div className="grid">
        <Section title="Versions">
          <VersionList
            key={name}
            name={name}
            selected={v?.version}
            onSelect={(n) => setParams({ version: String(n) })}
          />
        </Section>

        <Section title={v ? `Version ${v.version}` : "Version"}>
          <Loading show={version.loading && !v} />
          {v && (
            <Facts
              items={[
                ["Schedule", schedule ?? "manual"],
                ["Code", <span className="mono">{v.codeRef}</span>],
                ["Spec digest", <span className="mono">{v.specDigest.slice(0, 16)}</span>],
                ["Deployed", formatTime(v.createdAt)],
              ]}
            />
          )}
        </Section>
      </div>

      {current.data && <ScheduleSection schedule={current.data} />}

      <Section title="Graph">
        {v && !spec && <p className="muted">The graph is unavailable: this version's spec could not be read.</p>}
        {graph && <GraphView graph={graph} />}
      </Section>

      <Section title="Recent runs">
        <ErrorBox message={recent.error} />
        {recent.data && <RunsTable runs={recent.data.runs} nowMs={Date.now()} showJob={false} />}
        <p>
          <Link to={`/runs?job=${encodeURIComponent(name)}`}>All runs of {name}</Link>
        </p>
      </Section>
    </>
  );
}

// ScheduleSection shows the job's current schedule: its rule, the next
// runs in the schedule's own time zone, and the calendar's coverage warning.
function ScheduleSection({ schedule }: { schedule: JobSchedule }) {
  return (
    <Section title="Schedule">
      <p>{schedule.description}</p>
      {schedule.paused && <p className="muted">Paused{schedule.pauseNote ? `: ${schedule.pauseNote}` : ""}</p>}
      {schedule.coverageWarning && (
        <p className="warning" role="alert">
          {schedule.coverageWarning}
        </p>
      )}
      {schedule.nextRunTimesUnavailable ? (
        <p className="muted">Next runs unavailable: the scheduler could not be asked.</p>
      ) : schedule.nextRunTimes.length === 0 ? (
        <p className="muted">No runs in the next 13 months.</p>
      ) : (
        <>
          <h3>Next runs ({schedule.timezone})</h3>
          <ul>
            {schedule.nextRunTimes.map((t, i) => (
              <li key={i}>{formatInZone(t, schedule.timezone)}</li>
            ))}
          </ul>
        </>
      )}
    </Section>
  );
}

const versionPageSize = 50;

type VersionPages = { versions: JobVersion[]; next: string; loading: boolean; error: string | null };

// VersionList shows a job's versions, newest first, a page at a time.
function VersionList({
  name,
  selected,
  onSelect,
}: {
  name: string;
  selected: number | undefined;
  onSelect: (version: number) => void;
}) {
  const { jobs } = useClients();
  const [state, setState] = useState<VersionPages>({ versions: [], next: "", loading: true, error: null });

  const load = useCallback(
    async (pageToken: string) => {
      setState((s) => ({ ...s, loading: true, error: null }));
      try {
        const res = await jobs.listJobVersions({ jobName: name, pageSize: versionPageSize, pageToken });
        setState((s) => ({
          versions: pageToken ? [...s.versions, ...res.versions] : res.versions,
          next: res.nextPageToken,
          loading: false,
          error: null,
        }));
      } catch (err) {
        setState((s) => ({ ...s, loading: false, error: errorMessage(err) }));
      }
    },
    [jobs, name],
  );
  useEffect(() => {
    void load("");
  }, [load]);

  return (
    <>
      <ErrorBox message={state.error} />
      <ul className="versions">
        {state.versions.map((ver) => (
          <li key={ver.version}>
            <button
              type="button"
              className={ver.version === selected ? "link active" : "link"}
              aria-current={ver.version === selected ? "true" : undefined}
              onClick={() => onSelect(ver.version)}
            >
              v{ver.version}
            </button>{" "}
            <span className="muted">{formatTime(ver.createdAt)}</span>
          </li>
        ))}
      </ul>
      <Loading show={state.loading} />
      {state.next && !state.loading && (
        <button type="button" onClick={() => void load(state.next)}>
          Older versions
        </button>
      )}
    </>
  );
}
