import { useCallback } from "react";
import { useSearchParams } from "react-router";

// The task panel is part of the URL: ?task=<task row id> opens it, and
// &attempt=<n> picks one attempt in it. Other parameters are kept.
export type TaskSelection = {
  task: string;
  // 0 when no attempt is picked.
  attempt: number;
  // select opens the panel on a task (and an attempt of it, when given).
  select: (task: string, attempt?: number) => void;
  clear: () => void;
};

export function useTaskSelection(): TaskSelection {
  const [params, setParams] = useSearchParams();
  const task = params.get("task") ?? "";
  const n = Number.parseInt(params.get("attempt") ?? "", 10);
  const attempt = Number.isInteger(n) && n > 0 ? n : 0;
  const select = useCallback(
    (next: string, at = 0) =>
      setParams((p) => {
        const q = new URLSearchParams(p);
        q.set("task", next);
        if (at > 0) q.set("attempt", String(at));
        else q.delete("attempt");
        return q;
      }),
    [setParams],
  );
  const clear = useCallback(
    () =>
      setParams((p) => {
        const q = new URLSearchParams(p);
        q.delete("task");
        q.delete("attempt");
        return q;
      }),
    [setParams],
  );
  return { task, attempt, select, clear };
}
