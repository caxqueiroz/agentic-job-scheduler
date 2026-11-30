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

// deployScheduled deploys a one-task job with a weekly schedule, so the
// Schedules page has a row for it. The run it starts stays pending too.
async function deployScheduled(request: APIRequestContext, jobName: string) {
  await call(request, "ajs.v1.JobService/DeployJobVersion", {
    jobName,
    codeRef: "registry.example/e2e-digest:1",
    spec: {
      specFormat: 1,
      name: jobName,
      tasks: [{ id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" }],
      schedule: { cron: "0 9 * * 1", timezone: "UTC" },
    },
  });
}

// section finds a page section by its heading.
function section(page: Page, title: string) {
  return page.locator("section").filter({ has: page.getByRole("heading", { name: title, exact: true }) });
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
  // The text sits on the nearest ancestor with an opaque background.
  let bg: Element | null = el;
  while (bg && /rgba\(.*,\s*0\)$|transparent/.test(getComputedStyle(bg).backgroundColor)) {
    bg = bg.parentElement;
  }
  const back = bg ? getComputedStyle(bg).backgroundColor : "rgb(255, 255, 255)";
  const [hi, lo] = [luminance(style.color), luminance(back)].sort((a, b) => b - a);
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

  // Home is dark too, and a health tile's state is readable.
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Home", level: 1 })).toBeVisible();
  const health = section(page, "Health");
  const apiState = health.getByText("OK", { exact: true }).first();
  await expect(apiState).toBeVisible();
  const tileRatio = await apiState.evaluate(contrastOf);
  expect(tileRatio, `health tile contrast ${tileRatio.toFixed(2)}:1`).toBeGreaterThanOrEqual(4.5);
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
  await expect(page.getByRole("heading", { name: "Home", level: 1 })).toBeVisible();
  await expect(section(page, "Health")).toBeVisible();
  await expectNoSidewaysScroll(page);
  await viaMenu("Schedules");
  await expect(page.getByRole("heading", { name: "Schedules", level: 1 })).toBeVisible();
  await expect(section(page, "All schedules")).toBeVisible();
  await expectNoSidewaysScroll(page);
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

  await page.goto("/jobs");
  await page.getByLabel("Search", { exact: true }).fill(jobName);
  await page.getByRole("link", { name: jobName }).click();
  await expect(page.getByRole("heading", { name: jobName })).toBeVisible();
  // The job page opens on its Overview tab.
  await expect(page).toHaveURL(new RegExp(`/jobs/${jobName}/overview$`));
  await page.getByRole("navigation", { name: "Job pages" }).getByRole("link", { name: "Graph" }).click();
  const tasks = page.getByRole("list", { name: "Tasks" });
  await expect(tasks).toContainText("summarize");
  await expect(tasks).toContainText("after fetch");

  await page.getByRole("navigation", { name: "Job pages" }).getByRole("link", { name: "Runs" }).click();
  await page.locator(`main a[href="/runs/${runID}"]`).click();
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

test("home, jobs and schedules show the stack's state", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-pages-${info.project.name}-${Date.now()}`;
  await deployScheduled(request, jobName);
  const started = await call<{ run: { id: string } }>(request, "ajs.v1.RunService/StartRun", { jobName });
  const runID = started.run.id;

  try {
    await signIn(page);
    // Sign-in lands on Home.
    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByRole("heading", { name: "Home", level: 1 })).toBeVisible();

    const health = section(page, "Health");
    await expect(health).toContainText(/API\s*OK/);

    const last24 = section(page, "Last 24 hours");
    await expect(last24).toContainText(/Pending\s*\d+/);
    await expect(last24.getByRole("link", { name: /^Failed\s*\d+$/ })).toHaveAttribute("href", /^\/runs\?.*status=/);

    // Jobs: a row for the job, a bar for its run, and the run's page.
    await page.goto("/jobs");
    await page.getByLabel("Search", { exact: true }).fill(jobName);
    const row = page.getByRole("row").filter({ hasText: jobName });
    await expect(row).toHaveCount(1);
    const bars = row.getByRole("list", { name: "Recent runs" }).getByRole("link");
    await expect(bars.first()).toBeVisible();
    await bars.first().click();
    await expect(page).toHaveURL(/\/runs\/[0-9a-f-]+$/);
    await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);

    // Schedules: the month, and the job's schedule in the table.
    await page.goto("/schedules");
    await expect(page.getByRole("heading", { name: "Schedules", level: 1 })).toBeVisible();
    // The browser's clock and zone, as the page uses them; Node's may differ near a month boundary.
    const month = await page.evaluate(() => new Date().toLocaleString("en-US", { month: "long", year: "numeric" }));
    await expect(page.getByRole("heading", { name: month, level: 2 })).toBeVisible();
    const table = section(page, "All schedules");
    await expect(table.getByRole("row").filter({ hasText: jobName })).toHaveCount(1);
  } finally {
    // The run waits for a Python worker that this namespace does not have.
    await call(request, "ajs.v1.RunService/CancelRun", { runId: runID });
  }
});

const tabBar = (page: Page) => page.getByRole("navigation", { name: "Job pages" });

// The job page's tabs, on a job with two versions and one (pending) run. The
// e2e namespace has no worker, so the run never finishes.
test("the job page's tabs show the job's overview, grid, graph, code, versions and events", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-tabs-${info.project.name}-${Date.now()}`;
  const spec = (description: string) => ({
    specFormat: 1,
    name: jobName,
    description,
    tasks: [
      { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" },
      { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
    ],
    edges: [{ from: "fetch", to: "publish" }],
  });
  const deploy = (description: string) =>
    call(request, "ajs.v1.JobService/DeployJobVersion", {
      jobName,
      codeRef: "registry.example/e2e-tabs:1",
      spec: spec(description),
    });
  // A long description, so a line is wider than its half of the diff.
  const long = " lorem ipsum dolor sit amet".repeat(12);
  await deploy(`first version${long}`);
  const started = await call<{ run: { id: string } }>(request, "ajs.v1.RunService/StartRun", { jobName });
  const runID = started.run.id;
  // The second version changes one field.
  await deploy(`second version${long}`);
  await call(request, "ajs.v1.RunService/SendEvent", { jobName, name: "e2e_ping", body: { note: "hello" } });

  try {
    await signIn(page);
    await page.goto(`/jobs/${jobName}`);
    await expect(page).toHaveURL(new RegExp(`/jobs/${jobName}/overview$`));

    // Overview: the stat tiles and a chart with a row for each of 30 days.
    for (const label of ["Success rate", "Runs", "Failures", "p50 duration", "Cost per run"]) {
      await expect(page.getByText(label, { exact: true }).first()).toBeVisible();
    }
    await expect(page.getByRole("heading", { name: "Runs per day", exact: true })).toBeVisible();
    await expect(page.locator('table[aria-label="Runs per day"] tbody tr')).toHaveCount(30);
    // The charts drew: jsdom cannot tell, a real layout can. A chart with no
    // size renders an empty box.
    const runsChart = page.getByRole("img", { name: "Runs per day", exact: true });
    await expect(runsChart.locator("svg.recharts-surface")).toBeVisible();
    const drawn = await runsChart.locator("svg.recharts-surface").boundingBox();
    expect(drawn?.width ?? 0).toBeGreaterThan(100);
    expect(drawn?.height ?? 0).toBeGreaterThan(100);
    await expect(runsChart.locator(".recharts-bar-rectangle").first()).toBeVisible();

    // Grid: a cell opens the task's page.
    await tabBar(page).getByRole("link", { name: "Grid" }).click();
    await page.locator(`main a[href="/runs/${runID}/tasks/fetch"]`).click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}/tasks/fetch$`));

    // Graph: a node for each of the run's tasks.
    await page.goto(`/jobs/${jobName}/graph`);
    await expect(page.locator(".react-flow__node")).toHaveCount(2);
    await expect(page.getByRole("list", { name: "Tasks" })).toContainText("publish");

    // Code: the spec text holds the job's name.
    await tabBar(page).getByRole("link", { name: "Code" }).click();
    await expect(page.getByLabel("Job spec")).toContainText(jobName);

    // Versions: the diff of the two versions has a changed row.
    await page.goto(`/jobs/${jobName}/versions?from=1&to=2`);
    const diff = page.getByRole("table", { name: "Differences between version 1 and version 2" });
    await expect(diff).toContainText("first version");
    await expect(diff).toContainText("second version");
    await expect(diff.getByText(/^(removed|added) $/).first()).toBeAttached();
    // Each side stays in its own column: no line of the left one reaches the
    // right one, and no cell overflows itself.
    const overlaps = await diff.evaluate((table) => {
      const bad: string[] = [];
      table.querySelectorAll("tr").forEach((tr, i) => {
        const cells = tr.querySelectorAll("td");
        if (cells.length !== 6) return;
        const leftBox = cells[2].getBoundingClientRect();
        const rightBox = cells[5].getBoundingClientRect();
        if (leftBox.right > rightBox.left + 0.5) bad.push(`row ${i}: left ends ${leftBox.right}, right starts ${rightBox.left}`);
        for (const c of [cells[2], cells[5]]) {
          if (c.scrollWidth > c.clientWidth + 1) bad.push(`row ${i}: cell overflows ${c.scrollWidth} > ${c.clientWidth}`);
        }
      });
      return bad;
    });
    expect(overlaps).toEqual([]);

    // Events: the event sent above, and webhooks for an admin token.
    await tabBar(page).getByRole("link", { name: "Events" }).click();
    await expect(section(page, "Recent events")).toContainText("e2e_ping");
    await expect(section(page, "Webhooks")).toBeVisible();
    await expect(page.getByText("Webhooks are shown to admin tokens only")).toBeHidden();

    if (info.project.name === "phone") {
      // The tab bar scrolls inside itself; no tab makes the page wider.
      const bar = await tabBar(page).evaluate((el) => ({ scroll: el.scrollWidth, client: el.clientWidth }));
      expect(bar.scroll, JSON.stringify(bar)).toBeGreaterThan(bar.client);
      for (const tab of ["overview", "grid", "graph", "runs", "schedule", "code", "versions", "events"]) {
        await page.goto(`/jobs/${jobName}/${tab}`);
        await expect(page.getByRole("heading", { name: jobName })).toBeVisible();
        await expect(page.getByRole("status").filter({ hasText: "Loading" })).toHaveCount(0);
        expect(await overflow(page), tab).toMatchObject({ fits: true });
      }
    }
  } finally {
    await call(request, "ajs.v1.RunService/CancelRun", { runId: runID });
  }
});
