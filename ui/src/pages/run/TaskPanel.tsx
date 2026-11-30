import { CloseButton, Drawer, Portal } from "@chakra-ui/react";

import { TaskPage } from "../TaskPage";
import { useTaskSelection } from "./selection";

// TaskPanel is the drawer of the task named by ?task. It mounts its content
// only while open, so a closed panel reads and polls nothing.
export function TaskPanel({ runId }: { runId: string }) {
  const { task, clear } = useTaskSelection();
  return (
    <Drawer.Root lazyMount unmountOnExit open={task !== ""} onOpenChange={(e) => !e.open && clear()} placement="end" size="lg">
      <Portal>
        <Drawer.Backdrop />
        <Drawer.Positioner>
          <Drawer.Content aria-label="Task">
            <Drawer.CloseTrigger asChild>
              <CloseButton aria-label="Close task panel" />
            </Drawer.CloseTrigger>
            <Drawer.Body pt="10">{task !== "" && <TaskPage id={runId} taskId={task} />}</Drawer.Body>
          </Drawer.Content>
        </Drawer.Positioner>
      </Portal>
    </Drawer.Root>
  );
}
