import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { Scope } from "../gen/ajs/v1/token_pb";
import { backend, job, renderApp } from "../test/backend";

const runID = "0000000a-1111-2222-3333-444444444444";

// closed waits for the dialog to go. jsdom runs no exit animation, so it may
// stay mounted, marked closed.
function closed() {
  return waitFor(() => {
    const d = screen.queryByRole("dialog", { name: "Search", hidden: true });
    if (d) expect(d).toHaveAttribute("data-state", "closed");
  });
}

function palette() {
  return screen.findByRole("dialog", { name: "Search" });
}

describe("command palette", () => {
  it("opens on Ctrl+K, and the header button opens it too", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    expect(screen.queryByRole("dialog", { name: "Search" })).not.toBeInTheDocument();
    await user.keyboard("{Control>}k{/Control}");
    expect(await palette()).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Search jobs, runs and pages" })).toHaveFocus();
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Search (Ctrl K)" }));
    expect(await palette()).toBeInTheDocument();
  });

  it("lists the pages and jobs, and goes to the job that matches", async () => {
    renderApp(backend({ jobs: [job("digest"), job("nightly-report")] }), "/runs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Runs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    expect(await screen.findByRole("option", { name: "nightly-report" })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "Calendars" })).toBeInTheDocument();
    await user.keyboard("nightly{Enter}");
    await closed();
    expect(await screen.findByRole("heading", { name: "nightly-report" })).toBeInTheDocument();
  });

  it("opens a run from a pasted UUID", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await user.paste(runID);
    expect(await screen.findByRole("option", { name: "Open run 0000000a" })).toBeInTheDocument();
    await user.keyboard("{Enter}");
    await closed();
    await waitFor(() => expect(screen.queryByRole("heading", { name: "Jobs" })).not.toBeInTheDocument());
  });

  it("shows no run item for text that is not a full UUID", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await user.paste("0000000a-1111");
    expect(screen.queryByRole("option", { name: /Open run/ })).not.toBeInTheDocument();
  });

  it("closes on Escape", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await user.keyboard("{Escape}");
    await closed();
  });

  it("ignores a plain k typed in the Jobs search field", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    const field = await screen.findByLabelText("Search jobs");
    await user.click(field);
    await user.keyboard("k");
    expect(field).toHaveValue("k");
    expect(screen.queryByRole("dialog", { name: "Search" })).not.toBeInTheDocument();
  });

  it("opens on Meta+K while focus is in the Jobs search field", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    const field = await screen.findByLabelText("Search jobs");
    await user.click(field);
    await user.keyboard("{Meta>}k{/Meta}");
    expect(await palette()).toBeInTheDocument();
  });

  it("asks for the jobs only when it opens", async () => {
    const b = backend();
    renderApp(b, "/calendars");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Calendars" });
    const before = b.authHeaders.length;
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await screen.findByRole("option", { name: "digest" });
    expect(b.authHeaders.length).toBeGreaterThan(before);
  });

  it("shows which item Enter will select", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    const first = await screen.findByRole("option", { name: "Home" });
    const second = screen.getByRole("option", { name: "Jobs" });
    expect(first).toHaveAttribute("data-selected", "true");
    await user.keyboard("{ArrowDown}");
    expect(second).toHaveAttribute("data-selected", "true");
    expect(first).toHaveAttribute("data-selected", "false");
    // The selected item has a visible outline; the others do not.
    expect(getComputedStyle(second).outlineStyle).toBe("solid");
    expect(getComputedStyle(first).outlineStyle).not.toBe("solid");
  });

  it("lists Admin and its tabs for an admin token only", async () => {
    renderApp(backend({ scopes: [Scope.ADMIN] }), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    for (const name of ["Admin", "Admin: Tokens", "Admin: Webhooks", "Admin: Slack", "Admin: About"]) {
      expect(await screen.findByRole("option", { name })).toBeInTheDocument();
    }
    await user.keyboard("Admin: Slack{Enter}");
    await closed();
    expect(await screen.findByRole("heading", { name: "Admin" })).toBeInTheDocument();
  });

  it("hides Admin from a token without the admin scope", async () => {
    renderApp(backend({ scopes: [Scope.READ] }), "/jobs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Jobs" });
    await user.keyboard("{Control>}k{/Control}");
    await palette();
    await screen.findByRole("option", { name: "Calendars" });
    expect(screen.queryByRole("option", { name: /Admin/ })).not.toBeInTheDocument();
  });
});
