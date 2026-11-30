import { Button, Field, Input, Text } from "@chakra-ui/react";
import { useCallback, useEffect, useMemo, useState } from "react";

import { errorMessage } from "../api";
import { formatTime, none } from "../format";
import type { Job } from "../gen/ajs/v1/job_pb";
import { useClients } from "../useSession";
import { parseSpec, scheduleOf } from "../spec";
import { runStatus } from "../status";
import { AppLink } from "../ui/AppLink";
import { DataTable, type DataColumn } from "../ui/DataTable";
import { PageHeader } from "../ui/PageHeader";
import { ErrorState, Loading } from "../ui/States";
import { StatusBadge } from "../ui/StatusBadge";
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
  const columns = useMemo(() => jobColumns(), []);

  return (
    <>
      <PageHeader title="Jobs" />
      <Field.Root maxW="sm" mb="4">
        <Field.Label>Search</Field.Label>
        <Input type="search" value={search} onChange={(e) => setSearch(e.target.value)} placeholder="Job name" />
      </Field.Root>
      {page.error && <ErrorState message={page.error} onRetry={() => void load("")} />}
      {page.loading && page.jobs.length === 0 ? (
        <Loading />
      ) : (
        <DataTable
          columns={columns}
          data={shown}
          caption="Jobs"
          empty={q ? "No job matches." : "No jobs deployed yet."}
          getRowId={(j) => j.name}
        />
      )}
      {page.loading && page.jobs.length > 0 && <Loading />}
      {page.next && !page.loading && (
        <Button mt="3" variant="outline" onClick={() => void load(page.next)}>
          Load more
        </Button>
      )}
    </>
  );
}

function jobColumns(): DataColumn<Job>[] {
  return [
    {
      id: "job",
      header: "Job",
      cell: ({ row }) => <AppLink to={`/jobs/${encodeURIComponent(row.original.name)}`}>{row.original.name}</AppLink>,
    },
    { id: "version", header: "Latest version", cell: ({ row }) => `v${row.original.latestVersion}` },
    { id: "last", header: "Last run", cell: ({ row }) => <LastRun job={row.original} /> },
    { id: "schedule", header: "Schedule", cell: ({ row }) => <ScheduleCell job={row.original} /> },
    { id: "updated", header: "Updated", cell: ({ row }) => formatTime(row.original.updatedAt) },
  ];
}

// useJobInfo loads a job's schedule and latest run; the Last run and Schedule
// cells share one query.
function useJobInfo(job: Job) {
  const { jobs, runs } = useClients();
  return useQuery(`job-row:${job.name}:${job.latestVersion}`, async () => {
    const [v, r] = await Promise.all([
      jobs.getJobVersion({ jobName: job.name, version: 0 }),
      runs.listRuns({ jobName: job.name, pageSize: 1 }),
    ]);
    return { schedule: scheduleOf(parseSpec(v.version?.spec)), last: r.runs[0] };
  });
}

function LastRun({ job }: { job: Job }) {
  const info = useJobInfo(job);
  const last = info.data?.last;
  if (last) {
    return (
      <AppLink to={`/runs/${last.id}`}>
        <StatusBadge status={runStatus(last.status)[0]} />
      </AppLink>
    );
  }
  return <Text color="fg.muted">{info.loading ? "…" : info.error ? "unavailable" : "never run"}</Text>;
}

function ScheduleCell({ job }: { job: Job }) {
  const info = useJobInfo(job);
  if (!info.data) {
    return none;
  }
  return info.data.schedule ?? <Text as="span" color="fg.muted">manual</Text>;
}
