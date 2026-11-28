import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Link, useParams } from "react-router";

import { hasScope } from "../api";
import { Approvals } from "../Approvals";
import { EventWaits } from "../EventWaits";
import { Badge, ErrorBox, Facts, JsonView, Loading, Section } from "../components";
import { durationBetween, formatCost, formatDuration, formatTime, formatTokens, none, sumUsage } from "../format";
import { Scope } from "../gen/ajs/v1/token_pb";
import { TaskRunStatus, type TaskRun } from "../gen/ajs/v1/run_pb";
import { redactText } from "../redact";
import { useClients, useSession } from "../useSession";
import { graphOf, kindLabel, parseSpec } from "../spec";
import { TaskLogsView } from "../TaskLogsView";
import {
  baseTaskId,
  completionOf,
  fanOutFinished,
  instanceIndex,
  isTerminal,
  latestAttempts,
  pollWhileRunning,
  runPollMs,
  summarizeTasks,
  summaryLabel,
  taskStatus,
  waitKind,
} from "../status";
import { useQuery } from "../useQuery";

function ms(t: Timestamp | undefined): number | null {
  return t ? timestampMs(t) : null;
}

export function TaskPage() {
  const { id = "", taskId: param = "" } = useParams();
  // The page is per spec task. A fan-out instance id ("task[2]") shows just
  // that instance, with the spec task's settings.
  const taskId = baseTaskId(param);
  const only = instanceIndex(param);
  const { runs, jobs } = useClients();
  const { session } = useSession();
  const res = useQuery(`run:${id}`, () => runs.getRun({ runId: id }), { pollMs: pollWhileRunning });
  const run = res.data?.run;
  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const spec = parseSpec(version.data?.version?.spec);
  const task = spec?.tasks.find((t) => t.id === taskId);
  const edges = spec ? graphOf(spec).edges : [];

  const attempts = (res.data?.taskRuns ?? [])
    .filter((tr) => baseTaskId(tr.taskId) === taskId && (only === null || instanceIndex(tr.taskId) === only))
    .sort(
      (a, b) =>
        (instanceIndex(a.taskId) ?? -1) - (instanceIndex(b.taskId) ?? -1) || a.attempt - b.attempt,
    );
  const fanOut = task?.fanOut !== undefined || attempts.some((a) => instanceIndex(a.taskId) !== null);
  const summary = summarizeTasks(attempts).get(taskId);
  const completion = completionOf(taskId, edges, summarizeTasks(res.data?.taskRuns ?? []), run?.status);
  // A fan-out's total is known only once it has finished (see fanOutFinished).
  const wholeFanOut = fanOut && only === null;
  const finished = wholeFanOut ? fanOutFinished(summary, completion) : true;
  const latest = [...latestAttempts(attempts).values()];
  const errors = latest.filter((a) => a.error !== "");
  const starts = attempts.map((a) => ms(a.startedAt)).filter((x) => x !== null);
  const startMs = starts.length > 0 ? Math.min(...starts) : null;
  const open = !finished || summary === undefined || latest.some((a) => a.finishedAt === undefined);
  const finishes = latest.map((a) => ms(a.finishedAt)).filter((x) => x !== null);
  const finishMs = !open && finishes.length > 0 ? Math.max(...finishes) : null;
  const nowMs = Date.now();
  const allApprovals = res.data?.approvals ?? [];
  const allEventWaits = res.data?.eventWaits ?? [];
  const [label, tone] = waitKind(summaryLabel(summary, wholeFanOut, completion), taskId, allApprovals, allEventWaits);
  const recorded = summary?.instances.length ?? 0;

  const usage = sumUsage(attempts.map((a) => a.usage));
  const models = [...new Set(attempts.map((a) => [a.provider, a.model].filter(Boolean).join(" ")).filter(Boolean))];
  const approvals = allApprovals.filter((a) => a.taskId === taskId);
  const eventWaits = allEventWaits.filter((w) => w.taskId === taskId);

  return (
    <>
      <p className="crumbs">
        <Link to="/runs">Runs</Link> / <Link to={`/runs/${id}`}>{id.slice(0, 8)}</Link> /
      </p>
      <h1>
        Task <span className="mono">{only === null ? taskId : param}</span>{" "}
        {(summary || (wholeFanOut && finished)) && <Badge label={label} tone={tone} />}
      </h1>
      {only !== null && (
        <p>
          Instance {only} of a fan-out. <Link to={`/runs/${id}/tasks/${encodeURIComponent(taskId)}`}>All instances</Link>
        </p>
      )}
      {run && !isTerminal(run.status) && <p className="muted live">Live: refreshing every {runPollMs / 1000}s.</p>}
      <ErrorBox message={res.error} />
      <Loading show={res.loading && !res.data} />

      <Section title="Task">
        <Facts
          items={[
            ["Kind", task ? kindLabel(task.kind) : none],
            ["Function", task?.function ? <span className="mono">{task.function}</span> : none],
            ["Max attempts", task?.retry?.maximumAttempts ? String(task.retry.maximumAttempts) : none],
            ...(wholeFanOut
              ? [["Instances", finished ? String(recorded) : `${recorded} so far (total not known yet)`] as [string, string]]
              : []),
            ["Started", startMs === null ? none : new Date(startMs).toLocaleString()],
            ["Finished", finishMs === null ? none : new Date(finishMs).toLocaleString()],
            ["Duration", startMs === null ? none : formatDuration((finishMs ?? nowMs) - startMs)],
            ["Cost", formatCost(usage) ?? "none recorded"],
            ["Tokens", formatTokens(usage) ?? none],
            ["Model", models.join(", ") || none],
          ]}
        />
      </Section>

      {approvals.length > 0 && run && (
        <Section title="Approval">
          <Approvals
            runId={run.id}
            approvals={approvals}
            canDecide={hasScope(session?.scopes ?? [], Scope.APPROVE)}
            onDecided={res.reload}
            linkTasks={false}
          />
        </Section>
      )}

      {eventWaits.length > 0 && (
        <Section title="Event">
          <EventWaits waits={eventWaits} />
        </Section>
      )}

      {errors.length > 0 && (
        <Section title="Error">
          {errors.map((a) => (
            <div key={a.taskId}>
              {fanOut && <p className="mono">{a.taskId}</p>}
              <pre className="json error-text">{redactText(a.error)}</pre>
            </div>
          ))}
        </Section>
      )}

      <Section title="Attempts">
        {attempts.length === 0 ? (
          <p className="muted">
            {wholeFanOut && finished ? "This fan-out had no items, so no attempts ran." : "This task has not started."}
          </p>
        ) : (
          <table className="table">
            <thead>
              <tr>
                {fanOut && <th>Instance</th>}
                <th>Attempt</th>
                <th>Status</th>
                <th>Started</th>
                <th>Finished</th>
                <th>Duration</th>
                <th>Cost</th>
                <th>Error</th>
              </tr>
            </thead>
            <tbody>
              {attempts.map((a) => {
                const [label, tone] = waitKind(taskStatus(a.status), taskId, allApprovals, allEventWaits);
                return (
                  <tr key={`${a.taskId}#${a.attempt}`}>
                    {fanOut && (
                      <td data-label="Instance">
                        <Link to={`/runs/${id}/tasks/${encodeURIComponent(a.taskId)}`} className="mono">
                          {instanceIndex(a.taskId) ?? none}
                        </Link>
                      </td>
                    )}
                    <td data-label="Attempt">#{a.attempt}</td>
                    <td data-label="Status">
                      <Badge label={label} tone={tone} />
                      {a.reusedFromRunId && (
                        <>
                          {" "}
                          <Link to={`/runs/${a.reusedFromRunId}`} title="Outputs reused from the retried run">
                            <Badge label="reused" tone="info" />
                          </Link>
                        </>
                      )}
                    </td>
                    <td data-label="Started">{formatTime(a.startedAt)}</td>
                    <td data-label="Finished">{formatTime(a.finishedAt)}</td>
                    <td data-label="Duration">{durationBetween(a.startedAt, a.finishedAt, nowMs)}</td>
                    <td data-label="Cost">{formatCost(a.usage) ?? none}</td>
                    <td data-label="Error">{a.error ? redactText(a.error) : none}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </Section>

      <div className="grid">
        <Section title="Inputs">
          <AttemptValues
            attempts={attempts}
            fanOut={fanOut}
            valueOf={(a) => a.inputs}
            empty={(a) => (a.status === TaskRunStatus.SKIPPED ? "Skipped, so it had no inputs." : "No inputs recorded.")}
          />
        </Section>
        <Section title="Outputs">
          <AttemptValues
            attempts={attempts.filter((a) => a.status === TaskRunStatus.SUCCEEDED)}
            fanOut={fanOut}
            valueOf={(a) => a.outputs}
            empty={() => "No outputs."}
            none="No attempt has succeeded yet."
          />
        </Section>
      </div>
      <Section title="Logs" id="logs">
        {run && (
          <TaskLogsView
            runId={run.id}
            taskId={taskId}
            instance={only}
            fanOut={fanOut}
            attempts={attempts.map((a) => a.attempt)}
            active={!isTerminal(run.status)}
          />
        )}
      </Section>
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
function AttemptValues({ attempts, fanOut, valueOf, empty, none = "No attempt has started yet." }: AttemptValuesProps) {
  if (attempts.length === 0) {
    return <p className="muted">{none}</p>;
  }
  return (
    <>
      {attempts.map((a) => {
        const v = valueOf(a);
        const name = `${fanOut ? a.taskId : "Attempt"} #${a.attempt}`;
        return (
          <div key={`${a.taskId}#${a.attempt}`} className="attempt-value" role="group" aria-label={name}>
            <h3 className="mono">{name}</h3>
            {v && Object.keys(v).length > 0 ? <JsonView value={v} /> : <p className="muted">{empty(a)}</p>}
          </div>
        );
      })}
    </>
  );
}
