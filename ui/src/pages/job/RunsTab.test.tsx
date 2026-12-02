import { screen, waitFor } from "@testing-library/react";
import { Route, Routes } from "react-router";
import { describe, expect, it } from "vitest";

import { backend, renderPage, run } from "../../test/backend";
import { RunsTab } from "./RunsTab";

describe("RunsTab", () => {
  it("lists this job's runs, sends jobName, and has no Job field or column", async () => {
    const b = backend({
      runs: [run(), run({ id: "99999999-2222-3333-4444-555555555555", jobName: "other" })],
    });
    renderPage(
      b,
      <Routes>
        <Route path="/jobs/:name/runs" element={<RunsTab />} />
      </Routes>,
      "/jobs/digest/runs",
    );
    await screen.findByRole("link", { name: /11111111/ });
    expect(screen.queryByRole("link", { name: /99999999/ })).not.toBeInTheDocument();
    await waitFor(() => expect(b.listRuns).toHaveBeenCalled());
    expect(b.listRuns.mock.calls[0][0].jobName).toBe("digest");
    expect(screen.queryByLabelText("Job")).not.toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: "Job" })).not.toBeInTheDocument();
  });
});
