import { create } from "@bufbuild/protobuf";
import { durationFromMs, timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { LuCircleCheck, LuTriangleAlert } from "react-icons/lu";

import { HealthState, JobSummarySchema } from "../../gen/ajs/v1/insights_pb";
import { Scope } from "../../gen/ajs/v1/token_pb";
import { iconPaths } from "../../test/icons";
import { backend, renderPage, t0, type Backend } from "../../test/backend";
import { stamp } from "../../time";
import { AboutTab } from "./AboutTab";

const names = ["api", "postgres", "temporal", "orchestrator", "run_reconciler", "schedule_reconciler", "slack_sender"];

const withHealth = (over: Partial<Backend> = {}) =>
  backend({
    scopes: [Scope.ADMIN],
    health: {
      apiVersion: "1.4.2",
      checkedAt: timestampFromMs(t0),
      components: names.map((c, i) => ({
        component: c,
        state: i === 1 ? HealthState.DEGRADED : HealthState.OK,
        detail: `detail of ${c}`,
        lastOkAt: i === 6 ? undefined : timestampFromMs(t0 - 60_000),
        latency: i === 0 ? durationFromMs(42) : undefined,
      })),
      workers: {
        state: HealthState.DEGRADED,
        activeJobs: 4,
        activeJobsWithWorkers: 3,
        jobsWithoutWorkers: ["gamma"],
      },
    },
    jobSummaries: ["alpha", "beta", "gamma"].map((name) => create(JobSummarySchema, { name })),
    ...over,
  });

describe("AboutTab", () => {
  it("shows the API version and when it was checked", async () => {
    renderPage(withHealth(), <AboutTab />);
    expect(await screen.findByText("API version 1.4.2")).toBeInTheDocument();
    expect(screen.getByText(`Checked ${stamp(t0)}`)).toBeInTheDocument();
  });

  it("lists the seven components with state, detail, last OK and latency", async () => {
    renderPage(withHealth(), <AboutTab />);
    const table = await screen.findByRole("table", { name: "Components" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(7);
    const api = within(rows[0])
      .getAllByRole("cell")
      .map((c) => c.textContent);
    expect(api).toEqual(["API", "OK", "detail of api", stamp(t0 - 60_000), "42 ms"]);
    const pg = within(rows[1])
      .getAllByRole("cell")
      .map((c) => c.textContent);
    expect(pg.slice(0, 3)).toEqual(["Postgres", "Degraded", "detail of postgres"]);
    // No last OK and no latency show a dash.
    const slack = within(rows[6])
      .getAllByRole("cell")
      .map((c) => c.textContent);
    expect(slack).toEqual(["Slack alerts", "OK", "detail of slack_sender", "—", "—"]);
  });

  it("says how many active jobs have workers, and names the ones without", async () => {
    renderPage(withHealth(), <AboutTab />);
    expect(await screen.findByText("Workers: 3 of 4 active jobs have workers polling")).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "Jobs without workers" });
    expect(
      within(list)
        .getAllByRole("listitem")
        .map((l) => l.textContent),
    ).toEqual(["gamma"]);
  });

  it("lists each job's task queue with a copy button", async () => {
    const b = withHealth();
    renderPage(b, <AboutTab />);
    const table = await screen.findByRole("table", { name: "Task queues" });
    expect(await within(table).findByText("ajs-alpha")).toBeInTheDocument();
    expect(within(table).getByText("ajs-beta")).toBeInTheDocument();
    expect(within(table).getByRole("button", { name: "Copy ajs-alpha" })).toBeInTheDocument();
    expect(b.getTaskQueue).toHaveBeenCalledTimes(3);
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("copies the task queue", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    renderPage(withHealth(), <AboutTab />);
    fireEvent.click(await screen.findByRole("button", { name: "Copy ajs-alpha" }));
    expect(writeText).toHaveBeenCalledWith("ajs-alpha");
  });

  it("pages the queues with Load more", async () => {
    const b = withHealth({ summaryPageSize: 2 });
    renderPage(b, <AboutTab />);
    const table = await screen.findByRole("table", { name: "Task queues" });
    await within(table).findByText("ajs-beta");
    expect(within(table).queryByText("ajs-gamma")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await within(table).findByText("ajs-gamma")).toBeInTheDocument();
    expect(within(table).getByText("ajs-alpha")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
    expect(b.getTaskQueue.mock.calls.map((c) => c[0].jobName).sort()).toEqual(["alpha", "beta", "gamma"]);
  });

  it("shows a dash with the error when one queue lookup fails, and the other rows still render", async () => {
    const b = withHealth({
      taskQueueErrors: {
        beta: new ConnectError("no such queue", Code.Internal),
      },
    });
    renderPage(b, <AboutTab />);
    const table = await screen.findByRole("table", { name: "Task queues" });
    await within(table).findByText("ajs-alpha");
    const row = within(table).getByRole("row", { name: /beta/ });
    const dash = within(row).getByText("—");
    expect(dash.getAttribute("title")).toContain("no such queue");
    // The reason is visible text too, not only a tooltip.
    expect(within(row).getByText(/no such queue/)).toBeVisible();
    expect(within(table).getByText("ajs-gamma")).toBeInTheDocument();
  });

  it("shows each component's state with the shared icon, never colour alone", async () => {
    renderPage(withHealth(), <AboutTab />);
    const table = await screen.findByRole("table", { name: "Components" });
    const rows = within(table).getAllByRole("row").slice(1);
    const ok = within(rows[0]).getByText("OK");
    expect(ok.parentElement?.querySelector("svg")?.innerHTML).toBe(iconPaths(LuCircleCheck));
    const degraded = within(rows[1]).getByText("Degraded");
    expect(degraded.parentElement?.querySelector("svg")?.innerHTML).toBe(iconPaths(LuTriangleAlert));
  });

  it("asks for at most 25 jobs a page, first page and the next", async () => {
    const b = withHealth({
      jobSummaries: Array.from({ length: 30 }, (_, i) => create(JobSummarySchema, { name: `job${String(i).padStart(2, "0")}` })),
    });
    // The fake honours pageSize when summaryPageSize is unset.
    renderPage(b, <AboutTab />);
    await screen.findByText("ajs-job00");
    expect(b.listJobSummaries.mock.calls[0][0].pageSize).toBe(25);
    expect(b.getTaskQueue).toHaveBeenCalledTimes(25);
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    await screen.findByText("ajs-job29");
    expect(b.listJobSummaries.mock.calls[1][0].pageSize).toBe(25);
  });

  it("polls the health every 30 seconds", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const b = withHealth();
      renderPage(b, <AboutTab />);
      await screen.findByText("API version 1.4.2");
      const n = b.getSystemHealth.mock.calls.length;
      await vi.advanceTimersByTimeAsync(30_500);
      await waitFor(() => expect(b.getSystemHealth.mock.calls.length).toBeGreaterThan(n));
    } finally {
      vi.useRealTimers();
    }
  });
});
