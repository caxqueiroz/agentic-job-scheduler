import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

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

// deployAndStart deploys a one-task job and starts a run of it; it returns
// the run's ID. The run stays pending: the e2e namespace has no worker.
async function deployAndStart(request: APIRequestContext, jobName: string): Promise<string> {
  await call(request, "ajs.v1.JobService/DeployJobVersion", {
    jobName,
    codeRef: "registry.example/e2e-digest:1",
    spec: {
      specFormat: 1,
      name: jobName,
      tasks: [{ id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" }],
    },
  });
  const started = await call<{ run: { id: string } }>(request, "ajs.v1.RunService/StartRun", { jobName });
  return started.run.id;
}

async function signIn(page: Page) {
  await page.goto("/");
  await page.getByLabel("API token").fill(token);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Namespace:")).toContainText("e2e");
}

// contrastOf computes, in the page, the WCAG contrast ratio of an element's
// text colour on its background colour.
function contrastOf(el: Element): number {
  const channels = (c: string) => (c.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
  const luminance = (c: string) => {
    const [r, g, b] = channels(c).map((v) => {
      const s = v / 255;
      return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
    });
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  const style = getComputedStyle(el);
  const [hi, lo] = [luminance(style.color), luminance(style.backgroundColor)].sort((a, b) => b - a);
  return (hi + 0.05) / (lo + 0.05);
}

// overflow reports how far the page is wider than the phone's screen: the
// document against the layout viewport, and the layout viewport against the
// device (a phone browser widens the layout viewport to fit a wide page).
async function overflow(page: Page) {
  const width = page.viewportSize()?.width ?? 0;
  const m = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
  return { ...m, width, fits: m.scroll <= m.inner && m.inner <= width };
}

async function expectNoSidewaysScroll(page: Page) {
  expect(await overflow(page)).toMatchObject({ fits: true });
}

test("dark mode: the page is dark and the run's status badge is readable", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  test.skip(info.project.name !== "laptop-dark", "dark-mode checks run in laptop-dark");
  const runID = await deployAndStart(request, `e2e-dark-${Date.now()}`);

  await signIn(page);
  await page.goto(`/runs/${runID}`);
  const badge = page.locator("h1 .badge");
  await expect(badge).toHaveText(/pending|running/);

  const scheme = await page.evaluate(() => ({
    dark: document.documentElement.classList.contains("dark"),
    colorScheme: getComputedStyle(document.documentElement).colorScheme,
  }));
  expect(scheme.dark || scheme.colorScheme === "dark", JSON.stringify(scheme)).toBe(true);
  const ratio = await badge.evaluate(contrastOf);
  expect(ratio, `badge contrast ${ratio.toFixed(2)}:1`).toBeGreaterThanOrEqual(4.5);
});

test("phone: navigate with the menu; no page scrolls sideways", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  test.skip(info.project.name !== "phone", "phone checks run in phone");
  const runID = await deployAndStart(request, `e2e-phone-${Date.now()}`);

  const viaMenu = async (item: string) => {
    await page.getByRole("button", { name: "Menu" }).click();
    const drawer = page.getByRole("dialog", { name: "Navigation" });
    await drawer.getByRole("link", { name: item }).click();
    await expect(drawer).toBeHidden();
  };

  await signIn(page);
  await viaMenu("Runs");
  await expect(page.getByRole("heading", { name: "Runs", level: 1 })).toBeVisible();
  await expectNoSidewaysScroll(page);
  await viaMenu("Jobs");
  await expect(page.getByRole("heading", { name: "Jobs", level: 1 })).toBeVisible();
  await expect(page.getByRole("table").first()).toBeVisible();
  await expectNoSidewaysScroll(page);

  await viaMenu("Runs");
  // Run IDs are UUIDv7: runs started close together share the 8-character
  // prefix the list shows, so the link is found by its target.
  await page.locator(`main a[href="/runs/${runID}"]`).click();
  await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
  await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);
  await expect(page.getByRole("heading", { name: "Summary" })).toBeVisible();
  await expectNoSidewaysScroll(page);

  // The check itself catches a page that is too wide.
  await page.evaluate(() => {
    const wide = document.createElement("div");
    wide.id = "e2e-wide";
    wide.style.width = "2000px";
    wide.style.height = "1px";
    document.querySelector("main")?.append(wide);
  });
  expect(await overflow(page)).toMatchObject({ fits: false });
});

test("a missing asset answers 404, not the app's HTML", async ({ request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  test.skip(info.project.name !== "laptop", "checked once, in laptop");
  const res = await request.get("/assets/RunsPage-0ld0ld0l.js");
  expect(res.status()).toBe(404);
  expect((await request.get("/runs/not-a-run")).status()).toBe(200);
});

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
