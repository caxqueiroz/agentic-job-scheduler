import { BarChart, type ChartSeries } from "../../ui/Chart";
import type { ChartRow } from "./stats";

// Loaded with React.lazy from HomePage: this is the only Home module that
// imports the chart wrapper, so recharts stays out of the Home chunk.

const series: ChartSeries[] = [
  { key: "succeeded", label: "Succeeded", color: "state.succeeded.solid" },
  { key: "failed", label: "Failed", color: "state.failed.solid" },
  { key: "running", label: "Running", color: "state.running.solid" },
  { key: "queued", label: "Pending", color: "state.queued.solid" },
  { key: "cancelled", label: "Cancelled", color: "state.cancelled.solid" },
];

export default function RunsChart({ rows, height }: { rows: ChartRow[]; height: number }) {
  return <BarChart stacked data={rows} series={series} xKey="time" height={height} ariaLabel="Runs over time" />;
}
