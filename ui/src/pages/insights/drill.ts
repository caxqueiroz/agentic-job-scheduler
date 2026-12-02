import type { FailureClass, RunStatus } from "../../gen/ajs/v1/run_pb";
import { filtersToParams, noFilters } from "../runsFilters";

const pad = (n: number) => String(n).padStart(2, "0");

// localInput is an instant as the Runs page's after and before fields hold
// it: local YYYY-MM-DDTHH:mm.
function localInput(d: Date): string {
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export type DrillOptions = {
  job?: string;
  statuses?: RunStatus[];
  classes?: FailureClass[];
  late?: boolean;
  // Runs created in [from, to).
  from?: Date;
  to?: Date;
};

// runsHref is the Runs page filtered to the runs behind a bar, cell or row.
export function runsHref(opts: DrillOptions): string {
  const q = filtersToParams({
    ...noFilters,
    job: opts.job ?? "",
    statuses: opts.statuses ?? [],
    classes: opts.classes ?? [],
    late: opts.late ?? false,
    after: opts.from ? localInput(opts.from) : "",
    before: opts.to ? localInput(opts.to) : "",
  }).toString();
  return q ? `/runs?${q}` : "/runs";
}

export type Window = { from: Date; to: Date };

// bucketWindows is the window of each bucket, given the bucket starts in
// order: from its start to the next one's (the last runs to the range's
// end), clipped to the range. A week that starts before the range begins at
// the range's start.
export function bucketWindows(starts: readonly number[], range: Window): Window[] {
  const lo = range.from.getTime();
  const hi = range.to.getTime();
  return starts.map((s, i) => ({
    from: new Date(Math.max(s, lo)),
    to: new Date(Math.min(i + 1 < starts.length ? starts[i + 1] : hi, hi)),
  }));
}
