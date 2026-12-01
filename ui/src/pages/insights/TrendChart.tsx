import { useNavigate } from "react-router";

import { formatDuration } from "../../format";
import { RunStatus } from "../../gen/ajs/v1/run_pb";
import { BarChart, LineChart, type ChartRow } from "../../ui/Chart";
import { statusColor } from "../../ui/chartColor";
import { runsHref } from "./drill";
import { runSeries, usd, type TrendKind, type TrendRow } from "./trendRows";

// Loaded with React.lazy from Trends: this is the only Insights module that
// imports the chart wrapper, so recharts stays out of the page's chunk.

const percent = (v: number) => `${v}%`;
// A rate stops at 100%.
const rateTicks = [0, 25, 50, 75, 100];

// row is a chart row of the fields given; a value left out stays out, so a
// line has a gap there.
function chartRows(rows: TrendRow[], fields: (keyof TrendRow)[]): ChartRow[] {
  return rows.map((r) => {
    const out: ChartRow = { day: r.day };
    for (const f of fields) {
      const v = r[f];
      if (typeof v === "number") out[f] = v;
    }
    return out;
  });
}

type Props = { kind: TrendKind; rows: TrendRow[]; job: string; height: number };

// TrendChart draws one trend card's chart. A click on a bar (or a point)
// opens the Runs page for that bucket's window.
export default function TrendChart({ kind, rows, job, height }: Props) {
  const navigate = useNavigate();
  const at = (i: number) => rows[i]?.window;
  const go = (i: number, opts: { statuses?: RunStatus[]; late?: boolean } = {}) => {
    const w = at(i);
    if (w) void navigate(runsHref({ job, ...opts, from: w.from, to: w.to }));
  };
  switch (kind) {
    case "runs": {
      const data: ChartRow[] = rows.map((r) => Object.fromEntries([["day", r.day], ...runSeries.map((s) => [s.key, r[s.field]])]));
      return (
        <BarChart
          stacked
          data={data}
          series={runSeries}
          xKey="day"
          height={height}
          ariaLabel="Runs by status"
          onBarClick={(i, key) => {
            const s = runSeries.find((x) => x.key === key);
            const w = at(i);
            if (s && w) void navigate(s.href({ job, window: w }));
          }}
        />
      );
    }
    case "rate":
      return (
        <LineChart
          data={chartRows(rows, ["rate"])}
          series={[{ key: "rate", label: "Success rate", color: statusColor("succeeded") }]}
          xKey="day"
          height={height}
          ariaLabel="Success rate"
          valueFormat={percent}
          yTicks={rateTicks}
          onPointClick={(i) => go(i, { statuses: [RunStatus.SUCCEEDED, RunStatus.FAILED] })}
        />
      );
    case "duration":
      return (
        <LineChart
          data={chartRows(rows, ["p50", "p95"])}
          series={[
            { key: "p50", label: "p50", color: statusColor("running") },
            { key: "p95", label: "p95", color: statusColor("late") },
          ]}
          xKey="day"
          height={height}
          ariaLabel="Duration of succeeded runs, p50 and p95"
          valueFormat={formatDuration}
          onPointClick={(i) => go(i, { statuses: [RunStatus.SUCCEEDED] })}
        />
      );
    case "late":
      return (
        <BarChart
          data={chartRows(rows, ["late"])}
          series={[{ key: "late", label: "Late", color: statusColor("late") }]}
          xKey="day"
          height={height}
          ariaLabel="Late runs"
          onBarClick={(i) => go(i, { late: true })}
        />
      );
    case "cost":
      return (
        <BarChart
          data={chartRows(rows, ["cost"])}
          series={[{ key: "cost", label: "Cost", color: "brand.solid" }]}
          xKey="day"
          height={height}
          ariaLabel="Cost in dollars"
          valueFormat={usd}
          onBarClick={(i) => go(i)}
        />
      );
  }
}
