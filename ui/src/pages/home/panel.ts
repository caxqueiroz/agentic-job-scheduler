import type { Query } from "../../useQuery";

export type PanelState = { error: string | null; reload: () => void; loading: boolean; ready: boolean };

export const panelOf = (q: Query<unknown>): PanelState => ({ error: q.error, reload: q.reload, loading: q.loading, ready: q.data !== undefined });

// panelOfAll is one state for a card fed by several queries: ready when all
// have answered, failed when any failed; Retry reloads them all.
export function panelOfAll(qs: Query<unknown>[]): PanelState {
  const failed = qs.find((q) => q.error);
  return {
    error: failed?.error ?? null,
    reload: () => qs.forEach((q) => q.reload()),
    loading: qs.some((q) => q.loading),
    ready: qs.every((q) => q.data !== undefined),
  };
}
