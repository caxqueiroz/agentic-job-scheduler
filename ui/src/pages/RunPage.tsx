import { useCallback, useMemo, useState, type ReactNode } from "react";
import { Link, useParams } from "react-router";

import { errorMessage, hasScope } from "../api";
import { Approvals } from "../Approvals";
import { Badge, ErrorBox, Facts, JsonView, Loading, Section } from "../components";
import { EventWaits } from "../EventWaits";
import { FailureView } from "../FailureView";
import { durationBetween, formatCost, formatTime, formatTokens, hasUsage, lateText, none, sumUsage } from "../format";
import { GraphView } from "../GraphView";
import { ApprovalStatus, RunStatus, type TaskRun } from "../gen/ajs/v1/run_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { redactText } from "../redact";
import { useClients, useSession } from "../useSession";
import { graphOf, parseSpec } from "../spec";
import {
  canCancel,
  completionOf,
  isTerminal,
  pollWhileRunning,
  runPollMs,
  runStatus,
  runTrigger,
  summarizeTasks,
  summaryLabel,
  waitKind,
  type Tone,
} from "../status";
import { TimelineView } from "../TimelineView";
import { useQuery } from "../useQuery";

export function RunPage() {
  const id = useParams().id ?? "";
  const { runs, jobs } = useClients();
  const { session } = useSession();
  const res = useQuery(`run:${id}`, () => runs.getRun({ runId: id }), { pollMs: pollWhileRunning });
  const run = res.data?.run;
  const taskRuns = useMemo(() => res.data?.taskRuns ?? [], [res.data]);

  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const graph = useMemo(() => {
    const spec = parseSpec(version.data?.version?.spec);
    return spec ? graphOf(spec) : null;
  }, [version.data]);

  // Fan-out instances ("task[0]", "task[1]", ...) roll up to their spec task.
  const summaries = useMemo(() => summarizeTasks(taskRuns), [taskRuns]);
  const runState = res.data?.run?.status;
  const approvalList = useMemo(() => res.data?.approvals ?? [], [res.data]);
  const eventWaits = useMemo(() => res.data?.eventWaits ?? [], [res.data]);
  const statusOf = useCallback(
    (taskId: string): [string, Tone] =>
      waitKind(
        summaryLabel(
          summaries.get(taskId),
          graph?.tasks.find((t) => t.id === taskId)?.fanOut ?? false,
          completionOf(taskId, graph?.edges ?? [], summaries, runState),
        ),
        taskId,
        approvalList,
        eventWaits,
      ),
    [summaries, graph, runState, approvalList, eventWaits],
  );
  // The graph links to spec tasks, the timeline to the instance of a fan-out
  // ("task[2]"); the task page resolves both to the spec task.
  const linkFor = useCallback((rowId: string) => `/runs/${id}/tasks/${encodeURIComponent(rowId)}`, [id]);

  const [cancelError, setCancelError] = useState<string | null>(null);
  const [cancelling, setCancelling] = useState(false);
  const cancel = async () => {
    if (!window.confirm("Cancel this run?")) {
      return;
    }
    setCancelling(true);
    setCancelError(null);
    try {
      await runs.cancelRun({ runId: id });
      res.reload();
    } catch (err) {
      setCancelError(errorMessage(err));
    } finally {
      setCancelling(false);
    }
  };

  if (!run) {
    return (
      <>
        <h1>Run</h1>
        <ErrorBox message={res.error} />
        <Loading show={res.loading} />
      </>
    );
  }

  const [label, tone] = runStatus(run.status);
  const scopes = session?.scopes ?? [];
  const mayRun = hasScope(scopes, Scope.RUN);
  const mayCancel = canCancel(run.status) && mayRun;
  const failed = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const approvals = res.data?.approvals ?? [];
  const waiting = approvals.filter((a) => a.status === ApprovalStatus.WAITING).length;
  const usage = res.data?.usage;
  const nowMs = Date.now();
  const late = lateText(run, nowMs);
  return (
    <>
      <p className="crumbs">
        <Link to="/runs">Runs</Link> /
      </p>
      <div className="title-row">
        <h1>
          Run <span className="mono">{run.id.slice(0, 8)}</span> <Badge label={label} tone={tone} />
          {late && (
            <>
              {" "}
              <Badge label={late} tone="warn" />
            </>
          )}
        </h1>
        <div className="actions">
          {mayCancel && (
            <button type="button" className="danger" onClick={() => void cancel()} disabled={cancelling}>
              Cancel run
            </button>
          )}
        </div>
      </div>
      {!isTerminal(run.status) && <p className="muted live">Live: refreshing every {runPollMs / 1000}s.</p>}
      <ErrorBox message={cancelError ?? res.error} />
      {failed ? (
        <FailureView runId={run.id} mayRetry={mayRun} approvals={approvalList} eventWaits={eventWaits} />
      ) : (
        run.error && (
          <p className="error" role="alert">
            {redactText(run.error)}
          </p>
        )
      )}

      <Section title="Summary">
        <Facts
          items={[
            [
              "Job",
              <Link to={`/jobs/${encodeURIComponent(run.jobName)}?version=${run.jobVersion}`}>
                {run.jobName} v{run.jobVersion}
              </Link>,
            ],
            ["Created", formatTime(run.createdAt)],
            ["Started", formatTime(run.startedAt)],
            ["Finished", formatTime(run.finishedAt)],
            ["Duration", durationBetween(run.startedAt, run.finishedAt, nowMs)],
            ["Cancel requested", run.cancelRequestedAt ? formatTime(run.cancelRequestedAt) : none],
            ["Trigger", runTrigger(run.trigger)],
            ["Total cost", formatCost(usage) ?? "none recorded"],
            ["Tokens", formatTokens(usage) ?? none],
            ["Approvals", approvals.length === 0 ? none : waiting > 0 ? `${waiting} waiting` : `${approvals.length} decided`],
            ["Workflow", <span className="mono">{run.workflowId}</span>],
            ...(run.retryOfRunId
              ? ([
                  [
                    "Retry of",
                    <>
                      <Link to={`/runs/${run.retryOfRunId}`} className="mono">
                        {run.retryOfRunId.slice(0, 8)}
                      </Link>
                      {run.retryFromTaskId && (
                        <>
                          {" "}
                          from task <span className="mono">{run.retryFromTaskId}</span>
                        </>
                      )}
                    </>,
                  ],
                ] as [string, ReactNode][])
              : []),
          ]}
        />
      </Section>

      {approvals.length > 0 && (
        <Section title="Approvals">
          <Approvals runId={run.id} approvals={approvals} canDecide={hasScope(scopes, Scope.APPROVE)} onDecided={res.reload} />
        </Section>
      )}

      {eventWaits.length > 0 && (
        <Section title="Events">
          <EventWaits waits={eventWaits} runId={run.id} />
        </Section>
      )}

      <Section title="Graph">
        {graph ? (
          <GraphView graph={graph} statusOf={statusOf} linkFor={linkFor} />
        ) : (
          <p className="muted">{version.loading ? "Loading…" : "The graph is unavailable for this version."}</p>
        )}
      </Section>

      <Section title="Timeline">
        <TimelineView taskRuns={taskRuns} nowMs={nowMs} linkFor={linkFor} approvals={approvalList} eventWaits={eventWaits} />
      </Section>

      <Section title="Cost by task">
        <TaskCosts taskRuns={taskRuns} linkFor={linkFor} />
      </Section>

      <Section title="Inputs">
        <JsonView value={run.inputs} />
      </Section>
    </>
  );
}

// TaskCosts lists the token use and cost of each task row that recorded
// any, summed over its attempts (failed ones included, like the run total).
function TaskCosts({ taskRuns, linkFor }: { taskRuns: readonly TaskRun[]; linkFor: (rowId: string) => string }) {
  const rows = new Map<string, TaskRun[]>();
  for (const tr of taskRuns) {
    if (hasUsage(tr.usage)) rows.set(tr.taskId, [...(rows.get(tr.taskId) ?? []), tr]);
  }
  if (rows.size === 0) {
    return <p className="muted">No task recorded token use or cost.</p>;
  }
  return (
    <table className="table">
      <thead>
        <tr>
          <th>Task</th>
          <th>Model</th>
          <th>Tokens</th>
          <th>Cost</th>
        </tr>
      </thead>
      <tbody>
        {[...rows].map(([rowId, attempts]) => {
          const total = sumUsage(attempts.map((a) => a.usage));
          const models = [...new Set(attempts.map((a) => [a.provider, a.model].filter(Boolean).join(" ")).filter(Boolean))];
          return (
            <tr key={rowId}>
              <td data-label="Task">
                <Link to={linkFor(rowId)} className="mono">
                  {rowId}
                </Link>
              </td>
              <td data-label="Model">{models.join(", ") || none}</td>
              <td data-label="Tokens">{formatTokens(total) ?? none}</td>
              <td data-label="Cost">{formatCost(total) ?? none}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
