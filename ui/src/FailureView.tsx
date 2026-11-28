import { useState } from "react";
import { Link, useNavigate } from "react-router";

import { errorMessage } from "./api";
import { Badge, ErrorBox, JsonView, Loading } from "./components";
import { formatTime } from "./format";
import {
  FailureClass,
  LlmSummaryStatus,
  RunTrigger,
  type Approval,
  type EventWait,
  type FailedTaskExplanation,
} from "./gen/ajs/v1/run_pb";
import { redactText } from "./redact";
import { baseTaskId, taskStatus, waitKind } from "./status";
import { useClients } from "./useSession";
import { useQuery } from "./useQuery";

// classLabel turns FailureClass.RATE_LIMIT into "rate limit".
function classLabel(c: FailureClass): string {
  return (FailureClass[c] ?? "UNSPECIFIED").toLowerCase().replace(/_/g, " ");
}

function taskLink(runId: string, rowId: string): string {
  return `/runs/${runId}/tasks/${encodeURIComponent(rowId)}`;
}

type Waits = { approvals: readonly Approval[]; eventWaits: readonly EventWait[] };

function FailedTask({ runId, ft, approvals, eventWaits }: { runId: string; ft: FailedTaskExplanation } & Waits) {
  return (
    <div className="failed-task">
      <p>
        <strong>Failed task:</strong>{" "}
        <Link to={taskLink(runId, ft.taskRowId)} className="mono">
          {ft.taskRowId}
        </Link>{" "}
        <Badge label={classLabel(ft.classification)} tone="bad" /> after {ft.attempts} attempt(s) ·{" "}
        <Link to={`${taskLink(runId, ft.taskRowId)}#logs`}>Logs</Link>
      </p>
      {ft.error && (
        <p className="error-text">
          {ft.errorType && <span className="mono">{ft.errorType}: </span>}
          {redactText(ft.error)}
        </p>
      )}
      <h3>Retry history</h3>
      <table className="table" aria-label="Retry history">
        <thead>
          <tr>
            <th>Attempt</th>
            <th>Status</th>
            <th>Finished</th>
            <th>Error</th>
          </tr>
        </thead>
        <tbody>
          {ft.history.map((a) => {
            const [label, tone] = waitKind(taskStatus(a.status), baseTaskId(a.taskId), approvals, eventWaits);
            return (
              <tr key={a.attempt}>
                <td>{a.attempt}</td>
                <td>
                  <Badge label={label} tone={tone} />
                </td>
                <td>{formatTime(a.finishedAt)}</td>
                <td className="error-text">{redactText(a.error)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      <h3>Last log lines</h3>
      {ft.lastLogs.length === 0 ? (
        <p className="muted">No log lines were recorded for the last attempt.</p>
      ) : (
        <pre className="logs" aria-label="Last log lines">
          {ft.lastLogs.map((l) => redactText(l.message)).join("\n")}
        </pre>
      )}
      <h3>Inputs</h3>
      {ft.inputs ? <JsonView value={ft.inputs} /> : <p className="muted">The task's inputs were not recorded.</p>}
    </div>
  );
}

// FailureView leads a failed or cancelled run's page: what failed, where
// and why, with the evidence and the ways to retry.
export function FailureView({
  runId,
  mayRetry,
  approvals = [],
  eventWaits = [],
}: { runId: string; mayRetry: boolean } & Partial<Waits>) {
  const { runs } = useClients();
  const navigate = useNavigate();
  const res = useQuery(`explain:${runId}`, () => runs.explainFailure({ runId, includeLlmSummary: true }));
  const [retryError, setRetryError] = useState<string | null>(null);
  const [retrying, setRetrying] = useState(false);
  const e = res.data?.explanation;

  const retry = async (fromTaskId: string) => {
    setRetrying(true);
    setRetryError(null);
    try {
      const out = await runs.retryRun({ runId, fromTaskId, trigger: RunTrigger.MANUAL });
      if (out.run) {
        navigate(`/runs/${out.run.id}`);
      }
    } catch (err) {
      setRetryError(errorMessage(err));
    } finally {
      setRetrying(false);
    }
  };

  if (!e) {
    return (
      <section className="card failure" aria-label="Failure explanation">
        <h2>Why it failed</h2>
        <ErrorBox message={res.error} />
        <Loading show={res.loading} />
      </section>
    );
  }
  const ft = e.failedTask;
  return (
    <section className="card failure" aria-label="Failure explanation">
      <h2>
        Why it failed <Badge label={classLabel(e.classification)} tone="bad" />
      </h2>
      <p className="failure-summary">{redactText(e.summary)}</p>
      {e.llmSummaryStatus === LlmSummaryStatus.OK && e.llmSummary && (
        <blockquote className="llm-summary" aria-label="Model summary">
          {redactText(e.llmSummary)} <span className="muted">(written by a language model)</span>
        </blockquote>
      )}
      {e.path.length > 1 && (
        <p>
          <strong>Path:</strong>{" "}
          {e.path.map((t, i) => (
            <span key={t}>
              {i > 0 && " → "}
              <Link to={taskLink(runId, t)} className="mono">
                {t}
              </Link>
            </span>
          ))}
        </p>
      )}
      {e.suggestedSteps.length > 0 && (
        <>
          <h3>Next steps</h3>
          <ul aria-label="Next steps">
            {e.suggestedSteps.map((s) => (
              <li key={s}>{s}</li>
            ))}
          </ul>
        </>
      )}
      {mayRetry && (
        <div className="actions">
          <button type="button" onClick={() => void retry("")} disabled={retrying}>
            Retry run
          </button>
          {ft && (
            <button
              type="button"
              onClick={() => void retry(ft.taskId)}
              disabled={retrying}
              title={`Run ${ft.taskId} and what follows again, reusing the outputs of the tasks before it`}
            >
              Retry from failed task
            </button>
          )}
        </div>
      )}
      <ErrorBox message={retryError} />
      {ft && <FailedTask runId={runId} ft={ft} approvals={approvals} eventWaits={eventWaits} />}
      {e.otherFailedTasks.length > 0 && (
        <p>
          <strong>Other failed tasks:</strong>{" "}
          {e.otherFailedTasks.map((o, i) => (
            <span key={o.taskRowId}>
              {i > 0 && ", "}
              <Link to={taskLink(runId, o.taskRowId)} className="mono">
                {o.taskRowId}
              </Link>{" "}
              ({classLabel(o.classification)})
            </span>
          ))}
        </p>
      )}
    </section>
  );
}
