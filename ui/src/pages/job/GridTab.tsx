import { Box, Flex, Icon, NativeSelect, Table, Text } from "@chakra-ui/react";
import { useParams } from "react-router";

import { formatTime } from "../../format";
import type { RunBrief, TaskCell } from "../../gen/ajs/v1/insights_pb";
import { runStatus, taskStatus } from "../../status";
import { statusStyle } from "../../theme";
import { AppLink } from "../../ui/AppLink";
import { Panel } from "../../ui/Panel";
import { gridPollMs } from "./gridPoll";
import { useQuery } from "../../useQuery";
import { useSearchState } from "../../useSearchState";
import { useClients } from "../../useSession";
import { TaskRunStatus } from "../../gen/ajs/v1/run_pb";

const sizes = ["25", "50", "100"];

function cellLabel(task: string, c: TaskCell): string {
  if (c.status === TaskRunStatus.UNSPECIFIED) return `${task} · did not run`;
  const [status] = taskStatus(c.status);
  let s = `${task} · ${status} · ${c.attempts} attempts · ${formatTime(c.startedAt)} – ${formatTime(c.finishedAt)}`;
  if (c.instances > 0) s += ` · ${c.instances} instances`;
  return s;
}

const square = { boxSize: "5", rounded: "sm", display: "flex", alignItems: "center", justifyContent: "center" } as const;

function Cell({ runId, task, cell }: { runId: string; task: string; cell: TaskCell }) {
  const label = cellLabel(task, cell);
  if (cell.status === TaskRunStatus.UNSPECIFIED) {
    return <Box role="img" aria-label={label} title={label} {...square} borderWidth="1px" borderColor="border" />;
  }
  const [status] = taskStatus(cell.status);
  const style = statusStyle(status);
  return (
    <AppLink to={`/runs/${runId}/tasks/${encodeURIComponent(task)}`} label={label} fill>
      <Box
        {...square}
        data-status={status}
        bg={`status.${style.palette}.bg`}
        color={`status.${style.palette}.fg`}
        borderWidth="1px"
        borderColor={`status.${style.palette}.border`}
      >
        <Icon as={style.icon} aria-hidden="true" boxSize="3" />
      </Box>
    </AppLink>
  );
}

function RunHead({ run }: { run: RunBrief }) {
  const [status] = runStatus(run.status);
  const label = `Run ${run.id} · ${status} · ${formatTime(run.createdAt)}`;
  return (
    <AppLink to={`/runs/${run.id}`} label={label} fill>
      <Box w="2" h="5" rounded="sm" data-status={status} bg={`status.${statusStyle(status).palette}.fg`} mx="auto" />
    </AppLink>
  );
}

export function GridTab() {
  const name = useParams().name ?? "";
  const { insights } = useClients();
  const [f, set] = useSearchState({ runs: "25" });
  const runs = sizes.includes(f.runs) ? Number(f.runs) : 25;
  const q = useQuery(`grid:${name}:${runs}`, () => insights.getTaskGrid({ jobName: name, runs }), {
    pollMs: gridPollMs,
  });
  return (
    <Panel title="Task grid" q={q}>
      {(grid) => (
        <>
          <Flex align="center" gap="2" mb="3">
            <Text fontSize="sm" color="fg.muted" aria-hidden="true">
              Runs shown
            </Text>
            <NativeSelect.Root size="sm" w="24">
              <NativeSelect.Field aria-label="Runs shown" value={String(runs)} onChange={(e) => set({ runs: e.target.value })}>
                {sizes.map((s) => (
                  <option key={s} value={s}>
                    {s}
                  </option>
                ))}
              </NativeSelect.Field>
              <NativeSelect.Indicator />
            </NativeSelect.Root>
          </Flex>
          {grid.runs.length === 0 ? (
            <Text color="fg.muted">No runs yet.</Text>
          ) : (
            <Box overflowX="auto" maxW="full">
              <Table.Root size="sm" w="auto" aria-label="Task grid">
                <Table.Header>
                  <Table.Row>
                    <Table.ColumnHeader position="sticky" left="0" bg="bg" zIndex="1">
                      Task
                    </Table.ColumnHeader>
                    {grid.runs.map((r) => (
                      <Table.ColumnHeader key={r.id} p="1" w="7">
                        <RunHead run={r} />
                      </Table.ColumnHeader>
                    ))}
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {grid.rows.map((row) => (
                    <Table.Row key={row.taskId}>
                      <Table.Cell as="th" scope="row" position="sticky" left="0" bg="bg" zIndex="1" fontFamily="mono" whiteSpace="nowrap">
                        {row.taskId}
                      </Table.Cell>
                      {grid.runs.map((r, i) => (
                        <Table.Cell key={r.id} p="1">
                          {row.cells[i] && <Cell runId={r.id} task={row.taskId} cell={row.cells[i]} />}
                        </Table.Cell>
                      ))}
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table.Root>
            </Box>
          )}
        </>
      )}
    </Panel>
  );
}
