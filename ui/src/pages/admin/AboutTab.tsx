import { Box, Button, Code, HStack, List, Stack, Text } from "@chakra-ui/react";
import { useRef, useState } from "react";

import { errorMessage } from "../../api";
import { none } from "../../format";
import { HealthState, type ComponentHealth, type GetSystemHealthResponse } from "../../gen/ajs/v1/insights_pb";
import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";
import { CopyButton } from "../../ui/CopyButton";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { healthLabels } from "../../ui/health";
import { StateLabel } from "../../ui/HealthTile";
import { Panel } from "../../ui/Panel";
import { ErrorState } from "../../ui/States";
import { When } from "../../ui/When";

// QueueRow is one job and its Temporal task queue. A lookup that failed has
// the reason in error and no queue.
type QueueRow = { job: string; queue?: string; error?: string };

// queuePageSize caps the jobs per page, so at most this many GetTaskQueue calls
// run at once.
const queuePageSize = 25;

type Queues = { rows: QueueRow[]; next: string };

type Latency = ComponentHealth["latency"];

const latencyText = (d: Latency): string => (d ? `${Math.round(Number(d.seconds) * 1000 + d.nanos / 1e6)} ms` : none);

const componentColumns: DataColumn<ComponentHealth>[] = [
  {
    id: "component",
    header: "Component",
    cell: ({ row: { original: c } }) => healthLabels.find(([k]) => k === c.component)?.[1] ?? c.component,
  },
  {
    id: "state",
    header: "State",
    cell: ({ row: { original: c } }) => <StateLabel state={c.state} />,
  },
  {
    id: "detail",
    header: "Detail",
    cell: ({ row: { original: c } }) => c.detail || none,
  },
  {
    id: "lastOk",
    header: "Last OK",
    cell: ({ row: { original: c } }) => <When at={c.lastOkAt} />,
  },
  {
    id: "latency",
    header: "Latency",
    meta: { align: "end" },
    cell: ({ row: { original: c } }) => latencyText(c.latency),
  },
];

// inOrder puts the components in the order the API lists them; one the server
// did not send shows as Unknown.
function inOrder(h: GetSystemHealthResponse): ComponentHealth[] {
  const byName = new Map(h.components.map((c) => [c.component, c]));
  return healthLabels.map(
    ([key]) =>
      byName.get(key) ??
      ({
        component: key,
        state: HealthState.UNKNOWN,
        detail: "",
      } as ComponentHealth),
  );
}

function HealthPanel() {
  const { insights } = useClients();
  const q = useQuery("admin:about:health", () => insights.getSystemHealth({}), {
    pollMs: () => 30_000,
  });
  return (
    <Panel title="System health" q={q}>
      {(h) => (
        <Stack gap="4">
          <HStack gap="4" fontSize="sm" color="fg.muted">
            <Text>API version {h.apiVersion}</Text>
            <Text>
              <When at={h.checkedAt} label="Checked" />
            </Text>
          </HStack>
          <DataTable columns={componentColumns} data={inOrder(h)} caption="Components" empty="No components" getRowId={(c) => c.component} />
          <WorkersLine h={h} />
        </Stack>
      )}
    </Panel>
  );
}

function WorkersLine({ h }: { h: GetSystemHealthResponse }) {
  const w = h.workers;
  if (!w || w.state === HealthState.UNKNOWN) {
    return <Text>Workers: could not check</Text>;
  }
  return (
    <Box>
      <Text>
        Workers: {w.activeJobsWithWorkers} of {w.activeJobs} active jobs have workers polling
      </Text>
      {w.jobsWithoutWorkers.length > 0 && (
        <List.Root aria-label="Jobs without workers" ps="5" mt="1" fontSize="sm" color="fg.muted">
          {w.jobsWithoutWorkers.map((n) => (
            <List.Item key={n}>{n}</List.Item>
          ))}
        </List.Root>
      )}
    </Box>
  );
}

const queueColumns: DataColumn<QueueRow>[] = [
  { id: "job", header: "Job", cell: ({ row: { original: r } }) => r.job },
  {
    id: "queue",
    header: "Task queue",
    cell: ({ row: { original: r } }) =>
      r.queue ? (
        <HStack gap="2">
          <Code>{r.queue}</Code>
          <CopyButton text={r.queue} />
        </HStack>
      ) : (
        <HStack gap="2">
          <span title={r.error}>{none}</span>
          <Text fontSize="sm" color="fg.muted">
            {r.error}
          </Text>
        </HStack>
      ),
  },
];

function QueuesPanel() {
  const { insights, workers } = useClients();
  // A page of jobs, each with its queue. A lookup that fails costs only its row.
  const page = async (token: string): Promise<Queues> => {
    const res = await insights.listJobSummaries({
      pageToken: token,
      pageSize: queuePageSize,
      recentRuns: 1,
    });
    const settled = await Promise.allSettled(res.jobs.map((j) => workers.getTaskQueue({ jobName: j.name })));
    const rows = res.jobs.map((j, i): QueueRow => {
      const r = settled[i];
      return r.status === "fulfilled" ? { job: j.name, queue: r.value.taskQueue } : { job: j.name, error: errorMessage(r.reason) };
    });
    return { rows, next: res.nextPageToken };
  };
  const first = useQuery("admin:about:queues", () => page(""));
  const [more, setMore] = useState<Queues | null>(null);
  const [busy, setBusy] = useState(false);
  const [moreError, setMoreError] = useState<string | null>(null);
  // more holds the pages after the first; it is reset when the first reloads.
  const loaded = more ? [...(first.data?.rows ?? []), ...more.rows] : (first.data?.rows ?? []);
  const next = more ? more.next : (first.data?.next ?? "");
  // generation counts reloads of the first page; an answer for an older one is
  // dropped.
  const generation = useRef(0);
  const loadMore = async () => {
    const mine = generation.current;
    setBusy(true);
    setMoreError(null);
    try {
      const p = await page(next);
      if (mine !== generation.current) return;
      setMore({ rows: [...(more?.rows ?? []), ...p.rows], next: p.next });
    } catch (e) {
      if (mine === generation.current) setMoreError(errorMessage(e));
    } finally {
      if (mine === generation.current) setBusy(false);
    }
  };
  return (
    <Panel
      title="Task queues"
      q={{
        ...first,
        reload: () => {
          generation.current += 1;
          setMore(null);
          setMoreError(null);
          setBusy(false);
          first.reload();
        },
      }}
    >
      {() => (
        <Stack gap="3" alignItems="flex-start" w="full">
          <Box w="full">
            <DataTable columns={queueColumns} data={loaded} caption="Task queues" empty="No jobs" getRowId={(r) => r.job} />
          </Box>
          {moreError && <ErrorState message={moreError} onRetry={() => void loadMore()} />}
          {next && (
            <Button variant="outline" loading={busy} onClick={() => void loadMore()}>
              Load more
            </Button>
          )}
        </Stack>
      )}
    </Panel>
  );
}

// AboutTab is the About tab of the Admin page. AdminPage renders it only for an
// admin token.
export function AboutTab() {
  return (
    <Stack gap="6">
      <HealthPanel />
      <QueuesPanel />
    </Stack>
  );
}
