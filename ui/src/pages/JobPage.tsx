import { Alert, Button, Heading, List, SimpleGrid, Text } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useParams, useSearchParams } from "react-router";

import { errorMessage } from "../api";
import { formatInZone, formatTime } from "../format";
import type { JobVersion } from "../gen/ajs/v1/job_pb";
import type { JobSchedule } from "../gen/ajs/v1/schedule_pb";
import { GraphView } from "../GraphView";
import { useClients } from "../useSession";
import { graphOf, parseSpec, scheduleOf } from "../spec";
import { linkStyle } from "../theme";
import { useQuery } from "../useQuery";
import { AppLink } from "../ui/AppLink";
import { Crumbs } from "../ui/Crumbs";
import { PageHeader } from "../ui/PageHeader";
import { Facts, Section } from "../ui/Section";
import { ErrorState, Loading } from "../ui/States";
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
      <Crumbs items={[{ label: "Jobs", to: "/jobs" }]} />
      <PageHeader title={name}>{spec?.description && <Text mt="2">{spec.description}</Text>}</PageHeader>
      {version.error && <ErrorState message={version.error} />}

      <SimpleGrid columns={{ base: 1, md: 2 }} gap="4">
        <Section title="Versions">
          <VersionList
            key={name}
            name={name}
            selected={v?.version}
            onSelect={(n) => setParams({ version: String(n) })}
          />
        </Section>

        <Section title={v ? `Version ${v.version}` : "Version"}>
          {version.loading && !v && <Loading />}
          {v && (
            <Facts
              items={[
                ["Schedule", schedule ?? "manual"],
                ["Code", <Text as="span" fontFamily="mono">{v.codeRef}</Text>],
                ["Spec digest", <Text as="span" fontFamily="mono">{v.specDigest.slice(0, 16)}</Text>],
                ["Deployed", formatTime(v.createdAt)],
              ]}
            />
          )}
        </Section>
      </SimpleGrid>

      {current.data && <ScheduleSection schedule={current.data} />}

      <Section title="Graph">
        {v && !spec && (
          <Text color="fg.muted">The graph is unavailable: this version's spec could not be read.</Text>
        )}
        {graph && <GraphView graph={graph} />}
      </Section>

      <Section title="Recent runs">
        {recent.error && <ErrorState message={recent.error} />}
        {recent.data && <RunsTable runs={recent.data.runs} nowMs={Date.now()} showJob={false} />}
        <Text mt="3">
          <AppLink to={`/runs?job=${encodeURIComponent(name)}`}>All runs of {name}</AppLink>
        </Text>
      </Section>
    </>
  );
}

// ScheduleSection shows the job's current schedule: its rule, the next
// runs in the schedule's own time zone, and the calendar's coverage warning.
function ScheduleSection({ schedule }: { schedule: JobSchedule }) {
  return (
    <Section title="Schedule">
      <Text>{schedule.description}</Text>
      {schedule.paused && (
        <Text color="fg.muted">Paused{schedule.pauseNote ? `: ${schedule.pauseNote}` : ""}</Text>
      )}
      {schedule.coverageWarning && (
        <Alert.Root status="warning" role="alert" my="2">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{schedule.coverageWarning}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      )}
      {schedule.nextRunTimesUnavailable ? (
        <Text color="fg.muted">Next runs unavailable: the scheduler could not be asked.</Text>
      ) : schedule.nextRunTimes.length === 0 ? (
        <Text color="fg.muted">No runs in the next 13 months.</Text>
      ) : (
        <>
          <Heading as="h3" size="sm" mt="2" mb="1">
            Next runs ({schedule.timezone})
          </Heading>
          <List.Root ps="5">
            {schedule.nextRunTimes.map((t, i) => (
              <List.Item key={i}>{formatInZone(t, schedule.timezone)}</List.Item>
            ))}
          </List.Root>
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
      {state.error && <ErrorState message={state.error} />}
      <List.Root listStyle="none" gap="1">
        {state.versions.map((ver) => (
          <List.Item key={ver.version}>
            <Button
              type="button"
              variant="plain"
              size="sm"
              px="0"
              // The selected version is the current one, in bold body text;
              // the others look like links.
              css={ver.version === selected ? { color: "fg", fontWeight: "bold" } : { ...linkStyle, fontWeight: "normal" }}
              aria-current={ver.version === selected ? "true" : undefined}
              onClick={() => onSelect(ver.version)}
            >
              v{ver.version}
            </Button>{" "}
            <Text as="span" color="fg.muted">
              {formatTime(ver.createdAt)}
            </Text>
          </List.Item>
        ))}
      </List.Root>
      {state.loading && <Loading />}
      {state.next && !state.loading && (
        <Button size="sm" variant="outline" mt="2" onClick={() => void load(state.next)}>
          Older versions
        </Button>
      )}
    </>
  );
}
