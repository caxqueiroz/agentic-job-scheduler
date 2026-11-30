import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { renderApp } from "../test/render";
import { TwoPane } from "./TwoPane";

function pane() {
  return (
    <TwoPane
      left={<p>graph here</p>}
      right={<p>details here</p>}
      storageKey="test.split"
      leftLabel="Run tasks"
      rightLabel="Run details"
    />
  );
}

describe("TwoPane", () => {
  it("shows both panes as named regions with a resize handle", () => {
    renderApp(pane());
    expect(screen.getByRole("region", { name: "Run tasks" })).toHaveTextContent("graph here");
    expect(screen.getByRole("region", { name: "Run details" })).toHaveTextContent("details here");
    const handle = screen.getByRole("separator", { name: "Resize panes" });
    expect(handle).toHaveAttribute("aria-valuenow", "40");
  });

  it("resizes with the keyboard and keeps the width in localStorage", () => {
    const { unmount } = renderApp(pane());
    const handle = screen.getByRole("separator", { name: "Resize panes" });
    fireEvent.keyDown(handle, { key: "ArrowRight" });
    expect(handle).toHaveAttribute("aria-valuenow", "45");
    expect(localStorage.getItem("test.split")).toBe("45");
    unmount();
    renderApp(pane());
    expect(screen.getByRole("separator", { name: "Resize panes" })).toHaveAttribute("aria-valuenow", "45");
  });

  it("stacks on a phone with the left pane behind a toggle", async () => {
    window.innerWidth = 400;
    renderApp(pane());
    expect(screen.queryByRole("region", { name: "Run tasks" })).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Run details" })).toBeInTheDocument();
    const toggle = screen.getByRole("button", { name: "Show Run tasks" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await userEvent.click(toggle);
    expect(screen.getByRole("region", { name: "Run tasks" })).toHaveTextContent("graph here");
    expect(screen.queryByRole("separator")).not.toBeInTheDocument();
  });
});
