import { useCallback, useMemo, useState, type ReactNode } from "react";
import { Link, useParams } from "react-router";

import { errorMessage, hasScope } from "../api";
import { Badge, ErrorBox, Facts, JsonView, Loading, NotReported, Section } from "../components";
import { FailureView } from "../FailureView";
import { durationBetween, formatTime, none } from "../format";
import { GraphView } from "../GraphView";
import { RunStatus } from "../gen/ajs/v1/run_pb";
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
  summarizeTasks,
  summaryLabel,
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
  const statusOf = useCallback(
    (taskId: string): [string, Tone] =>
      summaryLabel(
        summaries.get(taskId),
        graph?.tasks.find((t) => t.id === taskId)?.fanOut ?? false,
        completionOf(taskId, graph?.edges ?? [], summaries, runState),
      ),
    [summaries, graph, runState],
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
  const mayRun = hasScope(session?.scopes ?? [], Scope.RUN);
  const mayCancel = canCancel(run.status) && mayRun;
  const failed = run.status === RunStatus.FAILED || run.status === RunStatus.CANCELLED;
  const nowMs = Date.now();
  return (
    <>
      <p className="crumbs">
        <Link to="/runs">Runs</Link> /
      </p>
      <div className="title-row">
        <h1>
          Run <span className="mono">{run.id.slice(0, 8)}</span> <Badge label={label} tone={tone} />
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
        <FailureView runId={run.id} mayRetry={mayRun} />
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
            ["Total cost", <NotReported />],
            ["Trigger", <NotReported />],
            ["Approvals", <NotReported />],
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

      <Section title="Graph">
        {graph ? (
          <GraphView graph={graph} statusOf={statusOf} linkFor={linkFor} />
        ) : (
          <p className="muted">{version.loading ? "Loading…" : "The graph is unavailable for this version."}</p>
        )}
      </Section>

      <Section title="Timeline">
        <TimelineView taskRuns={taskRuns} nowMs={nowMs} linkFor={linkFor} />
      </Section>

      <Section title="Inputs">
        <JsonView value={run.inputs} />
      </Section>
    </>
  );
}
