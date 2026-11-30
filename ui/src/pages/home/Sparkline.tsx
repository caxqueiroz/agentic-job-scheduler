import { Box } from "@chakra-ui/react";

// Sparkline is a tiny line of percentages (0 to 100), one point per bucket.
// A null point (no finished runs) breaks the line. Plain SVG, no chart
// library, so it costs nothing on the first load.
export function Sparkline({ points, label, color, width = 112, height = 28 }: { points: readonly (number | null)[]; label: string; color: string; width?: number; height?: number }) {
  const pad = 2;
  const n = points.length;
  const x = (i: number) => (n <= 1 ? width / 2 : pad + (i * (width - 2 * pad)) / (n - 1));
  // The low end follows the data (to the 10 below its minimum), so a rate
  // that moves between 95 and 100 still shows its dips.
  const defined = points.filter((v): v is number => v !== null);
  const lo = defined.length ? Math.max(0, Math.floor((Math.min(...defined) - 10) / 10) * 10) : 0;
  const y = (v: number) => pad + ((100 - v) * (height - 2 * pad)) / (100 - lo);
  // Runs of defined points, each drawn as one polyline (or a dot alone).
  const runs: [number, number][][] = [];
  let cur: [number, number][] = [];
  points.forEach((v, i) => {
    if (v === null) {
      if (cur.length) runs.push(cur);
      cur = [];
      return;
    }
    cur.push([x(i), y(v)]);
  });
  if (cur.length) runs.push(cur);
  return (
    <Box as="span" display="inline-flex" color={color} flex={`0 1 ${width}px`} minW="40px" role="img" aria-label={label} title={label}>
      {/* It shrinks to fit a narrow card; the stroke keeps its width. */}
      <svg width="100%" height={height} viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" aria-hidden="true">
        <line x1={pad} x2={width - pad} y1={height - pad} y2={height - pad} stroke="currentColor" strokeOpacity="0.2" strokeWidth="1" vectorEffect="non-scaling-stroke" />
        {runs.map((r, i) =>
          r.length === 1 ? (
            <circle key={i} cx={r[0][0]} cy={r[0][1]} r="1.75" fill="currentColor" />
          ) : (
            <polyline key={i} points={r.map(([px, py]) => `${px.toFixed(1)},${py.toFixed(1)}`).join(" ")} fill="none" stroke="currentColor" strokeWidth="1.75" strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
          ),
        )}
      </svg>
    </Box>
  );
}
