import { expect, test, type APIRequestContext } from "@playwright/test";

// One flow against the local stack: deploy a job and start a run over the
// API, then sign in, find the job and its graph, open the run and cancel it.
// Synthetic data only.

const apiURL = process.env.AJS_E2E_API_URL ?? "http://127.0.0.1:8080";
const token = process.env.AJS_E2E_TOKEN ?? "";

async function call<T>(request: APIRequestContext, method: string, body: object): Promise<T> {
  const res = await request.post(`${apiURL}/${method}`, {
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    data: body,
  });
  expect(res.ok(), `${method}: HTTP ${res.status()} ${await res.text()}`).toBeTruthy();
  return (await res.json()) as T;
}

test("sign in, see a job's graph, open a run and cancel it", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-digest-${info.project.name}-${Date.now()}`;

  await call(request, "ajs.v1.JobService/DeployJobVersion", {
    jobName,
    codeRef: "registry.example/e2e-digest:1",
    spec: {
      specFormat: 1,
      name: jobName,
      tasks: [
        { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" },
        { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
        { id: "summarize", kind: "TASK_KIND_LLM", function: "digest:summarize" },
      ],
      edges: [
        { from: "fetch", to: "summarize" },
        { from: "summarize", to: "publish" },
      ],
    },
  });
  const started = await call<{ run: { id: string } }>(request, "ajs.v1.RunService/StartRun", {
    jobName,
    inputs: { topic: "weather" },
  });
  const runID = started.run.id;

  await page.goto("/");
  await page.getByLabel("API token").fill(token);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Namespace:")).toContainText("e2e");

  await page.getByLabel("Search", { exact: true }).fill(jobName);
  await page.getByRole("link", { name: jobName }).click();
  await expect(page.getByRole("heading", { name: jobName })).toBeVisible();
  const tasks = page.getByRole("list", { name: "Tasks" });
  await expect(tasks).toContainText("summarize");
  await expect(tasks).toContainText("after fetch");

  await page.getByRole("link", { name: runID.slice(0, 8) }).click();
  await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
  await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);
  await expect(page.getByText("Total cost").locator("..")).toContainText("none recorded");

  page.once("dialog", (d) => void d.accept());
  await page.getByRole("button", { name: "Cancel run" }).click();
  await expect(page.locator("h1 .badge")).toHaveText(/cancelling|cancelled/);
  await expect(page.getByRole("button", { name: "Cancel run" })).toBeHidden();
});

// The e2e namespace has no Python worker, so this flow uses an approval task
// (the orchestrator runs it) and stores its log lines over the API as a worker
// would.
test("follow a waiting approval's logs live and approve it", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-review-${info.project.name}-${Date.now()}`;

  await call(request, "ajs.v1.JobService/DeployJobVersion", {
    jobName,
    codeRef: "registry.example/e2e-review:1",
    spec: {
      specFormat: 1,
      name: jobName,
      tasks: [
        { id: "review", kind: "TASK_KIND_APPROVAL", config: { message: "Publish the e2e digest?" } },
        { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
      ],
      edges: [{ from: "review", to: "publish" }],
    },
  });
  const started = await call<{ run: { id: string } }>(request, "ajs.v1.RunService/StartRun", {
    jobName,
    trigger: "RUN_TRIGGER_MANUAL",
  });
  const runID = started.run.id;

  type GetRun = { approvals?: { taskId: string; status: string }[] };
  await expect
    .poll(async () => (await call<GetRun>(request, "ajs.v1.RunService/GetRun", { runId: runID })).approvals?.[0]?.status, {
      timeout: 30_000,
    })
    .toBe("APPROVAL_STATUS_WAITING");

  const appendLog = (seq: number, message: string) =>
    call(request, "ajs.v1.WorkerService/AppendTaskLogs", {
      runId: runID,
      taskId: "review",
      attempt: 1,
      lines: [{ seq: String(seq), level: "LOG_LEVEL_INFO", message }],
    });
  await appendLog(0, "asked a reviewer");

  try {
    await page.goto("/");
    await page.getByLabel("API token").fill(token);
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page.getByText("Namespace:")).toContainText("e2e");

    await page.goto(`/runs/${runID}/tasks/review`);
    await expect(page.locator("h1 .badge")).toHaveText("waiting for approval");
    const logs = page.getByRole("log", { name: "Task logs" });
    await expect(logs).toContainText("asked a reviewer");
    // A line stored while the page is open shows up without a reload.
    await appendLog(1, "sent a reminder");
    await expect(logs).toContainText("sent a reminder");

    const review = page.getByRole("group", { name: "Approval review" });
    await expect(review).toContainText("Publish the e2e digest?");
    await review.getByLabel("Comment").fill("ship it");
    await review.getByRole("button", { name: "Approve" }).click();
    await expect(review.locator(".badge")).toHaveText("approved");
    await expect(review).toContainText("ship it");
    await expect(review.getByRole("button", { name: "Approve" })).toBeHidden();

    await page.goto(`/runs/${runID}`);
    await expect(page.getByText("Trigger", { exact: true }).locator("..")).toContainText("manual");
  } finally {
    // publish waits for a Python worker that this namespace does not have.
    await call(request, "ajs.v1.RunService/CancelRun", { runId: runID });
  }
});
