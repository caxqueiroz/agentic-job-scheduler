import { Box, Grid, Icon, Link, Text } from "@chakra-ui/react";
import { Link as RouterLink } from "react-router";

import { formatDuration } from "./format";
import type { Approval, EventWait, TaskRun } from "./gen/ajs/v1/run_pb";
import { baseTaskId, taskStatus, waitKind } from "./status";
import { statusStyle } from "./theme";
import { timeline, type Bar } from "./timeline";
import { AppLink } from "./ui/AppLink";

type Props = {
  taskRuns: readonly TaskRun[];
  nowMs: number;
  // Link to a task row, at one attempt when given.
  linkFor: (taskId: string, attempt?: number) => string;
  // The run is still going: the range reaches now, and now is marked.
  running?: boolean;
  approvals?: readonly Approval[];
  eventWaits?: readonly EventWait[];
};

const rowColumns = "minmax(6rem, 12rem) 1fr";

// Retry waits are hatched in a neutral colour.
const hatch =
  "repeating-linear-gradient(135deg, var(--chakra-colors-border) 0 3px, transparent 3px 7px)";

function NowLine({ at, label }: { at: number; label?: string }) {
  return (
    <Box
      position="absolute"
      top="0"
      bottom="0"
      w="2px"
      bg="state.running.solid"
      style={{ left: `calc(${at}% - 1px)` }}
      {...(label ? { role: "img", "aria-label": label, title: label } : { "aria-hidden": true })}
    />
  );
}

// TimelineView is a Gantt chart: one row per task row with a bar per
// attempt, the retry waits between attempts as hatched gaps, a time axis and,
// while the run goes on, a now line. A bar opens its attempt.
export function TimelineView({ taskRuns, nowMs, linkFor, running = false, approvals = [], eventWaits = [] }: Props) {
  const tl = timeline(taskRuns, nowMs, running);
  if (!tl) {
    return <Text color="fg.muted">No task has started yet.</Text>;
  }
  const byKey = new Map(taskRuns.map((tr) => [`${tr.taskId}#${tr.attempt}`, tr]));
  // Rows in order of their first start.
  const rows = new Map<string, Bar[]>();
  for (const b of tl.bars) rows.set(b.taskId, [...(rows.get(b.taskId) ?? []), b]);
  return (
    <Box role="table" aria-label="Timeline of attempts" display="flex" flexDirection="column" gap="1.5" fontSize="13px">
      <Grid role="row" templateColumns={rowColumns} gap="2" alignItems="end" color="fg.muted" fontSize="12px">
        <span role="columnheader">Task</span>
        <Box role="columnheader" position="relative" h="5" aria-label={`Time, 0s to ${formatDuration(tl.endMs - tl.startMs)}`}>
          {tl.ticks.map((t, i) => (
            <Text
              as="span"
              key={t.atMs}
              position="absolute"
              bottom="0"
              whiteSpace="nowrap"
              style={{
                left: `${t.left}%`,
                transform: i === 0 ? undefined : i === tl.ticks.length - 1 && t.left > 95 ? "translateX(-100%)" : "translateX(-50%)",
              }}
            >
              {t.label}
            </Text>
          ))}
          {tl.now !== null && <NowLine at={tl.now} label="Now" />}
        </Box>
      </Grid>
      {[...rows].map(([taskId, bars]) => (
        <Grid role="row" templateColumns={rowColumns} gap="2" alignItems="center" key={taskId}>
          <Box role="cell" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" title={taskId}>
            <AppLink to={linkFor(taskId)} mono>
              {taskId}
            </AppLink>
          </Box>
          <Box role="cell" position="relative" h="4.5" bg="bg.muted" rounded="sm">
            {tl.ticks.slice(1).map((t) => (
              <Box key={t.atMs} aria-hidden="true" position="absolute" top="0" bottom="0" w="1px" bg="border" style={{ left: `${t.left}%` }} />
            ))}
            {tl.gaps
              .filter((g) => g.taskId === taskId)
              .map((g) => {
                const label = `waiting to retry · ${formatDuration(g.toMs - g.fromMs)}`;
                return (
                  <Box
                    key={g.fromMs}
                    role="img"
                    aria-label={label}
                    title={label}
                    position="absolute"
                    top="1"
                    bottom="1"
                    style={{ left: `${g.left}%`, width: `${g.width}%`, backgroundImage: hatch }}
                  />
                );
              })}
            {bars.map((b) => {
              const tr = byKey.get(`${b.taskId}#${b.attempt}`);
              const label = tr ? waitKind(taskStatus(tr.status), baseTaskId(tr.taskId), approvals, eventWaits)[0] : "unknown";
              const s = statusStyle(label);
              const name = `${b.taskId} attempt ${b.attempt}: ${label}, ${formatDuration(b.endMs - b.startMs)}`;
              return (
                <Link asChild key={b.attempt}>
                  <RouterLink
                    to={linkFor(b.taskId, b.attempt)}
                    aria-label={name}
                    title={name}
                    style={{ position: "absolute", top: 0, bottom: 0, left: `${b.left}%`, width: `${b.width}%` }}
                  >
                    <Box
                      as="span"
                      display="flex"
                      alignItems="center"
                      justifyContent="center"
                      overflow="hidden"
                      w="full"
                      h="full"
                      rounded="sm"
                      color="white"
                      bg={s.state === "unknown" ? "fg.subtle" : `state.${s.state}.solid`}
                      opacity={b.open ? 0.8 : 1}
                    >
                      <Icon as={s.icon} boxSize="3" aria-hidden="true" />
                    </Box>
                  </RouterLink>
                </Link>
              );
            })}
            {tl.now !== null && <NowLine at={tl.now} />}
          </Box>
        </Grid>
      ))}
    </Box>
  );
}
