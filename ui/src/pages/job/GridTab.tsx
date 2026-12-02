import { durationMs } from "@bufbuild/protobuf/wkt";
import { Box, Icon, Table, Text } from "@chakra-ui/react";
import { LuPlay } from "react-icons/lu";
import { useParams } from "react-router";

import { formatDuration } from "../../format";
import type { RunBrief, TaskCell } from "../../gen/ajs/v1/insights_pb";
import { TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { runStatus, taskStatus } from "../../status";
import { statusStyle } from "../../theme";
import { stampOf } from "../../time";
import { AppLink } from "../../ui/AppLink";
import { ErrorState, Loading } from "../../ui/States";
import { useQuery } from "../../useQuery";
import { useSearchState } from "../../useSearchState";
import { useClients } from "../../useSession";
import { defaultRuns, gridPollMs, runCounts } from "./gridPoll";

// One column per run: a 14 px square plus a 4 px gap. The duration bar above
// is 6 px wide, centred in it.
const colW = 18;
const nameW = 168;
// The duration axis has a column of its own, between the names and the bars.
const axisW = 40;
const chartH = 60;
const minBar = 15;

function cellLabel(task: string, c: TaskCell): string {
  if (c.status === TaskRunStatus.UNSPECIFIED) return `${task} · did not run`;
  const [status] = taskStatus(c.status);
  let s = `${task} · ${status} · ${c.attempts} attempts · ${stampOf(c.startedAt)} – ${stampOf(c.finishedAt)}`;
  if (c.instances > 0) s += ` · ${c.instances} instances`;
  return s;
}

const square = { boxSize: "14px", rounded: "3px", display: "flex", alignItems: "center", justifyContent: "center", mx: "auto" } as const;

function Cell({ runId, task, cell }: { runId: string; task: string; cell: TaskCell }) {
  const label = cellLabel(task, cell);
  if (cell.status === TaskRunStatus.UNSPECIFIED) {
    return <Box role="img" aria-label={label} title={label} {...square} borderWidth="1px" borderColor="state.unknown.solid" />;
  }
  const [status] = taskStatus(cell.status);
  const style = statusStyle(status);
  return (
    <AppLink to={`/runs/${runId}/tasks/${encodeURIComponent(task)}`} label={label} fill>
      <Box {...square} data-status={status} bg={`state.${style.state}.solid`} color="white">
        <Icon as={style.icon} aria-hidden="true" boxSize="10px" />
      </Box>
    </AppLink>
  );
}

// RunBar is one bar of the duration chart: a link to the run, its height the
// run's duration against the longest shown, coloured by its state.
function RunBar({ run, longest }: { run: RunBrief; longest: number }) {
  const [status] = runStatus(run.status);
  const ms = run.duration ? durationMs(run.duration) : null;
  const pct = ms === null || longest === 0 ? minBar : Math.max(minBar, (ms / longest) * 100);
  const label = `Run ${run.id} · ${status} · ${stampOf(run.createdAt)}`;
  return (
    <AppLink to={`/runs/${run.id}`} label={label} fill>
      <Box display="flex" flexDirection="column" alignItems="center" justifyContent="flex-end" w="full" h="full" gap="1px">
        <Box data-status={status} w="6px" rounded="1px" bg={`state.${statusStyle(status).state}.solid`} style={{ height: `${pct}%` }} />
        <Icon as={LuPlay} aria-hidden="true" boxSize="6px" color="fg.muted" flexShrink={0} />
      </Box>
    </AppLink>
  );
}

// axisLabel writes a tick as the Gantt does: milliseconds under a second,
// tenths of a second under ten, whole seconds under a minute, then
// formatDuration. A sub-second job never reads "0s" at every tick.
function axisLabel(ms: number): string {
  if (ms === 0) return "0s";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 10_000) return `${Number((ms / 1000).toFixed(1))}s`;
  return ms < 60_000 ? `${Math.round(ms / 1000)}s` : formatDuration(ms);
}

// Axis is the tiny duration scale left of the bars: the longest, half, 0. It
// fills its own column; the labels are right-aligned and the top and bottom
// ones sit inside the box (top-aligned, bottom-aligned), so none is clipped.
function Axis({ longest }: { longest: number }) {
  const ticks = [
    { top: "0%", shift: "0%", text: axisLabel(longest) },
    { top: "50%", shift: "-50%", text: axisLabel(longest / 2) },
    { top: "100%", shift: "-100%", text: "0s" },
  ];
  return (
    <Box aria-hidden="true" position="relative" h={`${chartH}px`} fontSize="11px" lineHeight="12px" color="fg.muted">
      {ticks.map((t) => (
        <Text
          key={t.top}
          as="span"
          position="absolute"
          right="1"
          whiteSpace="nowrap"
          style={{ top: t.top, transform: `translateY(${t.shift})` }}
        >
          {t.text}
        </Text>
      ))}
    </Box>
  );
}

// GridTab is the grid of the left pane: a duration bar per run on top and one
// row of state squares per task below, each square under its run's bar.
export function GridTab() {
  const name = useParams().name ?? "";
  const { insights } = useClients();
  const [f] = useSearchState({ runs: String(defaultRuns), run: "" });
  const wanted = Number(f.runs);
  const runs = runCounts.includes(wanted) ? wanted : defaultRuns;
  const q = useQuery(`grid:${name}:${runs}`, () => insights.getTaskGrid({ jobName: name, runs }), {
    pollMs: gridPollMs,
  });
  if (q.error) return <ErrorState message={q.error} onRetry={q.reload} />;
  const grid = q.data;
  if (!grid) return <Loading />;
  if (grid.runs.length === 0) return <Text color="fg.muted">No runs yet.</Text>;

  // The API answers oldest first, which is how the chart reads.
  const order = grid.runs.map((_, i) => i);
  const longest = Math.max(0, ...grid.runs.map((r) => (r.duration ? durationMs(r.duration) : 0)));
  return (
    <Box overflowX="auto" maxW="full">
      <Table.Root
        size="sm"
        aria-label="Task grid"
        css={{ tableLayout: "fixed", borderCollapse: "separate", borderSpacing: 0 }}
        style={{ width: nameW + axisW + grid.runs.length * colW }}
      >
        <Table.Header>
          <Table.Row>
            <Table.ColumnHeader position="sticky" left="0" bg="bg" zIndex="1" p="0" w={`${nameW}px`} border="0" />
            <Table.ColumnHeader
              position="sticky"
              left={`${nameW}px`}
              bg="bg"
              zIndex="1"
              p="0"
              w={`${axisW}px`}
              border="0"
              fontWeight="normal"
            >
              <Axis longest={longest} />
            </Table.ColumnHeader>
            {order.map((i) => {
              const r = grid.runs[i];
              return (
                <Table.ColumnHeader key={r.id} p="0" w={`${colW}px`} h={`${chartH}px`} border="0" bg={r.id === f.run ? "brand.tint" : undefined}>
                  <RunBar run={r} longest={longest} />
                </Table.ColumnHeader>
              );
            })}
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {grid.rows.map((row) => (
            <Table.Row key={row.taskId} bg="transparent">
              <Table.Cell
                as="th"
                scope="row"
                position="sticky"
                left="0"
                bg="bg"
                zIndex="1"
                p="0"
                pe="2"
                h="22px"
                w={`${nameW}px`}
                maxW={`${nameW}px`}
                fontSize="12px"
                fontWeight="normal"
                textAlign="start"
                whiteSpace="nowrap"
                overflow="hidden"
                textOverflow="ellipsis"
                border="0"
                title={row.taskId}
              >
                {row.taskId}
              </Table.Cell>
              <Table.Cell position="sticky" left={`${nameW}px`} bg="bg" zIndex="1" p="0" w={`${axisW}px`} border="0" />
              {order.map((i) => {
                const r = grid.runs[i];
                const cell = row.cells[i];
                return (
                  <Table.Cell key={r.id} p="0" w={`${colW}px`} h="22px" border="0" bg={r.id === f.run ? "brand.tint" : undefined}>
                    {cell && <Cell runId={r.id} task={row.taskId} cell={cell} />}
                  </Table.Cell>
                );
              })}
            </Table.Row>
          ))}
        </Table.Body>
      </Table.Root>
    </Box>
  );
}
