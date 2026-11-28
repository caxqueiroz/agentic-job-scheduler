import { Link } from "react-router";

import { Badge } from "../components";
import { durationBetween, formatTime, lateText } from "../format";
import type { Run } from "../gen/ajs/v1/run_pb";
import { runStatus, runTrigger } from "../status";

type Props = {
  runs: readonly Run[];
  nowMs: number;
  showJob?: boolean;
};

export function RunsTable({ runs, nowMs, showJob = true }: Props) {
  if (runs.length === 0) {
    return <p className="muted">No runs.</p>;
  }
  return (
    <table className="table">
      <thead>
        <tr>
          <th>Run</th>
          {showJob && <th>Job</th>}
          <th>Status</th>
          <th>Trigger</th>
          <th>Created</th>
          <th>Duration</th>
        </tr>
      </thead>
      <tbody>
        {runs.map((r) => {
          const [label, tone] = runStatus(r.status);
          const late = lateText(r, nowMs);
          return (
            <tr key={r.id}>
              <td data-label="Run">
                <Link to={`/runs/${r.id}`} className="mono">
                  {r.id.slice(0, 8)}
                </Link>
              </td>
              {showJob && (
                <td data-label="Job">
                  <Link to={`/jobs/${encodeURIComponent(r.jobName)}`}>{r.jobName}</Link>
                  <span className="muted"> v{r.jobVersion}</span>
                </td>
              )}
              <td data-label="Status">
                <Badge label={label} tone={tone} />
                {late && (
                  <>
                    {" "}
                    <Badge label={late} tone="warn" />
                  </>
                )}
              </td>
              <td data-label="Trigger">{runTrigger(r.trigger)}</td>
              <td data-label="Created">{formatTime(r.createdAt)}</td>
              <td data-label="Duration">{durationBetween(r.startedAt, r.finishedAt, nowMs)}</td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}
