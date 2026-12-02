import { useCallback, useMemo } from "react";
import { useSearchParams } from "react-router";

// useSearchState keeps page state (filters, search text) in the URL's search
// params. A key equal to its default is left out, so a clean URL means the
// defaults. Changes replace the history entry instead of pushing one.
export function useSearchState<T extends Record<string, string>>(defaults: T): [T, (patch: Partial<T>) => void] {
  const [params, setParams] = useSearchParams();
  const defaultsKey = JSON.stringify(defaults);
  const state = useMemo(() => {
    const base: Record<string, string> = JSON.parse(defaultsKey) as Record<string, string>;
    const out: Record<string, string> = {};
    for (const key of Object.keys(base)) {
      out[key] = params.get(key) ?? base[key];
    }
    return out as T;
  }, [params, defaultsKey]);

  const update = useCallback(
    (patch: Partial<T>) => {
      setParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          const base: Record<string, string> = JSON.parse(defaultsKey) as Record<string, string>;
          for (const [key, value] of Object.entries(patch)) {
            if (value === undefined || value === base[key]) {
              next.delete(key);
            } else {
              next.set(key, value);
            }
          }
          return next;
        },
        { replace: true },
      );
    },
    [setParams, defaultsKey],
  );
  return [state, update];
}
