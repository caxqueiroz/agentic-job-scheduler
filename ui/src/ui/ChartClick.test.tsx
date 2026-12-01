import { fireEvent, screen } from "@testing-library/react";
import { cloneElement, type ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { renderApp } from "../test/render";
import { BarChart } from "./Chart";

// jsdom has no layout, so ResponsiveContainer measures 0 x 0 and draws no
// bar. Here it hands its chart a fixed size instead.
vi.mock("recharts", async (importOriginal) => {
  const mod = await importOriginal<typeof import("recharts")>();
  return {
    ...mod,
    ResponsiveContainer: ({ children }: { children: ReactElement<{ width?: number; height?: number }> }) =>
      cloneElement(children, { width: 400, height: 200 }),
  };
});

describe("BarChart onBarClick", () => {
  it("reports the clicked bar's row and series", () => {
    const onBarClick = vi.fn();
    // Row 0 has no "bad", so the only "bad" bar is row 1's.
    const data = [
      { day: "Mon", ok: 3, bad: 0 },
      { day: "Tue", ok: 5, bad: 2 },
    ];
    const series = [
      { key: "ok", label: "Succeeded", color: "green" },
      { key: "bad", label: "Failed", color: "red" },
    ];
    renderApp(<BarChart stacked data={data} series={series} xKey="day" ariaLabel="Runs" onBarClick={onBarClick} />);
    const red = [...screen.getByRole("img", { name: "Runs" }).querySelectorAll("path.recharts-rectangle")].filter((p) => p.getAttribute("fill") === "red");
    expect(red).toHaveLength(1);
    fireEvent.click(red[0]);
    expect(onBarClick).toHaveBeenCalledWith(1, "bad");
  });
});
