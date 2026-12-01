import { Chart, useChart } from "@chakra-ui/charts";
import { Box, VisuallyHidden } from "@chakra-ui/react";
import {
  Bar,
  BarChart as RechartsBarChart,
  CartesianGrid,
  Legend,
  Line,
  LineChart as RechartsLineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";

import { shortDate } from "./shortDate";

// Charts live in the tabs' own chunks: import this module only from a lazy
// page, so recharts stays out of the first load.

export type ChartRow = Record<string, string | number>;

export type ChartSeries = {
  // The field of a row that holds the value.
  key: string;
  // The name shown in the legend, the tooltip and the table.
  label: string;
  // A colour token ("state.failed.solid", "blue.solid") or a CSS colour.
  color: string;
};

type CommonProps = {
  data: ChartRow[];
  series: ChartSeries[];
  // The field of a row that holds its x label.
  xKey: string;
  // In pixels; default 240.
  height?: number;
  // What the chart shows, for screen readers.
  ariaLabel: string;
  // Appended to the y axis ticks ("s"), so the legend carries no units.
  yUnit?: string;
};

const tick = { fontSize: 12 };
// A tick needs about 56 px, so labels never touch; the ends always show.
const xAxisProps = {
  axisLine: false,
  tickLine: false,
  tick,
  tickMargin: 6,
  minTickGap: 28,
  interval: "preserveStartEnd",
  tickFormatter: (v: string) => shortDate(String(v)),
} as const;
const yAxisProps = { axisLine: false, tickLine: false, tick, width: 36, tickCount: 4 } as const;

type Format = (value: number) => string;

// DataTable is the chart's data as a table, visually hidden, for screen
// readers (the picture itself is one image to them).
function DataTable({ data, series, xKey, ariaLabel, format }: CommonProps & { format: Format }) {
  return (
    <VisuallyHidden>
      <table aria-label={ariaLabel}>
        <thead>
          <tr>
            <th scope="col">{xKey}</th>
            {series.map((s) => (
              <th key={s.key} scope="col">
                {s.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {data.map((row, i) => (
            <tr key={i}>
              <th scope="row">{String(row[xKey])}</th>
              {series.map((s) => (
                <td key={s.key}>{typeof row[s.key] === "number" ? format(row[s.key] as number) : String(row[s.key] ?? "")}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </VisuallyHidden>
  );
}

const plain: Format = (v) => String(v);

function useSeriesChart(data: ChartRow[], series: ChartSeries[], stacked: boolean) {
  return useChart<ChartRow>({
    data,
    series: series.map((s) => ({ name: s.key, label: s.label, color: s.color, stackId: stacked ? "stack" : undefined })),
  });
}

type BarProps = CommonProps & {
  stacked?: boolean;
  // Formats the y axis, the tooltip and the table (a cost); without it the
  // axis counts in whole numbers.
  valueFormat?: Format;
  // Called with the row's index and the series' key when a bar is clicked;
  // the bars then show a pointer.
  onBarClick?: (index: number, seriesKey: string) => void;
};

// BarChart draws one bar per series for each row, stacked or side by side.
export function BarChart({ stacked = false, height = 240, valueFormat, onBarClick, ...props }: BarProps) {
  const { data, series, xKey, ariaLabel, yUnit } = props;
  const chart = useSeriesChart(data, series, stacked);
  const format = valueFormat ?? plain;
  return (
    <Box>
      <Box role="img" aria-label={ariaLabel}>
        <Chart.Root chart={chart} h={`${height}px`} aspectRatio="auto">
          <ResponsiveContainer width="100%" height="100%">
          <RechartsBarChart data={chart.data} margin={{ left: 0, right: 12, top: 4 }}>
            <CartesianGrid stroke={chart.color("border.muted")} vertical={false} />
            <XAxis dataKey={chart.key(xKey)} {...xAxisProps} />
            <YAxis
              {...yAxisProps}
              width={valueFormat ? 52 : yAxisProps.width}
              allowDecimals={valueFormat !== undefined}
              tickFormatter={(v: number) => (valueFormat ? valueFormat(v) : `${v}${yUnit ?? ""}`)}
            />
            <Tooltip
              cursor={false}
              animationDuration={100}
              content={<Chart.Tooltip formatter={valueFormat && ((v: string | number) => (typeof v === "number" ? valueFormat(v) : String(v)))} />}
            />
            {series.length > 1 && <Legend content={<Chart.Legend />} />}
            {chart.series.map((s) => (
              <Bar
                key={s.name}
                isAnimationActive={false}
                dataKey={chart.key(s.name)}
                fill={chart.color(s.color)}
                stackId={s.stackId}
                cursor={onBarClick ? "pointer" : undefined}
                onClick={onBarClick && ((_: unknown, index: number) => onBarClick(index, String(s.name)))}
              />
            ))}
          </RechartsBarChart>
          </ResponsiveContainer>
        </Chart.Root>
      </Box>
      <DataTable {...props} format={format} />
    </Box>
  );
}

// LineChart draws one line per series. valueFormat formats the y axis, the
// tooltip and the table (a duration, a cost). A row without a series' value
// is a gap in that line. onPointClick is called with the index of the row
// clicked; the chart then shows a pointer. yTicks fixes the y axis's ticks,
// and its ends to the first and last (a percentage stops at 100), instead of
// rounding them past the data.
export function LineChart({
  height = 240,
  valueFormat = plain,
  onPointClick,
  yTicks,
  ...props
}: CommonProps & { valueFormat?: Format; onPointClick?: (index: number) => void; yTicks?: number[] }) {
  const { data, series, xKey, ariaLabel } = props;
  const chart = useSeriesChart(data, series, false);
  return (
    <Box>
      <Box role="img" aria-label={ariaLabel}>
        <Chart.Root chart={chart} h={`${height}px`} aspectRatio="auto">
          <ResponsiveContainer width="100%" height="100%">
          <RechartsLineChart
            data={chart.data}
            margin={{ left: 0, right: 12, top: 4 }}
            style={onPointClick ? { cursor: "pointer" } : undefined}
            onClick={
              onPointClick &&
              ((state) => {
                const i = Number(state.activeTooltipIndex ?? NaN);
                if (Number.isInteger(i)) onPointClick(i);
              })
            }
          >
            <CartesianGrid stroke={chart.color("border.muted")} vertical={false} />
            <XAxis dataKey={chart.key(xKey)} {...xAxisProps} />
            <YAxis {...yAxisProps} width={52} domain={yTicks && [yTicks[0], yTicks[yTicks.length - 1]]} ticks={yTicks} tickFormatter={(v: number) => valueFormat(v)} />
            <Tooltip
              cursor={false}
              animationDuration={100}
              content={<Chart.Tooltip formatter={(v: string | number) => (typeof v === "number" ? valueFormat(v) : String(v))} />}
            />
            {series.length > 1 && <Legend content={<Chart.Legend />} />}
            {chart.series.map((s) => (
              <Line
                key={s.name}
                type="monotone"
                isAnimationActive={false}
                dataKey={chart.key(s.name)}
                stroke={chart.color(s.color)}
                strokeWidth={2}
                dot={{ r: 2 }}
              />
            ))}
          </RechartsLineChart>
          </ResponsiveContainer>
        </Chart.Root>
      </Box>
      <DataTable {...props} format={valueFormat} />
    </Box>
  );
}
