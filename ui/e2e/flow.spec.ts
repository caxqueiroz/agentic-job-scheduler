import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

// Flows against the local stack: jobs are deployed and runs started over the
// API, then driven through the UI. The e2e namespace has no worker, so the
// flows use tasks the orchestrator runs itself (approvals and event waits),
// or runs that stay pending. Synthetic data only.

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

type Started = { run: { id: string } };
type GetRun = {
  run: { status: string };
  approvals?: { taskId: string; status: string }[];
  eventWaits?: { taskId: string; status: string }[];
};

const fetchTask = { id: "fetch", kind: "TASK_KIND_PYTHON", function: "digest:fetch" };

async function deploy(request: APIRequestContext, jobName: string, spec: object) {
  await call(request, "ajs.v1.JobService/DeployJobVersion", {
    jobName,
    codeRef: "registry.example/e2e-digest:1",
    spec: { specFormat: 1, name: jobName, ...spec },
  });
}

async function start(request: APIRequestContext, jobName: string): Promise<string> {
  return (await call<Started>(request, "ajs.v1.RunService/StartRun", { jobName })).run.id;
}

// deployAndStart deploys a one-task job and starts a run of it; it returns
// the run's ID. The run stays pending: the e2e namespace has no worker.
async function deployAndStart(request: APIRequestContext, jobName: string): Promise<string> {
  await deploy(request, jobName, { tasks: [fetchTask] });
  return start(request, jobName);
}

// eventJob is a job whose one task waits for the event e2e_ping. The
// orchestrator runs it: it succeeds when the event arrives (or was sent in
// the last hour) and fails when the wait times out.
function eventJob(wait: string) {
  return {
    tasks: [
      {
        id: "wait_ping",
        kind: "TASK_KIND_EVENT",
        config: { name: "e2e_ping", accept_since: "3600s" },
        timeouts: { eventWait: wait },
      },
    ],
  };
}

// settle cancels a run that may still be going; one that already finished
// answers failed_precondition, which is fine.
async function settle(request: APIRequestContext, runID: string) {
  const res = await request.post(`${apiURL}/ajs.v1.RunService/CancelRun`, {
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    data: { runId: runID },
  });
  expect(res.ok() || res.status() === 400 || res.status() === 412, `CancelRun: HTTP ${res.status()}`).toBeTruthy();
}

async function getRun(request: APIRequestContext, runID: string) {
  return call<GetRun>(request, "ajs.v1.RunService/GetRun", { runId: runID });
}

async function waitForRun(request: APIRequestContext, runID: string, status: string) {
  await expect.poll(async () => (await getRun(request, runID)).run.status, { timeout: 30_000 }).toBe(status);
}

async function appendLogs(request: APIRequestContext, runID: string, taskID: string, lines: [string, string][]) {
  await call(request, "ajs.v1.WorkerService/AppendTaskLogs", {
    runId: runID,
    taskId: taskID,
    attempt: 1,
    lines: lines.map(([level, message], seq) => ({ seq: String(seq), level, message })),
  });
}

// section finds a page section by its heading: the nearest section around
// it (the job and run pages' panes are sections too).
function section(page: Page, title: string) {
  return page.getByRole("heading", { name: title, exact: true }).locator("xpath=ancestor::section[1]");
}

// signIn signs in with the e2e token; it lands on Home.
async function signIn(page: Page) {
  await page.goto("/");
  await page.getByLabel("API token").fill(token);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Home", level: 1 })).toBeVisible();
}

// showLeftPane opens a two-pane page's left pane on a phone, where it sits
// behind a "Show …" toggle. Wider screens always show it.
async function showLeftPane(page: Page) {
  const left = page.locator("#two-pane-left");
  await left.waitFor({ state: "attached" });
  const toggle = page.locator('button[aria-controls="two-pane-left"]');
  if ((await toggle.isVisible()) && (await toggle.getAttribute("aria-expanded")) === "false") {
    await toggle.click();
  }
  await expect(left).toBeVisible();
}

// settled waits until nothing on the page says it is loading.
async function settled(page: Page) {
  await expect(page.locator('[role="status"]').filter({ hasText: /^Loading/ })).toHaveCount(0, { timeout: 15_000 });
  await expect(page.locator('[aria-label^="Loading"]')).toHaveCount(0, { timeout: 15_000 });
}

// The cron shape: two "*" fields in a row. Only the Code and Details tabs
// may show one.
const cronPattern = /\s\*\s\*\s/;

async function mainText(page: Page) {
  return page.locator("main").innerText();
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

// lowContrast lists, in the page, every visible text under root whose
// contrast is below WCAG AA: 4.5:1, or 3:1 for large text. The background is
// what is painted under the text, found with elementsFromPoint, so a fill
// drawn by a sibling (a progress bar, a badge) counts. Translucent colours
// are blended. Disabled controls, hidden text, decorative (aria-hidden) text
// and SVG text are skipped. The page is scrolled to reach every text.
async function lowContrast(page: Page): Promise<string[]> {
  return page.evaluate(async () => {
    // Let opening dialogs and menus finish fading in (not endless spinners).
    const finite = document.getAnimations().filter((a) => a.effect?.getComputedTiming().iterations !== Infinity);
    await Promise.race([Promise.all(finite.map((a) => a.finished.catch(() => undefined))), new Promise((resolve) => setTimeout(resolve, 2000))]);
    type RGBA = [number, number, number, number];
    const parse = (c: string): RGBA | null => {
      const rgb = c.match(/^rgba?\(([^)]+)\)$/);
      if (rgb) {
        const p = rgb[1].split(/[\s,/]+/).filter(Boolean).map(Number);
        return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1];
      }
      const srgb = c.match(/^color\(srgb ([^)]+)\)$/);
      if (srgb) {
        const p = srgb[1].split(/[\s/]+/).filter(Boolean).map(Number);
        return [p[0] * 255, p[1] * 255, p[2] * 255, p.length > 3 ? p[3] : 1];
      }
      return null;
    };
    const over = (top: RGBA, under: RGBA): RGBA => {
      const a = top[3];
      return [top[0] * a + under[0] * (1 - a), top[1] * a + under[1] * (1 - a), top[2] * a + under[2] * (1 - a), 1];
    };
    const lum = (c: RGBA) => {
      const [r, g, b] = c.slice(0, 3).map((v) => {
        const s = v / 255;
        return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const canvas = parse(getComputedStyle(document.body).backgroundColor) ?? [255, 255, 255, 1];
    const base: RGBA = canvas[3] === 1 ? canvas : [255, 255, 255, 1];
    // background blends the backgrounds of stack, top first, down to the
    // first opaque one.
    const background = (stack: Element[]): RGBA => {
      const layers: RGBA[] = [];
      for (const e of stack) {
        const c = parse(getComputedStyle(e).backgroundColor);
        if (!c || c[3] === 0) continue;
        layers.push(c);
        if (c[3] === 1) break;
      }
      let out = base;
      for (const l of layers.reverse()) out = over(l, out);
      return out;
    };
    const ancestors = (el: Element) => {
      const out: Element[] = [];
      for (let e: Element | null = el; e; e = e.parentElement) out.push(e);
      return out;
    };
    const opacity = (el: Element) => {
      let o = 1;
      for (const e of ancestors(el)) o *= Number(getComputedStyle(e).opacity);
      return o;
    };
    const textNode = (el: Element) => Array.from(el.childNodes).find((n) => n.nodeType === Node.TEXT_NODE && (n.textContent ?? "").trim() !== "");
    const candidates = Array.from(document.body.querySelectorAll("*")).filter((el) => {
      if (!textNode(el)) return false;
      if (el.closest('svg, script, style, option, :disabled, [aria-disabled="true"], [data-disabled]')) return false;
      // Decorative text is skipped, but not a graph node's: the canvas is
      // hidden from screen readers (the task list repeats it), yet seen.
      const hidden = el.closest('[aria-hidden="true"]');
      if (hidden && !(el.closest(".react-flow__node") && hidden.contains(el.closest(".react-flow__node")))) return false;
      const s = getComputedStyle(el);
      return s.visibility !== "hidden" && s.display !== "none";
    });
    const bad: string[] = [];
    const done = new Set<Element>();
    const check = (el: Element, rect: DOMRect, useStack: boolean) => {
      const s = getComputedStyle(el);
      const o = opacity(el);
      if (o < 0.05) return;
      let stack = ancestors(el);
      if (useStack) {
        const atPoint = document.elementsFromPoint(rect.left + Math.min(rect.width / 2, 4), rect.top + rect.height / 2);
        const i = atPoint.indexOf(el);
        if (i >= 0) stack = atPoint.slice(i);
      }
      const back = background(stack);
      const fg = parse(s.color);
      if (!fg) return;
      const text = over([fg[0], fg[1], fg[2], fg[3] * o], back);
      const [hi, lo] = [lum(text), lum(back)].sort((a, b) => b - a);
      const ratio = (hi + 0.05) / (lo + 0.05);
      const size = parseFloat(s.fontSize);
      const large = size >= 24 || (size >= 18.66 && Number(s.fontWeight) >= 700);
      if (ratio < (large ? 3 : 4.5)) {
        const t = (textNode(el)?.textContent ?? "").trim().slice(0, 40);
        const rgb = (c: RGBA) => `rgb(${c.slice(0, 3).map(Math.round).join(",")})`;
        bad.push(`"${t}" ${ratio.toFixed(2)}:1 (${rgb(text)} on ${rgb(back)}) <${el.tagName.toLowerCase()}>`);
      }
    };
    const rectOf = (el: Element) => {
      const r = document.createRange();
      const n = textNode(el);
      if (!n) return null;
      r.selectNodeContents(n);
      const rect = r.getBoundingClientRect();
      return rect.width >= 2 && rect.height >= 2 ? rect : null;
    };
    const height = document.documentElement.scrollHeight;
    for (let y = 0; ; y += window.innerHeight) {
      window.scrollTo(0, y);
      await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
      for (const el of candidates) {
        if (done.has(el)) continue;
        const rect = rectOf(el);
        if (!rect) continue;
        const mid = rect.top + rect.height / 2;
        if (mid < 0 || mid >= window.innerHeight || rect.left + 2 >= window.innerWidth || rect.right <= 0) continue;
        done.add(el);
        check(el, rect, true);
      }
      if (y + window.innerHeight >= height) break;
    }
    // Text out of view inside a scrolled box: the ancestors' backgrounds.
    for (const el of candidates) {
      if (done.has(el)) continue;
      const rect = rectOf(el);
      if (rect) check(el, rect, false);
    }
    window.scrollTo(0, 0);
    return [...new Set(bad)];
  });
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

  try {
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

    // The rail and the cards use the dark theme's colours.
    const colours = await page.evaluate(() => ({
      rail: getComputedStyle(document.querySelector("aside > div") ?? document.body).backgroundColor,
      header: getComputedStyle(document.querySelector("header") ?? document.body).backgroundColor,
    }));
    expect(colours).toEqual({ rail: "rgb(15, 23, 42)", header: "rgb(17, 24, 39)" });

    // Home is dark too, and a health row's state is readable.
    await page.goto("/");
    await expect(page.getByRole("heading", { name: "Home", level: 1 })).toBeVisible();
    const apiState = section(page, "Health").locator("li", { hasText: "API" }).getByText("OK", { exact: true });
    await expect(apiState).toBeVisible();
    const rowRatio = await apiState.evaluate(contrastOf);
    expect(rowRatio, `health row contrast ${rowRatio.toFixed(2)}:1`).toBeGreaterThanOrEqual(4.5);
  } finally {
    await settle(request, runID);
  }
});

test("phone: navigate with the menu; no page scrolls sideways", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  test.skip(info.project.name !== "phone", "phone checks run in phone");
  const runID = await deployAndStart(request, `e2e-phone-${Date.now()}`);

  const drawer = page.getByRole("dialog", { name: "Navigation" });
  const viaMenu = async (item: string) => {
    await page.getByRole("button", { name: "Menu" }).click();
    await drawer.getByRole("link", { name: item }).click();
    await expect(drawer).toBeHidden();
  };

  try {
    await signIn(page);
    // The rail is a drawer: hidden until the menu button opens it.
    await expect(page.getByRole("navigation", { name: "Main" })).toBeHidden();
    await expect(section(page, "Health")).toBeVisible();
    await expectNoSidewaysScroll(page);
    // The user menu is in the drawer and names the token's namespace.
    await page.getByRole("button", { name: "Menu" }).click();
    await drawer.getByRole("button", { name: "User menu" }).click();
    await expect(page.getByRole("menu")).toContainText("e2e");
    await page.keyboard.press("Escape");
    await page.keyboard.press("Escape");
    await expect(drawer).toBeHidden();

    await viaMenu("Schedules");
    await expect(page.getByRole("heading", { name: "Schedules", level: 1 })).toBeVisible();
    await expect(section(page, "All schedules")).toBeVisible();
    await expectNoSidewaysScroll(page);
    await viaMenu("Calendars");
    await expect(page.getByRole("heading", { name: "Calendars", level: 1 })).toBeAttached();
    await expectNoSidewaysScroll(page);
    await viaMenu("Jobs");
    await expect(page.getByRole("heading", { name: "Jobs", level: 1 })).toBeAttached();
    await expect(page.getByRole("list", { name: "Jobs" })).toBeVisible();
    await expectNoSidewaysScroll(page);

    await viaMenu("Runs");
    await expect(page.getByRole("heading", { name: "Runs", level: 1 })).toBeAttached();
    await expectNoSidewaysScroll(page);
    // Run IDs are UUIDv7: runs started close together share the 8-character
    // prefix the list shows, so the link is found by its target.
    await page.locator(`main a[href="/runs/${runID}"]`).click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
    await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);
    await expect(page.getByRole("tab", { name: "Task runs" })).toBeVisible();
    // The run's left pane is behind a toggle, above the details.
    await expect(page.getByRole("region", { name: "Run tasks" })).toBeHidden();
    await showLeftPane(page);
    await expect(page.getByRole("region", { name: "Run tasks" })).toBeVisible();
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
  } finally {
    await settle(request, runID);
  }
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

  await deploy(request, jobName, {
    tasks: [
      fetchTask,
      { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
      { id: "summarize", kind: "TASK_KIND_LLM", function: "digest:summarize" },
    ],
    edges: [
      { from: "fetch", to: "summarize" },
      { from: "summarize", to: "publish" },
    ],
  });
  const started = await call<Started>(request, "ajs.v1.RunService/StartRun", { jobName, inputs: { topic: "weather" } });
  const runID = started.run.id;

  try {
    await signIn(page);
    if (info.project.name !== "phone") {
      // The user menu at the bottom of the rail names the token's namespace.
      await page.getByRole("button", { name: "User menu" }).click();
      await expect(page.getByRole("menu")).toContainText("e2e");
      await page.keyboard.press("Escape");
    }

    await page.goto("/jobs");
    await page.getByLabel("Search jobs").fill(jobName);
    await page.locator(`[data-job-card="${jobName}"]`).getByRole("link", { name: jobName }).click();
    await expect(page.getByRole("heading", { name: jobName, level: 1 })).toBeVisible();
    // The job page opens on its Overview tab, with the grid on the left.
    await expect(page).toHaveURL(new RegExp(`/jobs/${jobName}/overview$`));
    const crumbs = page.getByRole("navigation", { name: /breadcrumb/i });
    await expect(crumbs).toContainText("Job");
    await expect(crumbs).toContainText(jobName);
    await showLeftPane(page);
    await page.getByRole("toolbar", { name: "Grid or graph" }).getByRole("button", { name: "Graph" }).click();
    await expect(page).toHaveURL(/[?&]pane=graph/);
    const tasks = page.getByRole("list", { name: "Tasks" });
    await expect(tasks).toContainText("summarize");
    await expect(tasks).toContainText("after fetch");

    await page.getByRole("navigation", { name: "Job pages" }).getByRole("link", { name: "Runs" }).click();
    await page.locator(`main a[href="/runs/${runID}"]:visible`).first().click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
    await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);
    await page.getByRole("tab", { name: "Details" }).click();
    await expect(page.getByText("Total cost").locator("..")).toContainText("none recorded");

    page.once("dialog", (d) => void d.accept());
    await page.getByRole("button", { name: "Cancel run" }).click();
    await expect(page.locator("h1 .badge")).toHaveText(/cancelling|cancelled/);
    await expect(page.getByRole("button", { name: "Cancel run" })).toBeHidden();
  } finally {
    await settle(request, runID);
  }
});

// The e2e namespace has no Python worker, so this flow uses an approval task
// (the orchestrator runs it) and stores its log lines over the API as a worker
// would.
test("follow a waiting approval's logs live and approve it", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-review-${info.project.name}-${Date.now()}`;

  await deploy(request, jobName, {
    tasks: [
      { id: "review", kind: "TASK_KIND_APPROVAL", config: { message: "Publish the e2e digest?" } },
      { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" },
    ],
    edges: [{ from: "review", to: "publish" }],
  });
  const started = await call<Started>(request, "ajs.v1.RunService/StartRun", { jobName, trigger: "RUN_TRIGGER_MANUAL" });
  const runID = started.run.id;

  await expect
    .poll(async () => (await getRun(request, runID)).approvals?.[0]?.status, { timeout: 30_000 })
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
    await signIn(page);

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
    // The API signals the workflow and answers; the workflow records the
    // decision a moment later, which the page sees on its next 5 s refresh.
    await expect(review.locator(".badge")).toHaveText("approved", { timeout: 15_000 });
    await expect(review).toContainText("ship it");
    await expect(review.getByRole("button", { name: "Approve" })).toBeHidden();

    await page.goto(`/runs/${runID}`);
    await expect(page.getByText("Trigger", { exact: true }).locator("..")).toContainText("manual");
  } finally {
    // publish waits for a Python worker that this namespace does not have.
    await settle(request, runID);
  }
});

// The trigger dialog starts a run; its task waits for an event. The flow
// reads the task's logs, filters them by level, then sends the event from
// the task, which finishes the run.
test("trigger a run from the dialog, read and filter its task's logs, and send its event", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-trigger-${info.project.name}-${Date.now()}`;
  await deploy(request, jobName, eventJob("600s"));
  let runID = "";

  try {
    await signIn(page);
    await page.goto(`/jobs/${jobName}`);
    await expect(page.getByRole("heading", { name: jobName, level: 1 })).toBeVisible();
    // The top bar's primary action on a job page.
    await page.getByRole("banner").getByRole("button", { name: "Trigger" }).click();
    const dialog = page.getByRole("dialog", { name: `Trigger job – ${jobName}` });
    await expect(dialog).toContainText("This job takes no inputs.");
    await dialog.getByRole("button", { name: "Trigger", exact: true }).click();
    await expect(dialog).toBeHidden();
    await expect(page).toHaveURL(/\/runs\/[0-9a-f-]+$/);
    runID = new URL(page.url()).pathname.split("/").pop() ?? "";
    expect(runID).not.toBe("");
    await expect(page.getByText("Trigger", { exact: true }).locator("..")).toContainText("manual");

    await expect
      .poll(async () => (await getRun(request, runID)).eventWaits?.[0]?.status, { timeout: 30_000 })
      .toBe("EVENT_WAIT_STATUS_WAITING");
    await appendLogs(request, runID, "wait_ping", [
      ["LOG_LEVEL_INFO", "waiting for e2e_ping"],
      ["LOG_LEVEL_WARN", "e2e_ping is slow to come"],
      ["LOG_LEVEL_ERROR", "e2e_ping still missing"],
    ]);

    // The run's task table opens the task.
    await page.getByRole("table", { name: "Task runs" }).getByRole("link", { name: "wait_ping" }).click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}/tasks/wait_ping$`));
    await expect(page.getByRole("heading", { level: 1 })).toContainText("wait_ping");
    await expect(page.locator("h1 .badge")).toHaveText("waiting for event");

    const logs = page.getByRole("log", { name: "Task logs" });
    await expect(logs.getByRole("listitem")).toHaveCount(3);
    // Each line: its number, [time] LEVEL - the task row and attempt, the message.
    const lines = logs.getByRole("listitem");
    await expect(lines.first()).toHaveText(/^1\[\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\] INFO - wait_ping #1 waiting for e2e_ping$/);
    await expect(lines.nth(1)).toContainText("WARNING - wait_ping #1 e2e_ping is slow to come");
    // The level filter shows that level and above.
    const level = page.getByLabel("Level");
    await level.selectOption({ label: "Error" });
    await expect(logs.getByRole("listitem")).toHaveCount(1);
    await expect(logs).toContainText("ERROR - wait_ping #1 e2e_ping still missing");
    await level.selectOption({ label: "Warning" });
    await expect(logs.getByRole("listitem")).toHaveCount(2);
    await expect(logs).not.toContainText("waiting for e2e_ping");
    await level.selectOption({ label: "All levels" });
    await expect(logs.getByRole("listitem")).toHaveCount(3);

    // Send event, from the task: the name is filled in with what it waits for.
    await page.getByRole("button", { name: "Send event" }).click();
    const send = page.getByRole("dialog", { name: `Send event – ${jobName}` });
    await expect(send.getByLabel("Event name")).toHaveValue("e2e_ping");
    await send.getByLabel("Body (JSON)").fill('{"note": "synthetic"}');
    await send.getByRole("button", { name: "Send event" }).click();
    await expect(send.getByRole("status")).toContainText("Delivered to 1 run.");
    await send.getByRole("button", { name: "Done" }).click();
    await expect(send).toBeHidden();

    await page.getByRole("link", { name: "Close task" }).click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
    await expect(page.locator("h1 .badge")).toHaveText("succeeded", { timeout: 30_000 });
  } finally {
    if (runID !== "") await settle(request, runID);
  }
});

// An event wait that times out fails the run; after the event is sent, a
// retry from the failed task picks it up and succeeds.
test("retry a failed run from its failed task", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-retry-${info.project.name}-${Date.now()}`;
  await deploy(request, jobName, eventJob("2s"));
  const runID = await start(request, jobName);
  await waitForRun(request, runID, "RUN_STATUS_FAILED");
  await call(request, "ajs.v1.RunService/SendEvent", { jobName, name: "e2e_ping", body: { note: "late" } });

  await signIn(page);
  await page.goto(`/runs/${runID}`);
  await expect(page.locator("h1 .badge")).toHaveText("failed");
  // The failure card says what failed and offers a retry from that task.
  const failure = page.getByRole("region", { name: "Failure explanation" });
  await expect(failure).toContainText("wait_ping");
  await expect(failure.getByRole("button", { name: "Retry from wait_ping" })).toBeVisible();

  await page.getByRole("table", { name: "Task runs" }).getByRole("link", { name: "wait_ping" }).click();
  await expect(page.locator("h1 .badge")).toHaveText("failed");
  await page.getByRole("tab", { name: "Error" }).click();
  await expect(page.getByRole("tabpanel", { name: "Error" })).toContainText("e2e_ping was not received");
  await page.getByRole("button", { name: "Retry from this task" }).click();

  await expect(page).not.toHaveURL(new RegExp(runID));
  await expect(page).toHaveURL(/\/runs\/[0-9a-f-]+$/);
  const retryID = new URL(page.url()).pathname.split("/").pop() ?? "";
  await expect(page.locator("h1 .badge")).toHaveText("succeeded", { timeout: 30_000 });
  await expect(page.getByText("Retry of", { exact: true }).locator("..")).toBeVisible();
  await settle(request, retryID);
});

test("home, jobs and schedules show the stack's state, with schedules in words", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-pages-${info.project.name}-${Date.now()}`;
  await deploy(request, jobName, { tasks: [fetchTask], schedule: { cron: "0 9 * * 1", timezone: "UTC" } });
  const runID = await start(request, jobName);

  try {
    await signIn(page);
    // Sign-in lands on Home.
    await expect(page).toHaveURL(/\/$/);

    const health = section(page, "Health");
    await expect(health.locator('li[data-state="ok"]').filter({ hasText: "API" })).toBeVisible();
    const stats = page.getByRole("region", { name: "Stats" });
    await expect(stats.getByRole("link", { name: /^Failed jobs/ })).toHaveAttribute("href", "/jobs?status=failed");
    await expect(stats.getByRole("link", { name: /^Running now/ })).toHaveAttribute("href", "/jobs?status=running");
    await expect(stats.getByRole("link", { name: /^Success rate/ })).toHaveAttribute("href", /^\/runs\?after=/);
    // Upcoming lists schedules in words. It shows the soonest few, which
    // need not include this job on a stack that other flows filled.
    await expect(section(page, "Upcoming")).toContainText("at 09:00");
    await settled(page);
    expect(await mainText(page)).not.toMatch(cronPattern);

    // Jobs: a card for the job, its schedule in words, a bar for its run,
    // and the run's page.
    await page.goto("/jobs");
    await page.getByLabel("Search jobs").fill(jobName);
    const card = page.locator(`[data-job-card="${jobName}"]`);
    await expect(card).toHaveCount(1);
    await expect(card).toContainText("Every Monday at 09:00");
    expect(await mainText(page)).not.toMatch(cronPattern);
    await page.getByRole("button", { name: "Table view" }).click();
    await expect(page.getByRole("row").filter({ hasText: jobName })).toHaveCount(1);
    expect(await mainText(page)).not.toMatch(cronPattern);
    await page.getByRole("button", { name: "Card view" }).click();
    const bars = card.getByRole("list", { name: "Recent runs" }).getByRole("link");
    await expect(bars.first()).toBeVisible();
    await bars.first().click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
    await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);

    // The job page: the schedule in words everywhere but Code and Details.
    await page.goto(`/jobs/${jobName}`);
    await expect(page.getByRole("heading", { name: jobName, level: 1 })).toBeVisible();
    await expect(page.locator("main")).toContainText("Every Monday at 09:00");
    await settled(page);
    expect(await mainText(page)).not.toMatch(cronPattern);
    const tabBar = page.getByRole("navigation", { name: "Job pages" });
    await tabBar.getByRole("link", { name: "Schedule" }).click();
    await settled(page);
    expect(await mainText(page)).not.toMatch(cronPattern);
    // The check bites: the Code and Details tabs show the cron itself.
    await tabBar.getByRole("link", { name: "Code" }).click();
    await expect(page.getByLabel("Job spec")).toContainText("0 9 * * 1");
    expect(await mainText(page)).toMatch(cronPattern);
    await tabBar.getByRole("link", { name: "Details" }).click();
    await expect(section(page, "Details")).toContainText("0 9 * * 1");

    // Schedules: a 14-day timeline by default, the job's card, and the month
    // view on request.
    await page.goto("/schedules");
    await expect(page.getByRole("heading", { name: "Schedules", level: 1 })).toBeVisible();
    await expect(page.getByRole("table", { name: "Timeline" })).toBeVisible();
    const all = section(page, "All schedules");
    const scheduleCard = all.getByRole("article", { name: jobName });
    await expect(scheduleCard).toBeVisible();
    await expect(scheduleCard).toContainText("Every Monday at 09:00");
    await settled(page);
    expect(await mainText(page)).not.toMatch(cronPattern);
    await page.goto("/schedules?view=month");
    // The browser's clock and zone, as the page uses them; Node's may differ near a month boundary.
    const month = await page.evaluate(() => new Date().toLocaleString("en-US", { month: "long", year: "numeric" }));
    await expect(page.getByRole("heading", { name: month, level: 2 })).toBeVisible();
    await settled(page);
    expect(await mainText(page)).not.toMatch(cronPattern);
    // Insights shows no cron either.
    await page.goto("/insights");
    await expect(page.getByRole("heading", { name: "Insights", level: 1 })).toBeVisible();
    await settled(page);
    expect(await mainText(page)).not.toMatch(cronPattern);
  } finally {
    // The run waits for a Python worker that this namespace does not have.
    await settle(request, runID);
  }
});

// A failed run shows on the Insights page: the trend cards render, the
// failure cards count it (the API classifies failures in the background; the
// test stack runs the classifier every 2s) and a heatmap cell opens the
// failed runs behind it.
test("insights: trends render, a failed run shows by cause and a heatmap cell opens the failed runs", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  test.setTimeout(120_000);
  const jobName = `e2e-insights-${info.project.name}-${Date.now()}`;
  await deploy(request, jobName, eventJob("2s"));
  const failed = await start(request, jobName);
  await waitForRun(request, failed, "RUN_STATUS_FAILED");

  await signIn(page);
  await page.goto(`/insights?job=${jobName}`);
  await expect(page.getByRole("heading", { name: "Insights", level: 1 })).toBeVisible();
  const trends = page.getByRole("region", { name: "Trends" });
  for (const title of ["Runs", "Success rate", "Duration", "Late runs", "Cost"]) {
    await expect(trends.getByRole("heading", { name: title, exact: true })).toBeVisible();
  }
  await expect(trends.getByText("1 run", { exact: true })).toBeVisible();

  // The cause card shows the failure once it is classified (the classifier
  // skips runs that finished in the last 10 seconds).
  const patterns = page.getByRole("region", { name: "Failure patterns" });
  const causes = section(page, "Failures by cause");
  await expect(async () => {
    await page.reload();
    await expect(causes.getByRole("link", { name: /: 1 failed$/ })).toBeVisible({ timeout: 5_000 });
    await expect(causes).not.toContainText("still being classified");
  }).toPass({ timeout: 60_000 });

  // A heatmap cell opens the job's failed runs of that day.
  const cell = patterns.getByRole("link", { name: new RegExp(`^${jobName}, \\d{4}-\\d{2}-\\d{2}: 1 failed$`) });
  await expect(cell).toHaveCount(1);
  await cell.click();
  await expect(page).toHaveURL(/\/runs\?/);
  const url = new URL(page.url());
  expect(url.searchParams.getAll("status")).toContain("failed");
  expect(url.searchParams.get("job")).toBe(jobName);
  await expect(page.locator(`a[href="/runs/${failed}"]`).first()).toBeVisible();
});

// The job page, on a job with two versions and one (pending) run. The e2e
// namespace has no worker, so the run never finishes.
test("the job page shows the grid and graph panes and the overview, code, versions, events and details tabs", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const jobName = `e2e-tabs-${info.project.name}-${Date.now()}`;
  const spec = (description: string) => ({
    description,
    tasks: [fetchTask, { id: "publish", kind: "TASK_KIND_TOOL", function: "digest:publish" }],
    edges: [{ from: "fetch", to: "publish" }],
  });
  // A long description, so a line is wider than its half of the diff.
  const long = " lorem ipsum dolor sit amet".repeat(12);
  await deploy(request, jobName, spec(`first version${long}`));
  const runID = await start(request, jobName);
  // The second version changes one field.
  await deploy(request, jobName, spec(`second version${long}`));
  await call(request, "ajs.v1.RunService/SendEvent", { jobName, name: "e2e_ping", body: { note: "hello" } });
  const tabBar = page.getByRole("navigation", { name: "Job pages" });

  try {
    await signIn(page);
    await page.goto(`/jobs/${jobName}`);
    await expect(page).toHaveURL(new RegExp(`/jobs/${jobName}/overview$`));
    await expect(page.getByRole("region", { name: "Job details" })).toBeVisible();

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

    // The grid pane: a cell opens the task in the run.
    await showLeftPane(page);
    await expect(page.getByRole("table", { name: "Task grid" })).toBeVisible();
    await page.locator(`main a[href="/runs/${runID}/tasks/fetch"]`).click();
    await expect(page).toHaveURL(new RegExp(`/runs/${runID}/tasks/fetch$`));
    await expect(page.getByRole("region", { name: "Task details" })).toBeVisible();

    // The graph pane, through the old /graph link: a node for each task.
    await page.goto(`/jobs/${jobName}/graph`);
    await expect(page).toHaveURL(new RegExp(`/jobs/${jobName}/overview\\?pane=graph$`));
    await showLeftPane(page);
    await expect(page.locator(".react-flow__node")).toHaveCount(2);
    // The minimap stays clear of the nodes.
    const minimap = await page.locator(".react-flow__minimap").boundingBox();
    expect(minimap).not.toBeNull();
    for (const node of await page.locator(".react-flow__node").all()) {
      const b = await node.boundingBox();
      if (!b || !minimap) continue;
      const apart = b.x + b.width <= minimap.x || minimap.x + minimap.width <= b.x || b.y + b.height <= minimap.y || minimap.y + minimap.height <= b.y;
      expect(apart, `node ${JSON.stringify(b)} under minimap ${JSON.stringify(minimap)}`).toBe(true);
    }
    await expect(page.getByRole("list", { name: "Tasks" })).toContainText("publish");

    // Code: the spec text holds the job's name. The pane stays as it was.
    await tabBar.getByRole("link", { name: "Code" }).click();
    await expect(page).toHaveURL(/\/code\?pane=graph$/);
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
    await tabBar.getByRole("link", { name: "Events" }).click();
    await expect(section(page, "Recent events")).toContainText("e2e_ping");
    await expect(section(page, "Webhooks")).toBeVisible();
    await expect(page.getByText("Webhooks are shown to admin tokens only")).toBeHidden();

    // Details: the version and its code ref.
    await tabBar.getByRole("link", { name: "Details" }).click();
    await expect(section(page, "Details")).toContainText("registry.example/e2e-digest:1");

    if (info.project.name === "phone") {
      // The tab bar scrolls inside itself; no tab makes the page wider. The
      // old grid and graph links open the overview.
      const bar = await tabBar.evaluate((el) => ({ scroll: el.scrollWidth, client: el.clientWidth }));
      expect(bar.scroll, JSON.stringify(bar)).toBeGreaterThan(bar.client);
      for (const tab of ["overview", "grid", "graph", "runs", "schedule", "code", "versions", "events", "details"]) {
        await page.goto(`/jobs/${jobName}/${tab}`);
        await expect(page.getByRole("heading", { name: jobName })).toBeVisible();
        await settled(page);
        expect(await overflow(page), tab).toMatchObject({ fits: true });
      }
    }
  } finally {
    await settle(request, runID);
  }
});

// Every page, in light (laptop, phone) and dark (laptop-dark): no text below
// WCAG AA contrast, and on a phone nothing scrolls sideways. The job has a
// calendar, a failed run with logs and a succeeded run.
test("every page is readable and fits the screen", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  test.setTimeout(240_000);
  const stamp = Date.now();
  const jobName = `e2e-sweep-${info.project.name}-${stamp}`;
  const calendar = `e2e-cal-${info.project.name}-${stamp}`;
  const year = new Date().getUTCFullYear();
  await call(request, "ajs.v1.CalendarService/CreateCalendar", { name: calendar });
  await call(request, "ajs.v1.CalendarService/SetHolidays", {
    name: calendar,
    from: `${year}-01-01`,
    to: `${year}-12-31`,
    holidays: [
      { date: `${year}-01-01`, name: "New Year's Day" },
      { date: `${year}-12-25`, name: "Christmas Day" },
    ],
    holidaysThrough: `${year}-12-31`,
  });
  await deploy(request, jobName, { ...eventJob("2s"), schedule: { cron: "0 9 * * 1-5", timezone: "UTC", calendar } });
  const failed = await start(request, jobName);
  await waitForRun(request, failed, "RUN_STATUS_FAILED");
  await appendLogs(request, failed, "wait_ping", [
    ["LOG_LEVEL_INFO", "waiting for e2e_ping"],
    ["LOG_LEVEL_WARN", "e2e_ping is slow to come"],
    ["LOG_LEVEL_ERROR", "e2e_ping never came"],
  ]);
  await call(request, "ajs.v1.RunService/SendEvent", { jobName, name: "e2e_ping", body: { note: "synthetic" } });
  const succeeded = await start(request, jobName);
  await waitForRun(request, succeeded, "RUN_STATUS_SUCCEEDED");

  const job = `/jobs/${jobName}`;
  const pages: [string, string][] = [
    ["Home", "/"],
    ["Jobs (cards)", "/jobs"],
    ["Jobs (table)", "/jobs?view=table"],
    ["Job overview, grid pane", `${job}/overview`],
    ["Job overview, graph pane", `${job}/overview?pane=graph`],
    ["Job runs", `${job}/runs`],
    ["Job schedule", `${job}/schedule`],
    ["Job events", `${job}/events`],
    ["Job code", `${job}/code`],
    ["Job versions", `${job}/versions`],
    ["Job details", `${job}/details`],
    ["Runs", "/runs"],
    ["Failed run, graph", `/runs/${failed}`],
    ["Failed run, grid", `/runs/${failed}?pane=grid`],
    ["Failed run, Gantt", `/runs/${failed}?pane=gantt`],
    ["Failed run, details", `/runs/${failed}?tab=details`],
    ["Task logs", `/runs/${failed}/tasks/wait_ping`],
    ["Succeeded run", `/runs/${succeeded}`],
    ["Insights", "/insights"],
    ["Insights, one job", `/insights?job=${jobName}`],
    ["Schedules (timeline)", "/schedules"],
    ["Schedules (month)", "/schedules?view=month"],
    ["Calendars", "/calendars"],
    ["Calendar", `/calendars/${calendar}`],
    ["Admin, tokens", "/admin/tokens"],
    ["Admin, webhooks", "/admin/webhooks"],
    ["Admin, Slack", "/admin/slack"],
    ["Admin, about", "/admin/about"],
  ];

  await signIn(page);
  const problems: string[] = [];
  for (const [name, path] of pages) {
    await page.goto(path);
    await expect(page.locator("main")).not.toBeEmpty();
    // A real page, not an error: it has its h1 and no error alert.
    await expect(page.getByRole("heading", { level: 1 }).first(), name).toBeAttached();
    await expect(page.getByText("Page not found.")).toHaveCount(0);
    // The job and run pages have two panes; on a phone the left one is
    // opened, so it is checked too.
    if (/^\/(jobs|runs)\/[^/?]+/.test(path)) await showLeftPane(page);
    await settled(page);
    const errors = await page.locator('[role="alert"][data-status="error"]').allInnerTexts();
    for (const e of errors) problems.push(`${name}: error shown: ${e}`);
    for (const p of await lowContrast(page)) problems.push(`${name}: ${p}`);
    if (info.project.name === "phone") {
      const o = await overflow(page);
      if (!o.fits) problems.push(`${name}: scrolls sideways ${JSON.stringify(o)}`);
    }
  }

  // The trigger and send-event dialogs.
  await page.goto(`${job}/overview`);
  await page.getByRole("banner").getByRole("button", { name: "Trigger" }).click();
  const trigger = page.getByRole("dialog", { name: `Trigger job – ${jobName}` });
  await expect(trigger).toContainText("This job takes no inputs.");
  await trigger.getByRole("button", { name: "Advanced options" }).click();
  for (const p of await lowContrast(page)) problems.push(`Trigger dialog: ${p}`);
  await trigger.getByRole("button", { name: "Close" }).click();
  await page.goto(`${job}/events`);
  await page.getByRole("button", { name: "Send event" }).click();
  await expect(page.getByRole("dialog", { name: `Send event – ${jobName}` })).toBeVisible();
  for (const p of await lowContrast(page)) problems.push(`Send event dialog: ${p}`);

  expect(problems).toEqual([]);
});

// cleanupAdmin removes what the admin flow may have left behind: the token
// named tokenName and the run webhook of jobName. It never revokes
// keepTokenID, the token the test signs in with, even if the name matches.
// It never throws: an unexpected status is logged with console.warn (the
// method and the HTTP status only, no secrets or tokens), and a thing
// already gone is fine.
async function cleanupAdmin(request: APIRequestContext, jobName: string, tokenName: string) {
  const post = (method: string, data: object) =>
    request.post(`${apiURL}/${method}`, {
      headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
      data,
    });
  const check = (method: string, status: number, ok: boolean) => {
    if (!ok && status !== 404) console.warn(`e2e admin cleanup: ${method}: HTTP ${status}`);
  };
  try {
    const who = await post("ajs.v1.AuthService/WhoAmI", {});
    if (!who.ok()) {
      check("WhoAmI", who.status(), false);
    } else {
      const keepTokenID = ((await who.json()) as { tokenId?: string }).tokenId ?? "";
      if (keepTokenID === "") {
        console.warn("e2e admin cleanup: WhoAmI returned no token id; no token revoked");
      } else {
        let pageToken = "";
        do {
          const res = await post("ajs.v1.TokenService/ListTokens", { pageSize: 100, pageToken });
          if (!res.ok()) {
            check("ListTokens", res.status(), false);
            break;
          }
          const body = (await res.json()) as { tokens?: { id: string; name: string; revokedAt?: string }[]; nextPageToken?: string };
          for (const t of body.tokens ?? []) {
            if (t.name !== tokenName || t.revokedAt || t.id === keepTokenID) continue;
            const r = await post("ajs.v1.TokenService/RevokeToken", { id: t.id });
            check("RevokeToken", r.status(), r.ok());
          }
          pageToken = body.nextPageToken ?? "";
        } while (pageToken !== "");
      }
    }
  } catch (err) {
    console.warn(`e2e admin cleanup: tokens: ${err instanceof Error ? err.name : "error"}`);
  }
  try {
    const del = await post("ajs.v1.WebhookService/DeleteWebhook", { jobName });
    check("DeleteWebhook", del.status(), del.ok());
  } catch (err) {
    console.warn(`e2e admin cleanup: webhook: ${err instanceof Error ? err.name : "error"}`);
  }
}

// The Admin page, with the e2e token (scope admin): create and revoke a
// token, create and delete a run webhook, read the Slack status and the
// About tab. It never sets a Slack URL: e2e never calls Slack. The secrets
// shown are the server's own and are not written down anywhere.
test("admin: tokens, webhooks, Slack status and About", async ({ page, request }, info) => {
  test.skip(token === "", "AJS_E2E_TOKEN is not set: run through deploy/smoke.sh e2e");
  const stamp = Date.now();
  const jobName = `e2e-admin-${info.project.name}-${stamp}`;
  const tokenName = `e2e-bot-${info.project.name}-${stamp}`;
  const runID = await deployAndStart(request, jobName);
  const problems: string[] = [];
  try {
    await signIn(page);
    await page.goto("/admin/tokens");
    await expect(page.getByRole("heading", { name: "Admin", level: 1 })).toBeAttached();
    await expect(page.getByText("Needs an admin token")).toHaveCount(0);

    // Tokens: create one with the Read scope; its secret shows once.
    await page.getByRole("button", { name: "New token" }).click();
    const create = page.getByRole("dialog", { name: "New token" });
    await create.getByLabel("Name").fill(tokenName);
    // Read is ticked by default.
    await expect(create.getByRole("checkbox", { name: "Read" })).toBeChecked();
    await create.getByRole("button", { name: "Create token" }).click();
    const secretBox = create.getByRole("group", { name: "Token secret" });
    await expect(secretBox).toBeVisible();
    await expect(secretBox.getByRole("button", { name: "Copy" })).toBeVisible();
    await expect(create).toContainText(tokenName);
    for (const p of await lowContrast(page)) problems.push(`New token dialog: ${p}`);
    await create.getByRole("button", { name: "Done" }).click();
    await expect(create).toBeHidden();
    // The dialog is gone with its secret, and the token is in the table.
    await expect(page.getByRole("group", { name: "Token secret" })).toHaveCount(0);
    const tokens = page.getByRole("table", { name: "Tokens" });
    await expect(tokens.getByRole("row", { name: new RegExp(tokenName) })).toBeVisible();

    // Revoke asks first, and names the token.
    await page.getByRole("button", { name: `Revoke ${tokenName}` }).click();
    const confirm = page.getByRole("dialog", { name: `Revoke token ${tokenName}?` });
    await expect(confirm).toBeVisible();
    await confirm.getByRole("button", { name: "Revoke", exact: true }).click();
    await expect(confirm).toBeHidden();
    await expect(tokens.getByRole("row", { name: new RegExp(tokenName) })).toHaveCount(0);
    // Show revoked brings it back, without a Revoke button.
    await page.getByText("Show revoked", { exact: true }).click();
    await expect(tokens.getByRole("row", { name: new RegExp(tokenName) })).toBeVisible();
    await expect(page.getByRole("button", { name: `Revoke ${tokenName}` })).toHaveCount(0);

    // Webhooks: a run webhook for the job.
    await page.getByRole("link", { name: "Webhooks", exact: true }).click();
    await expect(page).toHaveURL(/\/admin\/webhooks$/);
    await page.getByRole("button", { name: "New webhook" }).click();
    const hook = page.getByRole("dialog", { name: "New webhook" });
    await hook.getByLabel("Job", { exact: true }).selectOption(jobName);
    await hook.getByRole("button", { name: "Create webhook" }).click();
    await expect(hook.getByRole("group", { name: "New webhook secret" })).toBeVisible();
    for (const p of await lowContrast(page)) problems.push(`New webhook secret dialog: ${p}`);
    await hook.getByRole("button", { name: "Done" }).click();
    await expect(hook).toBeHidden();
    await expect(page.getByRole("group", { name: "New webhook secret" })).toHaveCount(0);
    const hooks = page.getByRole("table", { name: "Webhooks" });
    const row = hooks.getByRole("row", { name: new RegExp(jobName) });
    await expect(row).toHaveCount(1);
    await expect(row).toContainText(jobName);
    await expect(row.locator("code")).toContainText(/\/.+/);

    // Delete asks first.
    await page.getByRole("button", { name: `Delete Runs webhook of ${jobName}` }).click();
    const del = page.getByRole("dialog", { name: "Delete webhook" });
    await expect(del).toContainText(jobName);
    await del.getByRole("button", { name: "Delete webhook" }).click();
    await expect(del).toBeHidden();
    await expect(hooks.getByRole("row", { name: new RegExp(jobName) })).toHaveCount(0);

    // Slack: only the status; no URL is ever set here.
    await page.getByRole("link", { name: "Slack", exact: true }).click();
    await expect(page).toHaveURL(/\/admin\/slack$/);
    await expect(page.getByRole("heading", { name: "Slack alerts", exact: true })).toBeVisible();
    await expect(page.getByTestId("slack-status")).toContainText(/Slack alerts are off|Posting to /);

    // About: the API version and a task queue row for the job.
    await page.getByRole("link", { name: "About", exact: true }).click();
    await expect(page).toHaveURL(/\/admin\/about$/);
    await expect(page.getByText(/API version \S+/)).toBeVisible();
    const queues = page.getByRole("table", { name: "Task queues" });
    await expect(queues.getByRole("row", { name: new RegExp(jobName) })).toBeVisible();
    await settled(page);
    expect(problems).toEqual([]);
  } finally {
    try {
      await settle(request, runID);
    } finally {
      await cleanupAdmin(request, jobName, tokenName);
    }
    // The API has no job delete (proto/ajs/v1/job.proto), so the e2e-admin job stays.
  }
});
