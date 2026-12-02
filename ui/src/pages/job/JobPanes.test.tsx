import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { RunStatus, TaskRunStatus } from "../../gen/ajs/v1/run_pb";
import { JobScheduleSchema } from "../../gen/ajs/v1/schedule_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { backend, gridRow, renderApp, run, runBrief, t0, taskCell } from "../../test/backend";

const S = TaskRunStatus;
const grid = {
  runs: [runBrief("run-1"), runBrief("run-2", { status: RunStatus.FAILED })],
  rows: [
    gridRow("fetch", [taskCell(S.SUCCEEDED), taskCell(S.SUCCEEDED)]),
    gridRow("summarize", [taskCell(S.SUCCEEDED), taskCell(S.FAILED)]),
  ],
};
const schedules = () => ({
  digest: create(JobScheduleSchema, {
    jobName: "digest",
    cron: "0 6 * * *",
    description: "Every day at 06:00, UTC",
    timezone: "UTC",
    calendar: "br",
    nextRunTimes: [timestampFromMs(t0 + 86_400_000)],
  }),
});

describe("two panes", () => {
  it("renders the runs grid and the job details as landmarks", async () => {
    renderApp(backend({ taskGrid: grid }), "/jobs/digest/overview");
    const left = await screen.findByRole("region", { name: "Runs grid" });
    const right = screen.getByRole("region", { name: "Job details" });
    expect(await within(left).findByRole("table", { name: "Task grid" })).toBeInTheDocument();
    expect(within(right).getByRole("heading", { name: "digest" })).toBeInTheDocument();
    expect(within(right).getByRole("navigation", { name: "Job pages" })).toBeInTheDocument();
  });

  it("links a grid square to its task and a duration bar to its run", async () => {
    renderApp(backend({ taskGrid: grid }), "/jobs/digest/overview");
    const left = await screen.findByRole("region", { name: "Runs grid" });
    const square = await within(left).findByRole("link", { name: /^summarize · failed/ });
    expect(square).toHaveAttribute("href", "/runs/run-2/tasks/summarize");
    expect(within(left).getByRole("link", { name: /^Run run-2 · failed/ })).toHaveAttribute("href", "/runs/run-2");
  });

  it("round-trips the Grid | Graph toggle through ?pane=", async () => {
    renderApp(backend({ taskGrid: grid }), "/jobs/digest/overview");
    const toolbar = await screen.findByRole("toolbar", { name: "Grid or graph" });
    expect(within(toolbar).getByRole("button", { name: "Grid" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(within(toolbar).getByRole("button", { name: "Graph" }));
    expect(await screen.findByRole("region", { name: "Job graph" })).toBeInTheDocument();
    expect(within(toolbar).getByRole("button", { name: "Graph" })).toHaveAttribute("aria-pressed", "true");
    expect(await screen.findByRole("list", { name: "Tasks" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Overview" })).toHaveAttribute("href", "/jobs/digest/overview?pane=graph");
    await userEvent.click(within(toolbar).getByRole("button", { name: "Grid" }));
    expect(await screen.findByRole("region", { name: "Runs grid" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Overview" })).toHaveAttribute("href", "/jobs/digest/overview");
  });

  it("keeps the Runs tab's page when the left pane changes", async () => {
    const runs = Array.from({ length: 30 }, (_, i) =>
      run({ id: `${String(i).padStart(8, "0")}-0000-0000-0000-000000000000`, status: RunStatus.SUCCEEDED }),
    );
    renderApp(backend({ taskGrid: grid, runs }), "/jobs/digest/runs");
    const right = await screen.findByRole("region", { name: "Job details" });
    await userEvent.selectOptions(await within(right).findByRole("combobox", { name: "Rows per page" }), "25");
    await within(right).findByText("25+ runs");
    await userEvent.click(within(right).getByRole("button", { name: /Older/ }));
    expect(await within(right).findByText("Page 2")).toBeInTheDocument();
    const toolbar = await screen.findByRole("toolbar", { name: "Grid or graph" });
    await userEvent.click(within(toolbar).getByRole("button", { name: "Graph" }));
    expect(await screen.findByRole("region", { name: "Job graph" })).toBeInTheDocument();
    expect(within(right).getByText("Page 2")).toBeInTheDocument();
  });

  it("opens on the graph for ?pane=graph", async () => {
    renderApp(backend(), "/jobs/digest/overview?pane=graph");
    expect(await screen.findByRole("region", { name: "Job graph" })).toBeInTheDocument();
  });

  it("redirects /jobs/:name/grid to the overview with the grid pane", async () => {
    renderApp(backend({ taskGrid: grid }), "/jobs/digest/grid");
    const nav = await screen.findByRole("navigation", { name: "Job pages" });
    const overview = within(nav).getByRole("link", { name: "Overview" });
    expect(overview).toHaveAttribute("aria-current", "page");
    expect(overview).toHaveAttribute("href", "/jobs/digest/overview?pane=grid");
    expect(screen.getByRole("region", { name: "Runs grid" })).toBeInTheDocument();
  });

  it("redirects /jobs/:name/graph to the overview with the graph pane, keeping the version", async () => {
    renderApp(backend(), "/jobs/digest/graph?version=2");
    expect(await screen.findByRole("region", { name: "Job graph" })).toBeInTheDocument();
    const overview = within(screen.getByRole("navigation", { name: "Job pages" })).getByRole("link", { name: "Overview" });
    expect(overview).toHaveAttribute("aria-current", "page");
    expect(overview.getAttribute("href")).toMatch(/version=2/);
    expect(overview.getAttribute("href")).toMatch(/pane=graph/);
  });

  it("changes the number of runs from the Options menu", async () => {
    const b = backend({ taskGrid: grid });
    renderApp(b, "/jobs/digest/overview");
    await screen.findByRole("table", { name: "Task grid" });
    expect(b.getTaskGrid.mock.calls[0][0]).toMatchObject({ runs: 25 });
    await userEvent.click(screen.getByRole("button", { name: /Options/ }));
    await userEvent.click(await screen.findByRole("menuitem", { name: /^10 runs/ }));
    await waitFor(() => expect(b.getTaskGrid.mock.calls.at(-1)?.[0]).toMatchObject({ runs: 10 }));
  });
});

describe("header card", () => {
  it("shows the schedule in words, the latest run with its state, the next run, the calendar and the version", async () => {
    const b = backend({
      schedules: schedules(),
      runs: [run({ id: "aaaaaaaa-0000-0000-0000-000000000001", status: RunStatus.FAILED, createdAt: timestampFromMs(t0) })],
    });
    renderApp(b, "/jobs/digest/overview");
    const right = await screen.findByRole("region", { name: "Job details" });
    const fact = async (label: string) => (await within(right).findByText(label, { selector: "p" })).parentElement!;
    expect(await within(await fact("Schedule")).findByText("Every day at 06:00, UTC")).toBeInTheDocument();
    const latest = await fact("Latest run");
    expect(await within(latest).findByRole("img", { name: "failed" })).toBeInTheDocument();
    const link = within(latest).getByRole("link");
    expect(link).toHaveAttribute("href", "/runs/aaaaaaaa-0000-0000-0000-000000000001");
    expect(link.textContent).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
    expect(await within(await fact("Next run")).findByText(/^\d{4}-\d{2}-\d{2} /)).toBeInTheDocument();
    expect(within(await fact("Calendar")).getByRole("link", { name: "br" })).toHaveAttribute("href", "/calendars/br");
    expect(within(await fact("Latest version")).getByText("v2")).toBeInTheDocument();
  });

  it("shows the next run in the browser's zone with the job's zone on hover, as the Overview does", async () => {
    const tokyo = { digest: create(JobScheduleSchema, { ...schedules().digest, timezone: "Asia/Tokyo" }) };
    renderApp(backend({ schedules: tokyo }), "/jobs/digest/overview");
    const right = await screen.findByRole("region", { name: "Job details" });
    const next = (await within(right).findByText("Next run", { selector: "p" })).parentElement!;
    // t0 + 1 day: 06:00 in Sao Paulo (vitest's zone), 18:00 in Tokyo.
    expect(await within(next).findByText("2026-01-03 06:00:00")).toHaveAttribute("title", "2026-01-03 09:00 UTC · 18:00 Asia/Tokyo");
  });

  it("dates the latest run by its start, or its creation while it waits to start", async () => {
    const created = timestampFromMs(t0);
    const view = renderApp(backend({ runs: [run({ createdAt: created, startedAt: timestampFromMs(t0 + 90_000) })] }), "/jobs/digest/overview");
    const latest = async () => (await within(await screen.findByRole("region", { name: "Job details" })).findByText("Latest run", { selector: "p" })).parentElement!;
    expect(await within(await latest()).findByRole("link", { name: "2026-01-02 06:01:30" })).toBeInTheDocument();
    view.unmount();
    renderApp(backend({ runs: [run({ status: RunStatus.PENDING, createdAt: created, startedAt: undefined })] }), "/jobs/digest/overview");
    expect(await within(await latest()).findByRole("link", { name: "2026-01-02 06:00:00" })).toBeInTheDocument();
  });

  it("says a job without a schedule runs when triggered", async () => {
    renderApp(backend(), "/jobs/digest/overview");
    const right = await screen.findByRole("region", { name: "Job details" });
    expect(await within(right).findByText("Runs when triggered")).toBeInTheDocument();
    expect(within(right).queryByRole("checkbox", { name: /Active|Paused/ })).not.toBeInTheDocument();
  });

  it("pauses the schedule with the switch", async () => {
    const b = backend({ schedules: schedules() });
    renderApp(b, "/jobs/digest/overview");
    const sw = await screen.findByRole("checkbox", { name: "Active" });
    expect(sw).toBeChecked();
    await userEvent.click(sw);
    await waitFor(() => expect(b.pauseSchedule).toHaveBeenCalled());
  });

  it("shows no cron expression anywhere outside Details and Code", async () => {
    renderApp(backend({ schedules: schedules(), taskGrid: grid }), "/jobs/digest/overview");
    await screen.findByText("Every day at 06:00, UTC");
    await screen.findByRole("table", { name: "Task grid" });
    expect(document.body.textContent).not.toMatch(/\*\s\*\s\*/);
    expect(document.body.textContent).not.toContain("0 6 * * *");
  });

  it("opens the trigger dialog from the top bar and shows a server error inside it", async () => {
    const b = backend({ startRunError: new ConnectError("input schema needs topic", Code.InvalidArgument) });
    renderApp(b, "/jobs/digest/overview");
    const trigger = await screen.findByRole("button", { name: /Trigger/ });
    expect(trigger).toBeEnabled();
    await userEvent.click(trigger);
    const dlg = await screen.findByRole("dialog", { name: "Trigger job – digest" });
    expect(b.startRun).not.toHaveBeenCalled();
    await userEvent.click(within(dlg).getByRole("button", { name: /^Trigger$/ }));
    expect(await within(dlg).findByRole("alert")).toHaveTextContent("input schema needs topic");
    expect(screen.getByRole("dialog", { name: "Trigger job – digest" })).toBeInTheDocument();
  });

  it("disables the top bar Trigger without the run scope, with the reason", async () => {
    renderApp(backend({ scopes: [Scope.READ] }), "/jobs/digest/overview");
    const trigger = await screen.findByRole("button", { name: /Trigger/ });
    expect(trigger).toBeDisabled();
    expect(trigger).toHaveAttribute("title", "Needs a token with the run scope");
  });
});

describe("Details tab", () => {
  it("shows the spec facts and is the one place that labels the cron", async () => {
    renderApp(backend({ schedules: schedules() }), "/jobs/digest/details");
    const section = (await screen.findByRole("heading", { name: "Details" })).closest("section")!;
    expect(within(section).getByText("Cron")).toBeInTheDocument();
    expect(within(section).getByText("0 6 * * *")).toBeInTheDocument();
    expect(within(section).getByText("Time zone")).toBeInTheDocument();
    expect(within(section).getByText("UTC")).toBeInTheDocument();
    for (const label of ["Description", "Version", "Code ref", "Spec digest", "Input schema"]) {
      expect(within(section).getByText(label)).toBeInTheDocument();
    }
    expect(within(section).getByText("registry.example/digest:1")).toBeInTheDocument();
    expect(within(section).getByText("Fetch, summarise and publish a digest.")).toBeInTheDocument();
    expect(within(section).getByText("2026-01-02 06:00:00")).toHaveAttribute("title", "2026-01-02 09:00 UTC");
  });
});
