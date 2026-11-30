import { Box, Flex, Icon, Link, Table, Text } from "@chakra-ui/react";
import { useMemo } from "react";
import { Link as RouterLink, useParams } from "react-router";

import type { TaskRun } from "../../gen/ajs/v1/run_pb";
import { layout, type JobGraph } from "../../spec";
import { baseTaskId, instanceIndex, taskStatus, waitKind } from "../../status";
import { statusStyle, tableHead } from "../../theme";
import { stampOf } from "../../time";
import { AppLink } from "../../ui/AppLink";
import { StatusBadge } from "../../ui/StatusBadge";
import { useTaskState, type RunContext } from "./runContext";

// rowOrder lists the spec tasks in DAG order (by layer, then as written),
// then tasks only seen in the run, in first-seen order.
function rowOrder(graph: JobGraph | null, taskRuns: readonly TaskRun[]): string[] {
  const out: string[] = [];
  if (graph) {
    const pos = layout(graph);
    const ids = graph.tasks.map((t) => t.id);
    ids.sort((a, b) => (pos.get(a)?.x ?? 0) - (pos.get(b)?.x ?? 0) || (pos.get(a)?.y ?? 0) - (pos.get(b)?.y ?? 0));
    out.push(...ids);
  }
  for (const tr of taskRuns) {
    const id = baseTaskId(tr.taskId);
    if (!out.includes(id)) out.push(id);
  }
  return out;
}

// Square is one attempt: a 14 px rounded square in its state colour with a
// white icon, linking to that attempt.
function Square({ tr, ctx }: { tr: TaskRun; ctx: RunContext }) {
  const [label] = waitKind(taskStatus(tr.status), baseTaskId(tr.taskId), ctx.approvals, ctx.eventWaits);
  const s = statusStyle(label);
  const unknown = s.state === "unknown";
  const name = `${tr.taskId} attempt ${tr.attempt}: ${label}`;
  return (
    <Link asChild>
      <RouterLink to={ctx.taskHref(tr.taskId, tr.attempt)} aria-label={name} title={`${name} · ${stampOf(tr.startedAt)}`}>
        <Box
          as="span"
          display="inline-flex"
          alignItems="center"
          justifyContent="center"
          boxSize="14px"
          rounded="sm"
          color="white"
          bg={unknown ? "transparent" : `state.${s.state}.solid`}
          borderWidth={unknown ? "1px" : undefined}
          borderColor={`state.${s.state}.solid`}
        >
          {!unknown && <Icon as={s.icon} boxSize="10px" aria-hidden="true" />}
        </Box>
      </RouterLink>
    </Link>
  );
}

// RunGridView is the Grid pane: one row per task of the run, its state and
// a square per attempt (and per fan-out instance).
export function RunGridView({ ctx }: { ctx: RunContext }) {
  const selected = baseTaskId(useParams().taskId ?? "");
  const stateOf = useTaskState(ctx);
  const { graph, taskRuns } = ctx;
  const rows = useMemo(() => rowOrder(graph, taskRuns), [graph, taskRuns]);
  const attemptsOf = (id: string) =>
    ctx.taskRuns
      .filter((tr) => baseTaskId(tr.taskId) === id)
      .sort((a, b) => (instanceIndex(a.taskId) ?? -1) - (instanceIndex(b.taskId) ?? -1) || a.attempt - b.attempt);
  return (
    <Table.Root size="sm" aria-label="Task grid" fontSize="13px">
      <Table.Header>
        <Table.Row>
          <Table.ColumnHeader {...tableHead}>Task</Table.ColumnHeader>
          <Table.ColumnHeader {...tableHead}>State</Table.ColumnHeader>
          <Table.ColumnHeader {...tableHead}>Attempts</Table.ColumnHeader>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {rows.map((id) => {
          const attempts = attemptsOf(id);
          const instances = new Set(attempts.map((a) => instanceIndex(a.taskId)).filter((i) => i !== null)).size;
          const isSelected = id === selected;
          return (
            <Table.Row key={id} aria-selected={isSelected} bg={isSelected ? "brand.tint" : undefined}>
              <Table.Cell maxW="12rem" overflow="hidden" textOverflow="ellipsis" whiteSpace="nowrap" title={id}>
                <AppLink to={ctx.taskHref(id)} mono>
                  {id}
                </AppLink>
                {instances > 0 && (
                  <Text as="span" color="fg.muted">
                    {" "}
                    {instances} instance{instances === 1 ? "" : "s"}
                  </Text>
                )}
              </Table.Cell>
              <Table.Cell>
                <StatusBadge status={stateOf(id)[0]} />
              </Table.Cell>
              <Table.Cell>
                <Flex gap="1" wrap="wrap">
                  {attempts.map((a) => (
                    <Square key={`${a.taskId}#${a.attempt}`} tr={a} ctx={ctx} />
                  ))}
                </Flex>
              </Table.Cell>
            </Table.Row>
          );
        })}
      </Table.Body>
    </Table.Root>
  );
}
