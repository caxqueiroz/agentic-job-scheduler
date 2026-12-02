import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { Scope } from "../gen/ajs/v1/token_pb";
import { backend, renderApp } from "../test/backend";

describe("app shell", () => {
  it("links the pages and marks the current one", async () => {
    renderApp(backend({ namespace: "team-blue" }), "/runs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    expect(within(nav).getAllByRole("link").map((a) => a.textContent)).toEqual(["Home", "Jobs", "Runs", "Schedules", "Insights", "Calendars"]);
    expect(within(nav).getByRole("link", { name: "Runs" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Jobs" })).not.toHaveAttribute("aria-current");
    for (const l of within(nav).getAllByRole("link")) {
      expect(l.querySelector("svg")).not.toBeNull();
    }
    expect(screen.getByRole("button", { name: "Search (Ctrl K)" })).toBeEnabled();
  });

  it("keeps the namespace, token and scopes out of the top bar, inside the user menu", async () => {
    renderApp(backend({ namespace: "team-blue" }), "/runs");
    const user = userEvent.setup();
    await screen.findByRole("heading", { name: "Runs" });
    expect(screen.queryByText("team-blue")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "User menu" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByText("team-blue")).toBeInTheDocument();
    expect(within(menu).getByText("Namespace")).toBeInTheDocument();
    expect(within(menu).getByText("Token")).toBeInTheDocument();
    expect(within(menu).getByText("ui-token")).toBeInTheDocument();
    expect(within(menu).getByLabelText("Token scopes")).toBeInTheDocument();
    expect(within(menu).getByRole("menuitem", { name: "Sign out" })).toBeInTheDocument();
  });

  it("keeps the rail fixed on the left, with the logo linking home", async () => {
    renderApp(backend(), "/runs");
    const nav = await screen.findByRole("navigation", { name: "Main" });
    const aside = nav.closest("aside") as HTMLElement;
    expect(getComputedStyle(aside).position).toBe("sticky");
    expect(getComputedStyle(aside).top).toBe("0px");
    expect(getComputedStyle(aside).height).toBe(`${window.innerHeight}px`);
    expect(within(aside).getByRole("link", { name: "Home", description: "Agentic Job Scheduler" })).toHaveAttribute("href", "/");
  });

  it("marks the current theme in the user menu", async () => {
    renderApp(backend(), "/runs");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "User menu" }));
    const menu = await screen.findByRole("menu");
    expect(within(menu).getByRole("menuitem", { name: /System/ }).querySelector("[data-testid=current-theme]")).not.toBeNull();
    expect(within(menu).getByRole("menuitem", { name: /Dark/ }).querySelector("[data-testid=current-theme]")).toBeNull();
    expect(within(menu).getByRole("group", { name: "Token scopes" })).toBeInTheDocument();
  });

  it("shows the Search button with its shortcut", async () => {
    renderApp(backend(), "/runs");
    const btn = await screen.findByRole("button", { name: "Search (Ctrl K)" });
    expect(btn).toHaveTextContent("Search");
  });

  it("switches the theme from the Theme menu", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "User menu" }));
    await user.click(await screen.findByRole("menuitem", { name: /Dark/ }));
    await waitFor(() => expect(document.documentElement).toHaveClass("dark"));
    expect(localStorage.getItem("ajs.colorMode")).toBe("dark");
  });

  it("returns to sign-in on Sign out", async () => {
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "User menu" }));
    await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
    expect(await screen.findByLabelText("API token")).toBeInTheDocument();
    expect(sessionStorage.getItem("ajs.token")).toBeNull();
  });

  it("keeps the links in a drawer on a narrow screen", async () => {
    window.innerWidth = 400;
    renderApp(backend(), "/jobs");
    const user = userEvent.setup();
    const menu = await screen.findByRole("button", { name: "Menu" });
    expect(screen.queryByRole("link", { name: "Runs" })).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation", { name: "Main" })).not.toBeInTheDocument();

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

  it("gives a non-admin token a disabled Admin link that says why", async () => {
    renderApp(backend({ scopes: [Scope.READ] }), "/jobs");
    const item = await screen.findByRole("link", { name: /Admin/ });
    expect(item).toHaveAttribute("aria-disabled", "true");
    expect(item).not.toHaveAttribute("href");
    expect(within(item).getByText("(Needs an admin token)")).toBeInTheDocument();
    expect(item).toHaveAccessibleName("Admin (Needs an admin token)");
  });

  it("links Admin for an admin token", async () => {
    renderApp(backend({ scopes: [Scope.ADMIN] }), "/jobs");
    const item = await screen.findByRole("link", { name: "Admin" });
    expect(item).toHaveAttribute("href", "/admin");
    expect(item).not.toHaveAttribute("aria-disabled");
  });
});
