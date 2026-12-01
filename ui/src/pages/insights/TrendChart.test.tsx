import { screen } from "@testing-library/react";
import { cloneElement, type ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { renderApp } from "../../test/render";
import TrendChart from "./TrendChart";
import type { TrendRow } from "./trendRows";

// jsdom has no layout, so ResponsiveContainer measures 0 x 0 and draws no
// axis. Here it hands its chart a fixed size instead.
vi.mock("recharts", async (importOriginal) => {
  const mod = await importOriginal<typeof import("recharts")>();
  return {
    ...mod,
    ResponsiveContainer: ({ children }: { children: ReactElement<{ width?: number; height?: number }> }) =>
      cloneElement(children, { width: 400, height: 200 }),
  };
});

const row = (day: string, rate: number, cost = 0): TrendRow => ({
  day,
  window: { from: new Date(day), to: new Date(day) },
  succeeded: 0,
  failed: 0,
  running: 0,
  pending: 0,
  cancelled: 0,
  rate,
  late: 0,
  cost,
  costIncomplete: false,
});

const yTicks = (name: string) =>
  [...screen.getByRole("img", { name }).querySelectorAll(".recharts-yAxis-tick-labels .recharts-cartesian-axis-tick-value")].map((t) => t.textContent ?? "");

describe("TrendChart rate", () => {
  it("tops the y axis at 100%", () => {
    renderApp(<TrendChart kind="rate" rows={[row("2026-11-01", 99.7), row("2026-11-02", 100)]} job="" height={200} />);
    expect(yTicks("Success rate")).toEqual(["0%", "25%", "50%", "75%", "100%"]);
  });
});

describe("TrendChart cost", () => {
  it("never shows a tiny cost in scientific notation, on the axis or in the table", () => {
    renderApp(<TrendChart kind="cost" rows={[row("2026-11-01", 0, 1.2e-7), row("2026-11-02", 0, 3.4e-7)]} job="" height={200} />);
    const ticks = yTicks("Cost in dollars");
    expect(ticks.length).toBeGreaterThan(1);
    for (const t of ticks) expect(t).not.toMatch(/e-/);
    expect(screen.getByRole("table", { name: "Cost in dollars" }).textContent).toContain("$0.00000012");
  });
});
