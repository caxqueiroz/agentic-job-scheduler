import { useCallback, useEffect, useRef, useState } from "react";

import { errorMessage } from "./api";

export type Query<T> = {
  data: T | undefined;
  error: string | null;
  loading: boolean;
  reload: () => void;
};

export type QueryOptions<T> = {
  // Re-fetch every pollMs while it returns a number and the tab is visible.
  // Return null to stop (for example once a run has finished).
  pollMs?: (data: T | undefined) => number | null;
};

type State<T> = { key: string; data?: T; error: string | null; loading: boolean };

// useVisible reports whether the tab is visible; polling pauses while hidden.
export function useVisible(): boolean {
  const [visible, setVisible] = useState(() => document.visibilityState !== "hidden");
  useEffect(() => {
    const onChange = () => setVisible(document.visibilityState !== "hidden");
    document.addEventListener("visibilitychange", onChange);
    return () => document.removeEventListener("visibilitychange", onChange);
  }, []);
  return visible;
}

// useQuery runs fetcher when key changes, and again on reload() or on the
// poll interval. Responses for an older key are dropped.
export function useQuery<T>(key: string, fetcher: () => Promise<T>, opts: QueryOptions<T> = {}): Query<T> {
  const [state, setState] = useState<State<T>>({ key, error: null, loading: true });
  const [tick, setTick] = useState(0);
  const visible = useVisible();
  const fetcherRef = useRef(fetcher);
  useEffect(() => {
    fetcherRef.current = fetcher;
  });

  useEffect(() => {
    let live = true;
    setState((s) => (s.key === key ? { ...s, loading: true } : { key, error: null, loading: true }));
    fetcherRef.current().then(
      (data) => {
        if (live) setState({ key, data, error: null, loading: false });
      },
      (err: unknown) => {
        if (live) setState((s) => ({ ...s, key, error: errorMessage(err), loading: false }));
      },
    );
    return () => {
      live = false;
    };
  }, [key, tick]);

  const current = state.key === key;
  const data = current ? state.data : undefined;
  const interval = state.loading || !current ? null : (opts.pollMs?.(data) ?? null);
  useEffect(() => {
    if (interval === null || !visible) {
      return;
    }
    const id = window.setTimeout(() => setTick((t) => t + 1), interval);
    return () => window.clearTimeout(id);
  }, [interval, visible, state]);

  const reload = useCallback(() => setTick((t) => t + 1), []);
  return {
    data,
    error: current ? state.error : null,
    loading: state.loading || !current,
    reload,
  };
}
