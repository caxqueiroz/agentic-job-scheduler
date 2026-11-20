import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router";

import { errorMessage } from "../api";
import { Badge, ErrorBox, Loading } from "../components";
import { formatTime, none } from "../format";
import type { Job } from "../gen/ajs/v1/job_pb";
import { useClients } from "../useSession";
import { parseSpec, scheduleOf } from "../spec";
import { runStatus } from "../status";
import { useQuery } from "../useQuery";

type Page = { jobs: Job[]; next: string; loading: boolean; error: string | null };

export function JobsPage() {
  const { jobs } = useClients();
  const [page, setPage] = useState<Page>({ jobs: [], next: "", loading: true, error: null });
  const [search, setSearch] = useState("");

  const load = useCallback(
    async (pageToken: string) => {
      setPage((p) => ({ ...p, loading: true, error: null }));
      try {
        const res = await jobs.listJobs({ pageToken, pageSize: 100 });
        setPage((p) => ({
          jobs: pageToken ? [...p.jobs, ...res.jobs] : res.jobs,
          next: res.nextPageToken,
          loading: false,
          error: null,
        }));
      } catch (err) {
        setPage((p) => ({ ...p, loading: false, error: errorMessage(err) }));
      }
    },
    [jobs],
  );
  useEffect(() => {
    void load("");
  }, [load]);

  const q = search.trim().toLowerCase();
  const shown = q ? page.jobs.filter((j) => j.name.toLowerCase().includes(q)) : page.jobs;

  return (
    <>
      <h1>Jobs</h1>
      <label className="search">
        Search
        <input type="search" value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Job name" />
      </label>
      <ErrorBox message={page.error} />
      {shown.length > 0 ? (
        <table className="table">
          <thead>
            <tr>
              <th>Job</th>
              <th>Latest version</th>
              <th>Last run</th>
              <th>Schedule</th>
              <th>Updated</th>
            </tr>
          </thead>
          <tbody>
            {shown.map((j) => (
              <JobRow key={j.name} job={j} />
            ))}
          </tbody>
        </table>
      ) : (
        !page.loading && <p className="muted">{q ? "No job matches." : "No jobs deployed yet."}</p>
      )}
      <Loading show={page.loading} />
      {page.next && !page.loading && (
        <button type="button" onClick={() => void load(page.next)}>
          Load more
        </button>
      )}
    </>
  );
}

function JobRow({ job }: { job: Job }) {
  const { jobs, runs } = useClients();
  const info = useQuery(`job-row:${job.name}:${job.latestVersion}`, async () => {
    const [v, r] = await Promise.all([
      jobs.getJobVersion({ jobName: job.name, version: 0 }),
      runs.listRuns({ jobName: job.name, pageSize: 1 }),
    ]);
    return { schedule: scheduleOf(parseSpec(v.version?.spec)), last: r.runs[0] };
  });
  const last = info.data?.last;
  return (
    <tr>
      <td data-label="Job">
        <Link to={`/jobs/${encodeURIComponent(job.name)}`}>{job.name}</Link>
      </td>
      <td data-label="Latest version">v{job.latestVersion}</td>
      <td data-label="Last run">
        {last ? (
          <Link to={`/runs/${last.id}`}>
            <Badge label={runStatus(last.status)[0]} tone={runStatus(last.status)[1]} />
          </Link>
        ) : (
          <span className="muted">{info.loading ? "…" : info.error ? "unavailable" : "never run"}</span>
        )}
      </td>
      <td data-label="Schedule">{info.data ? (info.data.schedule ?? <span className="muted">manual</span>) : none}</td>
      <td data-label="Updated">{formatTime(job.updatedAt)}</td>
    </tr>
  );
}
