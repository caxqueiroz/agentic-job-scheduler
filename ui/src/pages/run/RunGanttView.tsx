import { isTerminal } from "../../status";
import { TimelineView } from "../../TimelineView";
import type { RunContext } from "./runContext";

// RunGanttView is the Gantt pane: one bar per attempt with the retry waits
// between them, an axis, and a now line while the run is running.
export function RunGanttView({ ctx }: { ctx: RunContext }) {
  const { run, taskRuns, approvals, eventWaits, taskHref } = ctx;
  return (
    <TimelineView
      taskRuns={taskRuns}
      nowMs={Date.now()}
      running={!isTerminal(run.status)}
      linkFor={taskHref}
      approvals={approvals}
      eventWaits={eventWaits}
    />
  );
}
