import { Box, Table, Tabs, Text } from "@chakra-ui/react";
import { useNavigate, useSearchParams } from "react-router";

import { hasScope } from "../../api";
import { Approvals } from "../../Approvals";
import { EventWaits } from "../../EventWaits";
import { FailureView } from "../../FailureView";
import { durationBetween, none } from "../../format";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { redactText } from "../../redact";
import { tableHead } from "../../theme";
import { latestAttempts } from "../../status";
import { AppLink } from "../../ui/AppLink";
import { EmptyState, ErrorState } from "../../ui/States";
import { StatusBadge } from "../../ui/StatusBadge";
import { When } from "../../ui/When";
import { useSession } from "../../useSession";
import { DetailsView } from "./DetailsView";
import { RunHeader } from "./RunHeader";
import { useRowState, useRunContext, type RunContext } from "./runContext";

// The tabs of the run's pane; the first is the default. ?tab picks one.
const tabs = [
  { id: "task-runs", label: "Task runs" },
  { id: "events", label: "Events" },
  { id: "details", label: "Details" },
] as const;

// RunOverview is the right pane with no task open: the header, for a failed
// run the "Why it failed" card, and the tabs.
export function RunOverview() {
  const ctx = useRunContext();
  const { run, approvals, eventWaits } = ctx;
  const { session } = useSession();
  const [params, setParams] = useSearchParams();
  const tab = tabs.find((t) => t.id === params.get("tab"))?.id ?? tabs[0].id;
  const failed = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const select = (next: string) =>
    setParams(
      (p) => {
        const q = new URLSearchParams(p);
        if (next === tabs[0].id) q.delete("tab");
        else q.set("tab", next);
        return q;
      },
      { replace: true },
    );
  return (
    <>
      <RunHeader run={run} reload={ctx.reload} />
      {failed ? (
        <FailureView
          runId={run.id}
          mayRetry={hasScope(session?.scopes ?? [], Scope.RUN)}
          showRetryRun={false}
          taskHref={ctx.taskHref}
          approvals={approvals}
          eventWaits={eventWaits}
        />
      ) : (
        run.error && <ErrorState message={redactText(run.error)} />
      )}
      <Tabs.Root value={tab} onValueChange={(e) => select(e.value)} lazyMount unmountOnExit size="sm">
        <Tabs.List overflowX="auto" overflowY="hidden">
          {tabs.map((t) => (
            <Tabs.Trigger key={t.id} value={t.id}>
              {t.label}
            </Tabs.Trigger>
          ))}
        </Tabs.List>
        <Tabs.Content value="task-runs">
          <TaskRunsTable ctx={ctx} />
        </Tabs.Content>
        <Tabs.Content value="events">
          <EventsTab ctx={ctx} />
        </Tabs.Content>
        <Tabs.Content value="details">
          <DetailsView />
        </Tabs.Content>
      </Tabs.Root>
    </>
  );
}

// Numbers are right-aligned, as in DataTable.
const numeric = new Set(["Duration", "Attempt"]);

// TaskRunsTable lists each task row's latest attempt, in start order. A row
// click opens the task.
function TaskRunsTable({ ctx }: { ctx: RunContext }) {
  const navigate = useNavigate();
  const stateOf = useRowState(ctx);
  const nowMs = Date.now();
  const rows = [...latestAttempts(ctx.taskRuns).values()].sort(
    (a, b) => Number(a.startedAt?.seconds ?? 0n) - Number(b.startedAt?.seconds ?? 0n) || a.taskId.localeCompare(b.taskId),
  );
  if (rows.length === 0) {
    return <EmptyState>No task has started yet.</EmptyState>;
  }
  return (
    <Box overflowX="auto">
      <Table.Root size="sm" aria-label="Task runs" fontSize="13px" interactive>
        <Table.Header>
          <Table.Row>
            {["Task ID", "State", "Start", "End", "Duration", "Attempt", "Model"].map((h) => (
              <Table.ColumnHeader key={h} {...tableHead} textAlign={numeric.has(h) ? "right" : undefined}>
                {h}
              </Table.ColumnHeader>
            ))}
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {rows.map((tr) => {
            const href = ctx.taskHref(tr.taskId);
            const [label] = stateOf(tr);
            return (
              <Table.Row
                key={tr.taskId}
                cursor="pointer"
                h="40px"
                onClick={(e) => {
                  // The Task ID link navigates itself (and opens new tabs).
                  if ((e.target as Element).closest("a") || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
                  navigate(href);
                }}
              >
                <Table.Cell maxW="14rem" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" title={tr.taskId}>
                  <AppLink to={href} mono>
                    {tr.taskId}
                  </AppLink>
                </Table.Cell>
                <Table.Cell>
                  <StatusBadge status={label} />
                </Table.Cell>
                <Table.Cell whiteSpace="nowrap">
                  <When at={tr.startedAt} />
                </Table.Cell>
                <Table.Cell whiteSpace="nowrap">
                  <When at={tr.finishedAt} />
                </Table.Cell>
                <Table.Cell textAlign="right">{durationBetween(tr.startedAt, tr.finishedAt, nowMs)}</Table.Cell>
                <Table.Cell textAlign="right">{tr.attempt}</Table.Cell>
                <Table.Cell>{[tr.provider, tr.model].filter(Boolean).join(" ") || none}</Table.Cell>
              </Table.Row>
            );
          })}
        </Table.Body>
      </Table.Root>
    </Box>
  );
}

// EventsTab shows the run's approvals (with Approve and Reject for a token
// with the approve scope) and its event waits.
function EventsTab({ ctx }: { ctx: RunContext }) {
  const { session } = useSession();
  const { run, approvals, eventWaits, reload } = ctx;
  if (approvals.length === 0 && eventWaits.length === 0) {
    return <EmptyState>This run has no approvals or event waits.</EmptyState>;
  }
  return (
    <>
      {approvals.length > 0 && (
        <Box as="section" aria-label="Approvals" mb="4">
          <Approvals
            runId={run.id}
            approvals={approvals}
            canDecide={hasScope(session?.scopes ?? [], Scope.APPROVE)}
            onDecided={reload}
            taskHref={ctx.taskHref}
          />
        </Box>
      )}
      {eventWaits.length > 0 && (
        <Box as="section" aria-label="Event waits">
          <Text fontSize="12px" fontWeight="semibold" color="fg.muted" mb="2">
            Event waits
          </Text>
          <EventWaits waits={eventWaits} taskHref={ctx.taskHref} />
        </Box>
      )}
    </>
  );
}
