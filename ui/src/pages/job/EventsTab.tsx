import { toJson } from "@bufbuild/protobuf";
import { timestampDate, ValueSchema, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Button, Code, Flex, HStack, Input, Text } from "@chakra-ui/react";
import { useEffect, useMemo, useRef, useState } from "react";
import { LuSend } from "react-icons/lu";
import { useParams } from "react-router";

import { errorMessage, hasScope } from "../../api";
import { none } from "../../format";
import { EventWaitStatus, type EventWait, type JobEvent } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import type { Webhook } from "../../gen/ajs/v1/webhook_pb";
import { relativeTime, utcTitle } from "../../time";
import { SendEventDialog } from "../../SendEventDialog";
import { useSearchState } from "../../useSearchState";
import { useQuery } from "../../useQuery";
import { useClients, useSession } from "../../useSession";
import { AppLink } from "../../ui/AppLink";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { JsonView } from "../../ui/JsonView";
import { Panel } from "../../ui/Panel";
import { Section } from "../../ui/Section";
import { ErrorState } from "../../ui/States";
import { When } from "../../ui/When";

const pageSize = 50;

// Ago renders an instant as relative time, with the UTC time on hover.
function Ago({ at, now }: { at: Timestamp | undefined; now: Date }) {
  if (!at) return <>{none}</>;
  const d = timestampDate(at);
  return <span title={utcTitle(d)}>{relativeTime(d, now)}</span>;
}

// useReloadOn calls reload each time version changes after the first render.
function useReloadOn(version: number, reload: () => void) {
  const seen = useRef(version);
  useEffect(() => {
    if (seen.current === version) return;
    seen.current = version;
    reload();
  }, [version, reload]);
}

// EventsTab shows the job's open event waits, its recent events, and (to
// admin tokens) its webhooks.
export function EventsTab() {
  const name = useParams().name ?? "";
  const { session } = useSession();
  const admin = hasScope(session?.scopes ?? [], Scope.ADMIN);
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const [sending, setSending] = useState(false);
  // Bumped after an event was sent, so the waits and events reload.
  const [version, setVersion] = useState(0);
  return (
    <>
      <Flex justify="flex-end" mb="3">
        <Button size="sm" colorPalette="blue" disabled={!mayRun} title={mayRun ? undefined : "Needs a token with the run scope"} onClick={() => setSending(true)}>
          <LuSend aria-hidden /> Send event
        </Button>
      </Flex>
      <SendEventDialog jobName={name} open={sending} onClose={() => setSending(false)} onSent={() => setVersion((v) => v + 1)} />
      <WaitsSection name={name} version={version} />
      <EventsSection name={name} version={version} />
      {admin ? (
        <WebhooksSection name={name} />
      ) : (
        <Section title="Webhooks">
          <Text color="fg.muted">Webhooks are shown to admin tokens only.</Text>
        </Section>
      )}
    </>
  );
}

function waitColumns(now: Date): DataColumn<EventWait>[] {
  return [
    {
      id: "run",
      header: "Run",
      cell: ({ row: { original: w } }) => (
        <AppLink to={`/runs/${w.runId}`} mono>
          {w.runId.slice(0, 8)}
        </AppLink>
      ),
    },
    { id: "task", header: "Task", cell: ({ row }) => row.original.taskId },
    { id: "event", header: "Event", cell: ({ row }) => row.original.name },
    { id: "since", header: "Since", cell: ({ row }) => <Ago at={row.original.since} now={now} /> },
    { id: "deadline", header: "Deadline", cell: ({ row }) => <Ago at={row.original.deadline} now={now} /> },
  ];
}

function WaitsSection({ name, version }: { name: string; version: number }) {
  const { runs } = useClients();
  const q = useQuery(
    `event-waits:${name}`,
    () => runs.listJobEventWaits({ jobName: name, openOnly: true, pageSize }),
    { pollMs: () => 30_000 },
  );
  useReloadOn(version, q.reload);
  return (
    <Panel title="Open event waits" q={q}>
      {(data) => (
        <>
          <WaitsTable waits={data.waits.filter((w) => w.status === EventWaitStatus.WAITING)} />
          {data.nextPageToken && (
            <Text mt="2" fontSize="sm" color="fg.muted">
              Showing the first {pageSize} open waits.
            </Text>
          )}
        </>
      )}
    </Panel>
  );
}

function WaitsTable({ waits }: { waits: EventWait[] }) {
  // Rebuilt with the data, so relative times are current at each poll.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const columns = useMemo(() => waitColumns(new Date()), [waits]);
  return (
    <DataTable
      columns={columns}
      data={waits}
      caption="Open event waits"
      empty="No open event waits."
      getRowId={(w) => `${w.runId}/${w.taskId}`}
    />
  );
}

function BodyCell({ e }: { e: JobEvent }) {
  const [open, setOpen] = useState(false);
  if (e.body === undefined) return <Text color="fg.muted">{none}</Text>;
  return (
    <>
      <Button size="xs" variant="outline" aria-expanded={open} onClick={() => setOpen(!open)}>
        {open ? "Hide body" : "Show body"}
      </Button>
      {open && <JsonView value={toJson(ValueSchema, e.body)} />}
    </>
  );
}

function eventColumns(now: Date): DataColumn<JobEvent>[] {
  return [
    { id: "received", header: "Received", cell: ({ row }) => <Ago at={row.original.receivedAt} now={now} /> },
    { id: "name", header: "Name", cell: ({ row }) => row.original.name },
    { id: "source", header: "Source", cell: ({ row }) => row.original.source || none },
    { id: "body", header: "Body", cell: ({ row }) => <BodyCell e={row.original} /> },
  ];
}

function EventsSection({ name, version }: { name: string; version: number }) {
  const { runs } = useClients();
  const [{ event: filter }, setState] = useSearchState({ event: "" });
  const first = useQuery(`events:${name}:${filter}`, () =>
    runs.listJobEvents({ jobName: name, name: filter, pageSize }),
  );
  useReloadOn(version, first.reload);
  // Pages after the first, fetched by Load more; dropped whenever the first
  // page is (re)loaded.
  const [more, setMore] = useState<{ items: JobEvent[]; token: string | null }>({ items: [], token: null });
  const [moreError, setMoreError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  // Bumped whenever the first page is reset, so a Load more answer that was
  // in flight for an older filter or before a Refresh is dropped.
  const generation = useRef(0);
  const resetMore = () => {
    generation.current++;
    setMore({ items: [], token: null });
    setMoreError(null);
    setBusy(false);
  };
  useEffect(resetMore, [first.data, filter]);
  // The input applies on Enter or blur: the server matches names exactly, so a
  // request per keystroke would only ask for partial names.
  const [draft, setDraft] = useState(filter);
  useEffect(() => setDraft(filter), [filter]);
  const apply = () => {
    if (draft !== filter) setState({ event: draft });
  };
  const refresh = () => {
    resetMore();
    first.reload();
  };

  const token = more.token ?? first.data?.nextPageToken ?? "";
  const loadMore = async () => {
    const gen = generation.current;
    setBusy(true);
    setMoreError(null);
    try {
      const res = await runs.listJobEvents({ jobName: name, name: filter, pageSize, pageToken: token });
      if (gen !== generation.current) return;
      setMore((m) => ({ items: [...m.items, ...res.events], token: res.nextPageToken }));
    } catch (err) {
      if (gen === generation.current) setMoreError(errorMessage(err));
    } finally {
      if (gen === generation.current) setBusy(false);
    }
  };

  const events = useMemo(() => [...(first.data?.events ?? []), ...more.items], [first.data, more.items]);
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const columns = useMemo(() => eventColumns(new Date()), [events]);
  return (
    <Section title="Recent events">
      <HStack mb="3" gap="2" align="center">
        <Input
          aria-label="Exact event name"
          placeholder="Exact event name"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={apply}
          onKeyDown={(e) => {
            if (e.key === "Enter") apply();
          }}
          maxW="xs"
        />
        <Button variant="outline" onClick={refresh}>
          Refresh
        </Button>
      </HStack>
      {first.error && <ErrorState message={first.error} onRetry={first.reload} />}
      {first.data && (
        <DataTable
          columns={columns}
          data={events}
          caption="Recent events"
          empty="No events."
          getRowId={(e) => e.id}
        />
      )}
      {moreError && <ErrorState message={moreError} onRetry={() => void loadMore()} />}
      {first.data && token && (
        <Button mt="3" variant="outline" loading={busy} onClick={() => void loadMore()}>
          Load more
        </Button>
      )}
    </Section>
  );
}

function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    navigator.clipboard?.writeText(text).then(
      () => setCopied(true),
      () => setCopied(false),
    );
  };
  return (
    <Button size="xs" variant="outline" aria-label={`Copy ${text}`} onClick={copy}>
      {copied ? "Copied" : "Copy"}
    </Button>
  );
}

function webhookColumns(now: Date): DataColumn<Webhook>[] {
  return [
    {
      id: "kind",
      header: "Kind",
      cell: ({ row: { original: w } }) => (w.eventName ? `Event: ${w.eventName}` : "Runs"),
    },
    {
      id: "path",
      header: "Path",
      cell: ({ row: { original: w } }) => (
        <HStack gap="2">
          <Code>{w.path}</Code>
          <CopyButton text={w.path} />
        </HStack>
      ),
    },
    { id: "created", header: "Created", cell: ({ row }) => <When at={row.original.createdAt} /> },
    { id: "lastUsed", header: "Last used", cell: ({ row }) => <Ago at={row.original.lastUsedAt} now={now} /> },
  ];
}

function WebhooksSection({ name }: { name: string }) {
  const { webhooks } = useClients();
  const q = useQuery(`webhooks:${name}`, () => webhooks.listWebhooks({ jobName: name }));
  return (
    <Panel title="Webhooks" q={q}>
      {(data) => (
        <DataTable
          columns={webhookColumns(new Date())}
          data={data.webhooks}
          caption="Webhooks"
          empty="No webhooks."
          getRowId={(w) => w.id}
        />
      )}
    </Panel>
  );
}
