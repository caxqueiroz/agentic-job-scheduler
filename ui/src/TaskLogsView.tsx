import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Badge, Box, Field, HStack, NativeSelect, Text } from "@chakra-ui/react";
import { useLayoutEffect, useRef, useState } from "react";

import { redactText } from "./redact";
import { logLevel, type Tone } from "./status";
import type { StatusPalette } from "./theme";
import { ErrorState, Loading } from "./ui/States";
import { useTaskLogs } from "./useTaskLogs";

// Log levels are not statuses; the level word is the label, the palette a hint.
const levelPalette: Record<Tone, StatusPalette> = { neutral: "gray", info: "blue", ok: "green", warn: "orange", bad: "red" };

type Props = {
  runId: string;
  // The spec task id.
  taskId: string;
  // A fan-out instance, or null for the whole task.
  instance: number | null;
  fanOut: boolean;
  // Attempt numbers recorded for the task, for the attempt filter.
  attempts: readonly number[];
  // Poll for new lines while true.
  active: boolean;
};

// TaskLogsView shows a task's log lines and follows new ones while the task
// runs. It stays at the bottom unless the reader scrolled up.
export function TaskLogsView({ runId, taskId, instance, fanOut, attempts, active }: Props) {
  const [attempt, setAttempt] = useState(0);
  const logs = useTaskLogs(
    {
      runId,
      taskId,
      itemIndex: instance ?? undefined,
      attempt,
      // Only one attempt of one row is append-only: a retry can run while
      // the previous attempt's last lines are still being shipped, and those
      // sort before the newer attempt's lines.
      appendOnly: (!fanOut || instance !== null) && attempt !== 0,
    },
    active,
  );
  const box = useRef<HTMLDivElement>(null);
  const atBottom = useRef(true);
  useLayoutEffect(() => {
    const el = box.current;
    if (el && atBottom.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [logs.lines.length]);

  // Show which row and attempt a line is from when several are listed.
  const showSource = attempt === 0 || (fanOut && instance === null);
  const options = [...new Set(attempts)].sort((a, b) => a - b);
  return (
    <>
      <HStack gap="4" mb="2" wrap="wrap">
        <Field.Root width="auto" orientation="horizontal">
          <Field.Label>Attempt</Field.Label>
          <NativeSelect.Root size="sm" width="auto">
            <NativeSelect.Field value={attempt} onChange={(e) => setAttempt(Number(e.target.value))}>
              <option value={0}>all</option>
              {options.map((a) => (
                <option key={a} value={a}>
                  #{a}
                </option>
              ))}
            </NativeSelect.Field>
            <NativeSelect.Indicator />
          </NativeSelect.Root>
        </Field.Root>
        {active && <Text color="fg.muted">Following new lines.</Text>}
      </HStack>
      {logs.error && <ErrorState message={logs.error} />}
      {logs.loading && logs.lines.length === 0 ? (
        <Loading />
      ) : logs.lines.length === 0 ? (
        <Text color="fg.muted">No log lines yet.</Text>
      ) : (
        <Box
          role="log"
          aria-label="Task logs"
          ref={box}
          tabIndex={0}
          maxH="16rem"
          overflow="auto"
          borderWidth="1px"
          rounded="md"
          p="2"
          bg="bg.muted"
          fontFamily="mono"
          fontSize="xs"
          onScroll={(e) => {
            const el = e.currentTarget;
            atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8;
          }}
        >
          {logs.lines.map((l) => {
            const [label, tone] = logLevel(l.line?.level ?? 0);
            const t = l.line?.time;
            const palette = levelPalette[tone];
            return (
              <Box key={`${l.taskRowId}#${l.attempt}#${l.line?.seq ?? 0n}`} whiteSpace="pre-wrap" wordBreak="break-word">
                <Text as="time" color="fg.muted">
                  {t ? new Date(timestampMs(t)).toLocaleTimeString() : ""}
                </Text>{" "}
                <Badge
                  variant="outline"
                  size="sm"
                  color={`status.${palette}.fg`}
                  bg={`status.${palette}.bg`}
                  borderColor={`status.${palette}.border`}
                  borderWidth="1px"
                >
                  {label}
                </Badge>{" "}
                {showSource && (
                  <Text as="span" color="fg.muted">
                    {l.taskRowId} #{l.attempt}{" "}
                  </Text>
                )}
                <span>{redactText(l.line?.message ?? "")}</span>
              </Box>
            );
          })}
        </Box>
      )}
    </>
  );
}
