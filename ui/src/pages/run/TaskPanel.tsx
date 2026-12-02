import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Box, Button, Code, Flex, Heading, HStack, IconButton, SimpleGrid, Tabs, Text } from "@chakra-ui/react";
import { useState } from "react";
import { LuRecycle, LuRotateCw, LuSend, LuTriangleAlert, LuX } from "react-icons/lu";
import { Link as RouterLink, useNavigate, useParams, useSearchParams } from "react-router";

import { errorMessage, hasScope } from "../../api";
import { Approvals } from "../../Approvals";
import { classLabel } from "../../failureClass";
import { durationBetween, formatCost, formatDuration, formatTokens, none, sumUsage } from "../../format";
import { EventWaitStatus, RunStatus, RunTrigger, TaskRunStatus, type TaskRun } from "../../gen/ajs/v1/run_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { redactText } from "../../redact";
import { kindLabel } from "../../spec";
import { SendEventDialog } from "../../SendEventDialog";
import {
  baseTaskId,
  completionOf,
  fanOutFinished,
  instanceIndex,
  isTerminal,
  latestAttempts,
  summarizeTasks,
  summaryLabel,
  taskStatus,
  waitKind,
} from "../../status";
import { TaskLogsView } from "../../TaskLogsView";
import { AppLink } from "../../ui/AppLink";
import { DataTable, type DataColumn } from "../../ui/DataTable";
import { JsonView } from "../../ui/JsonView";
import { Facts } from "../../ui/Section";
import { EmptyState, ErrorState, Loading } from "../../ui/States";
import { StatusBadge } from "../../ui/StatusBadge";
import { When } from "../../ui/When";
import { useQuery } from "../../useQuery";
import { useClients, useSession } from "../../useSession";
import { FactsRow } from "./facts";
import { needsRun } from "./RunHeader";
import { retryPendingIn, useRunContext, type RunContext } from "./runContext";

const needsApprove = "Needs a token with the approve scope";

function ms(t: Timestamp | undefined): number | null {
  return t ? timestampMs(t) : null;
}

const tabs = [
  { id: "logs", label: "Logs" },
  { id: "attempts", label: "Attempts" },
  { id: "io", label: "Inputs and outputs" },
  { id: "error", label: "Error" },
  { id: "usage", label: "Usage" },
] as const;

// TaskPanel is the right pane at /runs/:id/tasks/:taskId: Airflow's Task
// Instance view. The task row is "task" (every instance of a fan-out) or
// "task[2]" (one instance); ?attempt picks one attempt. It reads the run
// from the run page, so it makes no GetRun of its own.
export function TaskPanel() {
  const ctx = useRunContext();
  const param = useParams().taskId ?? "";
  const [search, setSearch] = useSearchParams();
  const [tab, setTab] = useState<string>("logs");
  const { run, spec } = ctx;

  // The view is per spec task. A fan-out instance id ("task[2]") shows just
  // that instance, with the spec task's settings.
  const taskId = baseTaskId(param);
  const only = instanceIndex(param);
  const n = Number.parseInt(search.get("attempt") ?? "", 10);
  const picked = Number.isInteger(n) && n > 0 ? n : 0;
  const task = spec?.tasks.find((t) => t.id === taskId);
  const edges = ctx.graph?.edges ?? [];

  const attempts = ctx.taskRuns
    .filter((tr) => baseTaskId(tr.taskId) === taskId && (only === null || instanceIndex(tr.taskId) === only))
    .sort((a, b) => (instanceIndex(a.taskId) ?? -1) - (instanceIndex(b.taskId) ?? -1) || a.attempt - b.attempt);
  const shown = picked > 0 ? attempts.filter((a) => a.attempt === picked) : attempts;
  const fanOut = task?.fanOut !== undefined || attempts.some((a) => instanceIndex(a.taskId) !== null);
  const pending = retryPendingIn(ctx);
  const summary = summarizeTasks(attempts, pending).get(taskId);
  const completion = completionOf(taskId, edges, summarizeTasks(ctx.taskRuns, pending), run.status);
  // A fan-out's total is known only once it has finished (see fanOutFinished).
  const wholeFanOut = fanOut && only === null;
  const finished = wholeFanOut ? fanOutFinished(summary, completion) : true;
  const latest = [...latestAttempts(attempts).values()];
  const nowMs = Date.now();

  // The header and facts describe the picked attempt, else the whole task.
  const one = picked > 0 && shown.length === 1 && !wholeFanOut ? shown[0] : null;
  const [taskLabel] = waitKind(summaryLabel(summary, wholeFanOut, completion), taskId, ctx.approvals, ctx.eventWaits);
  const label = one ? waitKind(taskStatus(one.status), taskId, ctx.approvals, ctx.eventWaits)[0] : taskLabel;
  // A task with no attempt has a state once the run has finished (it did not
  // run, or an upstream task failed); before that, no badge.
  const showBadge = one !== null || summary !== undefined || (wholeFanOut && finished) || isTerminal(run.status);
  const starts = shown.map((a) => ms(a.startedAt)).filter((x) => x !== null);
  const startMs = starts.length > 0 ? Math.min(...starts) : null;
  const ends = one ? [one] : latest;
  const open = one ? one.finishedAt === undefined : !finished || summary === undefined || latest.some((a) => a.finishedAt === undefined);
  const finishes = ends.map((a) => ms(a.finishedAt)).filter((x) => x !== null);
  const finishMs = !open && finishes.length > 0 ? Math.max(...finishes) : null;
  // The header's time is the shown attempt's start: the picked one, else the
  // latest attempt of a plain task or instance.
  const headAttempt = one ?? (only !== null || !fanOut ? latest[latest.length - 1] : undefined);
  const headMs = headAttempt ? ms(headAttempt.startedAt) : startMs;
  const models = [...new Set(shown.map((a) => [a.provider, a.model].filter(Boolean).join(" ")).filter(Boolean))];
  const recorded = summary?.instances.length ?? 0;
  const attemptText = one ? String(one.attempt) : latest.length > 0 ? String(Math.max(...latest.map((a) => a.attempt))) : none;

  // Logs follow new lines while their tab is open, the run goes on and an
  // attempt shown is still open.
  const logsActive = !isTerminal(run.status) && (picked > 0 ? shown : latest).some((a) => a.finishedAt === undefined);
  const pickAttempt = (a: number) =>
    setSearch(
      (p) => {
        const q = new URLSearchParams(p);
        if (a > 0) q.set("attempt", String(a));
        else q.delete("attempt");
        return q;
      },
      { replace: true },
    );

  return (
    <Box>
      <Box as="header" mb="3">
        <Flex align="flex-start" justify="space-between" gap="3">
          <Heading as="h1" fontSize="18px" fontWeight="semibold" display="flex" alignItems="center" gap="2" flexWrap="wrap" minW="0">
            <Text as="span" fontFamily="mono" truncate title={param} maxW="24rem">
              {param}
            </Text>{" "}
            <When ms={headMs} /> {showBadge && <StatusBadge status={label} />}
          </Heading>
          <IconButton asChild aria-label="Close task" title="Back to the run" size="sm" variant="ghost">
            <RouterLink to={ctx.runHref}>
              <LuX />
            </RouterLink>
          </IconButton>
        </Flex>
        {only !== null && (
          <Text fontSize="13px" mt="1">
            Instance {only} of a fan-out. <AppLink to={ctx.taskHref(taskId)}>All instances</AppLink>
          </Text>
        )}
        <TaskActions key={param} ctx={ctx} taskId={taskId} attempts={attempts} />
        <FactsRow
          items={[
            ["Kind", task ? kindLabel(task.kind) : none],
            ["Start", <When ms={startMs} />],
            ["End", <When ms={finishMs} />],
            ["Duration", startMs === null ? none : formatDuration((finishMs ?? nowMs) - startMs)],
            ["Attempt", attemptText],
            ["Model", models.join(", ") || none],
            ...(wholeFanOut
              ? [["Instances", finished ? String(recorded) : `${recorded} so far (total not known yet)`] as [string, string]]
              : []),
          ]}
        />
      </Box>

      <Tabs.Root value={tab} onValueChange={(e) => setTab(e.value)} lazyMount unmountOnExit size="sm">
        <Tabs.List overflowX="auto" overflowY="hidden">
          {tabs.map((t) => (
            <Tabs.Trigger key={t.id} value={t.id}>
              {t.label}
            </Tabs.Trigger>
          ))}
        </Tabs.List>
        <Tabs.Content value="logs">
          <Box as="section" id="logs" aria-label="Logs">
            <TaskLogsView
              runId={run.id}
              taskId={taskId}
              instance={only}
              fanOut={fanOut}
              attempts={attempts.map((a) => a.attempt)}
              attempt={picked}
              onAttemptChange={pickAttempt}
              active={logsActive}
            />
          </Box>
        </Tabs.Content>
        <Tabs.Content value="attempts">
          <Facts
            items={[
              ["Function", task?.function ? <Text as="span" fontFamily="mono">{task.function}</Text> : none],
              ["Max attempts", task?.retry?.maximumAttempts ? String(task.retry.maximumAttempts) : none],
            ]}
          />
          <Box mt="3">
            <DataTable
              columns={attemptColumns(ctx, taskId, fanOut, nowMs)}
              data={attempts}
              caption="Attempts"
              empty={wholeFanOut && finished ? "This fan-out had no items, so no attempts ran." : "This task has not started."}
              getRowId={(a) => `${a.taskId}#${a.attempt}`}
            />
          </Box>
        </Tabs.Content>
        <Tabs.Content value="io">
          <SimpleGrid columns={{ base: 1, lg: 2 }} gap="4">
            <Box>
              <Heading as="h2" fontSize="15px" fontWeight="semibold" mb="2">
                Inputs
              </Heading>
              <AttemptValues
                attempts={shown}
                fanOut={fanOut}
                valueOf={(a) => a.inputs}
                empty={(a) => (a.status === TaskRunStatus.SKIPPED ? "Skipped, so it had no inputs." : "No inputs recorded.")}
              />
            </Box>
            <Box>
              <Heading as="h2" fontSize="15px" fontWeight="semibold" mb="2">
                Outputs
              </Heading>
              <AttemptValues
                attempts={shown.filter((a) => a.status === TaskRunStatus.SUCCEEDED)}
                fanOut={fanOut}
                valueOf={(a) => a.outputs}
                empty={() => "No outputs."}
                none="No attempt has succeeded yet."
              />
            </Box>
          </SimpleGrid>
        </Tabs.Content>
        <Tabs.Content value="error">
          <TaskError ctx={ctx} param={param} taskId={taskId} latest={one ? [one] : latest} fanOut={fanOut} />
        </Tabs.Content>
        <Tabs.Content value="usage">
          <TaskUsage attempts={shown} fanOut={fanOut} />
        </Tabs.Content>
      </Tabs.Root>
    </Box>
  );
}

// TaskActions are the task's actions: retry the run from this task once the
// run finished without succeeding and the task ran, decide its approval
// (with a comment), send a waited-for event. Each shows only when it applies and is disabled, with the
// reason, without its scope. The page keys it by task row, so a comment or an
// error never carries over to another task.
function TaskActions({ ctx, taskId, attempts }: { ctx: RunContext; taskId: string; attempts: readonly TaskRun[] }) {
  const { runs } = useClients();
  const { session } = useSession();
  const navigate = useNavigate();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The event name the Send event dialog was opened for, or null when closed.
  // It is kept here, not read from the wait, which ends once the event lands.
  const [sendFor, setSendFor] = useState<string | null>(null);
  const { run } = ctx;
  const scopes = session?.scopes ?? [];
  const mayRun = hasScope(scopes, Scope.RUN);
  // Any task that ran can be retried from, succeeded ones included: the
  // server reuses the outputs of every task whose upstream tasks succeeded
  // (PlanReuse). A task that never started (no row, or a skip) cannot.
  const ran = attempts.some((a) => a.startedAt !== undefined);
  const canRetry = isTerminal(run.status) && run.status !== RunStatus.SUCCEEDED && ran;
  const approvals = ctx.approvals.filter((a) => a.taskId === taskId);
  const eventWait = ctx.eventWaits.find((w) => w.taskId === taskId && w.status === EventWaitStatus.WAITING);
  if (!canRetry && approvals.length === 0 && !eventWait && sendFor === null) {
    return null;
  }

  const retry = async () => {
    setBusy(true);
    setError(null);
    try {
      // A fan-out instance retries its whole spec task.
      const out = await runs.retryRun({ runId: run.id, fromTaskId: taskId, trigger: RunTrigger.MANUAL });
      if (out.run) navigate(`/runs/${out.run.id}`);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Box mt="2">
      {(canRetry || eventWait) && (
        <HStack gap="2" wrap="wrap" mb="2">
          {canRetry && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => void retry()}
              disabled={!mayRun || busy}
              title={mayRun ? `Run ${taskId} and what follows again` : needsRun}
            >
              <LuRotateCw aria-hidden="true" /> Retry from this task
            </Button>
          )}
          {eventWait && (
            <Button
              size="sm"
              variant="outline"
              onClick={() => setSendFor(eventWait.name)}
              disabled={!mayRun}
              title={mayRun ? `Send the event ${eventWait.name} that ${taskId} waits for` : needsRun}
            >
              <LuSend aria-hidden="true" /> Send event
            </Button>
          )}
        </HStack>
      )}
      {approvals.length > 0 && (
        <Approvals
          runId={run.id}
          approvals={approvals}
          canDecide={hasScope(scopes, Scope.APPROVE)}
          onDecided={ctx.reload}
          linkTasks={false}
          disabledReason={needsApprove}
        />
      )}
      {error && <ErrorState message={error} />}
      <SendEventDialog
        jobName={run.jobName}
        open={sendFor !== null}
        onClose={() => setSendFor(null)}
        defaultName={sendFor ?? undefined}
        onSent={ctx.reload}
      />
    </Box>
  );
}

function attemptColumns(ctx: RunContext, taskId: string, fanOut: boolean, nowMs: number): DataColumn<TaskRun>[] {
  const instance: DataColumn<TaskRun>[] = fanOut
    ? [
        {
          id: "instance",
          header: "Instance",
          cell: ({ row: { original: a } }) => (
            <AppLink to={ctx.taskHref(a.taskId)} mono>
              {instanceIndex(a.taskId) ?? none}
            </AppLink>
          ),
        },
      ]
    : [];
  return [
    ...instance,
    {
      id: "attempt",
      header: "Attempt",
      cell: ({ row: { original: a } }) => <AppLink to={ctx.taskHref(a.taskId, a.attempt)}>{`#${a.attempt}`}</AppLink>,
    },
    {
      id: "status",
      header: "State",
      cell: ({ row: { original: a } }) => (
        <>
          <StatusBadge status={waitKind(taskStatus(a.status), taskId, ctx.approvals, ctx.eventWaits)[0]} />
          {a.reusedFromRunId && (
            <>
              {" "}
              <AppLink to={`/runs/${a.reusedFromRunId}`}>
                <span title="Outputs reused from the retried run">
                  <StatusBadge status="reused" palette="blue" icon={LuRecycle} />
                </span>
              </AppLink>
            </>
          )}
        </>
      ),
    },
    { id: "started", header: "Start", cell: ({ row }) => <When at={row.original.startedAt} /> },
    { id: "finished", header: "End", cell: ({ row }) => <When at={row.original.finishedAt} /> },
    { id: "duration", header: "Duration", cell: ({ row: { original: a } }) => durationBetween(a.startedAt, a.finishedAt, nowMs), meta: { align: "end" } },
    { id: "cost", header: "Cost", cell: ({ row }) => formatCost(row.original.usage) ?? none, meta: { align: "end" } },
    { id: "error", header: "Error", cell: ({ row: { original: a } }) => (a.error ? redactText(a.error) : none) },
  ];
}

// TaskError shows why the task failed: for a failed run, the class and the
// explanation from ExplainFailure when it names this task; and the error of
// each latest attempt.
function TaskError({ ctx, param, taskId, latest, fanOut }: { ctx: RunContext; param: string; taskId: string; latest: TaskRun[]; fanOut: boolean }) {
  const { runs } = useClients();
  const { run } = ctx;
  const failed = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const res = useQuery(`explain:${run.id}#${failed ? 1 : 0}`, async () =>
    failed ? runs.explainFailure({ runId: run.id, includeLlmSummary: true }) : null,
  );
  const e = res.data?.explanation;
  const matches = (row: string) => row === param || (param === taskId && baseTaskId(row) === taskId);
  const ft = e?.failedTask && matches(e.failedTask.taskRowId) ? e.failedTask : e?.otherFailedTasks.find((o) => matches(o.taskRowId));
  const errors = latest.filter((a) => a.error !== "");
  if (!ft && errors.length === 0) {
    if (failed && res.loading) return <Loading />;
    // The explanation could not be read: say so, not that the task has no error.
    if (res.error) return <ErrorState message={res.error} />;
    return <EmptyState>This task has no error.</EmptyState>;
  }
  return (
    <>
      {res.error && <ErrorState message={res.error} />}
      {ft && (
        <Box mb="3">
          <Text mb="1">
            <StatusBadge status={classLabel(ft.classification)} palette="red" icon={LuTriangleAlert} /> after {ft.attempts} attempt(s)
          </Text>
          {e?.failedTask === ft && <Text fontSize="13px">{redactText(e.summary)}</Text>}
        </Box>
      )}
      {errors.map((a) => (
        <Box key={a.taskId} mb="2">
          {fanOut && (
            <Text fontFamily="mono" fontSize="12px" mb="1">
              {a.taskId}
            </Text>
          )}
          <Code as="pre" display="block" p="3" overflow="auto" whiteSpace="pre-wrap" color="fg.error" fontSize="12px">
            {redactText(a.error)}
          </Code>
        </Box>
      ))}
    </>
  );
}

// TaskUsage is the task's token use and cost, in total and per attempt.
function TaskUsage({ attempts, fanOut }: { attempts: TaskRun[]; fanOut: boolean }) {
  const usage = sumUsage(attempts.map((a) => a.usage));
  const models = [...new Set(attempts.map((a) => [a.provider, a.model].filter(Boolean).join(" ")).filter(Boolean))];
  const columns: DataColumn<TaskRun>[] = [
    { id: "attempt", header: "Attempt", cell: ({ row: { original: a } }) => (fanOut ? `${a.taskId} ` : "") + `#${a.attempt}` },
    { id: "model", header: "Model", cell: ({ row: { original: a } }) => [a.provider, a.model].filter(Boolean).join(" ") || none },
    { id: "tokens", header: "Tokens", cell: ({ row }) => formatTokens(row.original.usage) ?? none, meta: { align: "end" } },
    { id: "cost", header: "Cost", cell: ({ row }) => formatCost(row.original.usage) ?? none, meta: { align: "end" } },
  ];
  return (
    <>
      <Facts
        items={[
          ["Cost", formatCost(usage) ?? "none recorded"],
          ["Tokens", formatTokens(usage) ?? none],
          ["Model", models.join(", ") || none],
        ]}
      />
      <Box mt="3">
        <DataTable columns={columns} data={attempts} caption="Usage by attempt" empty="No attempt has started yet." getRowId={(a) => `${a.taskId}#${a.attempt}`} />
      </Box>
    </>
  );
}

type AttemptValuesProps = {
  attempts: readonly TaskRun[];
  fanOut: boolean;
  valueOf: (a: TaskRun) => TaskRun["inputs"];
  empty: (a: TaskRun) => string;
  none?: string;
};

// AttemptValues shows a JSON object recorded for each attempt (its inputs or
// outputs) with secret-looking keys redacted. The API stores and returns
// inputs redacted already; JsonView redacts again on the way to the page.
function AttemptValues({ attempts, fanOut, valueOf, empty, none: nothing = "No attempt has started yet." }: AttemptValuesProps) {
  if (attempts.length === 0) {
    return <Text color="fg.muted">{nothing}</Text>;
  }
  return (
    <>
      {attempts.map((a) => {
        const v = valueOf(a);
        const name = `${fanOut ? a.taskId : "Attempt"} #${a.attempt}`;
        return (
          <Box key={`${a.taskId}#${a.attempt}`} role="group" aria-label={name} _notFirst={{ mt: "3" }}>
            <Heading as="h3" fontSize="13px" fontFamily="mono" mb="1">
              {name}
            </Heading>
            {v && Object.keys(v).length > 0 ? <JsonView value={v} /> : <Text color="fg.muted">{empty(a)}</Text>}
          </Box>
        );
      })}
    </>
  );
}
