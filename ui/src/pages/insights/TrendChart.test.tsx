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

const row = (day: string, rate: number): TrendRow => ({
  day,
  window: { from: new Date(day), to: new Date(day) },
  succeeded: 0,
  failed: 0,
  running: 0,
  pending: 0,
  cancelled: 0,
  rate,
  late: 0,
  cost: 0,
  costIncomplete: false,
});

describe("TrendChart rate", () => {
  it("tops the y axis at 100%", () => {
    renderApp(<TrendChart kind="rate" rows={[row("2026-11-01", 99.7), row("2026-11-02", 100)]} job="" height={200} />);
    const ticks = [...screen.getByRole("img", { name: "Success rate" }).querySelectorAll(".recharts-yAxis-tick-labels .recharts-cartesian-axis-tick-value")].map(
      (t) => t.textContent ?? "",
    );
    expect(ticks).toEqual(["0%", "25%", "50%", "75%", "100%"]);
  });
});
