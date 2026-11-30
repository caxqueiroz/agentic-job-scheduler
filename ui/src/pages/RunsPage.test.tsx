import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { RunStatus } from "../gen/ajs/v1/run_pb";
import { backend, renderApp, run } from "../test/backend";

describe("RunsPage", () => {
  it("shows the Created after value of a link from a Home tile", async () => {
    const b = backend({ runStats: { total: { failed: 3 } } });
    renderApp(b, "/");
    await userEvent.click(await screen.findByRole("link", { name: /Failed/ }));
    const field = (await screen.findByLabelText("Created after")) as HTMLInputElement;
    // A datetime-local input drops a value it cannot parse, so it must be set.
    await waitFor(() => expect(field.value).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/));
    await waitFor(() => expect(b.listRuns).toHaveBeenCalledWith(expect.objectContaining({ createdAfter: expect.anything() })));
  });

  it("shows the Jobs | Runs tabs with Runs selected", async () => {
    renderApp(backend(), "/runs");
    expect(await screen.findByRole("tab", { name: "Runs" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "Jobs" })).toHaveAttribute("href", "/jobs");
  });

  it("keeps the Job field", async () => {
    renderApp(backend(), "/runs");
    expect(await screen.findByLabelText("Job")).toBeInTheDocument();
  });
});

describe("RunsBrowser on the job's Runs tab", () => {
  const other = run({ id: "cccccccc-0000-0000-0000-000000000003", jobName: "other" });

  it("sends jobName on every request and hides the Job field", async () => {
    const b = backend({ runs: [run(), other] });
    renderApp(b, "/jobs/digest/runs");
    expect(await screen.findByRole("link", { name: "11111111" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "cccccccc" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Job")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Created after")).toBeInTheDocument();
    for (const [req] of b.listRuns.mock.calls) {
      expect(req.jobName).toBe("digest");
    }
  });

  it("applies a status filter in the URL, still with jobName, and keeps the version", async () => {
    const b = backend({ runs: [run({ status: RunStatus.FAILED }), run({ id: "dddddddd-0000-0000-0000-000000000004", status: RunStatus.SUCCEEDED })] });
    renderApp(b, "/jobs/digest/runs?version=1");
    await screen.findByRole("link", { name: "dddddddd" });
    await userEvent.click(screen.getByRole("checkbox", { name: "failed" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(screen.queryByRole("link", { name: "dddddddd" })).not.toBeInTheDocument());
    expect(b.listRuns).toHaveBeenLastCalledWith(expect.objectContaining({ jobName: "digest", statuses: [RunStatus.FAILED] }));
    // The Runs tab link still carries the selected version.
    const tabs = screen.getByRole("navigation", { name: "Job pages" });
    expect(within(tabs).getByRole("link", { name: "Runs" })).toHaveAttribute("href", "/jobs/digest/runs?version=1");
  });

  it("ignores a job query in the URL", async () => {
    const b = backend({ runs: [run(), other] });
    renderApp(b, "/jobs/digest/runs?job=other");
    expect(await screen.findByRole("link", { name: "11111111" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "cccccccc" })).not.toBeInTheDocument();
  });
});
