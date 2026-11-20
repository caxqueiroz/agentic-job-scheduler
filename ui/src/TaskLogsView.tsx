import { timestampMs } from "@bufbuild/protobuf/wkt";
import { useLayoutEffect, useRef, useState } from "react";

import { Badge, ErrorBox } from "./components";
import { redactText } from "./redact";
import { logLevel } from "./status";
import { useTaskLogs } from "./useTaskLogs";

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
      <div className="log-controls">
        <label>
          Attempt{" "}
          <select value={attempt} onChange={(e) => setAttempt(Number(e.target.value))}>
            <option value={0}>all</option>
            {options.map((a) => (
              <option key={a} value={a}>
                #{a}
              </option>
            ))}
          </select>
        </label>
        {active && <span className="muted live">Following new lines.</span>}
      </div>
      <ErrorBox message={logs.error} />
      {logs.loading && logs.lines.length === 0 ? (
        <p className="muted">Loading…</p>
      ) : logs.lines.length === 0 ? (
        <p className="muted">No log lines yet.</p>
      ) : (
        <div
          className="logs"
          role="log"
          aria-label="Task logs"
          ref={box}
          onScroll={(e) => {
            const el = e.currentTarget;
            atBottom.current = el.scrollHeight - el.scrollTop - el.clientHeight < 8;
          }}
        >
          {logs.lines.map((l) => {
            const [label, tone] = logLevel(l.line?.level ?? 0);
            const t = l.line?.time;
            return (
              <div className="log-line" key={`${l.taskRowId}#${l.attempt}#${l.line?.seq ?? 0n}`}>
                <time className="muted">{t ? new Date(timestampMs(t)).toLocaleTimeString() : ""}</time>{" "}
                <Badge label={label} tone={tone} />{" "}
                {showSource && (
                  <span className="mono muted">
                    {l.taskRowId} #{l.attempt}{" "}
                  </span>
                )}
                <span className="log-msg">{redactText(l.line?.message ?? "")}</span>
              </div>
            );
          })}
        </div>
      )}
    </>
  );
}
