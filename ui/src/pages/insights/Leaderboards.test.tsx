import { durationFromMs } from "@bufbuild/protobuf/wkt";
import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { backend, renderPage, taskStats } from "../../test/backend";
import { Leaderboards } from "./Leaderboards";
import { resolveRange } from "./params";

const range = resolveRange({ range: "30d", from: "", to: "" }, new Date()).range;

const stat = (jobName: string, over: Record<string, unknown> = {}) => ({
  jobName,
  runs: 10,
  failed: 0,
  durationP50: durationFromMs(1000),
  durationP95: durationFromMs(2000),
  ...over,
});

const show = (b: ReturnType<typeof backend>, job = "") => renderPage(b, <Leaderboards range={range} job={job} />);
const table = async (name: string) => within(await screen.findByRole("table", { name }));

describe("Leaderboards", () => {
  it("shows four job tables and asks with the zone", async () => {
    const b = backend({
      jobStats: { jobs: [stat("a", { failed: 3, durationP50: durationFromMs(2000), previousP50: durationFromMs(1000), costPusd: 5_000_000_000n })] },
    });
    show(b);
    for (const name of ["Top failing", "Slowest", "Getting slower", "Most expensive"]) {
      expect(await screen.findByRole("table", { name })).toBeInTheDocument();
    }
    expect(b.getJobStats).toHaveBeenCalled();
    expect(b.getJobStats.mock.calls[0][0].timeZone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
    expect(b.getTaskStats).not.toHaveBeenCalled();
  });

  it("links the job and the failure count", async () => {
    const b = backend({ jobStats: { jobs: [stat("nightly", { failed: 3 })] } });
    show(b);
    const failing = await table("Top failing");
    expect(failing.getByRole("link", { name: "nightly" })).toHaveAttribute("href", "/jobs/nightly");
    const href = failing.getByRole("link", { name: "3" }).getAttribute("href") ?? "";
    const q = new URLSearchParams(href.split("?")[1]);
    expect(href.startsWith("/runs?")).toBe(true);
    expect(q.get("job")).toBe("nightly");
    expect(q.get("status")).toBe("failed");
    expect(q.get("after")).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/);
    expect(q.get("before")).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/);
    expect(failing.getByText("30.0%")).toBeInTheDocument();
  });

  it("shows growth, cost and the incomplete mark", async () => {
    const b = backend({
      jobStats: {
        jobs: [stat("a", { durationP50: durationFromMs(1420), previousP50: durationFromMs(1000), costPusd: 1n, costIncomplete: true })],
      },
    });
    show(b);
    expect((await table("Getting slower")).getByText("+42%")).toBeInTheDocument();
    expect((await table("Most expensive")).getByText("<$0.01 (incomplete)")).toBeInTheDocument();
  });

  it("shows the empty text for every table when there is nothing", async () => {
    show(backend());
    expect(await screen.findAllByText("Nothing to rank in this range")).toHaveLength(4);
  });

  it("with a job, ranks its tasks", async () => {
    const b = backend({
      taskStats: { tasks: [taskStats("fast", { durationP95: durationFromMs(1000) }), taskStats("slow", { durationP95: durationFromMs(60_000), costPusd: 5_000_000_000n })] },
    });
    show(b, "a");
    const slowest = await table("Slowest tasks");
    const rows = slowest.getAllByRole("row").slice(1);
    expect(within(rows[0]).getByText("slow")).toBeInTheDocument();
    expect((await table("Most expensive tasks")).getByText("$0.01")).toBeInTheDocument();
    await waitFor(() => expect(b.getTaskStats).toHaveBeenCalled());
    expect(b.getTaskStats.mock.calls[0][0].jobName).toBe("a");
    expect(b.getJobStats).not.toHaveBeenCalled();
    expect(screen.queryByRole("table", { name: "Top failing" })).not.toBeInTheDocument();
  });
});
