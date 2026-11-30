import { useQuery as useTanstackQuery } from "@tanstack/react-query";
import { useCallback, useContext, useEffect, useRef, useState } from "react";

import { errorMessage } from "./api";
import { SessionContext } from "./useSession";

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
// poll interval. Responses for an older key are dropped. It is built on
// TanStack Query: the key is the cache key, and the cache is not kept after
// the page unmounts, so a page always opens on a loading state.
export function useQuery<T>(key: string, fetcher: () => Promise<T>, opts: QueryOptions<T> = {}): Query<T> {
  // The key is scoped by the session (namespace and sign-in count), so an
  // answer fetched for one session is never reused by another.
  const sess = useContext(SessionContext);
  const scope = sess ? `${sess.session?.namespace ?? ""}#${sess.epoch}` : "";
  const fetcherRef = useRef(fetcher);
  const pollRef = useRef(opts.pollMs);
  useEffect(() => {
    fetcherRef.current = fetcher;
    pollRef.current = opts.pollMs;
  });

  const q = useTanstackQuery<T, Error>({
    queryKey: [scope, key],
    queryFn: () => fetcherRef.current(),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchIntervalInBackground: false,
    refetchInterval: (query) => pollRef.current?.(query.state.data) ?? false,
  });

  const { refetch } = q;
  const reload = useCallback(() => void refetch(), [refetch]);
  return {
    data: q.data,
    error: q.error ? errorMessage(q.error) : null,
    loading: q.isPending || (q.isFetching && q.data === undefined),
    reload,
  };
}
