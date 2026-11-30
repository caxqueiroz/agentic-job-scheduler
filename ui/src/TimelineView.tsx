import { Box, Grid, Text } from "@chakra-ui/react";

import { formatDuration } from "./format";
import type { Approval, EventWait, TaskRun } from "./gen/ajs/v1/run_pb";
import { baseTaskId, taskStatus, waitKind } from "./status";
import { statusStyle } from "./theme";
import { timeline } from "./timeline";
import { AppLink } from "./ui/AppLink";

type Props = {
  taskRuns: readonly TaskRun[];
  nowMs: number;
  linkFor: (taskId: string) => string;
  approvals?: readonly Approval[];
  eventWaits?: readonly EventWait[];
};

const rowColumns = "minmax(6rem, 12rem) 1fr";

// TimelineView is a Gantt chart with one bar per task attempt.
export function TimelineView({ taskRuns, nowMs, linkFor, approvals = [], eventWaits = [] }: Props) {
  const tl = timeline(taskRuns, nowMs);
  if (!tl) {
    return <Text color="fg.muted">No task has started yet.</Text>;
  }
  const byKey = new Map(taskRuns.map((tr) => [`${tr.taskId}#${tr.attempt}`, tr]));
  return (
    <Box role="table" aria-label="Timeline of attempts" display="flex" flexDirection="column" gap="1.5">
      <Grid role="row" templateColumns={rowColumns} gap="2" alignItems="center" fontSize="sm" color="fg.muted">
        <span role="columnheader">Task</span>
        <span role="columnheader">0s — {formatDuration(tl.endMs - tl.startMs)}</span>
      </Grid>
      {tl.bars.map((b) => {
        const tr = byKey.get(`${b.taskId}#${b.attempt}`);
        const label = tr ? waitKind(taskStatus(tr.status), baseTaskId(tr.taskId), approvals, eventWaits)[0] : "unknown";
        const { palette } = statusStyle(label);
        const duration = formatDuration(b.endMs - b.startMs);
        return (
          <Grid role="row" templateColumns={rowColumns} gap="2" alignItems="center" key={`${b.taskId}#${b.attempt}`}>
            <Box role="cell" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap">
              <AppLink to={linkFor(b.taskId)}>{b.taskId}</AppLink>
              {b.attempt > 1 && (
                <Text as="span" color="fg.muted">
                  {" "}
                  #{b.attempt}
                </Text>
              )}
            </Box>
            <Box role="cell" position="relative" h="4.5" bg="bg.muted" rounded="sm">
              <Box
                position="absolute"
                top="0"
                bottom="0"
                rounded="sm"
                bg={`status.${palette}.fg`}
                opacity={b.open ? 0.7 : 1}
                style={{ left: `${b.left}%`, width: `${b.width}%` }}
                title={`${b.taskId} attempt ${b.attempt}: ${label}, ${duration}`}
                aria-label={`${b.taskId} attempt ${b.attempt}: ${label}, ${duration}`}
              />
            </Box>
          </Grid>
        );
      })}
    </Box>
  );
}
