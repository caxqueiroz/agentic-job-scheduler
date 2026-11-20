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

  await page.getByLabel("Search").fill(jobName);
  await page.getByRole("link", { name: jobName }).click();
  await expect(page.getByRole("heading", { name: jobName })).toBeVisible();
  const tasks = page.getByRole("list", { name: "Tasks" });
  await expect(tasks).toContainText("summarize");
  await expect(tasks).toContainText("after fetch");

  await page.getByRole("link", { name: runID.slice(0, 8) }).click();
  await expect(page).toHaveURL(new RegExp(`/runs/${runID}$`));
  await expect(page.locator("h1 .badge")).toHaveText(/pending|running/);
  await expect(page.getByText("Total cost").locator("..")).toContainText("not reported yet");

  page.once("dialog", (d) => void d.accept());
  await page.getByRole("button", { name: "Cancel run" }).click();
  await expect(page.locator("h1 .badge")).toHaveText(/cancelling|cancelled/);
  await expect(page.getByRole("button", { name: "Cancel run" })).toBeHidden();
});
