import { BarChart, type ChartRow as WrapperRow, type ChartSeries } from "../../ui/Chart";
import type { ChartRow } from "./stats";

// Loaded with React.lazy from HomePage: this is the only Home module that
// imports the chart wrapper, so recharts stays out of the Home chunk.

// recharts sorts legend items by their data key, so the keys carry the order
// (the stack from the bottom, as in Run states): 1 Succeeded ... 5 Cancelled.
const series: (ChartSeries & { field: keyof Omit<ChartRow, "time"> })[] = [
  { key: "s1_succeeded", field: "succeeded", label: "Succeeded", color: "state.succeeded.solid" },
  { key: "s2_failed", field: "failed", label: "Failed", color: "state.failed.solid" },
  { key: "s3_running", field: "running", label: "Running", color: "state.running.solid" },
  { key: "s4_pending", field: "queued", label: "Pending", color: "state.queued.solid" },
  { key: "s5_cancelled", field: "cancelled", label: "Cancelled", color: "state.cancelled.solid" },
];

export default function RunsChart({ rows, height }: { rows: ChartRow[]; height: number }) {
  const data: WrapperRow[] = rows.map((r) => Object.fromEntries([["time", r.time], ...series.map((s) => [s.key, r[s.field]])]));
  return <BarChart stacked data={data} series={series} xKey="time" height={height} ariaLabel="Runs over time" />;
}
