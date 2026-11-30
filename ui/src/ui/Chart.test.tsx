import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { renderApp } from "../test/render";
import { BarChart, LineChart } from "./Chart";
import { shortDate } from "./shortDate";
import { statusColor } from "./chartColor";

const data = [
  { day: "Mon", ok: 3, bad: 1 },
  { day: "Tue", ok: 5, bad: 0 },
];
const series = [
  { key: "ok", label: "Succeeded", color: statusColor("succeeded") },
  { key: "bad", label: "Failed", color: statusColor("failed") },
];

describe("Chart", () => {
  it("BarChart renders a screen-reader table with the data rows", () => {
    renderApp(<BarChart data={data} series={series} xKey="day" stacked ariaLabel="Runs per day" />);
    const table = screen.getByRole("table", { name: "Runs per day" });
    expect(within(table).getAllByRole("columnheader").map((c) => c.textContent)).toEqual(["day", "Succeeded", "Failed"]);
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows.map((r) => [...within(r).getAllByRole("rowheader"), ...within(r).getAllByRole("cell")].map((c) => c.textContent))).toEqual([
      ["Mon", "3", "1"],
      ["Tue", "5", "0"],
    ]);
  });

  it("LineChart renders the table, formatting values with valueFormat", () => {
    renderApp(
      <LineChart data={data} series={[series[0]]} xKey="day" ariaLabel="Succeeded per day" valueFormat={(v) => `${v} runs`} />,
    );
    const table = screen.getByRole("table", { name: "Succeeded per day" });
    expect(within(table).getAllByRole("cell").map((c) => c.textContent)).toEqual(["3 runs", "5 runs"]);
    expect(within(table).getAllByRole("rowheader").map((c) => c.textContent)).toEqual(["Mon", "Tue"]);
  });

  it("labels the picture and hides the table's visual footprint", () => {
    renderApp(<BarChart data={data} series={series} xKey="day" ariaLabel="Runs per day" />);
    expect(screen.getByRole("img", { name: "Runs per day" })).toBeInTheDocument();
    expect(getComputedStyle(screen.getByRole("table", { name: "Runs per day" }).parentElement!).position).toBe("absolute");
  });

  it("takes the colour of a status from its palette token", () => {
    expect(statusColor("failed")).toBe("state.failed.solid");
    expect(statusColor("succeeded")).toBe("state.succeeded.solid");
  });

  it("shortens ISO dates to Nov 3 style and leaves other labels alone", () => {
    expect(shortDate("2026-11-03")).toBe("Nov 3");
    expect(shortDate("2026-12-01")).toBe("Dec 1");
    expect(shortDate("11-30 21:28")).toBe("11-30 21:28");
  });
});
