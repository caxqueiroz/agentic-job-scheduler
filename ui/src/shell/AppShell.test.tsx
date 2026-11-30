import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { backend, renderApp } from "../test/backend";

describe("app shell", () => {
  it("links the pages and marks the current one", async () => {
    renderApp(backend({ namespace: "team-blue" }), "/runs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getAllByRole("link").map((a) => a.textContent)).toEqual(["Home", "Jobs", "Runs", "Schedules", "Calendars"]);
    expect(within(nav).getByRole("link", { name: "Runs" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Jobs" })).not.toHaveAttribute("aria-current");
    expect(screen.getByText("Namespace:").textContent).toBe("Namespace: team-blue");
    expect(screen.getByRole("button", { name: "Search (Ctrl K)" })).toBeEnabled();
  });

  it("switches the theme from the Theme menu", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Theme" }));
    await user.click(await screen.findByRole("menuitem", { name: /Dark/ }));
    await waitFor(() => expect(document.documentElement).toHaveClass("dark"));
    expect(localStorage.getItem("ajs.colorMode")).toBe("dark");
  });

  it("returns to sign-in on Sign out", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Sign out" }));
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });

  it("keeps the links in a drawer on a narrow screen", async () => {
    window.innerWidth = 400;
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    const menu = await screen.findByRole("button", { name: "Menu" });
    expect(screen.queryByRole("link", { name: "Runs" })).not.toBeInTheDocument();

    await user.click(menu);
    expect(await screen.findByRole("button", { name: "Close menu" })).toBeInTheDocument();
    await user.click(await screen.findByRole("link", { name: "Runs" }));
    // jsdom runs no exit animation, so the drawer stays mounted, marked closed.
    await waitFor(() => expect(screen.getByRole("dialog", { hidden: true })).toHaveAttribute("data-state", "closed"));
    expect(await screen.findByRole("heading", { name: "Runs" })).toBeInTheDocument();
  });

  it("closes the drawer with the Close menu button", async () => {
    window.innerWidth = 400;
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Menu" }));
    await user.click(await screen.findByRole("button", { name: "Close menu" }));
    await waitFor(() => expect(screen.getByRole("dialog", { hidden: true })).toHaveAttribute("data-state", "closed"));
  });
});
