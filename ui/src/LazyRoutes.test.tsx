import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { backend, renderApp } from "./test/backend";

// The Runs page's chunk fails to load, as after a redeploy that removed it.
vi.mock("./pages/RunsPage", () => {
  throw new TypeError("Failed to fetch dynamically imported module: /assets/RunsPage-0ld.js");
});

beforeEach(() => {
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe("a route whose chunk fails to load", () => {
  it("shows the reload message in the shell, and other pages still open", async () => {
    renderApp(backend(), "/runs");
    expect(await screen.findByText("This page could not be loaded. The app was probably updated.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reload" })).toBeInTheDocument();

    const nav = screen.getByRole("navigation", { name: "Main" });
    await userEvent.click(within(nav).getByRole("link", { name: "Jobs" }));
    expect(await screen.findByRole("heading", { name: "Jobs" })).toBeInTheDocument();
    expect(screen.queryByText(/could not be loaded/)).not.toBeInTheDocument();
  });
});
