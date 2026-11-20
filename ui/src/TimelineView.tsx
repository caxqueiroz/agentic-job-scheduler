import { Link } from "react-router";

import { formatDuration } from "./format";
import type { TaskRun } from "./gen/ajs/v1/run_pb";
import { taskStatus } from "./status";
import { timeline } from "./timeline";

type Props = {
  taskRuns: readonly TaskRun[];
  nowMs: number;
  linkFor: (taskId: string) => string;
};

// TimelineView is a Gantt chart with one bar per task attempt.
export function TimelineView({ taskRuns, nowMs, linkFor }: Props) {
  const tl = timeline(taskRuns, nowMs);
  if (!tl) {
    return <p className="muted">No task has started yet.</p>;
  }
  const byKey = new Map(taskRuns.map((tr) => [`${tr.taskId}#${tr.attempt}`, tr]));
  return (
    <div className="gantt" role="table" aria-label="Timeline of attempts">
      <div className="gantt-scale" role="row">
        <span role="columnheader">Task</span>
        <span role="columnheader">0s — {formatDuration(tl.endMs - tl.startMs)}</span>
      </div>
      {tl.bars.map((b) => {
        const tr = byKey.get(`${b.taskId}#${b.attempt}`);
        const [label, tone] = tr ? taskStatus(tr.status) : ["unknown", "neutral" as const];
        const duration = formatDuration(b.endMs - b.startMs);
        return (
          <div className="gantt-row" role="row" key={`${b.taskId}#${b.attempt}`}>
            <span role="cell" className="gantt-label">
              <Link to={linkFor(b.taskId)}>{b.taskId}</Link>
              {b.attempt > 1 && <span className="muted"> #{b.attempt}</span>}
            </span>
            <span role="cell" className="gantt-track">
              <span
                className={`gantt-bar tone-${tone}${b.open ? " open" : ""}`}
                style={{ left: `${b.left}%`, width: `${b.width}%` }}
                title={`${b.taskId} attempt ${b.attempt}: ${label}, ${duration}`}
                aria-label={`${b.taskId} attempt ${b.attempt}: ${label}, ${duration}`}
              />
            </span>
          </div>
        );
      })}
    </div>
  );
}
