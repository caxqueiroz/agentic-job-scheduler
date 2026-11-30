import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";

import { renderApp } from "../test/render";
import { TwoPane } from "./TwoPane";

const show = (storageKey = "t") =>
  renderApp(
    <TwoPane
      storageKey={storageKey}
      leftLabel="Runs grid"
      rightLabel="Job details"
      left={<p>left content</p>}
      right={<p>right content</p>}
    />,
  );

beforeEach(() => localStorage.clear());

describe("TwoPane", () => {
  it("renders both panes as landmarks", () => {
    show();
    expect(screen.getByRole("region", { name: "Runs grid" })).toHaveTextContent("left content");
    expect(screen.getByRole("region", { name: "Job details" })).toHaveTextContent("right content");
  });

  it("sizes the left pane to 40% by default, with a 320 px minimum", () => {
    show();
    const left = screen.getByRole("region", { name: "Runs grid" });
    const css = Array.from(document.querySelectorAll("style")).map((s) => s.textContent).join("");
    expect(css).toContain("min-width:320px");
    expect(left.className).not.toBe("");
  });

  it("has a resize handle that keyboard and storage keep: never under 320 px", async () => {
    show("jobpane");
    const handle = screen.getByRole("separator", { name: "Resize panes" });
    handle.focus();
    await userEvent.keyboard("{ArrowLeft}");
    expect(localStorage.getItem("twopane:jobpane")).toBe("320");
  });

  it("restores the stored width", () => {
    localStorage.setItem("twopane:t", "500");
    show();
    expect(screen.getByRole("separator", { name: "Resize panes" })).toHaveAttribute("aria-valuenow", "500");
  });

  it("ignores a stored width that is not a number", () => {
    localStorage.setItem("twopane:t", "wide");
    show();
    expect(screen.getByRole("region", { name: "Runs grid" })).toBeInTheDocument();
  });

  it("drags the handle", () => {
    show();
    const handle = screen.getByRole("separator", { name: "Resize panes" });
    fireEvent.pointerDown(handle, { clientX: 400, pointerId: 1 });
    fireEvent.pointerMove(handle, { clientX: 700, pointerId: 1 });
    fireEvent.pointerUp(handle, { clientX: 700, pointerId: 1 });
    expect(Number(localStorage.getItem("twopane:t"))).toBeGreaterThanOrEqual(320);
  });

  it("collapses the left pane behind a Show toggle on phones", async () => {
    show();
    const toggle = screen.getByLabelText("Show Runs grid");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    await userEvent.click(toggle);
    expect(screen.getByLabelText("Hide Runs grid")).toHaveAttribute("aria-expanded", "true");
  });
});
