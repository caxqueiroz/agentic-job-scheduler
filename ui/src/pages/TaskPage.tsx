import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Link, useParams } from "react-router";

import { Badge, ErrorBox, Facts, Loading, NotReported, Section } from "../components";
import { durationBetween, formatDuration, formatTime, none } from "../format";
import { useClients } from "../useSession";
import { kindLabel, parseSpec } from "../spec";
import {
  baseTaskId,
  instanceIndex,
  isTerminal,
  latestAttempts,
  pollWhileRunning,
  runPollMs,
  summarizeTasks,
  summaryLabel,
  taskStatus,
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
  const res = useQuery(`run:${id}`, () => runs.getRun({ runId: id }), { pollMs: pollWhileRunning });
  const run = res.data?.run;
  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const task = parseSpec(version.data?.version?.spec)?.tasks.find((t) => t.id === taskId);

  const attempts = (res.data?.taskRuns ?? [])
    .filter((tr) => baseTaskId(tr.taskId) === taskId && (only === null || instanceIndex(tr.taskId) === only))
    .sort(
      (a, b) =>
        (instanceIndex(a.taskId) ?? -1) - (instanceIndex(b.taskId) ?? -1) || a.attempt - b.attempt,
    );
  const fanOut = task?.fanOut !== undefined || attempts.some((a) => instanceIndex(a.taskId) !== null);
  const summary = summarizeTasks(attempts).get(taskId);
  const latest = [...latestAttempts(attempts).values()];
  const errors = latest.filter((a) => a.error !== "");
  const starts = attempts.map((a) => ms(a.startedAt)).filter((x) => x !== null);
  const startMs = starts.length > 0 ? Math.min(...starts) : null;
  const open = summary === undefined || latest.some((a) => a.finishedAt === undefined);
  const finishes = latest.map((a) => ms(a.finishedAt)).filter((x) => x !== null);
  const finishMs = !open && finishes.length > 0 ? Math.max(...finishes) : null;
  const nowMs = Date.now();
  const [label, tone] = summaryLabel(summary, fanOut);

  return (
    <>
      <p className="crumbs">
        <Link to="/runs">Runs</Link> / <Link to={`/runs/${id}`}>{id.slice(0, 8)}</Link> /
      </p>
      <h1>
        Task <span className="mono">{only === null ? taskId : param}</span>{" "}
        {summary && <Badge label={label} tone={tone} />}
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
            ...(fanOut ? [["Instances", summary ? String(summary.instances) : "0"] as [string, string]] : []),
            ["Started", startMs === null ? none : new Date(startMs).toLocaleString()],
            ["Finished", finishMs === null ? none : new Date(finishMs).toLocaleString()],
            ["Duration", startMs === null ? none : formatDuration((finishMs ?? nowMs) - startMs)],
          ]}
        />
      </Section>

      {errors.length > 0 && (
        <Section title="Error">
          {errors.map((a) => (
            <div key={a.taskId}>
              {fanOut && <p className="mono">{a.taskId}</p>}
              <pre className="json error-text">{a.error}</pre>
            </div>
          ))}
        </Section>
      )}

      <Section title="Attempts">
        {attempts.length === 0 ? (
          <p className="muted">This task has not started.</p>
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
                <th>Error</th>
              </tr>
            </thead>
            <tbody>
              {attempts.map((a) => {
                const [label, tone] = taskStatus(a.status);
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
                    </td>
                    <td data-label="Started">{formatTime(a.startedAt)}</td>
                    <td data-label="Finished">{formatTime(a.finishedAt)}</td>
                    <td data-label="Duration">{durationBetween(a.startedAt, a.finishedAt, nowMs)}</td>
                    <td data-label="Error">{a.error || none}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </Section>

      <div className="grid">
        <Section title="Inputs">
          <NotReported />
        </Section>
        <Section title="Outputs">
          <NotReported />
        </Section>
      </div>
      <Section title="Logs">
        <NotReported />
      </Section>
    </>
  );
}
