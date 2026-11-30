import { TimelineView } from "../../TimelineView";
import { Section } from "../../ui/Section";
import { useRunContext } from "./runContext";

// RunGanttView is the Gantt tab: today's timeline of attempts, until the
// real one replaces it.
export function RunGanttView() {
  const { run, taskRuns, approvals, eventWaits } = useRunContext();
  return (
    <Section title="Timeline">
      <TimelineView
        taskRuns={taskRuns}
        nowMs={Date.now()}
        linkFor={(rowId) => `/runs/${run.id}/tasks/${encodeURIComponent(rowId)}`}
        approvals={approvals}
        eventWaits={eventWaits}
      />
    </Section>
  );
}
