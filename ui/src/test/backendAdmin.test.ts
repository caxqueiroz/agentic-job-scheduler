// The admin fakes of backend.tsx behave like the API: the admin pages' tests
// rely on them.
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { bearer, makeClients } from "../api";
import { Scope } from "../gen/ajs/v1/token_pb";
import { backend, t0, token, transportFor, validToken, webhook, type Backend } from "./backend";

function clients(b: Backend) {
  return makeClients(transportFor(b)(bearer(() => validToken, () => {})));
}

async function code(p: Promise<unknown>): Promise<Code | undefined> {
  try {
    await p;
    return undefined;
  } catch (err) {
    return ConnectError.from(err).code;
  }
}

describe("admin fakes", () => {
  it("deny every admin RPC without scope admin, recording the call", async () => {
    const b = backend({ scopes: [Scope.READ, Scope.RUN, Scope.APPROVE] });
    const c = clients(b);
    const calls: [Promise<unknown>, unknown][] = [
      [c.tokens.listTokens({}), b.listTokens],
      [c.tokens.createToken({ name: "x", scopes: [Scope.READ] }), b.createToken],
      [c.tokens.revokeToken({ id: "tok-1" }), b.revokeToken],
      [c.notifications.getNotificationSettings({}), b.getNotificationSettings],
      [c.notifications.setSlackWebhook({ url: "https://hooks.slack.com/services/T/B/synthetic", events: ["run_failed"] }), b.setSlackWebhook],
      [c.notifications.deleteSlackWebhook({}), b.deleteSlackWebhook],
      [c.notifications.sendTestNotification({}), b.sendTestNotification],
      [c.webhooks.listWebhooks({ jobName: "" }), b.listWebhooks],
      [c.webhooks.createWebhook({ jobName: "digest" }), b.createWebhook],
      [c.webhooks.createEventWebhook({ jobName: "digest", eventName: "go" }), b.createEventWebhook],
      [c.webhooks.deleteWebhook({ jobName: "digest" }), b.deleteWebhook],
      [c.webhooks.deleteEventWebhook({ jobName: "digest", eventName: "go" }), b.deleteEventWebhook],
    ];
    for (const [p, spy] of calls) {
      expect(await code(p)).toBe(Code.PermissionDenied);
      expect(spy).toHaveBeenCalledTimes(1);
    }
  });

  it("answers getTaskQueue with scope run, and admin implies it", async () => {
    const reader = backend({ scopes: [Scope.READ] });
    expect(await code(clients(reader).workers.getTaskQueue({ jobName: "digest" }))).toBe(Code.PermissionDenied);
    expect(reader.getTaskQueue).toHaveBeenCalledWith(expect.objectContaining({ jobName: "digest" }));
    for (const scopes of [[Scope.RUN], [Scope.ADMIN]]) {
      const b = backend({ scopes });
      expect((await clients(b).workers.getTaskQueue({ jobName: "digest" })).taskQueue).toBe("ajs-digest");
    }
  });

  it("fails getTaskQueue for a job named in taskQueueErrors", async () => {
    const b = backend({ taskQueueErrors: { beta: new ConnectError("queue lookup failed", Code.Unavailable) } });
    const c = clients(b);
    expect(await code(c.workers.getTaskQueue({ jobName: "beta" }))).toBe(Code.Unavailable);
    expect((await c.workers.getTaskQueue({ jobName: "digest" })).taskQueue).toBe("ajs-digest");
  });

  it("creates, lists and revokes tokens", async () => {
    const b = backend({ scopes: [Scope.ADMIN], tokens: [token("tok-1", "ui-token")] });
    const c = clients(b);
    const made = await c.tokens.createToken({ name: "deploy-bot", scopes: [Scope.READ, Scope.RUN] });
    expect(made.secret).toBe("ajs_new-secret");
    expect(made.namespace).toBe("team-a");
    expect(made.token?.name).toBe("deploy-bot");
    expect(made.token?.scopes).toEqual([Scope.READ, Scope.RUN]);
    expect(b.createToken).toHaveBeenCalledWith(expect.objectContaining({ name: "deploy-bot" }));
    // Newest first, like the API.
    expect((await c.tokens.listTokens({})).tokens.map((t) => t.name)).toEqual(["deploy-bot", "ui-token"]);

    const revoked = await c.tokens.revokeToken({ id: "tok-1" });
    expect(revoked.token?.revokedAt).toBeDefined();
    expect(b.tokens.find((t) => t.id === "tok-1")?.revokedAt).toBeDefined();
    expect(b.revokeToken).toHaveBeenCalledWith(expect.objectContaining({ id: "tok-1" }));
    expect(await code(c.tokens.revokeToken({ id: "missing" }))).toBe(Code.NotFound);
  });

  it("sets, tests and deletes the Slack webhook", async () => {
    const b = backend({ scopes: [Scope.ADMIN] });
    const c = clients(b);
    expect((await c.notifications.getNotificationSettings({})).settings?.slackSet).toBe(false);
    expect((await c.notifications.sendTestNotification({})).slackStatus).toBe(200);
    expect(await code(c.notifications.deleteSlackWebhook({}))).toBe(Code.NotFound);

    const set = await c.notifications.setSlackWebhook({
      url: "https://hooks.slack.com/services/T/B/synthetic",
      events: ["run_failed"],
      jobs: ["digest"],
    });
    expect(set.settings).toMatchObject({ slackSet: true, slackHost: "hooks.slack.com", events: ["run_failed"], jobs: ["digest"] });
    expect((await c.notifications.getNotificationSettings({})).settings).toMatchObject({ slackSet: true, events: ["run_failed"] });

    expect((await c.notifications.sendTestNotification({})).slackStatus).toBe(200);
    b.slackTestError = new ConnectError("slack answered HTTP 404", Code.Unavailable);
    expect(await code(c.notifications.sendTestNotification({}))).toBe(Code.Unavailable);

    await c.notifications.deleteSlackWebhook({});
    expect(b.notification.slackSet).toBe(false);
    expect(b.deleteSlackWebhook).toHaveBeenCalledTimes(2);
  });

  it("lists every job's webhooks for an empty job name, and one job's otherwise", async () => {
    const b = backend({
      scopes: [Scope.ADMIN],
      webhooks: [
        webhook("w3", "beta", { eventName: "zeta" }),
        webhook("w1", "digest"),
        webhook("w2", "beta"),
        webhook("w4", "beta", { eventName: "alpha" }),
      ],
    });
    const c = clients(b);
    expect((await c.webhooks.listWebhooks({ jobName: "" })).webhooks.map((w) => w.id)).toEqual(["w2", "w4", "w3", "w1"]);
    expect((await c.webhooks.listWebhooks({ jobName: "digest" })).webhooks.map((w) => w.id)).toEqual(["w1"]);
  });

  it("replaces a job's run or event webhook on create, and deletes them", async () => {
    const b = backend({ scopes: [Scope.ADMIN], webhooks: [webhook("w1", "digest"), webhook("w2", "digest", { eventName: "go" })] });
    const c = clients(b);
    const run = await c.webhooks.createWebhook({ jobName: "digest" });
    expect(run.secret).toBe("whsec_new");
    expect(run.webhook?.id).not.toBe("w1");
    expect(run.webhook?.eventName).toBe("");
    const ev = await c.webhooks.createEventWebhook({ jobName: "digest", eventName: "go" });
    expect(ev.secret).toBe("whsec_new");
    expect(ev.webhook?.eventName).toBe("go");
    expect(ev.webhook?.id).not.toBe(run.webhook?.id);
    expect(b.webhooks.map((w) => w.id).sort()).toEqual([run.webhook?.id, ev.webhook?.id].sort());

    await c.webhooks.deleteEventWebhook({ jobName: "digest", eventName: "go" });
    expect(b.webhooks.map((w) => w.id)).toEqual([run.webhook?.id]);
    await c.webhooks.deleteWebhook({ jobName: "digest" });
    expect(b.webhooks).toEqual([]);
    expect(await code(c.webhooks.deleteWebhook({ jobName: "digest" }))).toBe(Code.NotFound);
    expect(b.createWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "digest" }));
    expect(b.deleteEventWebhook).toHaveBeenCalledWith(expect.objectContaining({ jobName: "digest", eventName: "go" }));
  });

  it("builds tokens created at t0", () => {
    expect(token("tok-9", "deploy-bot").createdAt).toEqual(timestampFromMs(t0));
  });
});
