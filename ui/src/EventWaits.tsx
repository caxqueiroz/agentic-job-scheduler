import { Link } from "react-router";

import { Badge } from "./components";
import { formatTime } from "./format";
import { EventWaitStatus, type EventWait } from "./gen/ajs/v1/run_pb";
import { eventWaitStatus } from "./status";

type Props = {
  waits: EventWait[];
  // Link each wait to its task page, with the run it belongs to.
  runId?: string;
};

// EventWaits lists a run's event waits. The event body is never shown here;
// it is in the task's outputs.
export function EventWaits({ waits, runId }: Props) {
  return (
    <>
      {waits.map((w) => {
        const [label, tone] = eventWaitStatus(w.status);
        return (
          <div className="approval" aria-label={`Event ${w.taskId}`} role="group" key={w.taskId}>
            <h3>
              {runId ? (
                <Link to={`/runs/${runId}/tasks/${encodeURIComponent(w.taskId)}`} className="mono">
                  {w.taskId}
                </Link>
              ) : (
                <span className="mono">{w.taskId}</span>
              )}{" "}
              <Badge label={label} tone={tone} />
            </h3>
            <p>{describe(w)}</p>
          </div>
        );
      })}
    </>
  );
}

function describe(w: EventWait): string {
  switch (w.status) {
    case EventWaitStatus.WAITING:
      return `waiting for event ${w.name} since ${formatTime(w.startedAt)}, times out at ${formatTime(w.deadline)}`;
    case EventWaitStatus.RECEIVED:
      return `received ${formatTime(w.receivedAt)}`;
    case EventWaitStatus.TIMED_OUT:
      return `not received; timed out ${formatTime(w.deadline)}`;
    case EventWaitStatus.CANCELLED:
      return "cancelled";
    default:
      return `event ${w.name}`;
  }
}
