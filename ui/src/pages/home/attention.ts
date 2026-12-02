import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { JobSummary } from "../../gen/ajs/v1/insights_pb";
import type { Run } from "../../gen/ajs/v1/run_pb";

export type Reason = "Failed" | "Late" | "Waiting for approval" | "Waiting for event";

// The status StateIcon shows for each reason (theme.ts statusStyle).
export const reasonStatus: Record<Reason, string> = {
  Failed: "failed",
  Late: "late",
  "Waiting for approval": "waiting for approval",
  "Waiting for event": "waiting for event",
};

export type AttentionItem = { key: string; job: string; reason: Reason; runId: string; at: number };

const ms = (t: Timestamp | undefined) => (t ? timestampMs(t) : 0);

// attentionItems merges jobs whose latest run failed with late runs and runs
// waiting for an approval or an event, newest first. A run shows once, under
// the first reason that lists it (failed, late, approval, event).
export function attentionItems(src: { failedJobs: readonly JobSummary[]; late: readonly Run[]; approval: readonly Run[]; event: readonly Run[] }): AttentionItem[] {
  const seen = new Set<string>();
  const items: AttentionItem[] = [];
  for (const j of src.failedJobs) {
    const r = j.recentRuns[0];
    if (!r || seen.has(r.id)) continue;
    seen.add(r.id);
    items.push({ key: `job:${j.name}`, job: j.name, reason: "Failed", runId: r.id, at: ms(r.finishedAt ?? r.startedAt ?? r.createdAt) });
  }
  const add = (runs: readonly Run[], reason: Reason) => {
    for (const r of runs) {
      if (seen.has(r.id)) continue;
      seen.add(r.id);
      items.push({ key: `run:${r.id}`, job: r.jobName, reason, runId: r.id, at: ms(r.startedAt ?? r.createdAt) });
    }
  };
  add(src.late, "Late");
  add(src.approval, "Waiting for approval");
  add(src.event, "Waiting for event");
  return items.sort((a, b) => b.at - a.at);
}

// hasMore is true when any answered list has another page: its count is a floor.
export function hasMore(pages: readonly ({ nextPageToken: string } | undefined)[]): boolean {
  return pages.some((p) => p !== undefined && p.nextPageToken !== "");
}
