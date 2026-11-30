import { timestampMs } from "@bufbuild/protobuf/wkt";
import { Box, Button, Field, HStack, NativeSelect, Text } from "@chakra-ui/react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { LuMaximize2, LuMinimize2 } from "react-icons/lu";

import { LogLevel } from "./gen/ajs/v1/run_pb";
import { localStamp } from "./pages/run/stamp";
import { redactText } from "./redact";
import { ErrorState, Loading } from "./ui/States";
import { useTaskLogs } from "./useTaskLogs";

// Airflow's level words, coloured with theme-aware text tokens (the state
// solids are fills and too dark as text on a dark card).
const levels: Record<LogLevel, { word: string; color: string; rank: number }> = {
  [LogLevel.UNSPECIFIED]: { word: "INFO", color: "status.green.fg", rank: 1 },
  [LogLevel.DEBUG]: { word: "DEBUG", color: "fg.muted", rank: 0 },
  [LogLevel.INFO]: { word: "INFO", color: "status.green.fg", rank: 1 },
  [LogLevel.WARN]: { word: "WARNING", color: "status.orange.fg", rank: 2 },
  [LogLevel.ERROR]: { word: "ERROR", color: "status.red.fg", rank: 3 },
};

// The level filter shows lines at a level or above.
const filters = [
  { value: "all", label: "All levels", min: 0 },
  { value: "info", label: "Info", min: 1 },
  { value: "warning", label: "Warning", min: 2 },
  { value: "error", label: "Error", min: 3 },
] as const;

type Props = {
  runId: string;
  // The spec task id.
  taskId: string;
  // A fan-out instance, or null for the whole task.
  instance: number | null;
  fanOut: boolean;
  // Attempt numbers recorded for the task, for the attempt filter.
  attempts: readonly number[];
  // The attempt shown (0 for every attempt) and how to pick another.
  attempt: number;
  onAttemptChange: (attempt: number) => void;
  // Poll for new lines while true.
  active: boolean;
};

// TaskLogsView is Airflow's log viewer: numbered monospace lines with the
// time and a coloured level word, a level and an attempt filter, and a full
// screen toggle. It follows new lines while active, staying at the bottom
// unless the reader scrolled up.
export function TaskLogsView({ runId, taskId, instance, fanOut, attempts, attempt, onAttemptChange, active }: Props) {
  const [level, setLevel] = useState<(typeof filters)[number]["value"]>("all");
  const [full, setFull] = useState(false);
  // Escape leaves full screen.
  useEffect(() => {
    if (!full) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setFull(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [full]);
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
  const box = useRef<HTMLOListElement>(null);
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
  const min = filters.find((f) => f.value === level)?.min ?? 0;
  const shown = logs.lines
    .map((l, i) => ({ l, n: i + 1 }))
    .filter(({ l }) => (levels[l.line?.level ?? LogLevel.UNSPECIFIED] ?? levels[LogLevel.UNSPECIFIED]).rank >= min);
  return (
    <Box
      {...(full
        ? { position: "fixed", inset: "0", zIndex: "modal", bg: "bg", p: "4", display: "flex", flexDirection: "column" }
        : {})}
    >
      <HStack gap="3" mb="2" wrap="wrap" fontSize="13px">
        <Field.Root width="auto" orientation="horizontal">
          <Field.Label>Level</Field.Label>
          <NativeSelect.Root size="sm" width="auto">
            <NativeSelect.Field value={level} onChange={(e) => setLevel(e.target.value as typeof level)}>
              {filters.map((f) => (
                <option key={f.value} value={f.value}>
                  {f.label}
                </option>
              ))}
            </NativeSelect.Field>
            <NativeSelect.Indicator />
          </NativeSelect.Root>
        </Field.Root>
        <Field.Root width="auto" orientation="horizontal">
          <Field.Label>Attempt</Field.Label>
          <NativeSelect.Root size="sm" width="auto">
            <NativeSelect.Field value={attempt} onChange={(e) => onAttemptChange(Number(e.target.value))}>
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
        <Button size="xs" variant="outline" ms="auto" aria-pressed={full} onClick={() => setFull((v) => !v)} title={full ? "Exit full screen" : "Full screen"}>
          {full ? <LuMinimize2 aria-hidden="true" /> : <LuMaximize2 aria-hidden="true" />}
          Full screen
        </Button>
      </HStack>
      {logs.error && <ErrorState message={logs.error} />}
      {logs.loading && logs.lines.length === 0 ? (
        <Loading />
      ) : logs.lines.length === 0 ? (
        <Text color="fg.muted">No log lines yet.</Text>
      ) : (
        <Box
          as="ol"
          role="log"
          aria-label="Task logs"
          ref={box}
          tabIndex={0}
          listStyleType="none"
          m="0"
          flex={full ? "1" : undefined}
          maxH={full ? undefined : "60vh"}
          overflow="auto"
          borderWidth="1px"
          borderColor="card.border"
          rounded="6px"
          py="2"
          bg="card.bg"
          fontFamily="mono"
          fontSize="12px"
          lineHeight="1.6"
          onScroll={(e) => {
            const el = e.currentTarget;
            atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8;
          }}
        >
          {shown.map(({ l, n }) => {
            const lv = levels[l.line?.level ?? LogLevel.UNSPECIFIED] ?? levels[LogLevel.UNSPECIFIED];
            const t = l.line?.time;
            return (
              <Box as="li" key={`${l.taskRowId}#${l.attempt}#${l.line?.seq ?? 0n}`} display="flex" gap="3" px="2" _hover={{ bg: "bg.muted" }}>
                <Text as="span" color="fg.muted" minW="3ch" textAlign="end" userSelect="none" flexShrink={0}>
                  {n}
                </Text>
                <Box as="span" whiteSpace="pre-wrap" wordBreak="break-word" minW="0">
                  <Text as="time" color="fg.muted">
                    {t ? `[${localStamp(timestampMs(t))}]` : ""}
                  </Text>{" "}
                  <Text as="span" color={lv.color} fontWeight="semibold">
                    {lv.word}
                  </Text>{" "}
                  -{" "}
                  {showSource && (
                    <Text as="span" color="fg.muted">
                      {l.taskRowId} #{l.attempt}{" "}
                    </Text>
                  )}
                  <span>{redactText(l.line?.message ?? "")}</span>
                </Box>
              </Box>
            );
          })}
        </Box>
      )}
    </Box>
  );
}
