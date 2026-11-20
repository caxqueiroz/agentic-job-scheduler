import { useEffect, useRef, useState } from "react";

import { errorMessage } from "./api";
import type { TaskLog } from "./gen/ajs/v1/run_pb";
import { runPollMs } from "./status";
import { useClients } from "./useSession";
import { useVisible } from "./useQuery";

export type LogFilter = {
  runId: string;
  // The spec task id.
  taskId: string;
  // A fan-out instance, or undefined for every line of the task.
  itemIndex?: number;
  // 0 means every attempt.
  attempt: number;
  // True when new lines can only follow the lines already read: one attempt
  // of a single task row (a plain task or one instance). Lines of several
  // rows or attempts interleave in the API's (task, item, attempt, seq)
  // order (an earlier attempt's lines may still arrive during a retry), so
  // those are re-read from the start.
  appendOnly: boolean;
};

export const logPageSize = 500;

type Cursor = {
  key: string;
  lines: TaskLog[];
  seen: Set<string>;
  // Page token to re-read from: the token of the request that returned the
  // last page. ListTaskLogs returns no token on its last page, so lines added
  // later are only found by reading that page again.
  resume: string;
};

function lineKey(l: TaskLog): string {
  return `${l.taskRowId}#${l.attempt}#${l.line?.seq ?? 0n}`;
}

function filterKey(f: LogFilter): string {
  return JSON.stringify([f.runId, f.taskId, f.itemIndex ?? null, f.attempt, f.appendOnly]);
}

export type TaskLogs = { lines: TaskLog[]; error: string | null; loading: boolean };

// useTaskLogs reads the log lines of a task and, while active, polls for new
// ones every pollMs. When active turns false it reads once more, then stops.
// Changing the filter starts over; responses for an older filter are dropped.
export function useTaskLogs(f: LogFilter, active: boolean, pollMs = runPollMs): TaskLogs {
  const { runs } = useClients();
  const key = filterKey(f);
  const { runId, taskId, itemIndex, attempt, appendOnly } = f;
  const cursor = useRef<Cursor>({ key, lines: [], seen: new Set(), resume: "" });
  const [state, setState] = useState<TaskLogs & { key: string }>({ key, lines: [], error: null, loading: true });
  const visible = useVisible();

  useEffect(() => {
    // Cleared on cleanup, so reads of an older filter or state are dropped.
    let live = true;
    const current = () => live;
    if (cursor.current.key !== key) {
      cursor.current = { key, lines: [], seen: new Set(), resume: "" };
    }
    let timer: number | undefined;

    const readAll = async () => {
      const c = cursor.current;
      let token = appendOnly ? c.resume : "";
      const fresh: TaskLog[] = [];
      for (;;) {
        const res = await runs.listTaskLogs({
          runId,
          taskId,
          itemIndex,
          attempt,
          pageSize: logPageSize,
          pageToken: token,
        });
        if (!current()) return;
        fresh.push(...res.logs);
        if (res.nextPageToken === "") break;
        token = res.nextPageToken;
      }
      if (appendOnly) {
        for (const l of fresh) {
          const k = lineKey(l);
          if (!c.seen.has(k)) {
            c.seen.add(k);
            c.lines.push(l);
          }
        }
        c.resume = token;
      } else {
        c.lines = fresh;
        c.seen = new Set(fresh.map(lineKey));
      }
      setState({ key, lines: [...c.lines], error: null, loading: false });
    };

    const tick = async () => {
      try {
        await readAll();
      } catch (err) {
        if (current()) setState({ key, lines: [...cursor.current.lines], error: errorMessage(err), loading: false });
      }
      if (current() && active && visible) {
        timer = window.setTimeout(() => void tick(), pollMs);
      }
    };
    void tick();
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [key, runId, taskId, itemIndex, attempt, appendOnly, active, visible, pollMs, runs]);

  if (state.key !== key) {
    return { lines: [], error: null, loading: true };
  }
  return { lines: state.lines, error: state.error, loading: state.loading };
}
