import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Badge, Box, Flex, Icon, Link, Table, Text } from "@chakra-ui/react";
import { LuCode } from "react-icons/lu";
import { Link as RouterLink, useNavigate } from "react-router";

import { formatDuration, none } from "../format";
import type { Run } from "../gen/ajs/v1/run_pb";
import { runStatus, runTrigger } from "../status";
import { statusStyle } from "../theme";
import { EmptyState } from "../ui/States";

import { StatusBadge } from "../ui/StatusBadge";
import { lateShort, triggerIcons } from "./runsFilters";

type Props = {
  runs: readonly Run[];
  nowMs: number;
  showJob?: boolean;
};

const pad = (n: number) => String(n).padStart(2, "0");

// localStamp is "YYYY-MM-DD HH:mm:ss" in the browser's zone.
function localStamp(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

function lateMs(r: Run, nowMs: number): number | null {
  if (!r.lateAt) return null;
  const end = r.finishedAt ? timestampMs(r.finishedAt) : nowMs;
  return Math.max(end - timestampMs(r.lateAt), 0);
}

function durationMs(r: Run, nowMs: number): number | null {
  if (!r.startedAt) return null;
  return Math.max((r.finishedAt ? timestampMs(r.finishedAt) : nowMs) - timestampMs(r.startedAt), 0);
}

const linkProps = {
  color: "link",
  textDecoration: "none",
  _hover: { textDecoration: "underline" },
} as const;

const headProps = { fontSize: "12px", fontWeight: "semibold", color: "fg.muted", whiteSpace: "nowrap" } as const;

const rowHeight = "52px";

// RunsTable is the list of runs, in the style of Airflow's Dag Runs list: tall
// rows without lines between the links, and a click anywhere on a row opens
// the run.
export function RunsTable({ runs, nowMs, showJob = true }: Props) {
  const navigate = useNavigate();
  if (runs.length === 0) {
    return <EmptyState>No runs.</EmptyState>;
  }
  const longest = Math.max(1, ...runs.map((r) => durationMs(r, nowMs) ?? 0));
  const columns = ["State", "Run", ...(showJob ? ["Job"] : []), "Trigger", "Started", "Duration", "Late"];
  return (
    <Table.ScrollArea data-scroll="" borderWidth="1px" borderColor="card.border" rounded="md" bg="card.bg">
      <Table.Root aria-label="Runs" size="sm" stickyHeader>
        <Table.Header>
          <Table.Row bg="transparent">
            {columns.map((c) => (
              <Table.ColumnHeader key={c} {...headProps} bg="card.bg">
                {c}
              </Table.ColumnHeader>
            ))}
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {runs.map((r) => {
            const status = runStatus(r.status)[0];
            const href = `/runs/${r.id}`;
            const dur = durationMs(r, nowMs);
            const late = lateMs(r, nowMs);
            const TriggerIcon = triggerIcons[r.trigger] ?? LuCode;
            const started = r.startedAt ? timestampMs(r.startedAt) : null;
            return (
              <Table.Row
                key={r.id}
                bg="transparent"
                cursor="pointer"
                h={rowHeight}
                _hover={{ bg: { base: "blackAlpha.50", _dark: "whiteAlpha.50" } }}
                onClick={(e) => {
                  // A click on a link or button inside keeps its own action.
                  if ((e.target as HTMLElement).closest("a, button")) return;
                  void navigate(href);
                }}
              >
                <Table.Cell>
                  <StatusBadge status={status} />
                </Table.Cell>
                <Table.Cell>
                  <Link asChild fontFamily="mono" {...linkProps}>
                    <RouterLink to={href}>{r.id.slice(0, 8)}</RouterLink>
                  </Link>
                </Table.Cell>
                {showJob && (
                  <Table.Cell maxW="64">
                    <Flex gap="1" align="baseline" minW="0">
                      <Link asChild truncate title={r.jobName} {...linkProps}>
                        <RouterLink to={`/jobs/${encodeURIComponent(r.jobName)}`}>{r.jobName}</RouterLink>
                      </Link>
                      <Text as="span" color="fg.muted" flexShrink={0}>
                        v{r.jobVersion}
                      </Text>
                    </Flex>
                  </Table.Cell>
                )}
                <Table.Cell>
                  <Flex as="span" align="center" gap="1.5" display="inline-flex">
                    <Icon as={TriggerIcon} aria-hidden color="fg.muted" />
                    {runTrigger(r.trigger)}
                  </Flex>
                </Table.Cell>
                <Table.Cell whiteSpace="nowrap">
                  {started === null ? (
                    none
                  ) : (
                    <time dateTime={new Date(started).toISOString()} title={`${new Date(started).toISOString().replace("T", " ").slice(0, 19)} UTC`}>
                      {localStamp(started)}
                    </time>
                  )}
                </Table.Cell>
                <Table.Cell>
                  {dur === null ? (
                    none
                  ) : (
                    <Flex align="center" gap="2" minW="28">
                      <Text as="span" minW="14" fontVariantNumeric="tabular-nums">
                        {formatDuration(dur)}
                      </Text>
                      <Box flex="1" h="1.5" rounded="full" bg={{ base: "blackAlpha.100", _dark: "whiteAlpha.100" }} aria-hidden>
                        <Box
                          h="full"
                          rounded="full"
                          bg={`state.${statusStyle(status).state}.solid`}
                          style={{ width: `${Math.max((dur / longest) * 100, 3)}%` }}
                        />
                      </Box>
                    </Flex>
                  )}
                </Table.Cell>
                <Table.Cell>
                  {late !== null && (
                    <Badge rounded="full" px="2" py="0.5" fontSize="12px" bg="state.retrying.solid" color="white" title={`late by ${lateShort(late)}`}>
                      late {lateShort(late)}
                    </Badge>
                  )}
                </Table.Cell>
              </Table.Row>
            );
          })}
        </Table.Body>
      </Table.Root>
    </Table.ScrollArea>
  );
}
