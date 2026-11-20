import { Link, useParams } from "react-router";

import { Badge, ErrorBox, Facts, Loading, NotReported, Section } from "../components";
import { durationBetween, formatTime, none } from "../format";
import { useClients } from "../useSession";
import { kindLabel, parseSpec } from "../spec";
import { isTerminal, pollWhileRunning, runPollMs, taskStatus } from "../status";
import { useQuery } from "../useQuery";

export function TaskPage() {
  const { id = "", taskId = "" } = useParams();
  const { runs, jobs } = useClients();
  const res = useQuery(`run:${id}`, () => runs.getRun({ runId: id }), { pollMs: pollWhileRunning });
  const run = res.data?.run;
  const versionKey = run ? `${run.jobName}@${run.jobVersion}` : "";
  const version = useQuery(`run-version:${versionKey}`, async () =>
    run ? jobs.getJobVersion({ jobName: run.jobName, version: run.jobVersion }) : null,
  );
  const task = parseSpec(version.data?.version?.spec)?.tasks.find((t) => t.id === taskId);
  const attempts = (res.data?.taskRuns ?? []).filter((tr) => tr.taskId === taskId).sort((a, b) => a.attempt - b.attempt);
  const last = attempts[attempts.length - 1];
  const nowMs = Date.now();

  return (
    <>
      <p className="crumbs">
        <Link to="/runs">Runs</Link> / <Link to={`/runs/${id}`}>{id.slice(0, 8)}</Link> /
      </p>
      <h1>
        Task <span className="mono">{taskId}</span>{" "}
        {last && <Badge label={taskStatus(last.status)[0]} tone={taskStatus(last.status)[1]} />}
      </h1>
      {run && !isTerminal(run.status) && <p className="muted live">Live: refreshing every {runPollMs / 1000}s.</p>}
      <ErrorBox message={res.error} />
      <Loading show={res.loading && !res.data} />

      <Section title="Task">
        <Facts
          items={[
            ["Kind", task ? kindLabel(task.kind) : none],
            ["Function", task?.function ? <span className="mono">{task.function}</span> : none],
            ["Max attempts", task?.retry?.maximumAttempts ? String(task.retry.maximumAttempts) : none],
            ["Started", formatTime(attempts[0]?.startedAt)],
            ["Finished", formatTime(last?.finishedAt)],
            ["Duration", durationBetween(attempts[0]?.startedAt, last?.finishedAt, nowMs)],
          ]}
        />
      </Section>

      {last?.error && (
        <Section title="Error">
          <pre className="json error-text">{last.error}</pre>
        </Section>
      )}

      <Section title="Attempts">
        {attempts.length === 0 ? (
          <p className="muted">This task has not started.</p>
        ) : (
          <table className="table">
            <thead>
              <tr>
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
                  <tr key={a.attempt}>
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
