import { createClient } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { InsightsService } from "../gen/ajs/v1/insights_pb";
import { RunService, TaskRunStatus } from "../gen/ajs/v1/run_pb";
import { Scope } from "../gen/ajs/v1/token_pb";
import { WebhookService } from "../gen/ajs/v1/webhook_pb";
import { backend, gridRow, jobEvent, jobFailure, runBrief, taskCell, taskStats, transportFor, validToken, webhook, eventWait } from "./backend";

// The fakes of the job page's RPCs, as the tabs will call them.
function clients(b: ReturnType<typeof backend>) {
  const transport = transportFor(b)((next) => (req) => {
    req.header.set("Authorization", `Bearer ${validToken}`);
    return next(req);
  });
  return {
    insights: createClient(InsightsService, transport),
    runs: createClient(RunService, transport),
    webhooks: createClient(WebhookService, transport),
  };
}

describe("backend fakes for the job tabs", () => {
  it("serves and records GetTaskGrid, GetTaskStats and ListJobFailures", async () => {
    const b = backend({
      taskGrid: { runs: [runBrief("r1")], rows: [gridRow("fetch", [taskCell(TaskRunStatus.SUCCEEDED)])] },
      taskStats: { tasks: [taskStats("fetch")] },
      jobFailures: [jobFailure("r1")],
    });
    const c = clients(b);
    expect((await c.insights.getTaskGrid({ jobName: "digest", runs: 25 })).rows[0].taskId).toBe("fetch");
    expect((await c.insights.getTaskStats({ jobName: "digest" })).tasks).toHaveLength(1);
    expect((await c.insights.listJobFailures({ jobName: "digest", limit: 5 })).failures[0].runId).toBe("r1");
    expect(b.getTaskGrid).toHaveBeenCalledWith(expect.objectContaining({ jobName: "digest", runs: 25 }));
    expect(b.getTaskStats).toHaveBeenCalledTimes(1);
    expect(b.listJobFailures).toHaveBeenCalledTimes(1);
  });

  it("ListJobEvents honours the name filter, the job and paging", async () => {
    const events = [jobEvent("e3", "close"), jobEvent("e2", "open"), jobEvent("e1", "close")];
    const b = backend({ jobEvents: { digest: events, other: [jobEvent("x", "close")] } });
    const c = clients(b);
    expect((await c.runs.listJobEvents({ jobName: "digest", name: "close" })).events.map((e) => e.id)).toEqual(["e3", "e1"]);
    const p1 = await c.runs.listJobEvents({ jobName: "digest", pageSize: 2 });
    expect(p1.events.map((e) => e.id)).toEqual(["e3", "e2"]);
    expect(p1.nextPageToken).not.toBe("");
    const p2 = await c.runs.listJobEvents({ jobName: "digest", pageSize: 2, pageToken: p1.nextPageToken });
    expect(p2.events.map((e) => e.id)).toEqual(["e1"]);
    expect(p2.nextPageToken).toBe("");
    expect(b.listJobEvents).toHaveBeenCalledTimes(3);
  });

  it("ListJobEventWaits honours openOnly and paging", async () => {
    const b = backend({
      jobEventWaits: { digest: [eventWait("a"), eventWait("b", { status: 2 }), eventWait("c")] },
    });
    const c = clients(b);
    expect((await c.runs.listJobEventWaits({ jobName: "digest" })).waits.map((w) => w.taskId)).toEqual(["a", "b", "c"]);
    const open = await c.runs.listJobEventWaits({ jobName: "digest", openOnly: true });
    expect(open.waits.map((w) => w.taskId)).toEqual(["a", "c"]);
    const page = await c.runs.listJobEventWaits({ jobName: "digest", pageSize: 1 });
    expect(page.waits).toHaveLength(1);
    expect(page.nextPageToken).not.toBe("");
  });

  it("ListWebhooks records its calls and refuses a token without admin", async () => {
    const b = backend({ webhooks: [webhook("w1", "digest"), webhook("w2", "other")], scopes: [Scope.READ] });
    const c = clients(b);
    expect(b.listWebhooks).not.toHaveBeenCalled();
    await expect(c.webhooks.listWebhooks({ jobName: "digest" })).rejects.toMatchObject({ code: 7 });
    expect(b.listWebhooks).toHaveBeenCalledTimes(1);

    b.scopes = [Scope.READ, Scope.ADMIN];
    expect((await c.webhooks.listWebhooks({ jobName: "digest" })).webhooks.map((w) => w.id)).toEqual(["w1"]);
  });
});
