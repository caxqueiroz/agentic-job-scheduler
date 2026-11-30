import { Box, Heading, Text } from "@chakra-ui/react";

import { formatTime } from "./format";
import { EventWaitStatus, type EventWait } from "./gen/ajs/v1/run_pb";
import { eventWaitStatus } from "./status";
import { AppLink } from "./ui/AppLink";
import { StatusBadge } from "./ui/StatusBadge";

type Props = {
  waits: EventWait[];
  // Link each wait to its task page, with the run it belongs to.
  runId?: string;
  // The URL of a task's page, keeping the run page's view parameters. It
  // links the waits without a runId.
  taskHref?: (rowId: string) => string;
};

// EventWaits lists a run's event waits. The event body is never shown here;
// it is in the task's outputs.
export function EventWaits({ waits, runId, taskHref }: Props) {
  return (
    <>
      {waits.map((w) => {
        const [label] = eventWaitStatus(w.status);
        return (
          <Box role="group" aria-label={`Event ${w.taskId}`} key={w.taskId} _notFirst={{ mt: "3", pt: "3", borderTopWidth: "1px" }}>
            <Heading as="h3" size="sm" mb="1">
              {taskHref || runId ? (
                <AppLink to={taskHref ? taskHref(w.taskId) : `/runs/${runId}/tasks/${encodeURIComponent(w.taskId)}`} mono>
                  {w.taskId}
                </AppLink>
              ) : (
                <Text as="span" fontFamily="mono">
                  {w.taskId}
                </Text>
              )}{" "}
              <StatusBadge status={label} />
            </Heading>
            <Text>{describe(w)}</Text>
          </Box>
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
